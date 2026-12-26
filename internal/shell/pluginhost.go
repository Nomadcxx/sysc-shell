package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"log/slog"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/icons"
	"github.com/Nomadcxx/sysc-shell/internal/ipc"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/plugin/lint"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// PluginHostOptions is how the process attaches discovery, state, and notify.
type PluginHostOptions struct {
	Roots    []plugin.Root
	StateDir string
	// Notify posts a plugin's toast; the owner hears clicks on its actions.
	Notify func(context.Context, pluginToastOwner, v1.NotifyParams) (v1.NotifyResult, error)
	// Launcher is the shell binary, which applies each plugin's boundary
	// before executing it (plugin.LaunchFlag). Empty starts plugins directly.
	Launcher string
	// WithheldToast tells the user a plugin's click was refused because the
	// plugin changed since they approved it. Nil stays silent.
	WithheldToast func(id, name string, c plugin.Capability)
	// recordInputs keeps the test-only sent-input history. Production leaves it off.
	recordInputs bool
}

type pluginSlot struct {
	rt    *plugin.Runtime
	store plugin.StateStore
	// session is the runtime generation currently allowed to contribute state.
	// Registry.mu does not guard it; h.mu does.
	session uint64
	// ctx is cancelled by stopPlugin. The host context stays live across
	// disable, and the runtime never closes Messages, so this is what lets
	// pumpRuntime return.
	ctx    context.Context
	cancel context.CancelFunc
}

type pluginServiceKey struct {
	pluginID  string
	serviceID string
}

type pluginQuickAction struct {
	pluginID, serviceID string
	label, icon, action string
	status              v1.ServiceStatus
	running             bool
	hasStatus           bool
}

type detachedPluginView struct {
	id      string
	surface *pluginSurfaceHost
	pending []v1.InputEvent
}

type detachedPlugin struct {
	id    string
	slot  *pluginSlot
	views []detachedPluginView
}

type hostedView struct {
	ID         string
	Plugin     string
	Entry      string
	Instance   string
	Output     string
	Generation uint32
	Kind       v1.ViewKind
	Revision   uint64
	Root       *ui.Node
	// Events belongs to the rendered revision, not the newer wire tree.
	Events map[string][]v1.EventKind
	tree   *plugin.ViewTree
	Failed bool
	Label  string
	Width  int
	Height int
	// RequestedWidth/Height retain the manifest or panel.resize request;
	// Width/Height are the current host-granted bounds.
	RequestedWidth  int
	RequestedHeight int
	Title           string
	SurfaceKey      string
}

type pluginAnchor struct {
	Bounds     ui.Rect
	Output     string
	Generation uint32
}

type pluginHost struct {
	r    *Registry
	opts PluginHostOptions
	ctx  context.Context
	stop context.CancelFunc
	prep *plugin.Preparer

	mu               sync.Mutex
	surfaceMu        sync.Mutex
	syncQueueMu      sync.Mutex
	syncQueueRunning bool
	syncQueuePending bool
	syncQueueClosed  bool
	syncRuns         sync.WaitGroup
	starts           sync.WaitGroup
	closing          bool
	slots            map[string]*pluginSlot
	locations        pluginLocations
	views            map[string]*hostedView
	surfaces         map[string]*pluginSurfaceHost
	serviceStatuses  map[pluginServiceKey]v1.ServiceStatus
	// swapping holds plugin ids replace has stopped and not yet restarted.
	// ensure refuses to start one of these: a concurrent syncEnabled must not
	// resurrect the old copy while its directory is mid-swap.
	swapping            map[string]bool
	nextID              uint64
	recordInputs        bool
	inputs              []v1.InputEvent
	textOut             plugin.TextOut
	flushPending        bool
	flushTimer          *time.Timer
	flushing            sync.WaitGroup
	closed              []string
	panel               *hostedView
	wallpaperProjection pluginWallpaperProjection
	// lastAnchor keeps the last plugin trigger in bar-local coordinates, scoped
	// to the output view that delivered it. Panel placement converts it once.
	lastAnchor map[string]pluginAnchor
	// lastInput is when the user last sent input to each plugin, and
	// withheldToasted the copy (digest) each was last toasted for; see
	// withheldCall.
	lastInput       map[string]time.Time
	withheldToasted map[string]string
	catalog         plugin.Catalog
	// images decodes the absolute paths plugin image nodes name, off the
	// Wayland owner and under the worker's caps and bounded cache.
	images *icons.Worker
	// imageScale is the highest output scale in 120ths, so plugin images
	// decode at the physical pixels they paint rather than being enlarged
	// from their logical box. Zero reads as 100%.
	imageScale atomic.Int32
	// ensureRaceHook, when set, runs in ensure after a runtime has started but
	// before its slot is inserted. Production leaves it nil; tests use it to
	// land a concurrent replace's swapping mark inside that window.
	ensureRaceHook func(id string, rt *plugin.Runtime)
	// syncDropHook pauses a selected plugin removal before teardown. Tests use
	// it to interleave a newer config while the old slot is being removed.
	syncDropHook func(id string)
}

// The bar and tooltip slots are public because a plugin author needs them to
// check a view before shipping it: see plugin/lint. Camera+Record+Stop with the
// error-fill Record chip is ~128px under the host's measure; 120 failed and the
// bar showed "!" (no clicks).
const pluginBarViewWidth = lint.BarWidth
const pluginBarViewHeight = lint.BarHeight

var hostPluginCaps = []plugin.Capability{
	plugin.CapNotifications, plugin.CapPanels, plugin.CapSettings, plugin.CapState,
	plugin.CapFloatingSurfaces, plugin.CapWallpaper, plugin.CapClipboardRead,
	plugin.CapOpenURL, plugin.CapClipboardWrite, plugin.CapScreenshot,
	plugin.CapFiles, plugin.CapLocation,
	plugin.CapStateRead, plugin.CapStateWrite, plugin.CapWallpaperRead, plugin.CapWallpaperWrite,
	plugin.CapScreenshotCapture, plugin.CapScreenshotRead, plugin.CapOutputsRead, plugin.CapFilesBrowser,
}

// BindPlugins discovers enabled plugins and starts one runtime for each.
// Tests call it; production calls it once after NewRegistry.
func (r *Registry) BindPlugins(opts PluginHostOptions) error {
	ctx, stop := context.WithCancel(context.Background())
	h := &pluginHost{
		r:               r,
		opts:            opts,
		ctx:             ctx,
		stop:            stop,
		prep:            plugin.NewPreparer(2, plugin.Measure),
		slots:           make(map[string]*pluginSlot),
		views:           make(map[string]*hostedView),
		surfaces:        make(map[string]*pluginSurfaceHost),
		serviceStatuses: make(map[pluginServiceKey]v1.ServiceStatus),
		lastAnchor:      make(map[string]pluginAnchor),
		swapping:        make(map[string]bool),
		recordInputs:    opts.recordInputs,
	}
	h.images = icons.NewWorker(icons.FileResolver{}, h.applyPluginImage)
	go h.images.Run(ctx)
	r.mu.Lock()
	old := r.plugins
	r.plugins = h
	r.shutdown.plugins.store(h)
	r.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go h.pumpResults()
	return h.syncEnabled()
}

func (h *pluginHost) Close() {
	if h == nil {
		return
	}
	h.syncQueueMu.Lock()
	h.syncQueueClosed = true
	h.syncQueuePending = false
	h.syncQueueMu.Unlock()
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
	// Do not cancel the host context while a launch is completing: the
	// starting runtime must get a chance to stop cleanly before cancellation.
	// A worker can be parked on Registry.mu if a handler panic left it locked,
	// so bound this drain to the same grace period used by Registry.Close.
	drained := make(chan struct{})
	go func() {
		h.syncRuns.Wait()
		h.starts.Wait()
		close(drained)
	}()
	drainTimer := time.NewTimer(closeLockGrace)
	select {
	case <-drained:
	case <-drainTimer.C:
		slog.Warn("plugin host shutdown drain timed out; canceling outstanding launches", "grace", closeLockGrace)
	}
	drainTimer.Stop()
	h.settleTextFlush()
	h.mu.Lock()
	slots := h.slots
	views := h.views
	// Keystrokes still waiting on the flush timer have to reach the plugin
	// before Stop. Clearing the views first is what made flushText drop them.
	pending := h.textOut.Flush()
	h.noteInputsLocked(pending)
	h.slots = nil
	h.views = make(map[string]*hostedView)
	surfaces := h.surfaces
	h.surfaces = make(map[string]*pluginSurfaceHost)
	h.mu.Unlock()
	for i := range pending {
		v := views[pending[i].ViewID]
		if v == nil {
			continue
		}
		slot := slots[v.Plugin]
		if slot == nil {
			continue
		}
		_ = slot.rt.Send(&pending[i])
	}
	for _, surface := range surfaces {
		surface.closeWayland()
	}
	// Each plugin is asked to stop and given its grace period before the
	// host context goes: every plugin process runs under that context, so
	// cancelling it first killed them all before HostShutdown was sent, and
	// Notes lost whatever it had not yet autosaved. They stop in parallel so
	// the slowest grace, not their sum, bounds a shutdown under systemd's
	// stop timeout.
	var wg sync.WaitGroup
	for _, s := range slots {
		wg.Add(1)
		go func(s *pluginSlot) {
			defer wg.Done()
			s.rt.Stop()
		}(s)
	}
	wg.Wait()
	if h.stop != nil {
		h.stop()
	}
	for _, s := range slots {
		if h.r.depthClocks != nil {
			h.r.depthClocks.clearOwner(s.rt.Manifest().ID)
		}
	}
	if h.prep != nil {
		h.prep.Close()
	}
}

func (h *pluginHost) syncEnabled() error {
	cat, err := plugin.Discover(h.opts.Roots...)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.catalog = cat
	h.mu.Unlock()

	h.r.mu.Lock()
	enabled := append([]string(nil), h.r.cfg.Plugins.Enabled...)
	h.r.mu.Unlock()
	return h.finishSyncEnabled(enabled, cat, false)
}

// syncEnabledAsync keeps config reloads from waiting on plugin discovery and
// process handshakes on the Wayland owner. A burst becomes one follow-up pass;
// syncEnabled reads the committed config when each pass starts. syncBars
// publishes the resulting redraws through the registry's owner channel.
func (h *pluginHost) syncEnabledAsync() {
	h.syncQueueMu.Lock()
	if h.syncQueueClosed {
		h.syncQueueMu.Unlock()
		return
	}
	if h.syncQueueRunning {
		h.syncQueuePending = true
		h.syncQueueMu.Unlock()
		return
	}
	h.syncQueueRunning = true
	h.syncRuns.Add(1)
	h.syncQueueMu.Unlock()
	go h.runSyncEnabledQueue()
}

func (h *pluginHost) runSyncEnabledQueue() {
	defer h.syncRuns.Done()
	for {
		if err := h.syncEnabled(); err != nil {
			slog.Error("plugin sync after config reload failed", "err", err)
		}
		h.syncQueueMu.Lock()
		if h.syncQueueClosed || !h.syncQueuePending {
			h.syncQueueRunning = false
			h.syncQueueMu.Unlock()
			return
		}
		h.syncQueuePending = false
		h.syncQueueMu.Unlock()
	}
}

// syncEnabledLocked assumes Registry.mu is held (panel handle / enableLocked).
func (h *pluginHost) syncEnabledLocked() error {
	cat, err := plugin.Discover(h.opts.Roots...)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.catalog = cat
	h.mu.Unlock()
	enabled := append([]string(nil), h.r.cfg.Plugins.Enabled...)
	return h.finishSyncEnabled(enabled, cat, true)
}

func (h *pluginHost) finishSyncEnabled(enabled []string, cat plugin.Catalog, registryHeld bool) error {
	for _, id := range enabled {
		if err := h.ensure(id, cat, registryHeld); err != nil {
			// A plugin that cannot start still occupies its bar slot as a
			// placeholder; the rest of the bar must stay up.
			slog.Error("plugin start failed", "plugin", id, "err", err)
			continue
		}
	}
	h.mu.Lock()
	closing := h.closing
	h.mu.Unlock()
	if closing {
		return nil
	}

	if !registryHeld {
		h.r.mu.Lock()
	}
	want := make(map[string]bool, len(h.r.cfg.Plugins.Enabled))
	for _, id := range h.r.cfg.Plugins.Enabled {
		want[id] = true
	}
	h.mu.Lock()
	hasDrop := false
	for id := range h.slots {
		if !want[id] {
			hasDrop = true
			break
		}
	}
	h.mu.Unlock()
	if !hasDrop {
		if !registryHeld {
			h.r.mu.Unlock()
		}
	} else {
		// Surface opens take surfaceMu before consulting the runtime slot. Drop
		// selection must use the same order, so an old open cannot attach a view
		// after its slot has been detached. Registry.mu is released first when
		// the caller arrived from a locked handler.
		h.r.mu.Unlock()
		h.settleTextFlush()
		h.surfaceMu.Lock()
		h.r.mu.Lock()

		want = make(map[string]bool, len(h.r.cfg.Plugins.Enabled))
		for _, id := range h.r.cfg.Plugins.Enabled {
			want[id] = true
		}
		h.mu.Lock()
		var detached []detachedPlugin
		if !h.closing {
			for id := range h.slots {
				if !want[id] {
					detached = append(detached, h.detachPluginLocked(id))
				}
			}
		}
		closing = h.closing
		h.mu.Unlock()
		h.r.mu.Unlock()
		for _, old := range detached {
			if h.syncDropHook != nil {
				h.syncDropHook(old.id)
			}
			h.stopDetachedPlugin(old)
		}
		h.surfaceMu.Unlock()
		if registryHeld {
			h.r.mu.Lock()
		}
		if closing {
			return nil
		}
	}
	h.mu.Lock()
	closing = h.closing
	h.mu.Unlock()
	if closing {
		return nil
	}
	if registryHeld {
		h.syncBarsLocked()
	} else {
		h.syncBars()
	}
	return nil
}

func (h *pluginHost) ensure(id string, cat plugin.Catalog, registryHeld bool) error {
	h.mu.Lock()
	if h.closing || h.slots[id] != nil || h.swapping[id] {
		h.mu.Unlock()
		return nil
	}
	h.starts.Add(1)
	h.mu.Unlock()
	defer h.starts.Done()

	c, ok := cat.Lookup(id)
	if !ok {
		return fmt.Errorf("plugin %s is not installed", id)
	}
	var slot *pluginSlot
	rt := plugin.NewRuntime(c, plugin.RuntimeOptions{
		Supported: hostPluginCaps,
		Consent:   h.consentLookup(),
		Launcher:  h.opts.Launcher,
		StateDir:  h.stateDir(),
		Limits:    v1.DefaultLimits,
		SessionEnded: func(session uint64) {
			h.serviceSessionEnded(id, slot, session)
			h.clearWallpaperMasks(id)
		},
		SessionStarted: func(session uint64) {
			h.serviceSessionStarted(id, slot, session)
			h.reopenViews(id)
		},
	})
	store, err := plugin.OpenStore(h.stateDir(), id)
	if err != nil {
		return err
	}
	slotCtx, cancel := context.WithCancel(h.ctx)
	slot = &pluginSlot{rt: rt, store: store, ctx: slotCtx, cancel: cancel}
	if err := rt.Start(h.ctx); err != nil {
		cancel()
		return err
	}
	rt.SetCalls(plugin.NewDispatcher(h.callEnv(id, rt, store)))
	if h.ensureRaceHook != nil {
		h.ensureRaceHook(id, rt)
	}
	if !registryHeld {
		h.r.mu.Lock()
	}
	h.mu.Lock()
	if h.closing || h.swapping[id] || h.slots[id] != nil || !slices.Contains(h.r.cfg.Plugins.Enabled, id) {
		// The plugin was disabled, replaced, or closed while this runtime was
		// starting, or another ensure already won the insert.
		// Stop what was just started rather than let it occupy the slot.
		h.mu.Unlock()
		if !registryHeld {
			h.r.mu.Unlock()
		}
		cancel()
		rt.Stop()
		return nil
	}
	h.slots[id] = slot
	h.mu.Unlock()
	if !registryHeld {
		h.r.mu.Unlock()
	}
	go h.pumpRuntime(slot)
	if registryHeld {
		h.pushSettingsLocked(id, rt)
	} else {
		h.pushSettings(id, rt)
	}
	return nil
}

func (h *pluginHost) stateDir() string {
	if h.opts.StateDir != "" {
		return h.opts.StateDir
	}
	return plugin.StateRoot()
}

// consentLookup reads the approval ledger the store keeps in the managed root.
// It is read at every start, so an approval the store's worker records takes
// effect on the next start without the host caching it. With no managed root
// there is no ledger, and nothing is checked.
func (h *pluginHost) consentLookup() plugin.ConsentLookup {
	var path string
	for _, root := range h.opts.Roots {
		if root.Source == plugin.SourceManaged {
			path = plugin.ConsentPath(root.Path)
		}
	}
	if path == "" {
		return nil
	}
	return func(source plugin.Source, id string) (plugin.ConsentRecord, bool, error) {
		l, err := plugin.LoadConsent(path)
		if err != nil {
			slog.Warn("plugin approvals unreadable; withholding capabilities until repaired", "err", err)
			return plugin.ConsentRecord{}, false, err
		}
		rec, ok := l.Lookup(source, id)
		return rec, ok, nil
	}
}

func grantedCaps(rt *plugin.Runtime) []plugin.Capability {
	var out []plugin.Capability
	for _, c := range hostPluginCaps {
		if rt.Allows(c) {
			out = append(out, c)
		}
	}
	return out
}

func (h *pluginHost) pushSettings(id string, rt *plugin.Runtime) {
	h.r.mu.Lock()
	h.pushSettingsLocked(id, rt)
	h.r.mu.Unlock()
}

func (h *pluginHost) pushSettingsLocked(id string, rt *plugin.Runtime) {
	_ = rt.Send(&v1.SettingsChanged{Scope: v1.ScopePlugin, Values: h.r.cfg.Plugins.Settings[id]})
}

// stateValue reads one key from a running plugin's persistent state. The
// store holds its whole document in memory, so a page built under Registry.mu
// reads it without touching the disk. A plugin that is not running has no
// value: what it left on disk is from a source the user has since switched off.
func (h *pluginHost) stateValue(id, key string) (json.RawMessage, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	slot := h.slots[id]
	h.mu.Unlock()
	if slot == nil || slot.store == nil {
		return nil, false
	}
	return slot.store.Get(key)
}

func (h *pluginHost) stateChanged(id, key string) {
	if h == nil || h.r == nil {
		return
	}
	section := ""
	switch {
	case id == ccCalendarPluginID && key == ccCalendarStateKey:
		section = "calendar"
	case id == ccPrivacyPluginID && key == ccPrivacyStateKey:
		section = "privacy"
	default:
		return
	}
	r := h.r
	r.mu.Lock()
	panel := r.panelHosts[PanelControlCenter]
	if r.plugins != h || panel == nil || panel.section != section {
		r.mu.Unlock()
		return
	}
	r.rebuildPanel(panel)
	output := panel.output
	r.mu.Unlock()
	r.publishSurface(output, panelSurfaceID(PanelControlCenter))
}

func (h *pluginHost) stopPlugin(id string) {
	h.settleTextFlush()

	h.surfaceMu.Lock()
	defer h.surfaceMu.Unlock()

	h.mu.Lock()
	detached := h.detachPluginLocked(id)
	h.mu.Unlock()
	h.stopDetachedPlugin(detached)
}

// detachPluginLocked removes a plugin's views and runtime from shared state.
// h.mu must be held; callers stop the returned runtime after releasing it.
func (h *pluginHost) detachPluginLocked(id string) detachedPlugin {
	detached := detachedPlugin{id: id, slot: h.slots[id]}
	delete(h.slots, id)
	for viewID, view := range h.views {
		if view.Plugin != id {
			continue
		}
		pending := h.textOut.Take(viewID)
		detached.views = append(detached.views, detachedPluginView{
			id: viewID, surface: h.surfaces[viewID], pending: pending,
		})
		h.noteInputsLocked(pending)
		delete(h.views, viewID)
		delete(h.surfaces, viewID)
		h.closed = append(h.closed, viewID)
		if h.panel != nil && h.panel.ID == viewID {
			h.panel = nil
		}
	}
	return detached
}

func (h *pluginHost) stopDetachedPlugin(detached detachedPlugin) {
	for _, view := range detached.views {
		if view.surface != nil {
			view.surface.closeWayland()
		}
		if detached.slot == nil {
			continue
		}
		for i := range view.pending {
			_ = detached.slot.rt.Send(&view.pending[i])
		}
		_ = detached.slot.rt.Send(&v1.ViewClose{ViewID: view.id})
	}
	if detached.slot != nil {
		if detached.slot.cancel != nil {
			detached.slot.cancel()
		}
		detached.slot.rt.Stop()
	}
	h.clearWallpaperMasks(detached.id)
}

func (h *pluginHost) clearWallpaperMasks(id string) {
	if h.r.depthClocks != nil {
		h.r.depthClocks.clearOwner(id)
	}
}

func (h *pluginHost) serviceSessionStarted(id string, slot *pluginSlot, session uint64) {
	if slot == nil || session == 0 {
		return
	}
	h.mu.Lock()
	slot.session = session
	changed := false
	if current := h.slots[id]; current == nil || current == slot {
		changed = h.clearServiceStatusesLocked(id)
	}
	h.mu.Unlock()
	if changed {
		h.r.refreshPluginServiceStatus()
	}
}

func (h *pluginHost) serviceSessionEnded(id string, slot *pluginSlot, session uint64) {
	if slot == nil {
		return
	}
	h.mu.Lock()
	if slot.session == session {
		slot.session = 0
	}
	changed := false
	if current := h.slots[id]; current == nil || current == slot {
		changed = h.clearServiceStatusesLocked(id)
	}
	h.mu.Unlock()
	if changed {
		h.r.refreshPluginServiceStatus()
	}
}

func (h *pluginHost) clearServiceStatusesLocked(pluginID string) bool {
	changed := false
	for key := range h.serviceStatuses {
		if key.pluginID == pluginID {
			delete(h.serviceStatuses, key)
			changed = true
		}
	}
	return changed
}

func (h *pluginHost) serviceStatus(pluginID, serviceID string) (v1.ServiceStatus, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status, ok := h.serviceStatuses[pluginServiceKey{pluginID: pluginID, serviceID: serviceID}]
	return status, ok
}

func (h *pluginHost) quickActions(enabled []string) []pluginQuickAction {
	h.mu.Lock()
	defer h.mu.Unlock()
	var actions []pluginQuickAction
	for _, pluginID := range enabled {
		candidate, ok := h.catalog.Lookup(pluginID)
		if !ok {
			continue
		}
		slot := h.slots[pluginID]
		for _, service := range candidate.Manifest.Services {
			if service.QuickAction == nil {
				continue
			}
			quick := service.QuickAction
			action := pluginQuickAction{
				pluginID: pluginID, serviceID: service.ID,
				label: quick.Label, icon: quick.Icon, action: quick.Action,
				running: slot != nil && slot.session != 0 && !h.closing,
			}
			if status, found := h.serviceStatuses[pluginServiceKey{pluginID: pluginID, serviceID: service.ID}]; found {
				action.status, action.hasStatus = status, true
			}
			if !action.running {
				action.status = v1.ServiceStatus{State: v1.ServiceStateUnavailable, Message: "The plugin is not running."}
				action.hasStatus = true
			}
			actions = append(actions, action)
		}
	}
	return actions
}

func (h *pluginHost) acceptServiceStatus(slot *pluginSlot, session uint64, status *v1.ServiceStatus) {
	if slot == nil || slot.rt == nil || session == 0 || status == nil || status.Revision == 0 ||
		!validServiceState(status.State) || !validServiceStatusMessage(status.Message) {
		return
	}
	manifest := slot.rt.Manifest()
	declared := false
	for _, service := range manifest.Services {
		if service.ID == status.ServiceID {
			declared = true
			break
		}
	}
	if !declared {
		return
	}

	h.mu.Lock()
	if h.slots[manifest.ID] != slot || slot.session != session || h.closing {
		h.mu.Unlock()
		return
	}
	key := pluginServiceKey{pluginID: manifest.ID, serviceID: status.ServiceID}
	previous, found := h.serviceStatuses[key]
	if found && status.Revision <= previous.Revision {
		h.mu.Unlock()
		return
	}
	if h.serviceStatuses == nil {
		h.serviceStatuses = make(map[pluginServiceKey]v1.ServiceStatus)
	}
	h.serviceStatuses[key] = *status
	changed := !found || previous.State != status.State || previous.Busy != status.Busy || previous.Message != status.Message
	h.mu.Unlock()
	if changed {
		h.r.refreshPluginServiceStatus()
	}
}

func validServiceState(state v1.ServiceState) bool {
	switch state {
	case v1.ServiceStateUnknown, v1.ServiceStateInactive, v1.ServiceStateActive,
		v1.ServiceStateUnavailable, v1.ServiceStateError:
		return true
	default:
		return false
	}
}

func validServiceStatusMessage(message string) bool {
	if len(message) > v1.MaxServiceStatusMessageBytes || !utf8.ValidString(message) {
		return false
	}
	for _, r := range message {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (h *pluginHost) dispatchServiceAction(pluginID, serviceID, actionID string) error {
	if !v1.ValidPluginID(pluginID) || !v1.ValidEntryID(serviceID) || !v1.ValidEntryID(actionID) {
		return errors.New("plugin action contains an invalid identifier")
	}
	h.mu.Lock()
	slot := h.slots[pluginID]
	current := slot != nil && !h.closing && slot.session != 0
	h.mu.Unlock()
	if !current {
		return fmt.Errorf("plugin %s is not running", pluginID)
	}
	if slot.rt.Status().State != plugin.StateRunning {
		return fmt.Errorf("plugin %s is not running", pluginID)
	}
	manifest := slot.rt.Manifest()
	if slot.rt.Protocol().Minor < v1.ServiceActionMinor {
		return fmt.Errorf("plugin %s did not negotiate service actions", pluginID)
	}
	for _, service := range manifest.Services {
		if service.ID != serviceID {
			continue
		}
		if slices.Contains(service.Actions, actionID) {
			return slot.rt.Send(&v1.ServiceAction{ServiceID: serviceID, ActionID: actionID})
		}
		return fmt.Errorf("plugin %s does not declare action %q for service %q", pluginID, actionID, serviceID)
	}
	return fmt.Errorf("plugin %s does not declare service %q", pluginID, serviceID)
}

func (h *pluginHost) pumpRuntime(slot *pluginSlot) {
	for {
		select {
		case <-slot.ctx.Done():
			return
		case event, ok := <-slot.rt.Messages():
			if !ok {
				return
			}
			h.mu.Lock()
			current := h.slots[slot.rt.Manifest().ID] == slot && slot.session == event.Session
			h.mu.Unlock()
			if current && event.Message != nil {
				h.onMessage(slot, event.Session, event.Message)
			}
		}
	}
}

func (h *pluginHost) pumpResults() {
	for {
		select {
		case <-h.ctx.Done():
			return
		case res, ok := <-h.prep.Results():
			if !ok {
				return
			}
			h.applyResult(res)
		}
	}
}

func (h *pluginHost) onMessage(slot *pluginSlot, session uint64, msg v1.Message) {
	switch m := msg.(type) {
	case *v1.ServiceStatus:
		h.acceptServiceStatus(slot, session, m)
	case *v1.ViewSnapshot:
		h.mu.Lock()
		v, ok := h.views[m.ViewID]
		h.mu.Unlock()
		if !ok {
			// Snapshots can already be in flight when the host closes a view,
			// especially while replacing a panel. Discard them like stale patches.
			slog.Debug("plugin view for unknown placement dropped", "plugin", slot.rt.Manifest().ID, "view_id", m.ViewID)
			return
		}
		h.mu.Lock()
		if v.tree == nil {
			v.tree = &plugin.ViewTree{View: v.Kind}
		}
		_ = v.tree.ApplySnapshot(m.Revision, m.Root)
		// Read the bounds under the lock: PanelResize is a plugin-facing callback
		// and writes these fields from the plugin's goroutine (pluginhost.go:1265).
		w, ht := v.Width, v.Height
		h.mu.Unlock()
		h.prep.Submit(plugin.Job{
			ViewID: m.ViewID, Plugin: v.Plugin, View: v.Kind,
			Revision: m.Revision, Root: m.Root,
			Bounds: ui.Rect{W: w, H: ht},
		})
	case *v1.ViewPatch:
		h.mu.Lock()
		v, ok := h.views[m.ViewID]
		slot := (*pluginSlot)(nil)
		if ok {
			slot = h.slots[v.Plugin]
		}
		h.mu.Unlock()
		if !ok || slot == nil {
			return
		}
		h.mu.Lock()
		if v.tree == nil {
			h.mu.Unlock()
			_ = slot.rt.Send(&v1.ViewResync{ViewID: m.ViewID})
			return
		}
		resync, err := v.tree.ApplyPatch(m)
		root, rev := v.tree.Root, v.tree.Revision
		kind := v.Kind
		pluginID := v.Plugin
		w, ht := v.Width, v.Height
		h.mu.Unlock()
		if resync {
			_ = slot.rt.Send(&v1.ViewResync{ViewID: m.ViewID})
		}
		if err != nil {
			// A refused patch is as silent as a refused snapshot was: the
			// tree stays as it was and the plugin is told nothing. The
			// resync asks for a fresh tree; the error says why this one
			// was not taken.
			h.rejectView(pluginID, kind, m.ViewID, m.Revision, err)
			return
		}
		h.prep.Submit(plugin.Job{
			ViewID: m.ViewID, Plugin: pluginID, View: kind,
			Revision: rev, Root: root,
			Bounds: ui.Rect{W: w, H: ht},
		})
	}
}

func (h *pluginHost) applyResult(res plugin.Result) {
	h.mu.Lock()
	v, ok := h.views[res.ViewID]
	if !ok {
		h.mu.Unlock()
		return
	}
	v.Revision = res.Revision
	if res.Err != nil {
		v.Failed = true
		v.Root = nil
		v.Events = nil
		v.Label = res.Err.Error()
	} else {
		stampPluginActions(res.Root, res.ViewID)
		v.Failed = false
		v.Root = res.Root
		v.Events = res.Events
		v.Label = ""
		queuePluginImages(h, res.Root)
	}
	kind := v.Kind
	viewID := v.ID
	pluginID := v.Plugin
	h.mu.Unlock()
	if res.Err != nil {
		// A rejected view must reach the operator's journal and the plugin
		// that sent it: the failure surface shows the message, but silence
		// here makes a layout bug indistinguishable from a dead plugin.
		h.rejectView(pluginID, kind, viewID, res.Revision, res.Err)
	}
	if kind == v1.ViewPanel {
		h.refreshPanel()
		return
	}
	if kind == v1.ViewFloating {
		h.refreshFloatingSurface(viewID)
		return
	}
	h.r.refreshPluginBars()
}

// rejectView reports a publish the host refused.
//
// The journal line is what the operator reads and the view.error is what the
// plugin author reads. Without the second, a plugin whose view never appears
// can only see a blank panel and has to guess which rule it broke.
//
// The error goes only to a plugin that negotiated a protocol minor that
// carries view.error: a plugin built against an older minor rejects a message
// name it does not know, so sending it would take the plugin down instead of
// telling it anything.
func (h *pluginHost) rejectView(pluginID string, kind v1.ViewKind, viewID string, revision uint64, err error) {
	slog.Warn("plugin view rejected", "plugin", pluginID, "view", kind,
		"view_id", viewID, "revision", revision, "err", err)
	if pluginID == "" {
		return
	}
	h.mu.Lock()
	slot := h.slots[pluginID]
	h.mu.Unlock()
	if slot == nil || slot.rt == nil {
		return
	}
	if slot.rt.Protocol().Minor < v1.ViewErrorMinor {
		return
	}
	_ = slot.rt.Send(&v1.ViewError{ViewID: viewID, Revision: revision, Reason: err.Error()})
}

// pluginImageKey names the decode a node wants: the path plus the box the
// validator made it declare, in physical pixels at scale120. The box is part
// of the key, so one path at two sizes is two decodes rather than one badly
// rescaled, and a wordmark at 150% decodes from its source rather than being
// enlarged from a 100% raster. Fit large requests inside the worker's limit
// without distorting the declared box.
func pluginImageKey(n *ui.Node, scale120 int) (icons.Key, bool) {
	var w, h int
	switch {
	case n.ImageW > 0 && n.ImageH > 0:
		w, h = n.ImageW, n.ImageH
	case n.ImageSize > 0:
		w, h = n.ImageSize, n.ImageSize
	default:
		return icons.Key{}, false
	}
	scale := ui.Scale120(max(scale120, 120))
	pw, ph := scale.Physical(w), scale.Physical(h)
	if max(pw, ph) > icons.MaxTargetDimension {
		edge := max(w, h)
		pw = max(1, (w*icons.MaxTargetDimension+edge/2)/edge)
		ph = max(1, (h*icons.MaxTargetDimension+edge/2)/edge)
	}
	return icons.Key{Name: n.ImagePath, W: pw, H: ph}, true
}

// decodeScale is the scale plugin images decode at.
func (h *pluginHost) decodeScale() int {
	return max(int(h.imageScale.Load()), 120)
}

// queuePluginImages walks a freshly applied tree and fills every image node
// the worker already has a decode for; the rest queue. A failed decode
// publishes nothing, so the reserved box stays and the next revision tries
// again, which is also how a file that appears later gets picked up.
func queuePluginImages(h *pluginHost, n *ui.Node) {
	if n == nil {
		return
	}
	if n.Kind == ui.KindImage && n.Image == nil && n.ImagePath != "" {
		if key, ok := pluginImageKey(n, h.decodeScale()); ok {
			if image, hit, err := h.images.Request(key); err == nil && hit {
				n.Image = image
			}
		}
	}
	for _, c := range n.Children {
		queuePluginImages(h, c)
	}
}

// applyPluginImage is the worker's publish callback. It stamps the decode
// into every retained node waiting for that exact path and box, then
// invalidates the views that changed -- the same invalidation a view
// revision rides. A nil image never reflows: the box was reserved at
// layout time. The stamp holds r.mu around h.mu -- the order rebuildPanel
// already establishes -- because the retained tree is read under r.mu by
// the panel copy while revisions land under h.mu.
func (h *pluginHost) applyPluginImage(key icons.Key, image *ui.Image) {
	if image == nil {
		return
	}
	h.r.mu.Lock()
	storePanel := h.r.panelHosts[PanelPluginStore]
	storeImage := storePanel != nil && fillPluginImages(storePanel.root, key, image, h.decodeScale())
	var storeOutput uint32
	if storeImage {
		storeOutput = storePanel.output
		h.r.rebuildPanel(storePanel)
	}
	filesPanel := h.r.panelHosts[PanelFiles]
	filesImage := filesPanel != nil && fillPluginImages(filesPanel.root, key, image, h.decodeScale())
	var filesOutput uint32
	if filesImage {
		filesOutput = filesPanel.output
		h.r.rebuildPanel(filesPanel)
	}
	h.mu.Lock()
	panels, bars := false, false
	for _, v := range h.views {
		if v.Root == nil {
			continue
		}
		if fillPluginImages(v.Root, key, image, h.decodeScale()) {
			if v.Kind == v1.ViewPanel {
				panels = true
			} else {
				bars = true
			}
		}
	}
	h.mu.Unlock()
	h.r.mu.Unlock()
	if panels {
		h.refreshPanel()
	}
	if bars {
		h.r.refreshPluginBars()
	}
	if storeImage {
		h.r.publishSurface(storeOutput, panelSurfaceID(PanelPluginStore))
	}
	if filesImage {
		h.r.publishSurface(filesOutput, panelSurfaceID(PanelFiles))
	}
}

// fillPluginImages stamps image into the matching nodes of one tree and
// reports whether anything changed.
func fillPluginImages(n *ui.Node, key icons.Key, image *ui.Image, scale120 int) bool {
	changed := false
	if nodeKey, ok := pluginImageKey(n, scale120); ok &&
		n.Kind == ui.KindImage && n.Image == nil && nodeKey == key {
		n.Image = image
		changed = true
	}
	for _, c := range n.Children {
		changed = fillPluginImages(c, key, image, scale120) || changed
	}
	return changed
}

func (h *pluginHost) syncBars() {
	h.r.mu.Lock()
	desired := h.desiredBarViewsLocked()
	h.r.mu.Unlock()
	h.reconcileBarViews(desired, false)
}

// syncBarsLocked assumes Registry.mu is held.
func (h *pluginHost) syncBarsLocked() {
	h.reconcileBarViews(h.desiredBarViewsLocked(), true)
}

func (h *pluginHost) desiredBarViewsLocked() []hostedView {
	cfg := h.r.cfg
	var desired []hostedView
	for global, bar := range h.r.bars {
		conn := bar.connector()
		policy := cfg.ForConnector(conn)
		snapshot := bar.themeSnapshot()
		side := policy.Edge == "left" || policy.Edge == "right"
		width := pluginBarViewWidth
		if side {
			width = max(0, policy.Body()-2*snapshot.Metrics.BarPadding)
		}
		var appendItems func([]config.Item, int)
		appendItems = func(items []config.Item, width int) {
			for _, item := range items {
				if item.ID == "group" {
					groupWidth := width
					if side {
						groupWidth = max(0, width-2*snapshot.Metrics.CapsulePadding)
					}
					appendItems(item.Items, groupWidth)
					continue
				}
				if item.ID == "plugin" {
					desired = append(desired, hostedView{
						Plugin: item.Plugin, Entry: item.Entry, Instance: item.Instance,
						Output: conn, Generation: global, Kind: v1.ViewBar, Width: width, Height: pluginBarViewHeight,
					})
				}
			}
		}
		for _, section := range [][]config.Item{policy.Left, policy.Center, policy.Right} {
			appendItems(section, width)
		}
	}
	return desired
}

func (h *pluginHost) reconcileBarViews(desired []hostedView, registryHeld bool) {
	h.mu.Lock()
	haveBar := map[string]*hostedView{}
	haveTip := map[string]*hostedView{}
	for _, v := range h.views {
		key := barKey(v.Plugin, v.Instance, v.Output)
		switch v.Kind {
		case v1.ViewBar:
			haveBar[key] = v
		case v1.ViewTooltip:
			haveTip[key] = v
		}
	}
	h.mu.Unlock()

	want := map[string]hostedView{}
	for _, d := range desired {
		key := barKey(d.Plugin, d.Instance, d.Output)
		want[key] = d
		if v := haveBar[key]; v != nil && (v.Width != d.Width || v.Height != d.Height || v.Entry != d.Entry || v.Generation != d.Generation) {
			h.closeView(v.ID)
			delete(haveBar, key)
		}
		if v := haveTip[key]; v != nil && (v.Entry != d.Entry || v.Generation != d.Generation) {
			h.closeView(v.ID)
			delete(haveTip, key)
		}
		if _, ok := haveBar[key]; !ok {
			h.openView(d, registryHeld)
		}
		if _, ok := haveTip[key]; !ok {
			tip := d
			tip.Kind = v1.ViewTooltip
			tip.Width, tip.Height = lint.TooltipWidth, lint.TooltipHeight
			h.openView(tip, registryHeld)
		}
	}
	for key, v := range haveBar {
		if _, ok := want[key]; !ok {
			h.closeView(v.ID)
		}
	}
	for key, v := range haveTip {
		if _, ok := want[key]; !ok {
			h.closeView(v.ID)
		}
	}
}

func barKey(pluginID, instance, output string) string {
	return pluginID + "/" + instance + "/" + output
}

func (h *pluginHost) reserveView(spec hostedView) (hostedView, *pluginSlot, error) {
	h.mu.Lock()
	slot := h.slots[spec.Plugin]
	n := 0
	for _, v := range h.views {
		if v.Plugin == spec.Plugin {
			n++
		}
	}
	if slot == nil || n >= v1.DefaultLimits.MaxViews {
		h.mu.Unlock()
		if slot == nil {
			return hostedView{}, nil, errors.New("plugin is not running")
		}
		return hostedView{}, nil, fmt.Errorf("plugin %s reached the %d-view limit", spec.Plugin, v1.DefaultLimits.MaxViews)
	}
	h.nextID++
	spec.ID = fmt.Sprintf("v%d", h.nextID)
	copied := spec
	h.views[spec.ID] = &copied
	h.mu.Unlock()
	return spec, slot, nil
}

func (h *pluginHost) openView(spec hostedView, registryHeld bool) string {
	opened, slot, err := h.reserveView(spec)
	if err != nil {
		return ""
	}
	h.announceView(opened, slot, registryHeld)
	return opened.ID
}

func (h *pluginHost) announceView(spec hostedView, slot *pluginSlot, registryHeld bool) {
	_ = slot.rt.Send(&v1.ViewOpen{
		ViewID: spec.ID, View: spec.Kind, Entry: spec.Entry,
		Instance: spec.Instance, Output: spec.Output, Generation: spec.Generation,
		Width: spec.Width, Height: spec.Height,
	})
	var inst map[string]any
	if registryHeld {
		inst = h.r.cfg.Plugins.Instances[spec.Instance]
	} else {
		h.r.mu.Lock()
		inst = h.r.cfg.Plugins.Instances[spec.Instance]
		h.r.mu.Unlock()
	}
	if inst != nil {
		_ = slot.rt.Send(&v1.SettingsChanged{Scope: v1.ScopeInstance, Instance: spec.Instance, Values: inst})
	}
}

// reopenViews re-announces the shell's views to a freshly started process
// (sysc-456). Without it a respawned plugin never learns its view ids and
// the bar keeps rendering the dead process's last tree. It runs from the
// runtime's start paths, never under h.mu or Registry.mu. A view closed
// between the copy and the send just gets an unknown-id snapshot dropped.
func (h *pluginHost) reopenViews(pluginID string) {
	h.mu.Lock()
	slot := h.slots[pluginID]
	var specs []hostedView
	for _, v := range h.views {
		if v.Plugin == pluginID {
			specs = append(specs, *v)
		}
	}
	h.mu.Unlock()
	if slot == nil {
		return
	}
	for _, spec := range specs {
		h.announceView(spec, slot, false)
	}
}

func (h *pluginHost) closeView(id string) {
	h.closeViewUsing(id, nil)
}

func (h *pluginHost) closeViewUsing(id string, slot *pluginSlot) {
	h.mu.Lock()
	v, ok := h.views[id]
	if !ok {
		h.mu.Unlock()
		return
	}
	if slot == nil {
		slot = h.slots[v.Plugin]
	}
	// Text typed in the last frame is still waiting for the flush timer,
	// which drops changes for a view that has gone. It goes out first.
	pending := h.textOut.Take(id)
	h.noteInputsLocked(pending)
	delete(h.views, id)
	surface := h.surfaces[id]
	delete(h.surfaces, id)
	h.closed = append(h.closed, id)
	if h.panel != nil && h.panel.ID == id {
		h.panel = nil
	}
	h.mu.Unlock()
	if surface != nil {
		surface.closeWayland()
	}
	if slot != nil {
		for i := range pending {
			_ = slot.rt.Send(&pending[i])
		}
		_ = slot.rt.Send(&v1.ViewClose{ViewID: id})
	}
}

func (h *pluginHost) frames(output string) map[string]pluginFrame {
	out := map[string]pluginFrame{}
	tips := map[string]*hostedView{}
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make(map[string]string, len(h.catalog.Plugins))
	for _, candidate := range h.catalog.Plugins {
		if candidate.Err == nil && candidate.ShadowedBy == "" && candidate.Manifest.ID != "" {
			names[candidate.Manifest.ID] = candidate.Manifest.Name
		}
	}
	for _, v := range h.views {
		if v.Output != output {
			continue
		}
		switch v.Kind {
		case v1.ViewBar:
			name := names[v.Plugin]
			if name == "" {
				name = v.Plugin
			}
			out[v.Instance] = pluginFrame{
				Root: v.Root, Revision: v.Revision, Failed: v.Failed, Label: v.Label,
				Name: name, ViewID: v.ID,
			}
		case v1.ViewTooltip:
			tips[v.Instance] = v
		}
	}
	for inst, frame := range out {
		if tip := tips[inst]; tip != nil && !tip.Failed {
			frame.Tooltip = tip.Root
			out[inst] = frame
		}
	}
	return out
}

func (h *pluginHost) failPlugin(id, reason string) {
	h.mu.Lock()
	for _, v := range h.views {
		if v.Plugin == id {
			v.Failed = true
			v.Root = nil
			v.Label = reason
			v.Revision++
		}
	}
	h.mu.Unlock()
	h.r.refreshPluginBars()
	h.refreshPanel()
	h.r.dwell.leave()
}

// pluginCallTimeout bounds one host.call. A hook still running when it
// passes is answered as a failure and keeps its pending slot until it returns.
const pluginCallTimeout = 10 * time.Second

// callEnv is the host surface one running plugin may call. Every hook that
// changes shell state checks its context first: a call its session already
// cancelled, or that timed out while queued behind a lock, must not open a
// panel or post a toast after the plugin was told it failed.
func (h *pluginHost) callEnv(id string, rt *plugin.Runtime, store plugin.StateStore) plugin.CallEnv {
	m := rt.Manifest()
	var withheld plugin.Withheld
	if !rt.Status().Consent.Grants() {
		withheld = plugin.WithheldChanged
	}
	var notify func(context.Context, v1.NotifyParams) (v1.NotifyResult, error)
	if h.opts.Notify != nil {
		notify = func(ctx context.Context, p v1.NotifyParams) (v1.NotifyResult, error) {
			return h.opts.Notify(ctx, h.toastOwner(id, rt), p)
		}
	}
	return plugin.CallEnv{
		PluginID: id,
		Granted:  grantedCaps(rt),
		Declared: m.Capabilities,
		Withheld: withheld,
		WithheldCall: func(c plugin.Capability) {
			name := m.Name
			if name == "" {
				name = id
			}
			h.withheldCall(id, name, rt.Status().Consent.Digest, c)
		},
		Protocol:       m.Protocol,
		DeclaredPanels: m.Panels,
		Store:          store,
		StateChanged: func(key string) {
			// Panel rebuilds can outlast the plugin host-call timeout.
			go h.stateChanged(id, key)
		},
		CallTimeout: pluginCallTimeout,
		OpenPanel: func(ctx context.Context, p v1.PanelParams) (v1.PanelResult, error) {
			if err := ctx.Err(); err != nil {
				return v1.PanelResult{}, err
			}
			return h.openPanel(id, p)
		},
		ClosePanel: func(ctx context.Context, p v1.PanelParams) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return h.closePanel(id, p)
		},
		Notify: notify,
		OutputContext: func(_ context.Context, p v1.OutputContextParams) (v1.OutputContextResult, error) {
			return h.outputContext(p)
		},
		PanelResize: func(ctx context.Context, p v1.PanelResizeParams) (v1.PanelResizeResult, error) {
			if err := ctx.Err(); err != nil {
				return v1.PanelResizeResult{}, err
			}
			return h.resizePanel(id, p)
		},
		ViewFocus: func(ctx context.Context, p v1.ViewFocusParams) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return h.focusPanelView(id, p)
		},
		OpenSurface: func(ctx context.Context, p v1.SurfaceOpenParams) (v1.SurfaceResult, error) {
			return h.openFloatingSurface(ctx, id, p)
		},
		CloseSurface: func(ctx context.Context, p v1.SurfaceCloseParams) error {
			return h.closeFloatingSurface(ctx, id, p)
		},
		SurfacePin: func(ctx context.Context, p v1.SurfacePinParams) error {
			return h.pinFloatingSurface(ctx, id, p)
		},
		WallpaperSnapshot: h.wallpaperSnapshot,
		WallpaperMaskSet: func(ctx context.Context, p v1.WallpaperMaskSetParams) error {
			return h.registerWallpaperMask(ctx, id, p)
		},
		ClipboardRead: readSystemClipboard,

		Screenshot:          h.screenshotStart,
		ScreenshotDirectory: h.screenshotDirectory,
		BrowseFiles:         h.browseFiles,
		CanBrowse:           rt.CanBrowse,
		Location: func(ctx context.Context) (v1.Location, error) {
			return h.location(ctx, id)
		},
	}
}

func (h *pluginHost) browseFiles(ctx context.Context, p v1.FilesBrowseParams) (v1.FilesBrowseResult, error) {
	if err := ctx.Err(); err != nil {
		return v1.FilesBrowseResult{}, err
	}
	return h.r.openFilesBrowser(ctx, p)
}

// screenshotStart hands a capture to the registry. It runs in the dispatcher's
// own goroutine, never under Registry.mu, which Screenshot takes itself.
func (h *pluginHost) screenshotStart(ctx context.Context, mode string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return h.r.Screenshot(mode)
}

func (h *pluginHost) screenshotDirectory(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return h.r.screenshotDirectory(), nil
}

func (h *pluginHost) openPanel(pluginID string, p v1.PanelParams) (v1.PanelResult, error) {
	h.mu.Lock()
	slot := h.slots[pluginID]
	var spec plugin.Panel
	found := false
	anchor, hasAnchor := h.lastAnchor[pluginID]
	delete(h.lastAnchor, pluginID)
	if slot != nil {
		for _, panel := range slot.rt.Manifest().Panels {
			if panel.ID == p.Entry {
				spec = panel
				found = true
				break
			}
		}
	}
	h.mu.Unlock()
	if slot == nil {
		return v1.PanelResult{}, errors.New("plugin is not running")
	}
	if !found {
		return v1.PanelResult{}, fmt.Errorf("panel %q is not declared", p.Entry)
	}

	h.r.mu.Lock()
	conn, global, err := h.resolveOutputLocked(v1.OutputContextParams{Output: p.Output, Generation: p.Generation})
	trig := Trigger{}
	// size is what the surface will actually be. The manifest declares a
	// size; a short or narrow output fits it down, and view.open must say so
	// or the plugin lays out for a box it never gets (sysc-578).
	requested := ui.Rect{W: spec.Width, H: spec.Height}
	size := requested
	if err == nil {
		if bar, ok := h.r.bars[global]; ok {
			// triggerLocked carries the output's logical size. Without it the
			// panel was clamped against a 1920x1080 fallback and ran off the
			// right edge of smaller screens (sysc-578).
			trig = h.r.triggerLocked(global, bar.connector())
			trig.BarZone = exclusiveBarZone(bar)
			// A center panel keeps the zero anchor, so Align centres it on
			// the output under the wordmark.
			if hasAnchor && anchor.Output == conn && anchor.Generation == global &&
				spec.Placement != plugin.PlacementCenter {
				w, ht := bar.configuredSize()
				bounds := barRectOnOutput(anchor.Bounds, trig.BarEdge, trig.OutW, trig.OutH, w, ht)
				if bounds.W > 0 && bounds.H > 0 {
					trig.AnchorX = bounds.X + bounds.W/2
					trig.AnchorY = bounds.Y + bounds.H/2
				}
			}
			place := h.r.panelPlacementLocked(PanelPlugin, global, trig, size)
			h.r.panelOverlapLocked(global, &place)
			size.W, size.H = place.FittedSize()
		}
	}
	h.r.mu.Unlock()
	if err != nil {
		return v1.PanelResult{}, err
	}
	p.Output = conn

	// Toggle close: re-validate under r.mu then h.mu. If ownership moved,
	// errPanelNotOwned falls through to the open/replace path.
	if err := h.closePanelOwned(pluginID, p, global, true); err == nil {
		return v1.PanelResult{}, nil
	} else if !errors.Is(err, errPanelNotOwned) {
		return v1.PanelResult{}, err
	}

	// Size must be on h.panel before OpenPanel: spawnPanelLocked reads
	// panelSize() for the aux surface. Opening first kept the 320×280
	// fallback, so include_settings TextFields failed layout (sysc-139).
	h.mu.Lock()
	h.panel = &hostedView{
		Plugin: pluginID, Entry: p.Entry, Instance: p.Instance,
		Output: p.Output, Generation: global, Kind: v1.ViewPanel,
		Width: size.W, Height: size.H,
		RequestedWidth: requested.W, RequestedHeight: requested.H,
	}
	h.mu.Unlock()

	h.r.mu.Lock()
	_, open := h.r.panels.Output(PanelPlugin)
	h.r.mu.Unlock()
	if open {
		h.r.ClosePanel(PanelPlugin)
	}
	if err := h.r.OpenPanel(PanelPlugin, global, trig); err != nil {
		h.mu.Lock()
		h.panel = nil
		h.mu.Unlock()
		return v1.PanelResult{}, err
	}

	view := hostedView{
		Plugin: pluginID, Entry: p.Entry, Instance: p.Instance,
		Output: p.Output, Generation: global, Kind: v1.ViewPanel,
		Width: size.W, Height: size.H,
		RequestedWidth: requested.W, RequestedHeight: requested.H,
	}
	h.openView(view, false)
	h.mu.Lock()
	// The view we just opened is the newest panel for this plugin.
	var opened *hostedView
	for _, v := range h.views {
		if v.Kind == v1.ViewPanel && v.Plugin == pluginID && v.Entry == p.Entry {
			opened = v
		}
	}
	h.panel = opened
	id := ""
	if opened != nil {
		id = opened.ID
	}
	h.mu.Unlock()
	h.refreshPanel()
	return v1.PanelResult{ViewID: id}, nil
}

// errPanelNotOwned means this plugin+entry does not own PanelPlugin on the
// requested output, so openPanel should open/replace instead of toggling closed.
var errPanelNotOwned = errors.New("plugin panel not owned")

// closePanel sync-drops this plugin's panel views then closes PanelPlugin.
func (h *pluginHost) closePanel(pluginID string, p v1.PanelParams) error {
	return h.closePanelOwned(pluginID, p, 0, false)
}

// closePanelOwned drops matching panel views and closes PanelPlugin. When
// requireOutput is set, ownership is checked under r.mu then h.mu and the close
// runs in that same section; a mismatch returns errPanelNotOwned.
func (h *pluginHost) closePanelOwned(pluginID string, p v1.PanelParams, global uint32, requireOutput bool) error {
	h.r.mu.Lock()
	where, open := h.r.panels.Output(PanelPlugin)
	owns := open && h.r.panelOpenLocked(PanelPlugin)
	if requireOutput {
		owns = owns && where == global
	}
	h.mu.Lock()
	same := h.panel != nil && h.panel.Plugin == pluginID && (p.Entry == "" || h.panel.Entry == p.Entry)
	if requireOutput && (!same || !owns) {
		h.mu.Unlock()
		h.r.mu.Unlock()
		return errPanelNotOwned
	}
	var drop []string
	for _, v := range h.views {
		if v.Kind == v1.ViewPanel && v.Plugin == pluginID && (p.Entry == "" || v.Entry == p.Entry) {
			drop = append(drop, v.ID)
		}
	}
	h.mu.Unlock()
	h.r.closePanelLocked(PanelPlugin)
	h.r.mu.Unlock()
	for _, id := range drop {
		h.closeView(id)
	}
	return nil
}

// snapshotPanelViewIDs returns current panel view IDs. Called with Registry.mu
// held from panel close cleanup so a later drop cannot race a reopen.
func (h *pluginHost) snapshotPanelViewIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ids []string
	for _, v := range h.views {
		if v.Kind == v1.ViewPanel {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

// dropPanelViews closes only the snapshotted panel view IDs from close time.
// Under r.mu then h.mu it also refuses to drop the live panel view when
// PanelPlugin is already open again, so a bad snapshot cannot wipe a reopen.
func (h *pluginHost) dropPanelViews(ids []string) {
	h.r.mu.Lock()
	live := ""
	if _, open := h.r.panels.Output(PanelPlugin); open && h.r.panelOpenLocked(PanelPlugin) {
		h.mu.Lock()
		if h.panel != nil {
			live = h.panel.ID
		}
		h.mu.Unlock()
	}
	h.r.mu.Unlock()
	for _, id := range ids {
		if id != "" && id == live {
			continue
		}
		h.closeView(id)
	}
}

func (h *pluginHost) refreshPanel() {
	h.r.mu.Lock()
	host := h.r.panelHosts[PanelPlugin]
	h.r.mu.Unlock()
	if host == nil {
		return
	}
	h.r.mu.Lock()
	h.r.rebuildPanel(host)
	h.r.mu.Unlock()
	h.r.publishSurface(host.output, panelSurfaceID(PanelPlugin))
}

func (h *pluginHost) panelTree(host *PanelHost) *ui.Node {
	h.mu.Lock()
	v := h.panel
	if v == nil {
		h.mu.Unlock()
		return pluginPanelError("starting", false)
	}
	failed, label, root := v.Failed, v.Label, v.Root
	pluginID, entry := v.Plugin, v.Entry
	include := false
	var schema []plugin.Setting
	if slot := h.slots[pluginID]; slot != nil {
		m := slot.rt.Manifest()
		schema = m.Settings
		for _, panel := range m.Panels {
			if panel.ID == entry {
				include = panel.IncludeSettings
				break
			}
		}
	}
	h.mu.Unlock()
	if failed || root == nil {
		return pluginPanelError(label, true)
	}
	if !include {
		return root
	}
	settings := pluginPanelSettings(h.r, host, pluginID, schema)
	head := root
	if root.Kind != ui.KindCapsule {
		// Keep the host inset without painting over the captured backdrop.
		head = &ui.Node{Kind: ui.KindColumn, Padding: host.metrics().CardPadding,
			Children: []*ui.Node{root}}
	}
	return &ui.Node{Kind: ui.KindScroll, Key: pluginSettingsScrollKey, Gap: monitorCardGap, Padding: host.metrics().PanelPadding, Children: append([]*ui.Node{head}, settings...)}
}

func (h *pluginHost) panelSize() ui.Rect {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.panel != nil && h.panel.Width > 0 {
		return ui.Rect{W: h.panel.Width, H: h.panel.Height}
	}
	return ui.Rect{W: 320, H: 280}
}

// panelRequestedSize returns the plugin's declared or latest requested body
// size. It is separate from panelSize, which reports the current grant.
func (h *pluginHost) panelRequestedSize() ui.Rect {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.panel != nil {
		if h.panel.RequestedWidth > 0 && h.panel.RequestedHeight > 0 {
			return ui.Rect{W: h.panel.RequestedWidth, H: h.panel.RequestedHeight}
		}
		if h.panel.Width > 0 && h.panel.Height > 0 {
			return ui.Rect{W: h.panel.Width, H: h.panel.Height}
		}
	}
	return ui.Rect{W: 320, H: 280}
}

// panelPlacementChangedLocked updates the hosted bounds after the placement
// owner refits the panel. Caller holds Registry.mu; Runtime.Send only queues
// the immutable message, and its writer remains on the runtime goroutine.
func (h *pluginHost) panelPlacementChangedLocked(output uint32, size ui.Rect) {
	if size.W <= 0 || size.H <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	v := h.panel
	if v == nil || v.Kind != v1.ViewPanel || v.Generation != output ||
		(v.Width == size.W && v.Height == size.H) {
		return
	}
	v.Width, v.Height = size.W, size.H
	if current := h.views[v.ID]; current != nil && current != v {
		current.Width, current.Height = size.W, size.H
	}
	slot := h.slots[v.Plugin]
	if slot == nil || slot.rt == nil {
		return
	}
	protocol := slot.rt.Protocol()
	if protocol.Major != v1.ProtocolMajor || protocol.Minor < v1.ViewResizeMinor {
		return
	}
	if err := slot.rt.Send(&v1.ViewResize{ViewID: v.ID, Width: size.W, Height: size.H}); err != nil {
		slog.Warn("could not queue plugin panel resize", "plugin", v.Plugin, "view", v.ID, "err", err)
	}
}

// resizePanel retargets the calling plugin's open panel. The request is fitted
// to the output as view.open's is (sysc-578), and the tree re-lays-out at the
// granted bounds at once; the reply reports the fitted size and the
// compositor's configure completes the surface.
func (h *pluginHost) resizePanel(pluginID string, p v1.PanelResizeParams) (v1.PanelResizeResult, error) {
	requested := ui.Rect{W: p.Width, H: p.Height}
	h.r.mu.Lock()
	global, open := h.r.panels.Output(PanelPlugin)
	host := h.r.panelHosts[PanelPlugin]
	if !open || host == nil {
		h.r.mu.Unlock()
		return v1.PanelResizeResult{}, errors.New("panel surface is not open")
	}
	// The caller may only retarget the panel it owns. The check runs under the
	// same r.mu then h.mu order closePanelOwned uses, before host geometry or
	// view state changes.
	h.mu.Lock()
	if h.panel == nil {
		h.mu.Unlock()
		h.r.mu.Unlock()
		return v1.PanelResizeResult{}, errors.New("no open panel to resize")
	}
	if h.panel.Plugin != pluginID {
		owner := h.panel.Plugin
		h.mu.Unlock()
		h.r.mu.Unlock()
		return v1.PanelResizeResult{}, fmt.Errorf("panel belongs to %s, not %s", owner, pluginID)
	}
	place := host.place
	place.Panel = requested
	p.Width, p.Height = place.FittedSize()
	place.Panel.W, place.Panel.H = p.Width, p.Height
	host.place, host.rect, host.requestedPanel = place, place.Rect(), requested
	// The surface keeps the joints it opened with around the new body,
	// which is also what surfaceBody places it by (sysc-588).
	joints := place.Joints()
	sw, sh := host.surfaceSize()
	margins := panelSurfaceMargins(place, place.Margins())
	var input []ui.Rect
	if joints != (Joints{}) {
		input = []ui.Rect{host.surfaceBody(sw, sh)}
	}
	h.panel.Width, h.panel.Height = p.Width, p.Height
	h.panel.RequestedWidth, h.panel.RequestedHeight = requested.W, requested.H
	if current := h.views[h.panel.ID]; current != nil && current != h.panel {
		current.Width, current.Height = p.Width, p.Height
		current.RequestedWidth, current.RequestedHeight = requested.W, requested.H
	}
	h.mu.Unlock()
	h.r.mu.Unlock()
	h.refreshPanel()
	w, hgt := uint32(sw), uint32(sh)
	top, bottom := int32(margins.Top), int32(margins.Bottom)
	left, right := int32(margins.Left), int32(margins.Right)
	h.r.sendAux(wayland.AuxRequest{
		Output: global,
		ID:     panelSurfaceID(PanelPlugin),
		Update: &wayland.AuxUpdate{
			Width: &w, Height: &hgt, SetInputRegion: input != nil, InputRects: input,
			MarginTop: &top, MarginBottom: &bottom,
			MarginLeft: &left, MarginRight: &right,
		},
	})
	return v1.PanelResizeResult{Width: p.Width, Height: p.Height}, nil
}

// focusPanelView focuses one node of the calling plugin's open panel, matched
// by the action identity stamped at render time. A miss is an error, never a
// silent no-op: the plugin needs to know its dialog did not take focus.
func (h *pluginHost) focusPanelView(pluginID string, p v1.ViewFocusParams) error {
	h.mu.Lock()
	v, ok := h.views[p.View]
	same := ok && v.Kind == v1.ViewPanel && v.Plugin == pluginID && h.panel != nil && h.panel.ID == p.View
	h.mu.Unlock()
	if !same {
		return fmt.Errorf("view %q is not the open panel of %s", p.View, pluginID)
	}
	h.r.mu.Lock()
	host := h.r.panelHosts[PanelPlugin]
	var target *ui.Node
	if host != nil {
		action := pluginActionPrefix + p.View + ":" + p.Node
		for _, n := range host.focus {
			if n != nil && n.Action == action {
				target = n
				break
			}
		}
		if target != nil {
			host.setFocus(target)
		}
	}
	output := uint32(0)
	if host != nil {
		output = host.output
	}
	h.r.mu.Unlock()
	if target == nil {
		return fmt.Errorf("node %q is not focusable on view %q", p.Node, p.View)
	}
	h.r.publishSurface(output, panelSurfaceID(PanelPlugin))
	return nil
}

func pluginPanelError(reason string, actions bool) *ui.Node {
	if reason == "" {
		reason = "failed"
	}
	rows := []*ui.Node{{Kind: ui.KindText, Text: reason, Tone: ui.ToneError}}
	if actions {
		rows = append(rows,
			&ui.Node{Kind: ui.KindButton, Text: "Close", Tone: ui.ToneSubtle, Action: "plugin-close", Name: "Close", Role: "button", Focusable: true},
			&ui.Node{Kind: ui.KindButton, Text: "Retry", Fill: ui.FillAccent, Action: "plugin-retry", Name: "Retry", Role: "button", Focusable: true},
			&ui.Node{Kind: ui.KindButton, Text: "Disable", Tone: ui.ToneError, Fill: ui.FillError, Action: "plugin-disable", Name: "Disable", Role: "button", Focusable: true},
		)
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, Padding: theme.MarginL, Children: rows}
}

func (h *pluginHost) deliver(hit pluginHit, event v1.EventKind, button v1.PointerButton, text string, anchor ui.Rect) bool {
	return h.deliverValue(hit, event, button, text, nil, anchor)
}

func (h *pluginHost) deliverValue(hit pluginHit, event v1.EventKind, button v1.PointerButton, text string, value *float64, anchor ui.Rect) bool {
	h.mu.Lock()
	v, ok := h.views[hit.ViewID]
	var slot *pluginSlot
	declared := false
	if ok {
		slot = h.slots[v.Plugin]
		declared = pluginViewAcceptsEvent(v, hit.Node, event)
		// Some wire snapshots have no prepared event map. Fall back to the
		// declarative tree only when it is the revision currently on screen.
		if !declared && v.tree != nil && v.tree.Revision == v.Revision {
			declared = pluginNodeDeclaresEvent(v.tree.Root, hit.Node, event)
		}
		if declared && anchor.W > 0 && anchor.H > 0 {
			h.lastAnchor[v.Plugin] = pluginAnchor{Bounds: anchor, Output: v.Output, Generation: v.Generation}
		}
	}
	var toSend []v1.InputEvent
	if ok && declared {
		ev := v1.InputEvent{
			ViewID: hit.ViewID, Revision: v.Revision, Node: hit.Node,
			Event: event, Button: button, Text: text, Value: value, Output: v.Output, Generation: v.Generation,
		}
		toSend = h.textOut.Push(ev)
		h.noteInputsLocked(toSend)
		h.markInputLocked(v.Plugin)
		if event == v1.EventChange && len(toSend) == 0 {
			h.scheduleTextFlushLocked()
		}
	}
	h.mu.Unlock()
	if !ok || slot == nil || !declared {
		return false
	}
	for i := range toSend {
		_ = slot.rt.Send(&toSend[i])
	}
	return true
}

func pluginViewAcceptsEvent(view *hostedView, node string, event v1.EventKind) bool {
	if view == nil {
		return false
	}
	if event == v1.EventActivate {
		if view.Kind == v1.ViewBar && view.Failed && node == "camera" {
			// The failed-view placeholder has a shell-created diagnostic action.
			return true
		}
		if view.Kind != v1.ViewFloating {
			return pluginEventDeclared(view.Events, node, event)
		}
		switch node {
		case "surface-pin", "surface-close":
			// Sticky-note chrome is synthesized by the shell and handled by the
			// plugin through these two host-provided activation IDs.
			return true
		}
	}
	if view.Plugin == notesPluginID && view.Kind == v1.ViewPanel && view.Entry == "panel" &&
		node == "launcher-capture" && event == v1.EventSubmit {
		// The launcher delivers captured text without adding a visible node.
		return true
	}
	return pluginEventDeclared(view.Events, node, event)
}

func pluginEventDeclared(events map[string][]v1.EventKind, node string, event v1.EventKind) bool {
	for _, declared := range events[node] {
		if declared == event {
			return true
		}
	}
	return false
}

func pluginNodeDeclaresEvent(root *v1.Node, id string, event v1.EventKind) bool {
	if root == nil {
		return false
	}
	if root.ID == id {
		for _, declared := range root.Events {
			if declared == event {
				return true
			}
		}
		return false
	}
	for _, child := range root.Children {
		if pluginNodeDeclaresEvent(child, id, event) {
			return true
		}
	}
	return false
}

func (h *pluginHost) deliverShortcut(key string, modifiers []string) bool {
	h.mu.Lock()
	v := h.panel
	if v == nil || v.Kind != v1.ViewPanel || v.Failed {
		h.mu.Unlock()
		return false
	}
	slot := h.slots[v.Plugin]
	if slot == nil {
		h.mu.Unlock()
		return false
	}
	target := ""
	for _, panel := range slot.rt.Manifest().Panels {
		if panel.ID != v.Entry {
			continue
		}
		for _, shortcut := range panel.Shortcuts {
			if shortcut.Key != key || len(shortcut.Modifiers) != len(modifiers) {
				continue
			}
			matched := true
			for i := range modifiers {
				if shortcut.Modifiers[i] != modifiers[i] {
					matched = false
					break
				}
			}
			if matched {
				target = shortcut.Node
				break
			}
		}
		break
	}
	if target == "" {
		h.mu.Unlock()
		return false
	}
	ev := v1.InputEvent{
		ViewID: v.ID, Revision: v.Revision, Node: target,
		Event: v1.EventShortcut, Key: key, Modifiers: append([]string(nil), modifiers...),
		Output: v.Output, Generation: v.Generation,
	}
	h.noteInputLocked(ev)
	h.markInputLocked(v.Plugin)
	h.mu.Unlock()
	_ = slot.rt.Send(&ev)
	return true
}

func (h *pluginHost) scheduleTextFlushLocked() {
	if h.flushPending {
		return
	}
	h.flushPending = true
	h.flushing.Add(1)
	h.flushTimer = time.AfterFunc(time.Second/30, func() {
		defer h.flushing.Done()
		h.flushText()
	})
}

// settleTextFlush stops a timer that has not fired and waits for one that
// has, so Stop cannot race an in-flight Send. Must not hold h.mu.
func (h *pluginHost) settleTextFlush() {
	h.mu.Lock()
	if h.flushTimer != nil && h.flushPending {
		if h.flushTimer.Stop() {
			h.flushing.Done()
			h.flushPending = false
		}
		h.flushTimer = nil
	}
	h.mu.Unlock()
	h.flushing.Wait()
}

func (h *pluginHost) flushText() {
	h.mu.Lock()
	h.flushPending = false
	h.flushTimer = nil
	pending := h.textOut.Flush()
	h.noteInputsLocked(pending)
	slots := make([]*pluginSlot, 0, len(pending))
	for _, ev := range pending {
		v := h.views[ev.ViewID]
		if v == nil {
			slots = append(slots, nil)
			continue
		}
		slots = append(slots, h.slots[v.Plugin])
	}
	h.mu.Unlock()
	for i, ev := range pending {
		if slots[i] == nil {
			continue
		}
		_ = slots[i].rt.Send(&ev)
	}
}

func (h *pluginHost) lastInputs() []v1.InputEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]v1.InputEvent, len(h.inputs))
	copy(out, h.inputs)
	return out
}

// noteInputsLocked records the input history only for tests that opt in.
// Callers already hold h.mu, so production event delivery allocates no history.
func (h *pluginHost) noteInputsLocked(events []v1.InputEvent) {
	if h.recordInputs {
		h.inputs = append(h.inputs, events...)
	}
}

// noteInputLocked is the single-event form, avoiding a temporary slice when
// input recording is disabled.
func (h *pluginHost) noteInputLocked(event v1.InputEvent) {
	if h.recordInputs {
		h.inputs = append(h.inputs, event)
	}
}

func (h *pluginHost) closedViews() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, len(h.closed))
	copy(out, h.closed)
	return out
}

func (h *pluginHost) pid(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.slots[id]; s != nil {
		return s.rt.Status().PID
	}
	return 0
}

func (h *pluginHost) barViewIDs(output string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ids []string
	for _, v := range h.views {
		if v.Kind == v1.ViewBar && v.Output == output {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

// retryOrDisable runs under Registry.mu from the panel input handler.
func (h *pluginHost) retryOrDisable(action string) {
	h.mu.Lock()
	id := ""
	if h.panel != nil {
		id = h.panel.Plugin
	}
	h.mu.Unlock()
	h.r.closePanelLocked(PanelPlugin)
	if id == "" {
		return
	}
	// Process shutdown and handshake must never occupy the Wayland input loop.
	switch action {
	case "plugin-retry":
		go func() {
			if err := h.retry(id); err != nil {
				slog.Warn("plugin retry failed", "plugin", id, "err", err)
			}
		}()
	case "plugin-disable":
		go func() { _ = h.enable(id, false) }()
	}
}

func (r *Registry) refreshPluginBars() {
	r.mu.Lock()
	var changed []uint32
	for global, bar := range r.bars {
		if bar.apply(r.viewLocked(bar.connector())) {
			changed = append(changed, global)
		}
	}
	r.mu.Unlock()
	r.publish(changed)
}

func (r *Registry) outputGlobalLocked(connector string) uint32 {
	if connector != "" {
		for global, bar := range r.bars {
			if bar.connector() == connector {
				return global
			}
		}
	}
	if r.focused != "" {
		for global, bar := range r.bars {
			if bar.connector() == r.focused {
				return global
			}
		}
	}
	for global := range r.bars {
		return global
	}
	return 0
}

func (h *pluginHost) outputContext(p v1.OutputContextParams) (v1.OutputContextResult, error) {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	conn, gen, err := h.resolveOutputLocked(p)
	if err != nil {
		return v1.OutputContextResult{}, err
	}
	return v1.OutputContextResult{Output: conn, Generation: gen}, nil
}

func (h *pluginHost) resolveOutputLocked(p v1.OutputContextParams) (string, uint32, error) {
	if p.Output != "" {
		for global, bar := range h.r.bars {
			if bar.connector() == p.Output {
				if p.Generation != 0 && p.Generation != global {
					return "", 0, fmt.Errorf("output %s generation is stale", p.Output)
				}
				return p.Output, global, nil
			}
		}
		return "", 0, fmt.Errorf("output %s is not declared", p.Output)
	}
	global := h.r.outputGlobalLocked("")
	if global == 0 {
		return "", 0, errors.New("no output")
	}
	conn := h.r.bars[global].connector()
	if p.Generation != 0 && p.Generation != global {
		return "", 0, fmt.Errorf("output %s generation is stale", conn)
	}
	return conn, global, nil
}

func (r *Registry) handlePluginBar(action string, event wayland.Event, anchor ui.Rect) bool {
	hit, ok := parsePluginAction(action)
	if !ok || r.plugins == nil {
		return false
	}
	kind := v1.EventActivate
	var button v1.PointerButton
	switch event.Kind {
	case wayland.EventPointerPress:
		kind = v1.EventPointer
		button = pointerButton(event.Button)
		// Secondary/middle fire on release only. Press+release both used to
		// deliver, so a right-click opened the panel and the implicit grab's
		// release toggled it closed.
		if button != v1.ButtonPrimary {
			return false
		}
	case wayland.EventPointerRelease:
		if event.Button != 0 && event.Button != 272 {
			kind = v1.EventPointer
			button = pointerButton(event.Button)
		}
	}
	return r.plugins.deliver(hit, kind, button, "", anchor)
}

func (r *Registry) deliverPluginText(action, text string, kind v1.EventKind) bool {
	hit, ok := parsePluginAction(action)
	if !ok || r.plugins == nil {
		return false
	}
	return r.plugins.deliver(hit, kind, "", text, ui.Rect{})
}

func (r *Registry) deliverPluginSlider(action string, value float64) bool {
	hit, ok := parsePluginAction(action)
	if !ok || r.plugins == nil {
		return false
	}
	return r.plugins.deliverValue(hit, v1.EventChange, "", "", &value, ui.Rect{})
}

func (r *Registry) PluginPID(id string) int {
	if r.plugins == nil {
		return 0
	}
	return r.plugins.pid(id)
}

// PluginAction dispatches a manifest-declared action to a running plugin.
func (r *Registry) PluginAction(pluginID, serviceID, actionID string) error {
	if r.plugins == nil {
		return errors.New("plugins not bound")
	}
	return r.plugins.dispatchServiceAction(pluginID, serviceID, actionID)
}

// PluginActionCall is the API-2 handler for plugin.action. The host performs
// the same manifest authorization as UI actions before it queues the message.
func (r *Registry) PluginActionCall(params json.RawMessage) (any, error) {
	var p struct {
		PluginID  string `json:"plugin_id"`
		ServiceID string `json:"service_id"`
		ActionID  string `json:"action_id"`
	}
	if err := ipc.DecodeParams(params, &p); err != nil {
		return nil, err
	}
	if !v1.ValidPluginID(p.PluginID) || !v1.ValidEntryID(p.ServiceID) || !v1.ValidEntryID(p.ActionID) {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "invalid plugin, service, or action identifier"}
	}
	if err := r.PluginAction(p.PluginID, p.ServiceID, p.ActionID); err != nil {
		return nil, err
	}
	return map[string]any{"queued": true}, nil
}

func (r *Registry) refreshPluginServiceStatus() {
	r.mu.Lock()
	output, open := r.rebuildControlCentreLocked()
	r.mu.Unlock()
	if open {
		r.publishSurface(output, panelSurfaceID(PanelControlCenter))
	}
}

func (r *Registry) SetPluginEnabled(id string, on bool) error {
	if r.plugins == nil {
		return errors.New("plugins not bound")
	}
	return r.plugins.enable(id, on)
}

func (r *Registry) PluginBarViews(output string) int {
	if r.plugins == nil {
		return 0
	}
	return len(r.plugins.barViewIDs(output))
}

func (h *pluginHost) discovered() plugin.Catalog {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.catalog
}

func (h *pluginHost) status(id string) plugin.Status {
	h.mu.Lock()
	slot := h.slots[id]
	h.mu.Unlock()
	if slot == nil {
		return plugin.Status{State: plugin.StateDisabled}
	}
	return slot.rt.Status()
}

func (h *pluginHost) enable(id string, on bool) error {
	h.r.mu.Lock()
	err := h.r.writePluginsLocked(pluginsWithEnabled(h.r.cfg.Plugins, id, on))
	h.r.mu.Unlock()
	if err != nil {
		return err
	}
	return h.syncEnabled()
}

// enableLocked assumes Registry.mu is held (panel handle).
func (h *pluginHost) enableLocked(id string, on bool) error {
	if err := h.r.writePluginsLocked(pluginsWithEnabled(h.r.cfg.Plugins, id, on)); err != nil {
		return err
	}
	return h.syncEnabledLocked()
}

func pluginsWithEnabled(p config.Plugins, id string, on bool) config.Plugins {
	p = p.Clone()
	next := make([]string, 0, len(p.Enabled)+1)
	for _, have := range p.Enabled {
		if have != id {
			next = append(next, have)
		}
	}
	if on {
		next = append(next, id)
	}
	p.Enabled = next
	return p
}

// writePluginsLocked saves a new plugins block and adopts it. An open Settings
// panel writes its whole draft on every edit, so the block is written over
// that draft and stored back into it: either write alone would undo the other
// until the reload lands. Nothing changes in memory when the write fails.
// Registry.mu is held.
func (r *Registry) writePluginsLocked(next config.Plugins) error {
	doc := r.cfg
	h := r.panelHosts[PanelSettings]
	if h != nil {
		doc = h.draft
	}
	doc.Plugins = next
	if err := r.writeConfig(doc); err != nil {
		return err
	}
	r.cfg.Plugins = next
	if h != nil {
		h.draft.Plugins = next.Clone()
	}
	return nil
}

func (h *pluginHost) retry(id string) error {
	// Views belong to a process lifetime. Recreate them along with the runtime.
	h.stopPlugin(id)
	h.mu.Lock()
	cat := h.catalog
	h.mu.Unlock()
	if err := h.ensure(id, cat, false); err != nil {
		return err
	}
	h.syncBars()
	return nil
}

func (h *pluginHost) retryLocked(id string) error {
	h.mu.Lock()
	slot := h.slots[id]
	h.mu.Unlock()
	if slot == nil {
		return h.enableLocked(id, true)
	}
	h.r.mu.Unlock()
	h.settleTextFlush()
	h.mu.Lock()
	var pending []v1.InputEvent
	for _, v := range h.views {
		if v.Plugin == id {
			pending = append(pending, h.textOut.Take(v.ID)...)
		}
	}
	h.noteInputsLocked(pending)
	h.mu.Unlock()
	for i := range pending {
		_ = slot.rt.Send(&pending[i])
	}
	err := slot.rt.Retry(h.ctx)
	h.r.mu.Lock()
	return err
}

func (h *pluginHost) rescan() error { return h.syncEnabled() }

// replace stops a plugin, lets the store swap its directory, and rescans. The
// store calls it for every change to the managed tree, so no process runs from
// a directory mid-swap; the rescan restarts the plugin when it is enabled and
// the swap left something startable. It takes Registry.mu itself, through
// syncEnabled, and must be called without it.
//
// id is marked swapping before stopPlugin and cleared after swap returns, so
// a concurrent syncEnabled's ensure(id) — racing in between on another
// caller's goroutine — refuses to restart the old copy from the stale
// catalog; this replace's own rescan below is what starts the new one.
func (h *pluginHost) replace(id string, swap func() error) error {
	h.mu.Lock()
	h.swapping[id] = true
	h.mu.Unlock()
	h.stopPlugin(id)
	err := swap()
	h.mu.Lock()
	delete(h.swapping, id)
	h.mu.Unlock()
	if serr := h.syncEnabled(); serr != nil {
		err = errors.Join(err, serr)
	}
	return err
}

// declaredValues copies the stored values the schema still declares. A plugin
// release can drop a setting a user once saved; carrying that key into the
// write would fail validation and block every later change to the plugin's
// settings, so the stale key is left behind instead.
func declaredValues(schema []plugin.Setting, stored map[string]any) map[string]any {
	declared := make(map[string]bool, len(schema))
	for _, s := range schema {
		declared[s.Key] = true
	}
	out := map[string]any{}
	for k, v := range stored {
		if declared[k] {
			out[k] = v
		}
	}
	return out
}

func (h *pluginHost) applySetting(pluginID, key string, value any) error {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.applySettingLocked(pluginID, key, value)
}

// applySettingLocked assumes Registry.mu is held (panel handle).
func (h *pluginHost) applySettingLocked(pluginID, key string, value any) error {
	h.mu.Lock()
	slot := h.slots[pluginID]
	var schema []plugin.Setting
	if slot != nil {
		schema = slot.rt.Manifest().Settings
	} else {
		if c, ok := h.catalog.Lookup(pluginID); ok {
			schema = c.Manifest.Settings
		}
	}
	h.mu.Unlock()
	next := h.r.cfg.Plugins.Clone()
	if next.Settings == nil {
		next.Settings = map[string]map[string]any{}
	}
	cur := declaredValues(schema, next.Settings[pluginID])
	cur[key] = value
	if err := plugin.CheckValues(schema, cur); err != nil {
		return err
	}
	next.Settings[pluginID] = cur
	if err := h.r.writePluginsLocked(next); err != nil {
		return err
	}
	if slot != nil {
		_ = slot.rt.Send(&v1.SettingsChanged{Scope: v1.ScopePlugin, Values: cur})
	}
	return nil
}
