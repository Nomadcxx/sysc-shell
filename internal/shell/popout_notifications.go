package shell

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/icons"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// activeGroup is one Current-tab group: live notifications sharing a
// case-folded desktop entry (or app name when none is set), newest first.
type activeGroup struct {
	key     string
	members []protocol.Notification
}

func activeGroups(active []protocol.Notification) []activeGroup {
	byKey := map[string][]protocol.Notification{}
	order := []string{}
	for _, n := range active {
		key := n.DesktopEntry
		if key == "" {
			key = n.AppName
		}
		key = strings.ToLower(key)
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], n)
	}
	for _, members := range byKey {
		sort.Slice(members, func(i, j int) bool { return members[i].Timestamp.After(members[j].Timestamp) })
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := byKey[order[i]], byKey[order[j]]
		aCrit, bCrit := groupCritical(a), groupCritical(b)
		if aCrit != bCrit {
			return aCrit
		}
		return a[0].Timestamp.After(b[0].Timestamp)
	})
	out := make([]activeGroup, 0, len(order))
	for _, key := range order {
		out = append(out, activeGroup{key: key, members: byKey[key]})
	}
	return out
}

func groupCritical(members []protocol.Notification) bool {
	for _, n := range members {
		if n.Urgency == protocol.UrgencyCritical {
			return true
		}
	}
	return false
}

// unseenIDs lists the unread history entries the centre reports with
// history.mark-seen. It changes nothing: the daemon owns seen state and
// confirms with a history-seen delta, so an unreachable daemon leaves the
// badge as it was.
func (s *notifyState) unseenIDs() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []uint32
	for _, e := range s.history {
		if !e.Seen {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// unread counts unseen history entries for the bar badge.
func (s *notifyState) unread() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.history {
		if !e.Seen {
			n++
		}
	}
	return n
}

// DND. A preset stores one end time and clears when it passes; permanent DND
// has no end. One timer clears whichever end is set.
func (s *notifyState) setDND(on bool) {
	s.setDNDAt(on, time.Now())
}

func (s *notifyState) setDNDAt(on bool, now time.Time) {
	s.mu.Lock()
	wasActive := s.dndActiveLocked(now)
	changed := wasActive != on
	if on && !wasActive {
		s.finishDNDSuppressionLocked(now)
		s.dndSince = now
	} else if !on {
		s.finishDNDSuppressionLocked(now)
	}
	s.dnd = on
	s.dndUntil = time.Time{}
	hook := s.onDND
	s.mu.Unlock()
	if changed && hook != nil {
		hook(on)
	}
}

func (s *notifyState) setDNDPreset(now time.Time, d time.Duration) {
	s.mu.Lock()
	wasActive := s.dndActiveLocked(now)
	if !wasActive {
		s.finishDNDSuppressionLocked(now)
		s.dndSince = now
	}
	changed := !wasActive
	s.dnd = true
	s.dndUntil = now.Add(d)
	hook := s.onDND
	s.mu.Unlock()
	if changed && hook != nil {
		hook(true)
	}
}

func (s *notifyState) finishDNDSuppressionLocked(end time.Time) {
	if s.dndSince.IsZero() {
		return
	}
	if !s.dndUntil.IsZero() && s.dndUntil.Before(end) {
		end = s.dndUntil
	}
	if end.Before(s.dndSince) {
		end = s.dndSince
	}
	s.rememberSuppressionLocked(s.dndSince, end, true)
	s.dndSince = time.Time{}
}

func (s *notifyState) dndState(now time.Time) (time.Time, bool) {
	s.expireDND(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dnd {
		return time.Time{}, false
	}
	return s.dndUntil, true
}

// expireDND clears a timed preset whose end has passed and reports whether it
// did. The hook fires once, outside the lock, so the OSD shows the lift.
func (s *notifyState) expireDND(now time.Time) bool {
	s.mu.Lock()
	if !s.dnd || s.dndUntil.IsZero() || now.Before(s.dndUntil) {
		s.mu.Unlock()
		return false
	}
	s.finishDNDSuppressionLocked(s.dndUntil)
	s.dnd = false
	s.dndUntil = time.Time{}
	hook := s.onDND
	s.mu.Unlock()
	if hook != nil {
		hook(false)
	}
	return true
}

// dndActiveLocked reports whether DND suppresses right now, treating an
// expired preset as off without clearing it. The caller holds s.mu.
func (s *notifyState) dndActiveLocked(now time.Time) bool {
	if !s.dnd {
		return false
	}
	return s.dndUntil.IsZero() || now.Before(s.dndUntil)
}

// Registry wrappers.
func (r *Registry) unreadCount() int { return r.notify.unread() }
func (r *Registry) setDND(on bool)   { r.notify.setDND(on) }
func (r *Registry) setDNDPresetAt(now time.Time, d time.Duration) {
	r.notify.setDNDPreset(now, d)
}
func (r *Registry) dndStateAt(now time.Time) (time.Time, bool) { return r.notify.dndState(now) }

// centerTree builds the notification centre: a header block, then one
// scrolled list with live groups pinned above closed history.
func (r *Registry) centerTree() *ui.Node { return r.centerTreeFor(nil) }

func (r *Registry) centerTreeFor(h *PanelHost) *ui.Node {
	metrics := h.metrics()
	padding := metrics.CardPadding
	s := r.notify
	s.mu.Lock()
	active := make([]protocol.Notification, 0, len(s.active))
	for _, n := range s.active {
		active = append(active, n)
	}
	history := append([]protocol.HistoryEntry(nil), s.history...)
	s.mu.Unlock()

	now := r.clockNow()
	_, dnd := r.dndStateAt(now)
	tr := func(key, english string) string {
		if h != nil {
			return h.tr(key, english)
		}
		return english
	}
	filter := "all"
	expand := ""
	showMenu := false
	if h != nil {
		if h.notifyFilter != "" {
			filter = h.notifyFilter
		}
		expand = h.notifyExpand
		showMenu = h.notifyMenu
	}

	size := panelTargetSize(PanelNotifications)
	surfaceW, surfaceH := size.W, size.H
	if h != nil {
		if h.place.Panel.W > 0 {
			surfaceW = h.place.Panel.W
		}
		if h.logicalH > 0 {
			surfaceH = h.logicalH
		} else if h.place.Panel.H > 0 {
			surfaceH = h.place.Panel.H
		}
	}
	// Filter sits inside the header capsule, which itself sits in the root
	// column: both carry CardPadding, so the row's box is four pads shy of the
	// surface. Setting Width past that squeezes "Yesterday (N)" out of its slot
	// and the compositor tears the panel down.
	innerW := surfaceW - 4*padding
	if innerW < 1 {
		innerW = 1
	}

	header := &ui.Node{
		Kind: ui.KindCapsule, Fill: ui.FillContainerHigh, Shape: ui.ShapeLarge,
		Padding: padding, Children: []*ui.Node{
			{Kind: ui.KindColumn, Gap: cardGap, Children: []*ui.Node{
				centreHeaderRow(tr, dnd),
				centreFilterRow(active, history, filter, now, innerW, tr),
			}},
		},
	}
	children := []*ui.Node{header}
	if showMenu {
		children = append(children, dndPresetColumn(tr))
	}

	sort.Slice(history, func(i, j int) bool { return history[i].Timestamp.After(history[j].Timestamp) })

	var live []*ui.Node
	closed := map[string][]*ui.Node{}
	active = slices.DeleteFunc(active, func(n protocol.Notification) bool {
		return !historyFilter(filter, n.Timestamp, now)
	})
	for _, g := range activeGroups(active) {
		latest := g.members[0]
		raster := r.notificationLeadImageLocked(latest.AppIcon, latest.DesktopEntry, latest.Image)
		live = append(live, activeGroupCardWithMetrics(g, now, expand == g.key, raster, r.linksAllowed(), tr, metrics))
	}
	for _, e := range history {
		if !historyFilter(filter, e.Timestamp, now) {
			continue
		}
		raster := r.notificationLeadImageLocked(e.AppIcon, e.DesktopEntry, e.Image)
		day := historyDay(e.Timestamp, now)
		closed[day] = append(closed[day], historyCardWithMetrics(e, now, raster, r.linksAllowed(), tr, metrics))
	}

	body := []*ui.Node{}
	if len(live) > 0 {
		body = append(body, centreSectionLabel(tr("notify.section.live", "LIVE")))
		body = append(body, live...)
	}
	// Closed notifications sit under the day they came, in the words the
	// filter above uses, so the heading and the filter cannot disagree.
	for _, c := range historyChips {
		if cards := closed[c.id]; len(cards) > 0 {
			body = append(body, centreSectionLabel(strings.ToUpper(tr("notify.filter."+c.id, c.label))))
			body = append(body, cards...)
		}
	}
	if len(body) == 0 {
		body = append(body, &ui.Node{Kind: ui.KindColumn, Gap: cardGap, Padding: theme.MarginL, Children: []*ui.Node{
			{Kind: ui.KindIcon, Icon: "notifications", IconSize: centreIconSize, Tone: ui.ToneSubtle, CenterX: true},
			{Kind: ui.KindText, Text: tr("notify.empty", "No notifications"), Tone: ui.ToneSubtle, CenterX: true},
		}})
	}

	// fitNotificationBody below resolves the real height from the surface this
	// has to fit inside, so the value here is only a non-zero starting point.
	scroll := &ui.Node{Kind: ui.KindScroll, Key: notificationsScrollKey, Height: 1, Gap: cardGap, Children: body} // token-exempt: a placeholder fitNotificationBody overwrites, not a measured height
	children = append(children, scroll)
	root := &ui.Node{Kind: ui.KindColumn, Gap: cardGap, Padding: padding, Children: children}
	fitNotificationBody(root, scroll, surfaceW, surfaceH, h)
	return root
}

func fitNotificationBody(root, scroll *ui.Node, width, height int, h *PanelHost) {
	if root == nil || scroll == nil {
		return
	}
	measure := func(s string, _ ui.TextAttrs) (int, int) { return len(s) * 8, 16 }
	if h != nil {
		measure = h.measureText()
	}
	fixed := 2*root.Padding + max(len(root.Children)-1, 0)*root.Gap
	innerW := max(width-2*root.Padding, 0)
	for _, child := range root.Children {
		if child == nil || child == scroll {
			continue
		}
		childH, err := ui.ContentHeight(child, innerW, measure)
		if err != nil {
			continue
		}
		fixed += childH
	}
	scroll.Height = max(height-fixed, 1)
}

func centreSectionLabel(text string) *ui.Node {
	return &ui.Node{Kind: ui.KindText, Text: text,
		TextRole: theme.RoleCaption, Tone: ui.ToneAccent}
}

// linksAllowed reports whether notification bodies can launch a bounded web
// URL through the desktop handler.
func (r *Registry) linksAllowed() bool { return openNotificationURL.Get() != nil }

func (r *Registry) clockNow() time.Time {
	if r != nil && !r.now.IsZero() {
		return r.now
	}
	return time.Now()
}

func (r *Registry) lookupNotifyIcon(name string) *ui.Image {
	if r == nil || r.trayIcons == nil || name == "" {
		return nil
	}
	key := icons.Square(name, notifyIconRaster)
	if img, ok := r.trayIcons.Lookup(key); ok {
		return img
	}
	_, _, _ = r.trayIcons.Request(key)
	return nil
}

// notifyIcon resolves a notification's icon: the app-icon hint when present,
// otherwise the Icon= key of the desktop entry it names. With neither the
// card draws its letter placeholder.
func (r *Registry) notifyIcon(appIcon, desktopEntry string) *ui.Image {
	name := appIcon
	if name == "" {
		name = desktopEntryIcon(desktopEntry)
	}
	return r.lookupNotifyIcon(name)
}

func desktopEntryIcon(entry string) string { return desktopEntryValue(entry, "Icon") }

// desktopEntryValue reads a key of a freedesktop desktop entry from the
// standard applications directories. A name with a path separator is
// rejected: entries are looked up by name, not opened wherever asked.
func desktopEntryValue(entry, key string) string {
	if entry == "" || strings.ContainsRune(entry, filepath.Separator) {
		return ""
	}
	var dirs []string
	if data := os.Getenv("XDG_DATA_HOME"); data != "" {
		dirs = append(dirs, filepath.Join(data, "applications"))
	} else if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "applications"))
	}
	shared := os.Getenv("XDG_DATA_DIRS")
	if shared == "" {
		shared = "/usr/local/share:/usr/share"
	}
	for _, dir := range strings.Split(shared, ":") {
		if dir != "" {
			dirs = append(dirs, filepath.Join(dir, "applications"))
		}
	}
	for _, dir := range dirs {
		file, err := os.Open(filepath.Join(dir, entry+".desktop"))
		if err != nil {
			continue
		}
		value := readDesktopValue(file, key)
		_ = file.Close()
		if value != "" {
			return value
		}
	}
	return ""
}

func readDesktopValue(file *os.File, key string) string {
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		value, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), key+"=")
		if ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// centreIconButton is one circular control in the centre's header. The glyph
// carries no fill of its own; the button around it resolves one.
func centreIconButton(icon, action, name string) *ui.Node {
	return &ui.Node{
		Kind: ui.KindButton, Action: action, Name: name, Role: "button",
		Focusable: true, Shape: ui.ShapeCircle,
		Padding:  centreIconPad,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: icon, IconSize: centreIconSize}},
	}
}

func centreHeaderRow(tr translateFunc, dnd bool) *ui.Node {
	title := &ui.Node{Kind: ui.KindRow, Gap: cardGap, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: "notifications", IconSize: centreIconSize, Tone: ui.ToneAccent},
		{Kind: ui.KindText, Text: tr("notify.title", "Notifications"), TextRole: theme.RoleHeadline},
	}}
	dndIcon := "notifications"
	if dnd {
		dndIcon = "do_not_disturb_on"
	}
	controls := &ui.Node{Kind: ui.KindRow, Gap: cardGap, Children: []*ui.Node{
		centreIconButton(dndIcon, "notify:center:dnd", tr("notify.dnd", "Do not disturb")),
		centreIconButton("schedule", "notify:center:schedule", tr("notify.schedule", "Schedule")),
		centreIconButton("delete", "notify:center:clear", tr("notify.clear_all", "Clear all")),
		centreIconButton("settings", "notify:center:settings", tr("notify.settings", "Settings")),
		centreIconButton("close", "notify:center:close", tr("notify.close", "Close")),
	}}
	return &ui.Node{Kind: ui.KindRow, Gap: cardGap, PinEnd: true,
		Children: []*ui.Node{title, controls}}
}

var historyChips = []struct{ id, label string }{
	{"all", "All"},
	{"today", "Today"},
	{"yesterday", "Yesterday"},
	{"earlier", "Earlier"},
}

// bucketCount is how many entries one filter segment would show. Active
// notifications are counted with the closed ones because the merged list shows
// them together: a segment whose number disagrees with its list is a defect.
func bucketCount(bucket string, active []protocol.Notification, history []protocol.HistoryEntry, now time.Time) int {
	n := 0
	for _, a := range active {
		if historyFilter(bucket, a.Timestamp, now) {
			n++
		}
	}
	for _, e := range history {
		if historyFilter(bucket, e.Timestamp, now) {
			n++
		}
	}
	return n
}

// centreFilterRow is the one control selecting what the list shows. It replaced
// a tab row plus a six-chip row: two controls for one question.
func centreFilterRow(active []protocol.Notification, history []protocol.HistoryEntry, filter string, now time.Time, width int, tr translateFunc) *ui.Node {
	segments := make([]*ui.Node, 0, len(historyChips))
	for _, c := range historyChips {
		label := cardT(tr, "notify.filter."+c.id, c.label)
		seg := &ui.Node{
			Kind: ui.KindButton, Action: "notify:center:filter:" + c.id,
			Name: label, Role: "tab", Focusable: true, Padding: theme.MarginXS,
			Children: []*ui.Node{{Kind: ui.KindText, TextRole: theme.RoleCaption,
				Text: fmt.Sprintf("%s %d", label, bucketCount(c.id, active, history, now))}},
		}
		if filter == c.id {
			seg.State |= ui.StateSelected
		}
		segments = append(segments, seg)
	}
	return &ui.Node{Kind: ui.KindSegmented, Key: "notify-filter", Gap: theme.MarginXXS,
		Width: width, Children: segments}
}

var dndPresets = []struct {
	label string
	id    string
}{
	{"15 minutes", "15m"},
	{"30 minutes", "30m"},
	{"1 hour", "1h"},
	{"3 hours", "3h"},
	{"8 hours", "8h"},
	{"Tomorrow 08:00", "tomorrow"},
	{"Until turned off", "until"},
}

func dndPresetColumn(tr translateFunc) *ui.Node {
	col := &ui.Node{Kind: ui.KindColumn, Gap: cardGap}
	for _, p := range dndPresets {
		label := cardT(tr, "notify.preset."+p.id, p.label)
		col.Children = append(col.Children, &ui.Node{
			Kind: ui.KindButton, Text: label, Padding: theme.MarginXS,
			Action: "notify:center:preset:" + p.id, Name: label, Role: "button",
			Focusable: true,
		})
	}
	return col
}

func dndPresetDuration(id string, now time.Time) (d time.Duration, untilOff bool, ok bool) {
	switch id {
	case "15m":
		return 15 * time.Minute, false, true
	case "30m":
		return 30 * time.Minute, false, true
	case "1h":
		return time.Hour, false, true
	case "3h":
		return 3 * time.Hour, false, true
	case "8h":
		return 8 * time.Hour, false, true
	case "tomorrow":
		t := time.Date(now.Year(), now.Month(), now.Day(), 8, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
		return t.Sub(now), false, true
	case "until":
		return 0, true, true
	}
	return 0, false, false
}
