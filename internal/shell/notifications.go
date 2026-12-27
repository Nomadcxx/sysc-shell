package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/notifyclient"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// notifyState is the shell's projection of service-owned notifications. It
// lives under Registry.mu; only the Wayland owner applies messages. The shell
// never invents expiry: lifetimes arrive with snapshots and deltas and are
// refreshed by renew replies.
type notifyState struct {
	mu           sync.Mutex
	generation   uint64
	active       map[uint32]protocol.Notification
	lifetimes    map[uint32]protocol.Lifetime
	history      []protocol.HistoryEntry
	capabilities []string
	onDND        func(on bool)

	// outputs is the set of configured connector names the projection
	// projects to. Zero outputs means everything is suppressed.
	outputs                     []string
	dnd                         bool
	dndUntil                    time.Time
	dndSince                    time.Time
	centerOpen                  bool
	centerOpenSince             time.Time
	pendingSuppressionIntervals []notifySuppressionInterval
}

type notifySuppressionInterval struct {
	start time.Time
	end   time.Time
	dnd   bool
}

func newNotifyState() *notifyState {
	return &notifyState{
		active:    make(map[uint32]protocol.Notification),
		lifetimes: make(map[uint32]protocol.Lifetime),
	}
}

func (r *Registry) notificationRasterLocked(img *protocol.Image) *ui.Image {
	return r.notificationImages.get(img)
}

// notificationLeadImageLocked picks the card's lead image in FDO precedence:
// a decoded image-data beats the app_icon hint, which beats the Icon= key of
// the desktop entry the notification names. sysc-notify keeps DesktopEntry on
// the wire and clears AppIcon when it decodes an image, so asking for the icon
// first would let the desktop entry take over as soon as the icon worker
// answers, one frame after the picture was drawn. GH #380.
func (r *Registry) notificationLeadImageLocked(appIcon, desktopEntry string, img *protocol.Image) *ui.Image {
	if raster := r.notificationRasterLocked(img); raster != nil {
		return raster
	}
	return r.notifyIcon(appIcon, desktopEntry)
}

func (r *Registry) pruneNotificationRastersLocked() {
	live := make(map[*protocol.Image]struct{})
	if r.notify != nil {
		r.notify.mu.Lock()
		for _, notification := range r.notify.active {
			if notification.Image != nil {
				live[notification.Image] = struct{}{}
			}
		}
		for _, entry := range r.notify.history {
			if entry.Image != nil {
				live[entry.Image] = struct{}{}
			}
		}
		r.notify.mu.Unlock()
	}
	r.notificationImages.prune(live)
}

func notificationMessageRetiresImages(m notifyclient.Message) bool {
	switch m.Kind {
	case notifyclient.KindSnapshot, notifyclient.KindDisconnected:
		return true
	case notifyclient.KindDelta:
		switch m.Delta.Kind {
		case protocol.DeltaReplaced, protocol.DeltaClosed, protocol.DeltaHistoryRemoved, protocol.DeltaHistoryCleared:
			return true
		}
	}
	return false
}

// applyNotify applies one immutable client message. Messages from a stale
// generation are discarded; a disconnect drops everything so a reconnecting
// snapshot starts clean.
func (s *notifyState) applyNotify(m notifyclient.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch m.Kind {
	case notifyclient.KindSnapshot:
		s.generation = m.Generation
		s.active = make(map[uint32]protocol.Notification, len(m.Snapshot.Active))
		s.lifetimes = make(map[uint32]protocol.Lifetime, len(m.Snapshot.Lifetimes))
		for _, n := range m.Snapshot.Active {
			s.active[n.ID] = n
		}
		for _, lt := range m.Snapshot.Lifetimes {
			s.lifetimes[lt.ID] = lt
		}
		s.history = append(s.history[:0], m.Snapshot.History...)
		s.capabilities = append(s.capabilities[:0], m.Capabilities...)

	case notifyclient.KindDelta:
		if m.Generation != s.generation {
			return
		}
		d := m.Delta
		switch d.Kind {
		case protocol.DeltaAdded, protocol.DeltaReplaced:
			if d.Notification != nil {
				s.active[d.Notification.ID] = *d.Notification
			}
			if d.Lifetime != nil {
				s.lifetimes[d.Lifetime.ID] = *d.Lifetime
			}
		case protocol.DeltaClosed:
			delete(s.active, d.ID)
			delete(s.lifetimes, d.ID)
		case protocol.DeltaHistoryAdded:
			if d.History != nil {
				s.history = append(s.history, *d.History)
			}
		case protocol.DeltaHistoryRemoved:
			// One entry per delta, in ID: eviction, expiry, removal, and the
			// old entry an id that is added again replaces.
			for i, e := range s.history {
				if e.ID == d.ID {
					s.history = append(s.history[:i], s.history[i+1:]...)
					break
				}
			}
		case protocol.DeltaHistoryCleared:
			s.history = s.history[:0]
		case protocol.DeltaHistorySeen:
			seen := make(map[uint32]bool, len(d.IDs))
			for _, id := range d.IDs {
				seen[id] = true
			}
			for i := range s.history {
				if seen[s.history[i].ID] {
					s.history[i].Seen = true
				}
			}
		}

	case notifyclient.KindReply:
		// Renew replies refresh the authoritative lifetimes in place.
		if m.Generation != s.generation {
			return
		}
		for _, lt := range m.Reply.Lifetimes {
			s.lifetimes[lt.ID] = lt
		}

	case notifyclient.KindDisconnected:
		s.generation = 0
		s.active = make(map[uint32]protocol.Notification)
		s.lifetimes = make(map[uint32]protocol.Lifetime)
		s.history = s.history[:0]
		s.capabilities = nil
	}
}

func (s *notifyState) rememberSuppressionLocked(start, end time.Time, dnd bool) {
	if start.IsZero() || !end.After(start) {
		return
	}
	s.pendingSuppressionIntervals = append(s.pendingSuppressionIntervals, notifySuppressionInterval{start: start, end: end, dnd: dnd})
}

// suppressionIntervals returns completed intervals plus any suppression
// still active at now. Deltas can arrive after the interval that created them.
func (s *notifyState) suppressionIntervals(now time.Time) []notifySuppressionInterval {
	s.expireDND(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suppressionIntervalsLocked(now)
}

// takeSuppressionIntervals returns and clears completed intervals since the
// previous service snapshot. A reconnect or resync snapshot can distinguish
// suppressed arrivals from later ones.
func (s *notifyState) takeSuppressionIntervals(now time.Time) []notifySuppressionInterval {
	s.expireDND(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	intervals := s.suppressionIntervalsLocked(now)
	s.pendingSuppressionIntervals = nil
	return intervals
}

func (s *notifyState) suppressionIntervalsLocked(now time.Time) []notifySuppressionInterval {
	intervals := append([]notifySuppressionInterval(nil), s.pendingSuppressionIntervals...)
	if s.dndActiveLocked(now) && !s.dndSince.IsZero() {
		intervals = append(intervals, notifySuppressionInterval{start: s.dndSince, end: s.dndUntil, dnd: true})
	}
	if s.centerOpen && !s.centerOpenSince.IsZero() {
		intervals = append(intervals, notifySuppressionInterval{start: s.centerOpenSince})
	}
	return intervals
}

func (s *notifyState) activeIDs() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]uint32, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	return ids
}

func (s *notifyState) lifetime(id uint32) *protocol.Lifetime {
	s.mu.Lock()
	defer s.mu.Unlock()
	lt, ok := s.lifetimes[id]
	if !ok {
		return nil
	}
	return &lt
}

func (s *notifyState) summary(id uint32) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[id].Summary
}

func (s *notifyState) idsForGroup(key, filter string, now time.Time) []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if filter == "" {
		filter = "all"
	}
	var ids []uint32
	for _, n := range s.active {
		k := n.DesktopEntry
		if k == "" {
			k = n.AppName
		}
		if strings.ToLower(k) == key && historyFilter(filter, n.Timestamp, now) {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

func (s *notifyState) historyCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.history)
}

// Registry-facing wrappers. The registry owns one notifyState; tests reach
// through these rather than the lock directly.
func (r *Registry) applyNotify(m notifyclient.Message) {
	arrived := r.notify.arrival(m)
	r.notify.applyNotify(m)
	r.pluginToasts.apply(m)
	// A snapshot is the service answering: anything held back while it was
	// unreachable, such as the startup theme apply's report, can go now.
	if m.Kind == notifyclient.KindSnapshot {
		r.flushTemplateToasts()
	}
	var batteryAction *batteryProducerAction
	if r.batteryWarning != nil {
		switch m.Kind {
		case notifyclient.KindSnapshot:
			batteryAction = r.batteryWarning.snapshot(m.Generation, m.Capabilities)
		case notifyclient.KindReply:
			batteryAction = r.batteryWarning.reply(m.Generation, m.RequestID, m.Reply)
		case notifyclient.KindDisconnected:
			batteryAction = r.batteryWarning.disconnect(m.Generation)
		}
	}
	if m.Kind == notifyclient.KindReply {
		// ponytail: replies only refresh protocol state; rebuilding unchanged surfaces would restart the renewal loop.
		r.dispatchBatteryWarning(batteryAction)
		return
	}
	r.mu.Lock()
	if arrived {
		r.cueNotificationLocked()
		if r.toasts != nil && m.Delta.Notification != nil {
			r.toasts.suppressArrival(*m.Delta.Notification)
		}
	}
	if m.Kind == notifyclient.KindSnapshot && r.toasts != nil {
		r.toasts.suppressSnapshotArrivals(m.Snapshot.Active)
	}
	if notificationMessageRetiresImages(m) {
		r.pruneNotificationRastersLocked()
	}
	if r.toasts != nil {
		r.toasts.recompute()
	}
	// The bar badge reads unread history.
	var bars []uint32
	for global, bar := range r.bars {
		if bar.apply(r.viewLocked(bar.connector())) {
			bars = append(bars, global)
		}
	}
	var out uint32
	var open bool
	if h := r.panelHosts[PanelNotifications]; h != nil {
		r.rebuildPanel(h)
		out, open = h.output, true
	}
	// The centre is open, so anything unseen is on screen: mark it seen the
	// same way opening the centre does. The daemon confirms with a
	// history-seen delta; an unreachable daemon leaves the badge as it was.
	if open {
		if ids := r.notify.unseenIDs(); len(ids) > 0 {
			if err := r.sendNotify(protocol.Command{Kind: protocol.CommandHistoryMarkSeen, IDs: ids}); err != nil {
				fmt.Fprintf(os.Stderr, "sysc-shell: mark notifications seen: %v\n", err)
			}
		}
	}
	controlOut, controlOpen := r.rebuildControlCentreLocked()
	r.mu.Unlock()
	r.publish(bars)
	if open {
		r.publishSurface(out, panelSurfaceID(PanelNotifications))
	}
	if controlOpen {
		r.publishSurface(controlOut, panelSurfaceID(PanelControlCenter))
	}
	r.dispatchBatteryWarning(batteryAction)
}

// arrival reports whether m brings a new notification into the projection:
// an add in the current generation. A replacement, a close, a history change,
// a snapshot and a stale delta are not arrivals, so none of them can cue.
func (s *notifyState) arrival(m notifyclient.Message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.Kind == notifyclient.KindDelta && m.Generation == s.generation &&
		m.Delta.Kind == protocol.DeltaAdded && m.Delta.Notification != nil
}

func (r *Registry) notifyActiveIDs() []uint32 { return r.notify.activeIDs() }
func (r *Registry) notifyLifetime(id uint32) *protocol.Lifetime {
	return r.notify.lifetime(id)
}
func (r *Registry) notifySummary(id uint32) string { return r.notify.summary(id) }
func (r *Registry) notifyHistoryCount() int        { return r.notify.historyCount() }

// sendNotify sends one command to the daemon. Most callers ignore the error:
// with the daemon gone, a dismiss or an action has nothing to act on.
func (r *Registry) sendNotify(c protocol.Command) error {
	if r == nil || r.notifySender == nil {
		return errNotifyUnavailable
	}
	_, err := r.notifySender.Send(c)
	return err
}

// invokeNotifyAction sends a click on notification id to the service, which
// closes the toast, and to the plugin that posted it, if one did. Opening the
// notification also focuses the app that sent it; its other actions, such as
// marking a message read, leave focus alone. Caller holds r.mu.
func (r *Registry) invokeNotifyAction(id uint32, key string) {
	if err := r.sendNotify(protocol.Command{Kind: protocol.CommandAction, ID: id, ActionKey: key}); err == nil && key == "default" {
		r.focusSenderLocked(id)
	}
	r.pluginToasts.route(id, key)
}

var errNotifyUnavailable = errors.New("notifications are not available")

// notifyCommandSender is the client's Send seam: one method, so tests can
// record instead of dialing.
type notifyCommandSender interface {
	Send(protocol.Command) (uint64, error)
}

type notifyProducerSender interface {
	SendProducer(protocol.Command) (uint64, error)
}

// BindNotifications wires the toast host and the command sender. main calls
// it once before running the client; tests that drive applyNotify directly
// leave it nil.
func (r *Registry) BindNotifications(sender notifyCommandSender) {
	r.notifySender = sender
	r.producerSender, _ = sender.(notifyProducerSender)
	r.toasts = newToastHost(r, nil)
	r.toasts.startLeaseRenew(presentationLeaseRenew)
}

// PluginNotify is the plugin host's notify seam: it republishes each plugin
// toast as a producer command with a unique key, because the service replaces
// live notifications that share one key. The reply ID is the client request
// ID; plugins treat it as opaque. A click on one of the toast's actions goes
// to owner as well as to the service.
func (r *Registry) PluginNotify(ctx context.Context, owner pluginToastOwner, p v1.NotifyParams) (v1.NotifyResult, error) {
	if r.producerSender == nil {
		return v1.NotifyResult{}, errNotifyUnavailable
	}
	// A call the plugin's session already gave up on must not post.
	if err := ctx.Err(); err != nil {
		return v1.NotifyResult{}, err
	}
	urgency := protocol.UrgencyNormal
	switch p.Urgency {
	case v1.UrgencyLow:
		urgency = protocol.UrgencyLow
	case v1.UrgencyCritical:
		urgency = protocol.UrgencyCritical
	}
	timeout := p.TimeoutMS
	if timeout <= 0 {
		timeout = -1 // server default; 0 would mean never expire
	}
	var actions []protocol.Action
	for _, a := range p.Actions {
		actions = append(actions, protocol.Action{Key: a.Key, Label: a.Label})
	}
	id, err := r.pluginToasts.publish(owner, func() (uint64, error) {
		return r.publishToast(fmt.Sprintf("sysc-shell:plugin-toast:%d", r.pluginNotifySeq.Add(1)),
			p.Summary, p.Body, urgency, timeout, actions)
	})
	if err != nil {
		return v1.NotifyResult{}, err
	}
	return v1.NotifyResult{ID: uint32(id)}, nil
}

// publishToast posts one sysc-shell toast through the service's producer
// protocol. A timeout of -1 is the service default; 0 never expires.
func (r *Registry) publishToast(key, summary, body string, urgency protocol.Urgency, timeoutMS int32, actions []protocol.Action) (uint64, error) {
	if r.producerSender == nil {
		return 0, errNotifyUnavailable
	}
	return r.producerSender.SendProducer(protocol.Command{
		Kind: protocol.CommandProducerPublish,
		Producer: &protocol.ProducerRequest{
			Key:             key,
			AppName:         "sysc-shell",
			Summary:         summary,
			Body:            body,
			Urgency:         urgency,
			ExpireTimeoutMS: timeoutMS,
			Actions:         actions,
		},
	})
}

// NotifyMessages returns the channel the notifyclient publishes to and main
// drains onto applyNotify.
func (r *Registry) NotifyMessages() chan notifyclient.Message { return r.notifyCh }

// ApplyNotify applies one client message. main's pump calls it; the exported
// form keeps applyNotify reachable for the wiring layer only.
func (r *Registry) ApplyNotify(m notifyclient.Message) { r.applyNotify(m) }

// SyncToastOutputs opens or closes toast surfaces as outputs come and go.
// The registry calls it from its output bookkeeping, with no lock held: the
// toast host's own state is under Registry.mu, because the compositor drives
// its configure, paint, and pointer callbacks on another goroutine.
func (r *Registry) SyncToastOutputs(globals map[string]uint32) {
	r.notify.mu.Lock()
	connectors := make([]string, 0, len(globals))
	for c := range globals {
		connectors = append(connectors, c)
	}
	r.notify.outputs = connectors
	r.notify.mu.Unlock()

	r.mu.Lock()
	if r.toasts != nil {
		r.toasts.syncOutputs(globals)
	}
	var effects depthClockEffects
	if r.depthClocks != nil {
		effects = r.depthClocks.syncOutputsLocked(globals)
	}
	r.mu.Unlock()
	if r.depthClocks != nil {
		r.depthClocks.emit(effects)
	}
}
