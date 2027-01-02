package shell

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	launcher "github.com/Nomadcxx/sysc-launch"
	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"

	"github.com/Nomadcxx/sysc-shell/internal/render"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/i18n"
	"github.com/Nomadcxx/sysc-shell/internal/services/polkit"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/internal/wallpaper"
)

// settingsSections is the rail, and the vocabulary IPC section addressing
// validates against. It is the registry's own ordering rather than a second
// list: a section named here and nowhere else renders empty, and one named
// only there is unreachable.
var settingsSections = settings.SectionNames()

// trn picks the plural form for count. Russian keeps three forms; the other
// locales here distinguish two. English literals are the fallback.
func (h *PanelHost) trn(key string, count int, one, other string) string {
	return plural(settingsLocale(h), key, count, one, other)
}

// plural is trn where there is a locale but no panel.
func plural(locale, key string, count int, one, other string) string {
	english, form := other, "other"
	if count == 1 {
		english, form = one, "one"
	}
	if locale == "ru" {
		switch {
		case count%10 == 1 && count%100 != 11:
			form = "one"
		case count%10 >= 2 && count%10 <= 4 && (count%100 < 12 || count%100 > 14):
			form = "few"
		default:
			form = "many"
		}
		if form != "one" {
			english = other
		}
	}
	return i18n.T(locale, key+"."+form, english)
}

// settingsLocale resolves the interface language for the draft the panel is
// showing, so picking a language restyles the panel before it is saved away.
func settingsLocale(h *PanelHost) string {
	return i18n.Resolve(h.draft.Session.Language)
}

// tr translates a shell surface string in the draft's locale. Keys are stable
// IDs; the English fallback keeps any surface not yet in a catalog rendering
// exactly as before.
func (h *PanelHost) tr(key, english string) string {
	return i18n.T(settingsLocale(h), key, english)
}

// settingsRailWidth holds an icon and a section name (settings redesign D5).
// The control centre's 56 fitted a glyph and nothing else.
const settingsRailWidth = 208

// settingsSectionIcons names one glyph per section. Every name is confirmed
// against the pinned Material Symbols source and asserted by the render
// package's inventory: a name the subset lacks shapes to nothing and paints an
// invisible control rather than failing anywhere visible.
var settingsSectionIcons = map[string]string{
	"Appearance":       "palette",
	"Palettes":         "tune",
	"Templates":        "description",
	"Bar":              "toolbar",
	"Widgets":          "widgets",
	"Panels":           "web_asset",
	"Monitor":          "memory",
	"Wallpaper":        "wallpaper",
	"Terminal Art":     "terminal",
	"Screensaver":      "schedule",
	"Night Light":      "bedtime",
	"Weather":          "partly_cloudy_day",
	"Tray":             "apps",
	"Applications":     "apps",
	"Plugins":          "extension",
	"Display Settings": "display_settings",
	"Network":          "wifi",
	"Session":          "power_settings_new",
	"Lock Screen":      "lock",
	"Shortcuts":        "keyboard",
	"Accessibility":    "accessibility_new",
	"Sounds":           "volume_up",
}

// settingsControlWidth is the room the trailing column takes. Controls used to
// take a fixed 200 regardless of the surface, which reads as a token field in
// a wide panel; sizing from the body keeps a field usable and keeps the row
// inside the column it sits in.
func settingsControlWidth(h *PanelHost) int {
	body := settingsBodyWidth(h)
	w := body * 2 / 5
	if w > body/2 {
		w = body / 2
	}
	return max(w, 0)
}

// settingsDropdownFixedWidth is the width every dropdown and the narrowest
// segmented control take when the panel has room (the Appearance polish,
// carried to every page by sysc-858). A menu that hugs its value has no room
// for its chevron and reads as a static tag.
const settingsDropdownFixedWidth = 240

// settingsControlRoom is the control column's cap, less Reset. Reset's place is
// kept on a row at its default too, so a control does not change width, or
// turn from buttons into a menu, when its value changes.
func settingsControlRoom(h *PanelHost) int {
	return max(settingsBodyWidth(h)/2-settingsResetWidth(h)-theme.MarginS, 0)
}

func settingsDropdown(h *PanelHost, e settings.Entry) bool {
	if e.Kind == settings.KindFont {
		return true
	}
	return e.Kind == settings.KindEnum && len(e.Options) > 1 && !settingsSegments(h, e)
}

// settingsSegments is a short choice shown whole. When its longest label would
// not fit an equal share of the control column, in another language or at a
// larger text size, the choice becomes a menu, which has room to spell it out.
func settingsSegments(h *PanelHost, e settings.Entry) bool {
	n := len(e.Options)
	if e.Kind != settings.KindEnum || e.Present != settings.PresentAuto || n < 2 || n > settingsSegmentLimit {
		return false
	}
	room := settingsControlRoom(h)
	return room <= 0 || n*settingsWidestOption(h, e)+(n-1)*theme.MarginXXS <= room
}

func settingsWidestOption(h *PanelHost, e settings.Entry) int {
	measure := settingsMeasure(h)
	widest := 0
	for i := range e.Options {
		w, _ := measure(h.say(settingsEntryOptionLabel(e, i)), ui.TextAttrs{})
		widest = max(widest, w)
	}
	return widest
}

func settingsDropdownWidth(h *PanelHost, e settings.Entry) int {
	return min(settingsDropdownFixedWidth, settingsControlRoom(h))
}

// settingsSegmentWidth gives every option the same width: the fixed width,
// or more when the longest label needs it, never past the control column.
func settingsSegmentWidth(h *PanelHost, e settings.Entry) int {
	n := len(e.Options)
	need := n*(settingsWidestOption(h, e)+2*h.metrics().ButtonPadding) + (n-1)*theme.MarginXXS
	return min(max(settingsDropdownFixedWidth, need), settingsControlRoom(h))
}

func settingsControlWidthFor(h *PanelHost, e settings.Entry) int {
	w := settingsControlWidth(h)
	maxColumn := max(settingsBodyWidth(h)/2, 0)
	need := 0
	switch {
	case settingsSegments(h, e):
		need = settingsSegmentWidth(h, e)
	case settingsDropdown(h, e):
		need = settingsDropdownWidth(h, e)
	}
	if need > 0 {
		need += settingsResetWidth(h) + theme.MarginS
	}
	return min(max(w, need), maxColumn)
}

// settingsBodyWidth is what is left for the rows once the rail and the gutter
// have taken theirs. The rows right-pin their controls, so the column has to
// carry it: without a width the controls pin to the panel's own edge and every
// enum and field is clipped by the surface.
func settingsBodyWidth(h *PanelHost) int {
	panelWidth := panelTargetSize(PanelSettings).W
	if h != nil && h.place.Panel.W > 0 {
		panelWidth = h.place.Panel.W
	}
	pad, rail := 0, settingsRailWidth
	if h != nil {
		pad, rail = h.metrics().PanelPadding, h.textShare(settingsRailWidth)
	}
	return max(panelWidth-2*pad-rail-theme.MarginXL-2*render.FocusOutset, 0)
}

// settingsBodyKey and settingsRailKey name the pane's two independent scrolls.
const (
	settingsBodyKey       = "settings-body"
	settingsSearchBodyKey = "settings-search-body"
	settingsRailKey       = "settings-rail"
)

// settingsBody is the one scrolling column the pane's content sits in. It
// carries the retained offset, so an edit that rebuilds the tree leaves the
// user where they were rather than at the top.
func settingsBody(h *PanelHost, gap int, children ...*ui.Node) *ui.Node {
	settingsWrapNotes(h, children, settingsBodyWidth(h))
	key, offset := settingsBodyKey, h.settingsScroll
	if strings.TrimSpace(h.query) != "" {
		key, offset = settingsSearchBodyKey, h.settingsSearchScroll
	}
	return &ui.Node{
		Kind: ui.KindScroll, Key: key, Width: settingsBodyWidth(h) + 2*render.FocusOutset, Padding: render.FocusOutset, Gap: gap,
		// The bar sits in the pane's padding, clear of the cards' right edge.
		ScrollOffset: offset, ScrollbarGap: 2, Children: children,
	}
}

// settingsWrapNotes breaks each line of prose among nodes that is wider than
// width into as many lines as it needs. A page's notes say why a control is
// unavailable or what to do next, and one cut off at the edge says neither.
func settingsWrapNotes(h *PanelHost, nodes []*ui.Node, width int) {
	measure := h.measureText()
	for i, n := range nodes {
		if n == nil || n.Kind != ui.KindText || n.Role == "heading" {
			continue
		}
		if w, _ := measure(n.Text, ui.TextAttrsOf(n)); w <= width {
			continue
		}
		wrapped := h.wrappedText(n.Text, n.TextRole, n.Tone, width, 0)
		wrapped.Name, wrapped.Role = cmp.Or(n.Name, n.Text), n.Role
		nodes[i] = wrapped
	}
}

// settingsScrollOffset reads the offset back out of a built tree, so the next
// rebuild can restore it. layoutScroll clamps, so an offset left over from a
// longer list cannot strand the view past the end of a shorter one.
func settingsScrollOffset(root *ui.Node) int {
	if out, ok := settingsScrollOffsetFor(root, settingsBodyKey); ok {
		return out
	}
	out, _ := settingsScrollOffsetFor(root, settingsSearchBodyKey)
	return out
}

func settingsScrollOffsetFor(root *ui.Node, key string) (int, bool) {
	var out int
	found := false
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil || found {
			return
		}
		// The pane has independent scrolls for its section rail and body.
		if n.Kind == ui.KindScroll && n.Key == key {
			out = n.ScrollOffset
			found = true
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out, found
}

// settingsRail is the section list: search first, then each cluster's
// caption and its sections as icon-and-name tabs (settings redesign D5). It
// runs the full height of the pane, so the title and page tabs sit over the
// content only, and search stays the first thing the keyboard reaches.
func settingsRail(h *PanelHost, section string, head []*ui.Node) *ui.Node {
	if h.search == nil {
		h.search = ui.NewField("")
	}
	search := h.search.Node("Search")
	search.Width = h.textShare(settingsRailWidth) - 2*render.FocusOutset
	settingsFieldInset(h, search)
	search.Placeholder = h.say("Search settings…")
	if section == "Applications" {
		search.Placeholder = h.tr("applications.search", "Search applications…")
	}
	// Bounded like the content column: a tall font, a short pane or a long
	// section list scrolls the rail instead of pushing its last tab past the
	// pane's content edge.
	rail := &ui.Node{Kind: ui.KindScroll, Key: settingsRailKey, Width: h.textShare(settingsRailWidth), Padding: render.FocusOutset, Height: settingsContentHeight(h, head), Gap: settingsRailGap(), ScrollOffset: h.settingsRailScroll, Children: []*ui.Node{search}}
	item, itemPad := settingsRailItemHeight(h, search)
	locale := settingsLocale(h)
	for _, c := range settings.SectionClusters() {
		rail.Children = append(rail.Children, &ui.Node{
			Kind: ui.KindText, Text: i18n.T(locale, "cluster."+c.Name, h.say(c.Name)), TextRole: theme.RoleCaption,
			Tone: ui.ToneSubtle, Role: "heading",
		})
		for _, name := range c.Sections {
			entry := &ui.Node{
				Kind: ui.KindButton, Width: h.textShare(settingsRailWidth) - 2*render.FocusOutset, Height: item,
				Action: "section:" + name, Name: name, Role: "tab", Focusable: true,
				// Tabs sit settingsRailGap apart, inside the outward ring's reach.
				FocusInward: true,
				// A rail tab is a list row, not a push button: the button
				// padding (18 at spacious) would make twelve of them overrun
				// a short pane.
				Tooltip: i18n.T(locale, "section."+name, h.say(name)), Shape: ui.ShapeMedium, Padding: itemPad,
				// One row child: layoutButtonContent lays a single row out in
				// full, where several children would get no box (barChip).
				Children: []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
					{Kind: ui.KindIcon, Icon: settingsSectionIcons[name]},
					{Kind: ui.KindText, Text: i18n.T(locale, "section."+name, h.say(name))},
				}}},
			}
			if name == section {
				entry.State |= ui.StateSelected
				entry.Fill = ui.FillAccent
			}
			rail.Children = append(rail.Children, entry)
		}
	}
	return rail
}

// settingsFieldInset gives a Settings text field the button inset, as the
// setting rows' fields have. Without it a field measures to its bare text, a
// strip about 22 px tall with the first glyph against the rounded edge; with
// it the field is a full control. A fixed height would not do: a field
// measures text plus padding in a row and its declared height in a column,
// and the two disagree once the padding outgrows the height.
func settingsFieldInset(h *PanelHost, n *ui.Node) {
	n.Padding = h.metrics().ButtonPadding
}

// ponytail: keep all sections visible on short outputs; each tab keeps its full icon and padding.
func settingsRailGap() int { return max(theme.MarginXXS/2, 1) }

// settingsRailItemHeight is a section tab's height and inset: the density's
// standard control, or less when the tabs, the cluster captions and search
// would not fit the pane. At spacious density on a 1280x720 output they ran
// 150 px past its bottom edge. The inset narrows in two steps before an icon
// row is allowed to force the rail past the pane.
func settingsRailItemHeight(h *PanelHost, search *ui.Node) (height, pad int) {
	m := h.metrics()
	if m.StandardControl <= 0 {
		return 0, theme.MarginS // no density metrics: the layout measures the tab
	}
	ph := h.place.Panel.H
	if ph <= 0 {
		ph = panelTargetSize(PanelSettings).H
	}
	clusters := settings.SectionClusters()
	measure := settingsMeasure(h)
	_, captionH := measure("Look", ui.TextAttrs{Role: theme.RoleCaption})
	// The field's laid-out height, as the row layout measures it: one padded
	// line, or its declared height when that is taller. Assuming InputHeight
	// ran the last tab past the pane once the field took the button inset.
	_, lineH := measure(" ", ui.TextAttrsOf(search))
	searchH := max(search.Height, lineH+2*search.Padding)
	children := 1 + len(clusters) + len(settingsSections)
	room := ph - 2*m.PanelPadding - 2*render.FocusOutset - searchH - len(clusters)*captionH - (children-1)*settingsRailGap()
	per := room / max(len(settingsSections), 1)
	pad = theme.MarginS
	for _, tighter := range []int{theme.MarginXS, theme.MarginXXS} {
		if per < m.IconNormal+2*pad {
			pad = tighter
		}
	}
	if per < m.IconNormal+2*pad {
		pad = theme.MarginXXS
	}
	// Never shorter than the icon and its padding, which the tab has to hold.
	floor := max(captionH, m.IconNormal+2*pad)
	if m.TextScale > 100 {
		// Larger text outgrows the icon. The rail scrolls, so a tab keeps
		// its whole line rather than shrinking to show every section.
		floor = max(floor, lineH+2*theme.MarginXS)
	}
	return max(min(m.StandardControl, per), floor), pad
}

// settingsPageTabs switches a section's pages. They are a segmented control
// of radios: "tab" is the rail's role, one per section.
func settingsPageTabs(h *PanelHost, pages []string, page string) *ui.Node {
	m := h.metrics()
	locale := settingsLocale(h)
	seg := &ui.Node{Kind: ui.KindSegmented, Key: "settings-page", Gap: theme.MarginXXS, Height: m.CompactControl, Name: "Pages", Role: "radiogroup"}
	for _, p := range pages {
		b := &ui.Node{
			Kind: ui.KindButton, Action: "page:" + p, Name: p, Role: "radio",
			Focusable: true, Height: m.CompactControl,
			Children: []*ui.Node{{Kind: ui.KindText, Text: i18n.T(locale, "page."+p, h.say(p))}},
		}
		if p == page {
			b.State |= ui.StateSelected
		}
		seg.Children = append(seg.Children, b)
	}
	return seg
}

// settingsCurrentPage is the page the section shows: the host's, when the
// section has it, else the section's first. Empty for a one-page section.
func settingsCurrentPage(h *PanelHost, section string) string {
	pages := settings.SectionPages(section)
	if len(pages) == 0 {
		return ""
	}
	if slices.Contains(pages, h.settingsPage) {
		return h.settingsPage
	}
	return pages[0]
}

func settingsTree(r *Registry, h *PanelHost) *ui.Node {
	h.settingsTreeScale = h.scale120
	section := h.section
	if section == "" {
		section = settingsSections[0]
	}
	page := settingsCurrentPage(h, section)
	searching := strings.TrimSpace(h.query) != ""

	head := []*ui.Node{}
	if h.errLabel != "" {
		head = append(head, &ui.Node{Kind: ui.KindText, Text: h.errLabel, Tone: ui.ToneError})
	}
	if r != nil && r.configReloadError != "" {
		// ponytail: KindText is single-line; retain the located header here and the full diagnostic in IPC until Settings gains multiline text.
		diagnostic, _, _ := strings.Cut(r.configReloadError, "\n")
		head = append(head, &ui.Node{
			Kind: ui.KindText, Text: diagnostic, Name: "Configuration reload error",
			Role: "status", Tone: ui.ToneError,
		})
	}
	// The section name is always visible over the content, which is what lets
	// the group titles inside the column stay unsticky.
	heading := section
	if searching && section != "Applications" {
		heading = "Search"
	}
	head = append(head, settingsSectionHeading(h, heading))
	if pages := settings.SectionPages(section); len(pages) > 0 && !searching {
		head = append(head, settingsPageTabs(h, pages, page))
	}

	body := func(content *ui.Node) *ui.Node {
		settingsDimIdle(r, h, content)
		settingsDimTerminalBlur(h, r, content)
		if content.Kind == ui.KindScroll {
			content.Height = settingsContentHeight(h, head)
		}
		right := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginL, Children: append(append([]*ui.Node{}, head...), content)}
		return &ui.Node{Kind: ui.KindColumn, Padding: h.metrics().PanelPadding, Children: []*ui.Node{{
			Kind: ui.KindRow, Gap: theme.MarginXL, Children: []*ui.Node{settingsRail(h, section, head), right},
		}}}
	}
	if section == "Applications" {
		return body(applicationsSettingsTree(r, h))
	}

	if searching {
		var hits []settings.Entry
		if h.set != nil {
			hits = overlayIdleGets(r, h.draft.Session.Locker, h.set.Search(h.query))
		}
		// The display entries are not in the config registry, so search adds
		// them itself: a search for an output name must find its page.
		hits = append(hits, sayDisplayEntries(h, displaysSearchEntries(r, h.query))...)
		return body(settingsSearchColumn(h, hits, settingsSearchPlaces(r, h)...))
	}

	if section == "Palettes" {
		return body(settingsBody(h, theme.MarginM, palettesTree(r, h)))
	}

	if section == "Lock Screen" {
		return body(lockScreenSettingsTree(r, h))
	}

	if section == shortcutsSection {
		return body(shortcutsSettingsTree(r, h))
	}

	if section == "Terminal Art" {
		return body(terminalArtSettingsTree(r, h))
	}
	if section == "Plugins" {
		// The plugin host's view is a column of cards with no width of its
		// own, so inside the body row its switches stretched the full
		// surface. It gets the same bounded, scrolling column as a section.
		return body(settingsBody(h, theme.MarginM, pluginsTree(r, h)))
	}
	if section == "Bar" {
		return body(settingsBarPage(r, h, page))
	}
	if section == "Screensaver" {
		return body(screensaverSettingsBody(r, h))
	}
	if section == displaysSection {
		// A section with one body of its own: the outputs are live, so the
		// entries are built from the service rather than from the config.
		return body(displaysSettingsBody(r, h))
	}
	var entries []settings.Entry
	if h.set != nil {
		entries = overlayIdleGets(r, h.draft.Session.Locker, h.set.Section(section))
	}
	if section == "Tray" {
		entries = settingsTrayTitles(r, entries)
	}
	content := settingsSectionColumn(r, h, section, entries)
	if section == "Session" {
		content.Children = append(content.Children, polkitStatusCard(r, h))
		content.Children = append(content.Children, onboardingReopenCard(h))
	}
	if section == "Appearance" && r != nil {
		// The source may say custom while a saved palette is not what is
		// painted; say why where the source is chosen (P4).
		if problem := customPaletteProblem(h.draft, r.themeErr, r.palettes); problem != "" {
			content.Children = append([]*ui.Node{h.wrappedText(problem, theme.RoleBody, ui.ToneError, settingsBodyWidth(h), 0)}, content.Children...)
		}
	}
	return body(content)
}

func applicationsSettingsTree(r *Registry, h *PanelHost) *ui.Node {
	if r == nil {
		return settingsBody(h, theme.MarginL, &ui.Node{
			Kind: ui.KindText, Text: h.tr("applications.unavailable", "Installed applications are unavailable."),
			Role: "status", TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
		})
	}
	r.refreshLauncherApplicationsLocked(h)
	snapshot := r.launcherApplications.Load()
	if snapshot == nil {
		return settingsBody(h, theme.MarginL, &ui.Node{
			Kind: ui.KindText, Text: h.tr("applications.loading", "Loading installed applications…"),
			Role: "status", TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
		})
	}
	if !snapshot.available {
		return settingsBody(h, theme.MarginL, &ui.Node{
			Kind: ui.KindText, Text: h.tr("applications.unavailable", "Installed applications are unavailable."),
			Role: "status", TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
		})
	}
	entries := slices.Clone(snapshot.entries)
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if left != right {
			return left < right
		}
		return entries[i].ID < entries[j].ID
	})
	installed := make(map[string]launcher.Entry, len(entries))
	terminalCount := 0
	for _, entry := range entries {
		installed[entry.ID] = entry
		if entry.TerminalApp {
			terminalCount++
		}
	}

	stale := make(map[string]struct{})
	for _, ids := range [][]string{h.draft.Applications.Favourites, h.draft.Applications.Hidden} {
		for _, id := range ids {
			if _, ok := installed[id]; !ok {
				stale[id] = struct{}{}
			}
		}
	}
	selectedTerminal := ""
	if id := h.draft.Applications.DefaultTerminal; id != "" {
		if entry, ok := installed[id]; ok && entry.TerminalApp {
			selectedTerminal = entry.Name
		} else {
			stale[id] = struct{}{}
		}
	}

	children := []*ui.Node{{
		Kind: ui.KindText, Text: h.tr("applications.hint", "Choose launcher favourites, hidden apps, and a supported terminal. These choices do not edit desktop files."),
		TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
	}}
	children = append(children, launcherDisplayCard(h))
	defaultStatus := h.tr("applications.default_detected", "Using the detected terminal.")
	if selectedTerminal != "" {
		defaultStatus = fmt.Sprintf(h.tr("applications.default_selected", "%s is the default terminal."), selectedTerminal)
	} else if h.draft.Applications.DefaultTerminal != "" {
		defaultStatus = h.tr("applications.default_stale", "The saved terminal is unavailable. Using the detected terminal.")
	} else if terminalCount == 0 {
		defaultStatus = h.tr("applications.no_terminals", "No supported terminal applications are installed.")
	}
	defaultRows := []*ui.Node{{
		Kind: ui.KindText, Text: defaultStatus, Name: "Default terminal status", Role: "status",
		TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
	}}
	if h.draft.Applications.DefaultTerminal != "" {
		defaultRows = append(defaultRows, applicationPreferenceButton(h, h.tr("applications.clear", "Clear"),
			h.tr("applications.clear_default_name", "Clear the saved default terminal"), "applications:clear-terminal"))
	}
	children = append(children, settingsGroupCard(h, h.tr("applications.default_terminal", "Default terminal"), defaultRows))

	if len(stale) > 0 {
		feedback := fmt.Sprintf(h.trn("applications.stale", len(stale),
			"%d saved application preference is unavailable.", "%d saved application preferences are unavailable."), len(stale))
		children = append(children, settingsGroupCard(h, h.tr("applications.saved_choices", "Saved choices"), []*ui.Node{
			{
				Kind: ui.KindRow, PinEnd: true, Gap: theme.MarginM, Width: settingsCardInner(h),
				Children: []*ui.Node{
					{Kind: ui.KindText, Text: feedback, Name: "Stale application preferences", Role: "status", TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
					applicationPreferenceButton(h, h.tr("applications.remove_stale", "Remove stale"),
						h.tr("applications.remove_stale_name", "Remove unavailable application choices"), "applications:remove-stale"),
				},
			},
		}))
	}

	query := strings.ToLower(strings.TrimSpace(h.query))
	favourites, hidden := stringSet(h.draft.Applications.Favourites), stringSet(h.draft.Applications.Hidden)
	var rows []*ui.Node
	for _, entry := range entries {
		if query != "" && !applicationMatchesQuery(entry, query) {
			continue
		}
		rows = append(rows, applicationPreferenceRow(h, entry, favourites[entry.ID], hidden[entry.ID],
			h.draft.Applications.DefaultTerminal == entry.ID))
	}
	if len(rows) == 0 {
		message := h.tr("applications.no_apps", "No installed applications match.")
		if query == "" {
			message = h.tr("applications.no_installed", "No installed applications were found.")
		}
		rows = append(rows, &ui.Node{Kind: ui.KindText, Text: message, Role: "status", TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	children = append(children, settingsGroupCard(h, h.tr("applications.installed", "Installed applications"), rows))
	return settingsBody(h, theme.MarginL, children...)
}

func applicationMatchesQuery(entry launcher.Entry, query string) bool {
	fields := []string{entry.Name, entry.GenericName, entry.Comment, entry.ID}
	fields = append(fields, entry.Keywords...)
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func applicationPreferenceRow(h *PanelHost, entry launcher.Entry, favourite, hidden, defaultTerminal bool) *ui.Node {
	label := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: entry.Name, Name: entry.Name, Role: "heading", TextRole: theme.RoleLabel},
	}}
	if entry.Comment != "" {
		label.Children = append(label.Children, &ui.Node{Kind: ui.KindText, Text: entry.Comment, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	controls := []*ui.Node{
		applicationPreferenceToggle(h, h.tr("applications.favourite", "Favourite"),
			fmt.Sprintf(h.tr("applications.favourite_name", "Mark %s as a favourite"), entry.Name), favourite, "applications:favourite:"+entry.ID),
		applicationPreferenceToggle(h, h.tr("applications.hidden", "Hidden"),
			fmt.Sprintf(h.tr("applications.hidden_name", "Hide %s from the launcher"), entry.Name), hidden, "applications:hidden:"+entry.ID),
	}
	if entry.TerminalApp {
		text, name := h.tr("applications.set_terminal", "Set terminal"), fmt.Sprintf(h.tr("applications.set_terminal_name", "Set %s as the default terminal"), entry.Name)
		if defaultTerminal {
			text, name = h.tr("applications.current_terminal", "Default"), fmt.Sprintf(h.tr("applications.current_terminal_name", "%s is the default terminal"), entry.Name)
		}
		button := applicationPreferenceButton(h, text, name, "applications:terminal:"+entry.ID)
		if defaultTerminal {
			button.State |= ui.StateSelected
			button.Fill = ui.FillAccent
		}
		controls = append(controls, button)
	}
	return &ui.Node{Kind: ui.KindColumn, Width: settingsCardInner(h), Gap: theme.MarginXS, Children: []*ui.Node{
		label,
		{Kind: ui.KindRow, Gap: theme.MarginM, Children: controls},
	}}
}

func applicationPreferenceToggle(h *PanelHost, label, name string, active bool, action string) *ui.Node {
	value := 0.0
	if active {
		value = 1
	}
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: label, TextRole: theme.RoleCaption},
		{Kind: ui.KindToggle, Value: value, Action: action, Name: name, Role: "switch", Focusable: true},
	}}
}

// launcherDisplayCard picks how the launcher lays out application results.
// It is a setting rather than a control inside the launcher, so the launcher
// keeps the same chrome whatever is installed.
func launcherDisplayCard(h *PanelHost) *ui.Node {
	current := h.draft.Launcher.Display
	if !slices.Contains(config.LauncherDisplays, current) {
		current = config.LauncherDisplayList
	}
	labels := map[string]string{
		config.LauncherDisplayList:    h.tr("applications.display.list", "List"),
		config.LauncherDisplayCompact: h.tr("applications.display.compact", "Compact"),
		config.LauncherDisplayGrid:    h.tr("applications.display.grid", "Grid"),
	}
	title := h.tr("applications.launcher_display", "Launcher display")
	control := &ui.Node{Kind: ui.KindSegmented, Key: "applications-launcher-display", Gap: theme.MarginXXS,
		Height: h.metrics().CompactControl, Name: title, Role: "radiogroup"}
	for _, mode := range config.LauncherDisplays {
		segment := &ui.Node{
			Kind: ui.KindButton, Action: "applications:display:" + mode, Name: labels[mode], Role: "radio",
			Focusable: true, Height: h.metrics().CompactControl,
			Children: []*ui.Node{{Kind: ui.KindText, Text: labels[mode]}},
		}
		if mode == current {
			segment.State |= ui.StateSelected
		}
		control.Children = append(control.Children, segment)
	}
	return settingsGroupCard(h, title, []*ui.Node{control})
}

func applicationPreferenceButton(h *PanelHost, text, name, action string) *ui.Node {
	return &ui.Node{Kind: ui.KindButton, Text: text, Action: action, Name: name, Role: "button", Focusable: true,
		Height: h.metrics().CompactControl, Padding: h.metrics().ButtonPadding, Shape: ui.ShapeMedium, Fill: ui.FillOutline}
}

func (h *PanelHost) applicationSettingsAction(r *Registry, n *ui.Node) bool {
	if h == nil || h.id != PanelSettings || r == nil || n == nil {
		return false
	}
	action, value, ok := strings.Cut(strings.TrimPrefix(n.Action, "applications:"), ":")
	if !ok && strings.TrimPrefix(n.Action, "applications:") != "clear-terminal" && strings.TrimPrefix(n.Action, "applications:") != "remove-stale" {
		return false
	}
	prefs := h.draft.Applications
	prefs.Favourites = slices.Clone(prefs.Favourites)
	prefs.Hidden = slices.Clone(prefs.Hidden)
	display := h.draft.Launcher.Display
	switch action {
	case "display":
		if !slices.Contains(config.LauncherDisplays, value) {
			return false
		}
		display = value
	case "favourite", "hidden":
		if n.Kind != ui.KindToggle {
			return false
		}
		if _, found := applicationFromSnapshot(r, value); !found {
			h.errLabel = h.tr("applications.unavailable", "Installed applications are unavailable.")
			r.rebuildPanel(h)
			return true
		}
		ui.Activate(n)
		active := n.Value != 0
		if action == "favourite" {
			if active {
				prefs.Favourites = addUnique(prefs.Favourites, value)
				prefs.Hidden = removeString(prefs.Hidden, value)
			} else {
				prefs.Favourites = removeString(prefs.Favourites, value)
			}
		} else if active {
			prefs.Hidden = addUnique(prefs.Hidden, value)
			prefs.Favourites = removeString(prefs.Favourites, value)
		} else {
			prefs.Hidden = removeString(prefs.Hidden, value)
		}
	case "terminal":
		entry, found := applicationFromSnapshot(r, value)
		if !found || !entry.TerminalApp {
			h.errLabel = h.tr("applications.terminal_unavailable", "That terminal application is no longer available.")
			r.rebuildPanel(h)
			return true
		}
		prefs.DefaultTerminal = value
	case "clear-terminal":
		prefs.DefaultTerminal = ""
	case "remove-stale":
		snapshot := r.launcherApplications.Load()
		if snapshot == nil || !snapshot.available {
			h.errLabel = h.tr("applications.unavailable", "Installed applications are unavailable.")
			r.rebuildPanel(h)
			return true
		}
		installed := make(map[string]launcher.Entry, len(snapshot.entries))
		for _, entry := range snapshot.entries {
			installed[entry.ID] = entry
		}
		prefs.Favourites = keepInstalledIDs(prefs.Favourites, installed)
		prefs.Hidden = keepInstalledIDs(prefs.Hidden, installed)
		if entry, found := installed[prefs.DefaultTerminal]; !found || !entry.TerminalApp {
			prefs.DefaultTerminal = ""
		}
	default:
		return false
	}
	return h.saveApplicationPreferences(r, prefs, display)
}

func applicationFromSnapshot(r *Registry, id string) (launcher.Entry, bool) {
	snapshot := r.launcherApplications.Load()
	if snapshot == nil || !snapshot.available {
		return launcher.Entry{}, false
	}
	for _, entry := range snapshot.entries {
		if entry.ID == id {
			return entry, true
		}
	}
	return launcher.Entry{}, false
}

func keepInstalledIDs(ids []string, installed map[string]launcher.Entry) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := installed[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (h *PanelHost) saveApplicationPreferences(r *Registry, prefs config.ApplicationPreferences, display string) bool {
	h.draft.Applications = prefs
	h.draft.Launcher.Display = display
	saved := false
	if err := r.writeConfig(h.draft); err != nil {
		h.errLabel = err.Error()
	} else {
		saved = true
		h.errLabel = ""
		r.cfg.Launcher.Display = display
		r.cfg.Applications = config.ApplicationPreferences{
			Favourites:      slices.Clone(prefs.Favourites),
			Hidden:          slices.Clone(prefs.Hidden),
			DefaultTerminal: prefs.DefaultTerminal,
		}
		r.storeLauncherAppPreferences(prefs)
	}
	h.set = r.settingsForLocked(h.draft)
	r.rebuildPanel(h)
	if saved {
		if launcherOutput, launcherRefresh := r.refreshOpenLauncherLocked(); launcherRefresh {
			r.publishSurface(launcherOutput, panelSurfaceID(PanelLauncher))
		}
	}
	return true
}

// settingsTrayTitles names each Tray card after the item it holds (sysc-861).
// A running item gives its own title; one that is not running falls back to
// the token's value, marked with what kind of token it is, so id:blueman and
// title:blueman stay two cards that can be told apart. Only the card title
// changes: the paths and the stored tokens do not.
func settingsTrayTitles(r *Registry, entries []settings.Entry) []settings.Entry {
	live := map[string]string{}
	if r != nil && r.tray != nil {
		r.tray.mu.Lock()
		for _, item := range r.tray.items {
			if token, ok := stableTrayToken(item); ok && strings.TrimSpace(item.Title) != "" {
				live[token] = strings.TrimSpace(item.Title)
			}
		}
		r.tray.mu.Unlock()
	}
	out := make([]settings.Entry, len(entries))
	for i, e := range entries {
		switch kind, value, _ := strings.Cut(e.Group, ":"); {
		case live[e.Group] != "":
			e.Group = live[e.Group]
		case kind == "id":
			e.Group = value + " (app ID)"
		case kind == "title":
			e.Group = value + " (title)"
		}
		out[i] = e
	}
	return out
}

// settingsSectionHeading frames the section title with the launcher's SYSC
// rail, "////// appearance //////", set left over the content (owner decision,
// appearance polish design, 2026-09-30). The slashes take the title's role so
// they sit on its line, and carry no name: the title alone is the heading.
// The card padding insets it, so the first slash lines up with the card text
// under it rather than with the card's edge.
func settingsSectionHeading(h *PanelHost, section string) *ui.Node {
	slashes := func() *ui.Node {
		return &ui.Node{Kind: ui.KindText, Text: launcherSlashRun, TextRole: theme.RolePage, Tone: ui.ToneAccent}
	}
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Padding: h.metrics().CardPadding, Children: []*ui.Node{
		slashes(),
		{
			Kind: ui.KindText, Text: strings.ToLower(i18n.T(settingsLocale(h), "section."+section, h.say(section))), Name: section, Role: "heading",
			TextRole: theme.RolePage, Tone: ui.ToneAccent,
		},
		slashes(),
	}}
}

// settingsContentHeight is what the scrolling body gets once the title, the
// page tabs and their gaps are taken. The body sits in a column under them,
// and a scroll in a column with no height of its own takes the layout's 240
// fallback: the live gate found the Appearance page cut off after Shape.
func settingsContentHeight(h *PanelHost, head []*ui.Node) int {
	ph := h.place.Panel.H
	if ph <= 0 {
		ph = panelTargetSize(PanelSettings).H
	}
	used := 2 * h.metrics().PanelPadding
	measure := settingsMeasure(h)
	for _, n := range head {
		if n.Height > 0 {
			used += n.Height
		} else if height, err := ui.ContentHeight(n, settingsBodyWidth(h), measure); err == nil {
			used += height
		} else {
			_, height := measure(n.Text, ui.TextAttrsOf(n))
			used += height
		}
		used += theme.MarginL
	}
	return max(ph-used, 0)
}

// settingsMeasure is the pane's text measure with the text engine loaded. The
// tree is built before anything else loads it, and measureText's fallback
// guesses (sysc-589 was that guess).
func settingsMeasure(h *PanelHost) ui.MeasureText {
	if h.theme.Valid() == nil {
		_ = h.ensureText()
	}
	return h.measureText()
}

// settingsBarPage is one of Bar's pages (settings redesign D8). Appearance
// starts with the Enabled control, then the live preview and Style and Shape
// picture cards; Layout is the lane editor; Displays holds the per-output
// overrides.
func settingsBarPage(r *Registry, h *PanelHost, page string) *ui.Node {
	var entries []settings.Entry
	if h.set != nil {
		entries = h.set.PageEntries("Bar", page)
	}
	switch page {
	case "Layout":
		if r == nil {
			return settingsBody(h, theme.MarginL)
		}
		return settingsBody(h, theme.MarginL, h.barLaneStripFor(r))
	case "Displays":
		return settingsBarDisplays(r, h)
	}
	var lead, pictureCards []*ui.Node
	var rest []settings.Entry
	for _, e := range entries {
		if e.Path == "bar.enabled" {
			rows := settingsGroupRows(h, []settings.Entry{e}, settingsCardInner(h))
			lead = append(lead, settingsGroupCard(h, "", rows))
			continue
		}
		if e.Present == settings.PresentCards {
			cardRows := []*ui.Node{settingsCardsFor(r, h, e)}
			if reason := settingsBarDimReason(h, e.Path); reason != "" {
				reason = h.say(reason)
				settingsDimRow(&ui.Node{Kind: ui.KindRow, PinEnd: true, Children: []*ui.Node{{Kind: ui.KindColumn}, cardRows[0]}}, reason)
				cardRows = append(cardRows, &ui.Node{Kind: ui.KindText, Text: reason, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
			}
			pictureCards = append(pictureCards, settingsGroupCard(h, e.Label, cardRows))
			continue
		}
		rest = append(rest, e)
	}
	if r != nil {
		lead = append(lead, settingsBarPreview(r, h))
	}
	lead = append(lead, pictureCards...)
	col := settingsPageColumn(h, rest, lead...)
	settingsDimBarRows(h, col)
	return col
}

// settingsCardsFor is the picture cards, or the same choices without pictures
// when there is no registry to paint from.
func settingsCardsFor(r *Registry, h *PanelHost, e settings.Entry) *ui.Node {
	if r != nil {
		return settingsPictureCards(r, h, e)
	}
	raw := ""
	if e.Get != nil {
		raw = e.Get(h.draft)
	}
	return settingsSegmented(h, e, raw)
}

// settingsBarDimReason says why a Bar setting does not apply to the draft,
// or "" when it does. Enabled always applies: it is how the rest comes back.
func settingsBarDimReason(h *PanelHost, path string) string {
	return settingsBarDimReasonFor(h.draft.Bar, h.draft.Accessibility.HighContrast, path)
}

// settingsBarDimReasonFor judges path against one resolved bar, which is the
// shared bar or a display's own.
func settingsBarDimReasonFor(b config.Bar, hc bool, path string) string {
	switch {
	case path == "bar.enabled" || !strings.HasPrefix(path, "bar."):
		return ""
	case !b.Enabled:
		return "The bar is off. Turn it on to change this."
	}
	switch path {
	case "bar.frost-opacity":
		if hc {
			return "High contrast draws the bar solid."
		}
		if b.Style != "frosted" {
			return "Applies to the Frosted style."
		}
	case "bar.pill-opacity":
		if hc {
			return "High contrast draws the bar solid."
		}
		if b.Style == "solid" {
			return "Applies to the Frosted and Islands styles."
		}
	case "bar.shape":
		if b.Style == "islands" {
			return "Islands always floats."
		}
	}
	return ""
}

// settingsDimBarRows dims each row that does not apply, label and all, and
// puts the reason where its description was (design D8). The row stays, so
// the user learns why rather than hunting for a setting that vanished.
func settingsDimBarRows(h *PanelHost, root *ui.Node) {
	var walk func(n *ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if path := settingsRowPath(n); path != "" {
			if reason := settingsBarDimReason(h, path); reason != "" {
				settingsDimRow(n, h.say(reason))
			}
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
}

// settingsRowPath is the setting a settingsEntryRow edits, or "" when n is
// not one: a pinned row of a label column and its trailing control.
func settingsRowPath(n *ui.Node) string {
	if n.Kind != ui.KindRow || !n.PinEnd || len(n.Children) != 2 || n.Children[0].Kind != ui.KindColumn {
		return ""
	}
	path := ""
	var find func(c *ui.Node)
	find = func(c *ui.Node) {
		if c == nil || path != "" {
			return
		}
		for _, prefix := range []string{"set:", "pick:", "step:up:", "step:down:"} {
			if rest, ok := strings.CutPrefix(c.Action, prefix); ok {
				path, _, _ = strings.Cut(rest, "=")
				return
			}
		}
		for _, k := range c.Children {
			find(k)
		}
	}
	find(n.Children[1])
	return path
}

// settingsDimRow disables every control in n, mutes its text, and replaces
// its description with reason.
func settingsDimRow(n *ui.Node, reason string) {
	var walk func(c *ui.Node)
	walk = func(c *ui.Node) {
		if c == nil {
			return
		}
		if c.Focusable || c.Action != "" {
			c.State |= ui.StateDisabled
			c.Focusable = false
		}
		if c.Kind == ui.KindText {
			c.Tone = ui.ToneSubtle
		}
		for _, k := range c.Children {
			walk(k)
		}
	}
	walk(n)
	label := n.Children[0]
	why := &ui.Node{Kind: ui.KindText, Text: reason, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle}
	if len(label.Children) > 1 {
		label.Children[1] = why
	} else {
		label.Children = append(label.Children, why)
	}
}

// settingsAddress resolves an IPC or shortcut section name. "Section/Page"
// picks a page; "Displays" is the old rail section, now Bar › Displays.
func settingsAddress(requested string) (section, page string, ok bool) {
	section, page, _ = strings.Cut(requested, "/")
	if section == "Displays" && page == "" {
		section, page = "Bar", "Displays"
	}
	if section == "Display" && page == "" {
		section = displaysSection
	}
	if !slices.Contains(settingsSections, section) {
		return "", "", false
	}
	pages := settings.SectionPages(section)
	switch {
	case len(pages) == 0:
		return section, "", page == ""
	case page == "":
		return section, pages[0], true
	default:
		return section, page, slices.Contains(pages, page)
	}
}

// settingsEmptySection explains a section that legitimately has nothing in it
// yet. Tray and Displays build their entries from what the configuration
// already names, so a user who has never set a tray preference or overridden
// an output is shown an empty column and no way to fill it. An empty surface
// that says nothing reads as a defect; saying why is the honest minimum until
// Tray can enumerate from the live host and Displays gets the per-output
// editing model, which belongs to sub-project C.
var settingsEmptySection = map[string]string{
	"Tray":     "No tray item has been given a preference yet. Pin or hide one from the tray itself and it will appear here.",
	"Displays": "No output overrides the bar yet. Every display follows the settings on Appearance.",
	"Widgets":  "The bar carries no widgets, so there is nothing to configure here.",
}

func settingsEmptyNote(h *PanelHost, section string) *ui.Node {
	text := settingsEmptySection[section]
	if text == "" {
		text = "Nothing to configure in this section yet."
	}
	text = h.say(text)
	return &ui.Node{
		Kind: ui.KindText, Text: text,
		TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
	}
}

// settingsSearchColumn groups matches under the section that owns them, in
// rail order. The shipped pane replaced the rail with a flat list of labels,
// which told the user what matched but never where it lived; at two hundred
// entries that is the difference between a result and an answer. The rows are
// the real ones, so a setting found by searching can be changed where it was
// found.
func settingsSearchColumn(h *PanelHost, hits []settings.Entry, places ...*ui.Node) *ui.Node {
	groups := []*ui.Node{}
	if len(places) > 0 {
		groups = append(groups, &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: places})
	}
	for _, name := range settingsSections {
		pages := settings.SectionPages(name)
		if len(pages) == 0 {
			pages = []string{""}
		}
		// A hit says where it lives: "Bar › Appearance", or just the section
		// when it has one page.
		for _, page := range pages {
			body := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM}
			for _, e := range hits {
				if e.Section == name && e.Page == page {
					body.Children = append(body.Children, settingsEntryRow(h, e, settingsBodyWidth(h)))
				}
			}
			if len(body.Children) == 0 {
				continue
			}
			caption := name
			if page != "" {
				caption += " › " + page
			}
			groups = append(groups, &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: caption, TextRole: theme.RoleLabel},
				body,
			}})
		}
	}
	if len(groups) == 0 {
		groups = append(groups, &ui.Node{
			Kind: ui.KindText, Text: h.tr("settings.search_empty", "Nothing matches. Try another word, or pick a section on the left."),
			TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
		})
	}
	column := settingsBody(h, theme.MarginXL, groups...)
	settingsDimBarRows(h, column)
	return column
}

// settingsSearchPlaces are the matches that are somewhere to go rather than a
// value to change: whole sections, many of which own no registry entry, and
// installed plugins.
func settingsSearchPlaces(r *Registry, h *PanelHost) []*ui.Node {
	words := strings.Fields(strings.ToLower(h.query))
	if len(words) == 0 {
		return nil
	}
	var out []*ui.Node
	add := func(action, icon, label, where string) {
		m := h.metrics()
		out = append(out, &ui.Node{
			Kind: ui.KindButton, Action: action, Name: label, Role: "button", Focusable: true,
			Width: settingsBodyWidth(h), Height: m.StandardControl, Padding: m.ButtonPadding,
			Fill: ui.FillContainerHigh, Shape: ui.ShapeMedium,
			Children: []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
				{Kind: ui.KindIcon, Icon: icon},
				{Kind: ui.KindText, Text: label},
				{Kind: ui.KindText, Text: where, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
			}}},
		})
	}
	for _, name := range settingsSections {
		label := h.tr("section."+name, name)
		if settings.MatchWords(words, name, label) {
			add("search-section:"+name, settingsSectionIcons[name], label, h.tr("settings.search_section", "Section"))
		}
	}
	if r != nil {
		for _, row := range pluginManagerRows(r) {
			label := pluginManagerName(row, r.pluginsManagerLocale(h))
			if settings.MatchWords(words, label, row.id) {
				add("search-plugin:"+row.id, "extension", label, h.tr("section.Plugins", "Plugins"))
			}
		}
	}
	return out
}

// settingsSectionColumn lays the whole section out rather than virtualising
// it. KindVirtualList is strictly uniform stride — column.go boxes every item
// at ItemHeight and advances by exactly that — so a caption beneath a label
// and a heading above a run of rows cannot exist under it. Sections bound the
// row count, which is what keeps laying the whole thing out cheap.
func settingsSectionColumn(r *Registry, h *PanelHost, section string, entries []settings.Entry) *ui.Node {
	if len(entries) == 0 {
		return settingsBody(h, theme.MarginXL, settingsEmptyNote(h, section))
	}
	if section == "Appearance" {
		return settingsPageColumn(h, entries, settingsAppearanceIntro(h))
	}
	if section == "Night Light" && r != nil && r.nightLight != nil {
		status := &ui.Node{
			Kind: ui.KindText, Name: "Night Light status", Role: "status",
			Text: nightLightStatusText(r.nightLight.State(), h.say), TextRole: theme.RoleCaption,
		}
		return settingsPageColumn(h, entries, settingsGroupCard(h, "Status", []*ui.Node{status}))
	}
	return settingsPageColumn(h, entries)
}

func polkitStatusLabel(status polkit.Status) string {
	switch {
	case status.Policy == polkit.PolicyOff || status.Reason == "disabled":
		return "Off"
	case status.Reason == polkit.ErrNoHelper.Error():
		return "Helper missing"
	case status.Registered:
		return "Registered"
	case status.Passive != "":
		return "Passive · " + status.Passive
	default:
		return "Unavailable"
	}
}

func polkitStatusCard(r *Registry, h *PanelHost) *ui.Node {
	label := "Unavailable"
	if r != nil {
		label = polkitStatusLabel(r.polkitStatusLocked())
	}
	return settingsGroupCard(h, "Authentication status", []*ui.Node{{
		Kind: ui.KindRow, PinEnd: true, Children: []*ui.Node{
			{Kind: ui.KindText, Text: h.say("Status"), TextRole: theme.RoleLabel},
			{Kind: ui.KindText, Text: label, TextRole: theme.RoleBody, Tone: ui.ToneSubtle},
		},
	}})
}

func settingsAppearanceIntro(h *PanelHost) *ui.Node {
	return &ui.Node{
		Kind: ui.KindColumn, Width: settingsBodyWidth(h), Gap: theme.MarginXS,
		Children: []*ui.Node{
			{Kind: ui.KindText, Text: h.say("theme and interface"), Name: "Theme and interface", Role: "heading", TextRole: theme.RoleHeadline},
			{Kind: ui.KindText, Text: h.say("Choose a palette, then adjust type, surfaces, transparency, and motion."),
				TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		},
	}
}

var settingsWidgetGroup = regexp.MustCompile(`^(.+) \((left|center|right) (\d+)(?:, item (\d+))?\)$`)

// settingsGroupTitle is a group's title in the panel's language. A widget's
// group also says where on the bar it sits, so its parts are said apart.
func settingsGroupTitle(h *PanelHost, group string) string {
	parts := settingsWidgetGroup.FindStringSubmatch(group)
	if parts == nil {
		return h.say(group)
	}
	place := h.say(parts[2]) + " " + parts[3]
	if parts[4] != "" {
		place += ", " + h.sayf("item %s", parts[4])
	}
	return h.say(parts[1]) + " (" + place + ")"
}

// settingsGroupCard is one group as a titled card (settings redesign D3,
// reversing the foundation design's plain columns).
func settingsGroupCard(h *PanelHost, title string, rows []*ui.Node) *ui.Node {
	return settingsGroupCardTitled(h, h.say(title), false, rows)
}

// settingsGroupCardLiteral is settingsGroupCard for a group whose title is an
// identifier -- a connector or a tray token -- rather than prose. Those keep
// the case they are written in (sysc-872).
func settingsGroupCardLiteral(h *PanelHost, title string, rows []*ui.Node) *ui.Node {
	return settingsGroupCardTitled(h, title, true, rows)
}

func settingsGroupCardTitled(h *PanelHost, title string, literal bool, rows []*ui.Node) *ui.Node {
	m := h.metrics()
	settingsWrapNotes(h, rows, settingsCardInner(h))
	col := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM}
	if title != "" {
		col.Children = append(col.Children, settingsCardHeading(title, literal))
	}
	col.Children = append(col.Children, rows...)
	return &ui.Node{
		Kind: ui.KindCapsule, Padding: m.CardPadding, Fill: ui.FillContainerHigh,
		Shape: ui.ShapeCard, Width: settingsBodyWidth(h), Children: []*ui.Node{col},
	}
}

// settingsCardHeading is a group's title: lowercase on screen for a prose
// name, as written for an identifier, and the title as written for assistive
// technology either way.
func settingsCardHeading(title string, literal bool) *ui.Node {
	text := title
	if !literal {
		text = strings.ToLower(title)
	}
	return &ui.Node{
		Kind: ui.KindText, Text: text, Name: title, Role: "heading",
		TextRole: theme.RoleSection, Tone: ui.ToneAccent,
	}
}

// settingsCardInner is the width a row gets inside a group card.
func settingsCardInner(h *PanelHost) int {
	return max(settingsBodyWidth(h)-2*h.metrics().CardPadding, 0)
}

// settingsPageColumn is a page's groups as cards, after any lead blocks (the
// bar preview, the picture cards), in the scrolling body.
func settingsPageColumn(h *PanelHost, entries []settings.Entry, lead ...*ui.Node) *ui.Node {
	rowW := settingsCardInner(h)
	var order []string
	groups := map[string][]settings.Entry{}
	for _, e := range entries {
		if _, seen := groups[e.Group]; !seen {
			order = append(order, e.Group)
		}
		groups[e.Group] = append(groups[e.Group], e)
	}
	children := append([]*ui.Node{}, lead...)
	section := ""
	if len(entries) > 0 {
		section = entries[0].Section
	}
	locale := settingsLocale(h)
	for _, g := range order {
		rows := settingsGroupRows(h, groups[g], rowW)
		// An identifier group has no catalogue key and must not be lowercased,
		// so it skips the lookup the prose names use.
		if groups[g][0].GroupLiteral {
			children = append(children, settingsGroupCardLiteral(h, g, rows))
			continue
		}
		children = append(children, settingsGroupCard(h, i18n.T(locale, "group."+g, settingsGroupTitle(h, g)), rows))
	}
	gap := theme.MarginL
	if section == "Appearance" {
		gap = theme.MarginXL
	}
	return settingsBody(h, gap, children...)
}

// settingsGroupRows builds a card's rows. When every row in the card shares
// one description (Templates' twelve applications), it is said once, under
// the card's title, rather than repeated on every row. The entries keep it,
// so search still finds each one by it.
func settingsGroupRows(h *PanelHost, entries []settings.Entry, rowW int) []*ui.Node {
	shared := ""
	if len(entries) > 1 {
		shared = entries[0].Describe
		for _, e := range entries[1:] {
			if e.Describe != shared {
				shared = ""
				break
			}
		}
	}
	var rows []*ui.Node
	if shared != "" {
		rows = append(rows, &ui.Node{Kind: ui.KindText, Text: shared, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	for _, e := range entries {
		if shared != "" {
			e.Describe = ""
		}
		rows = append(rows, settingsEntryRow(h, e, rowW))
	}
	return rows
}

// settingsEntryRow is one setting: its label over its description, and the
// control at the end. width is the column the row sits in: the body for a
// search hit, the inside of a card for a group row.
func settingsEntryRow(h *PanelHost, e settings.Entry, width int) *ui.Node {
	controlW := settingsControlWidthFor(h, e)
	label := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: e.Label, Name: e.Label},
	}}
	if e.Describe != "" {
		label.Children = append(label.Children, &ui.Node{
			Kind: ui.KindText, Text: e.Describe,
			TextRole: theme.RoleCaption, Tone: ui.ToneSubtle,
		})
	}
	// Both columns carry their width. Without it the description sets the
	// row's width and pushes the right-pinned control past the edge of the
	// column, which is invisible on a wide output and clips on a small one.
	label.Width = max(width-controlW-theme.MarginL, 0)
	settingsWrapNotes(h, label.Children[1:], label.Width)

	// Only a control that benefits from length takes the column: a slider is
	// swept and a field is typed into. A toggle and a dropdown have a size of
	// their own, and stretching them across a 300-pixel column is what made
	// them read as taking the whole panel. Either way the group is not a
	// pinned row of its own: the row pins it, so every control ends at the
	// card's edge with Reset beside it. Pinning inside the group moved a
	// control from the column's left edge to the card's edge the moment Reset
	// appeared, because a row only pins its second of two children.
	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS}
	if settingsControlFills(e) {
		trailing.Width = controlW
	}
	room := max(controlW-settingsResetWidth(h)-theme.MarginS, 0)
	if !e.IsDefault(h.draft) {
		trailing.Children = append(trailing.Children, settingsResetButton(h, e))
	} else if settingsControlFills(e) {
		trailing.Children = append(trailing.Children, &ui.Node{Kind: ui.KindRow, Width: settingsResetWidth(h)})
	}
	switch {
	case settingsDropdown(h, e):
		room = settingsDropdownWidth(h, e)
	case !settingsControlFills(e):
		room = 0
	}
	control := settingsControl(h, e, room)
	if e.Inert != nil && e.Inert(h.draft) {
		settingsDisable(control)
		label.Children[0].Tone = ui.ToneSubtle
	}
	browseFeedback := ""
	if e.Kind == settings.KindPath && h.settingsBrowsePath == e.Path {
		switch {
		case h.settingsBrowsePending:
			browseFeedback = "Loading directories…"
		case h.settingsBrowseError != "":
			browseFeedback = "Could not read directories: " + h.settingsBrowseError
		}
	}
	if browseFeedback != "" {
		tone := ui.ToneSubtle
		if h.settingsBrowseError != "" {
			tone = ui.ToneError
		}
		control = &ui.Node{
			Kind: ui.KindColumn, Gap: theme.MarginXXS, Width: room,
			Children: []*ui.Node{
				control,
				{Kind: ui.KindText, Text: browseFeedback, Tone: tone, Role: "status"},
			},
		}
	}
	trailing.Children = append(trailing.Children, control)

	row := &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: width, Children: []*ui.Node{label, trailing}}
	if e.Describe == "" && browseFeedback == "" {
		// A one-line row takes the control height so a run of them reads as a
		// ladder. A described row is two stacked lines and a fixed height
		// would crop the caption, so it measures itself; every size inside it
		// still comes from the density ladder.
		row.Height = h.metrics().StandardControl
		if settingsDropdown(h, e) {
			// A dropdown is its text and padding, which can pass the control
			// height, and a row its control does not fit ends the layout.
			if _, tall, err := ui.Measure(control, h.measureText()); err == nil {
				row.Height = max(row.Height, tall)
			}
		}
		label.Height, label.Children[0].CenterY = row.Height, true
	}
	return row
}

// settingsControlFills reports whether this entry's control earns the whole
// control column. Length is worth having where it is used: a slider is swept
// along it and a field is typed into it. A toggle, a stepper and a dropdown
// each have a size of their own and are simply placed at the end of the row.
func settingsControlFills(e settings.Entry) bool {
	switch e.Kind {
	case settings.KindString, settings.KindHex, settings.KindPath:
		return true
	case settings.KindInt:
		// A short range renders as a stepper, which is three small controls.
		return !settingsSteps(e)
	}
	return false
}

// settingsSteps reports whether an int row is a stepper. A short range is
// worth a pixel at a time, unless the entry asks for a slider so it matches
// the related values around it.
func settingsSteps(e settings.Entry) bool {
	return e.Present != settings.PresentSlider && e.Max-e.Min > 0 && e.Max-e.Min <= settingsStepperSpan
}

// settingsDisable turns off a control whose setting has no effect at present.
// It stays readable, so the row still says what it will be.
func settingsDisable(n *ui.Node) {
	if n == nil {
		return
	}
	if n.Action != "" || n.Focusable {
		disable(n)
		n.Focusable = false
	}
	for _, c := range n.Children {
		settingsDisable(c)
	}
}

// settingsResetWidth is the room every row keeps for its reset control.
func settingsResetWidth(h *PanelHost) int { return h.metrics().CompactControl }

// settingsResetButton is outlined button chrome (sysc-864), set apart from the
// control beside it. It is an icon because the word took a third of the column.
func settingsResetButton(h *PanelHost, e settings.Entry) *ui.Node {
	m := h.metrics()
	name := "Reset " + e.Label
	if e.Inherited != nil {
		name += " on " + e.Group + " to shared"
	}
	return &ui.Node{
		Kind: ui.KindButton, Action: "reset:" + e.Path,
		Name: name, Role: "button", Focusable: true, Tooltip: h.say("Reset"),
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: "restart_alt", IconSize: m.IconSmall}},
		Width:    settingsResetWidth(h), Height: m.CompactControl,
		Fill: ui.FillOutline, Shape: ui.ShapeMedium,
	}
}

func settingsControl(h *PanelHost, e settings.Entry, width int) *ui.Node {
	raw := ""
	if e.Get != nil {
		raw = e.Get(h.draft)
	}
	action := "set:" + e.Path
	switch e.Kind {
	case settings.KindBool:
		v := 0.0
		if raw == "true" {
			v = 1
		}
		return &ui.Node{
			Kind: ui.KindToggle, Value: v, Action: action,
			Focusable: true, Name: e.Label, Role: "switch",
		}
	case settings.KindInt:
		n, _ := strconv.Atoi(raw)
		// A short range is worth a pixel at a time, and a slider cannot give
		// that: a 0..32 track is a handful of pixels per step. A wide one —
		// an opacity, a scale — is easier to sweep than to click.
		if settingsSteps(e) {
			return settingsStepper(e, n, h.metrics().CompactControl)
		}
		// The value sits beside the track in a cell measured for the widest
		// value the range holds, unit included (design D4; a fixed cell
		// overflowed at 1.25 in the audio panel, sysc-589).
		valueW, _ := settingsMeasure(h)(strconv.Itoa(max(e.Max, -e.Min))+e.Unit, ui.TextAttrs{Tabular: true})
		return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS, Width: width, Children: []*ui.Node{
			{
				Kind: ui.KindSlider, Value: float64(n), Min: float64(e.Min), Max: float64(e.Max), Step: float64(max(e.Step, 1)),
				Action: action, Width: max(width-valueW-theme.MarginS, 0), Focusable: true, Name: e.Label, Role: "slider",
			},
			{Kind: ui.KindText, Text: strconv.Itoa(n) + e.Unit, Tabular: true, Width: valueW},
		}}
	case settings.KindFont:
		options, values := settingsPickerOptions(e)
		return settingsPickerControl(h, e, options, values, raw, width)
	case settings.KindPath:
		// The field gives up exactly what the browse button takes. This used
		// to reserve the reset control's width instead, which is a different
		// control: the two happened to be close at standard density and would
		// have diverged on any other row of the ladder.
		browse := h.metrics().IconButton
		return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS, Width: width, Children: []*ui.Node{
			settingsField(h, e, raw, max(width-browse-theme.MarginS, 0)),
			{
				Kind: ui.KindButton, Action: "browse:" + e.Path,
				Name: "Browse " + e.Label, Role: "button", Focusable: true,
				// Carrying the width the field just gave up is what keeps the
				// pair inside the control column instead of overrunning it.
				Width: browse, Height: browse,
				Shape:    ui.ShapeMedium,
				Children: []*ui.Node{{Kind: ui.KindIcon, Icon: "folder_open"}},
			},
		}}
	case settings.KindEnum:
		e = settingsShownEntry(e, raw)
		// One option is a fact, not a choice: a one-row menu drew as a
		// clipped pill (the bar's Edge, which is only ever top).
		if len(e.Options) == 1 {
			return &ui.Node{Kind: ui.KindText, Text: settingsEntryOptionLabel(e, 0), Tone: ui.ToneSubtle, Name: e.Label}
		}
		if settingsSegments(h, e) {
			return settingsSegmented(h, e, raw)
		}
		if e.Present == settings.PresentSwatch {
			return settingsSwatchControl(h, e, raw, width)
		}
		if len(e.OptionLabels) > 0 && len(e.OptionLabels) == len(e.Options) {
			options, values := settingsPickerOptions(e)
			return settingsPickerControl(h, e, options, values, raw, width)
		}
		return settingsMenuControl(h, e, e.Options, raw, width)
	default:
		return settingsField(h, e, raw, width)
	}
}

// settingsSegmentLimit is the most options a segmented control shows. Past
// it the labels crowd the control column and a menu reads better (settings
// redesign D2).
const settingsSegmentLimit = 4

// settingsSegmented shows every option at once, the way the audio panel's
// tabs do. Each segment writes its value through the pick action.
func settingsSegmented(h *PanelHost, e settings.Entry, raw string) *ui.Node {
	m := h.metrics()
	seg := &ui.Node{
		Kind: ui.KindSegmented, Key: "seg:" + e.Path, Gap: theme.MarginXXS,
		Height: m.CompactControl, Name: e.Label, Role: "radiogroup",
		Width: settingsSegmentWidth(h, e),
	}
	for i, opt := range e.Options {
		label := settingsEntryOptionLabel(e, i)
		b := &ui.Node{
			Kind: ui.KindButton, Action: "pick:" + e.Path + "=" + opt,
			Name: label, Role: "radio", Focusable: true, Height: m.CompactControl,
			Children: []*ui.Node{{Kind: ui.KindText, Text: label}},
		}
		if opt == raw {
			b.State |= ui.StateSelected
		}
		seg.Children = append(seg.Children, b)
	}
	return seg
}

// settingsOptionLabel turns a config value into a label: "auto-pause" reads
// "Auto pause".
// settingsEntryOptionLabel is option i as the entry names it on screen: its
// own label when it carries labels, the readable form of the value otherwise.
func settingsEntryOptionLabel(e settings.Entry, i int) string {
	if len(e.OptionLabels) == len(e.Options) {
		return e.OptionLabels[i]
	}
	return settingsOptionLabel(e.Options[i])
}

func settingsOptionLabel(opt string) string {
	return settings.OptionLabel(opt)
}

// settingsStepperSpan is the widest range that reads better one step at a
// time than as a track to sweep.
const settingsStepperSpan = 32

// settingsStepper composes from existing kinds rather than adding one: two
// buttons and the value between them.
func settingsStepper(e settings.Entry, value, size int) *ui.Node {
	step := func(icon, dir, name string, enabled bool) *ui.Node {
		n := &ui.Node{
			Kind: ui.KindButton, Name: name + " " + e.Label, Role: "button",
			Width: size, Height: size,
			Shape: ui.ShapeMedium, Children: []*ui.Node{{Kind: ui.KindIcon, Icon: icon}},
		}
		if enabled {
			n.Action = "step:" + dir + ":" + e.Path
			n.Focusable = true
		} else {
			n.AriaDisabled = true
			n.State |= ui.StateDisabled
		}
		return n
	}
	return &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS, Name: e.Label, Children: []*ui.Node{
		step("remove", "down", "Decrease", value > e.Min),
		{Kind: ui.KindText, Text: strconv.Itoa(value) + e.Unit},
		step("add", "up", "Increase", value < e.Max),
	}}
}

func settingsMenuControl(h *PanelHost, e settings.Entry, options []string, raw string, width int) *ui.Node {
	return settingsPickerControl(h, e, options, nil, raw, width)
}

// settingsSwatchControl shows a theme role as what it looks like: a swatch of
// the selected role beside a dropdown of readable names ("Surface variant",
// not surface_variant). The dropdown still writes the role's stored name.
func settingsSwatchControl(h *PanelHost, e settings.Entry, raw string, width int) *ui.Node {
	size := h.metrics().CompactControl
	options, values := settingsPickerOptions(e)
	menu := settingsPickerControl(h, e, options, values, raw, max(width-size-theme.MarginS, 0))
	row := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS, Width: width}
	if role, ok := ui.PaintRoleFor(raw); ok {
		row.Children = append(row.Children, &ui.Node{
			Kind: ui.KindCapsule, Width: size, Height: size, Shape: ui.ShapeMedium,
			Fill: ui.FillRole, FillRole: role, Role: "img", Name: settingsOptionLabel(raw) + " swatch",
		})
	} else {
		row.Children = append(row.Children, &ui.Node{Kind: ui.KindColumn, Width: size})
	}
	row.Children = append(row.Children, menu)
	return row
}

// settingsMenuLimit is the point past which a list stops being readable whole
// and becomes something to search. An enum's vocabulary never approaches it;
// the font list passes it on any machine with fonts installed.
const settingsMenuLimit = 12

// settingsPickerControl renders one menu, filtered when its list is long
// enough to need it. values may be nil, in which case each option writes
// itself.
func settingsPickerControl(h *PanelHost, e settings.Entry, options, values []string, raw string, width int) *ui.Node {
	idx := settingsOptionIndex(options, values, raw)
	if h.menus == nil {
		h.menus = map[string]*Menu{}
	}
	m := h.menus[e.Path]
	if m == nil || !m.Opened() {
		if len(options) > settingsMenuLimit {
			m = NewPicker(options, values, idx)
		} else {
			m = newMenu(options, values, idx, false)
		}
		h.menus[e.Path] = m
	}
	// Reassigned on every build rather than at construction: the ladder moves
	// when the density does, and a retained menu outlives that change.
	m.filterHeight = h.metrics().InputHeight
	n := m.Node()
	n.Action = "set:" + e.Path
	n.Name = e.Label
	n.Padding = h.metrics().ButtonPadding
	if width > 0 {
		n.Width = width
	}
	return n
}

// settingsShownEntry is the entry as an enum control shows it for its current
// raw value: a legacy value is appended as its own row while it is current, so
// the control never highlights a row the user did not choose (sysc-2249).
func settingsShownEntry(e settings.Entry, raw string) settings.Entry {
	if !slices.Contains(e.Legacy, raw) || slices.Contains(e.Options, raw) {
		return e
	}
	if len(e.OptionLabels) == 0 {
		for _, option := range e.Options {
			e.OptionLabels = append(e.OptionLabels, settingsOptionLabel(option))
		}
	}
	label := settingsOptionLabel(raw)
	if raw == "" {
		label = "Not set"
	}
	e.Options = append(slices.Clone(e.Options), raw)
	e.OptionLabels = append(slices.Clone(e.OptionLabels), label)
	return e
}

func settingsPickerOptions(e settings.Entry) ([]string, []string) {
	if e.Kind == settings.KindFont {
		return settingsFontOptions(e)
	}
	if e.Present == settings.PresentSwatch {
		options := make([]string, len(e.Options))
		for i, option := range e.Options {
			options[i] = settingsOptionLabel(option)
		}
		return options, e.Options
	}
	if len(e.OptionLabels) == len(e.Options) && len(e.OptionLabels) > 0 {
		return e.OptionLabels, e.Options
	}
	return e.Options, nil
}

func (h *PanelHost) reseedSettingsMenus() {
	if h == nil || h.set == nil {
		return
	}
	for path, menu := range h.menus {
		if menu == nil || !menu.Opened() {
			continue
		}
		entry := h.set.ByPath(path)
		if entry == nil || entry.Get == nil || (entry.Kind != settings.KindEnum && entry.Kind != settings.KindFont) {
			continue
		}
		raw := entry.Get(h.draft)
		options, values := settingsPickerOptions(settingsShownEntry(*entry, raw))
		menu.reseed(options, values, settingsOptionIndex(options, values, raw))
	}
}

func (h *PanelHost) closeUnrenderedSettingsMenu() {
	if h == nil || h.id != PanelSettings || h.menu == nil || !h.menu.Opened() || h.menuPath == "" || h.set == nil {
		return
	}
	entry := h.set.ByPath(h.menuPath)
	if entry == nil || entry.Get == nil {
		return
	}
	for _, n := range h.focus {
		if n == nil {
			continue
		}
		if n.Action == "set:"+h.menuPath && n.Kind == ui.KindMenu {
			return
		}
		if entry.Kind == settings.KindPath && n.Action == "browse:"+h.menuPath {
			return
		}
	}
	h.menu.Cancel()
	h.menu = nil
	h.menuPath = ""
}

// settingsOptionIndex finds the row the stored value sits on. A font family
// is compared normalized when nothing matches outright: a configuration
// written before the picker offered descriptive names carries "dejavusans"
// for the row now drawn as "DejaVu Sans", and showing the first row instead
// would claim the user had chosen something they had not.
func settingsOptionIndex(options, values []string, raw string) int {
	against := options
	if len(values) > 0 {
		against = values
	}
	for i, v := range against {
		if v == raw {
			return i
		}
	}
	if raw == "" {
		return 0
	}
	want := font.NormalizeFamily(raw)
	for i, v := range against {
		if v != "" && font.NormalizeFamily(v) == want {
			return i
		}
	}
	return 0
}

func settingsField(h *PanelHost, e settings.Entry, raw string, width int) *ui.Node {
	if h.fields == nil {
		h.fields = map[string]*ui.Field{}
	}
	f := h.fields[e.Path]
	if f == nil {
		f = ui.NewField(raw)
		h.fields[e.Path] = f
	}
	n := f.Node(e.Label)
	if e.Example != "" {
		n.Placeholder = "e.g. " + e.Example
	}
	n.Action = "set:" + e.Path
	n.Width = width
	n.Padding = h.metrics().ButtonPadding
	// A colour is checkable as it is typed, so the field says so itself
	// rather than waiting for the write to fail.
	if e.Kind == settings.KindHex && !settingsValidHex(f.Text) {
		n.Tone = ui.ToneError
	}
	return n
}

func (h *PanelHost) reseedSettingsFields() {
	for path, field := range h.fields {
		entry := h.set.ByPath(path)
		// The Settings host also keeps fields for palettes and service forms.
		// Reseed config entries without discarding fields owned by those views.
		if field == nil || entry == nil || entry.Get == nil {
			continue
		}
		value := entry.Get(h.draft)
		if field.Text != value {
			field.SyncFrom(&ui.Node{Text: value, Cursor: len(value)})
		}
	}
}

// settingsValidHex asks the loader's own rule rather than restating it. The
// field marks a colour good as it is typed and the entry's setter decides
// whether the write is accepted; if those were two patterns, a value could
// mark itself valid and then be refused by the very write it was typed for.
// Both trim here, at this layer, so the rule itself matches what is stored.
func settingsValidHex(v string) bool { return config.ValidColor(strings.TrimSpace(v)) }

// settingsFontFamilies enumerates the scanned system fonts once. fontscan
// reads the disk, so it is not something a tree build can afford to repeat.
//
// Footprint.Family is stored normalized — "dejavusans", not "DejaVu Sans" —
// which is not a name to show anyone, and title-casing it cannot recover the
// word boundaries it dropped. The font's own name table is the only honest
// source, so each family's first file is opened for its metadata: the
// container loads without parsing coverage tables, which is what makes this
// affordable. Measured here over 345 families: 21ms to scan, 10ms to name.
// A full font.ParseTTF of the same files costs 623ms, and buys nothing this
// needs.
//
// The value written is the descriptive name, matching theme.DefaultFontFamily
// ("Inter Variable"), which is what the rest of the configuration already
// carries. A font whose metadata will not read keeps its normalized name
// rather than dropping out of the list.
var settingsFontFamilies = sync.OnceValue(func() []string {
	fonts, err := fontscan.SystemFonts(nil, render.DefaultFontCacheDir())
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	var buf []byte
	for _, f := range fonts {
		if f.Family == "" || seen[f.Family] {
			continue
		}
		seen[f.Family] = true
		name := f.Family
		if described, rest := settingsFontName(f.Location.File, buf); described != "" {
			name, buf = described, rest
		}
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i]), strings.ToLower(out[j])
		if a == b {
			return out[i] < out[j]
		}
		return a < b
	})
	return out
})

// settingsFontName reads one font file's descriptive family. It returns the
// scratch buffer back so a run over several hundred files reuses one
// allocation, which is the shape font.Describe is built for.
func settingsFontName(path string, buf []byte) (string, []byte) {
	f, err := os.Open(path)
	if err != nil {
		return "", buf
	}
	defer f.Close()
	ld, err := opentype.NewLoader(f)
	if err != nil {
		return "", buf
	}
	desc, rest := font.Describe(ld, buf)
	return strings.TrimSpace(desc.Family), rest
}

// settingsFontOptions is the font picker's vocabulary: every scanned family,
// behind the entry's own row for the empty value where it declares one. A
// field could always be cleared; a menu can only offer what it draws, and it
// must not offer an empty the loader will refuse — the appearance families
// have no empty state, and the bar's is "follow the appearance font".
func settingsFontOptions(e settings.Entry) (options, values []string) {
	families := settingsFontFamilies()
	options = make([]string, 0, len(families)+1)
	values = make([]string, 0, len(families)+1)
	if e.EmptyLabel != "" {
		options = append(options, e.EmptyLabel)
		values = append(values, "")
	}
	for _, f := range families {
		options = append(options, f)
		values = append(values, f)
	}
	return options, values
}

// ponytail: cap published child directories at 256; add paging only if a real
// library needs more of one directory in the menu.
const settingsBrowseDirectoryLimit = 256

// settingsBrowseOptions lists where a path setting can go from where it is:
// the directories inside it, and the one above it. No portal is involved.
func settingsBrowseOptions(current string) []string {
	options, _ := settingsBrowseOptionsRead(current, os.ReadDir)
	return options
}

func settingsBrowseOptionsRead(current string, readDir func(string) ([]os.DirEntry, error)) ([]string, error) {
	dir := wallpaper.ExpandHome(current)
	var out []string
	if parent := filepath.Dir(dir); parent != dir && parent != "" {
		out = append(out, parent)
	}
	if readDir == nil {
		readDir = os.ReadDir
	}
	items, err := readDir(dir)
	if err != nil {
		return out, err
	}
	children := 0
	for _, item := range items {
		if item.IsDir() && !strings.HasPrefix(item.Name(), ".") {
			out = append(out, filepath.Join(dir, item.Name()))
			children++
			if children == settingsBrowseDirectoryLimit {
				break
			}
		}
	}
	return out, nil
}

// openSettingsBrowse marks the path pending and starts its scan on a worker.
// Registry.mu is held by the caller.
func (r *Registry) openSettingsBrowse(h *PanelHost, path string) {
	e := h.set.ByPath(path)
	if e == nil || e.Kind != settings.KindPath || e.Get == nil {
		return
	}
	current := e.Get(h.draft)
	dir := wallpaper.ExpandHome(current)
	if h.settingsBrowseReady && h.settingsBrowseError == "" &&
		h.settingsBrowsePath == path && h.settingsBrowseDir == dir {
		if m := h.menus[path]; m != nil {
			if h.menu != nil && h.menu != m {
				h.menu.Cancel()
			}
			m.Open()
			h.menu, h.menuPath = m, path
			r.rebuildPanel(h)
			return
		}
	}

	h.invalidateSettingsBrowse()
	generation := h.settingsBrowseGeneration
	h.settingsBrowsePath, h.settingsBrowseDir = path, dir
	h.settingsBrowsePending = true
	h.settingsBrowseReady = false
	h.settingsBrowseError = ""
	if focused := h.focused(); focused != nil {
		h.settingsBrowseFocus = focused.StableKey()
	}
	readDir := r.settingsReadDir
	r.rebuildPanel(h)
	go r.finishSettingsBrowse(h, path, current, dir, generation, readDir)
}

func (h *PanelHost) invalidateSettingsBrowse() {
	h.settingsBrowseGeneration++
	if h.menu != nil && h.menuPath == h.settingsBrowsePath {
		h.menu.Cancel()
		h.menu, h.menuPath = nil, ""
	}
	h.settingsBrowsePath = ""
	h.settingsBrowseDir = ""
	h.settingsBrowseFocus = ""
	h.settingsBrowsePending = false
	h.settingsBrowseReady = false
	h.settingsBrowseError = ""
}

func (h *PanelHost) invalidateSettingsBrowseIfChanged(cfg config.Config) {
	if h == nil {
		return
	}
	path := h.settingsBrowsePath
	if path == "" {
		return
	}
	if h.set == nil {
		h.invalidateSettingsBrowse()
		return
	}
	entry := h.set.ByPath(path)
	if entry == nil || entry.Kind != settings.KindPath || entry.Get == nil ||
		wallpaper.ExpandHome(entry.Get(cfg)) != h.settingsBrowseDir {
		h.invalidateSettingsBrowse()
	}
}

func (r *Registry) finishSettingsBrowse(h *PanelHost, path, current, dir string, generation uint64, readDir func(string) ([]os.DirEntry, error)) {
	options, err := settingsBrowseOptionsRead(current, readDir)
	r.mu.Lock()
	if r.panelHosts[PanelSettings] != h || h.settingsBrowseGeneration != generation ||
		h.settingsBrowsePath != path || h.settingsBrowseDir != dir {
		r.mu.Unlock()
		return
	}
	e := h.set.ByPath(path)
	if e == nil || e.Get == nil || wallpaper.ExpandHome(e.Get(h.draft)) != dir {
		h.invalidateSettingsBrowse()
		r.rebuildPanel(h)
		output, id := h.output, panelSurfaceID(h.id)
		r.mu.Unlock()
		r.publishSurface(output, id)
		return
	}
	if h.menus == nil {
		h.menus = map[string]*Menu{}
	}
	m := NewMenu(options, 0)
	h.menus[path] = m
	h.settingsBrowsePending = false
	h.settingsBrowseReady = err == nil
	h.settingsBrowseError = ""
	if err != nil {
		h.settingsBrowseError = err.Error()
	}
	if focused := h.focused(); len(options) > 0 && focused != nil &&
		focused.StableKey() == h.settingsBrowseFocus && focused.Action == "browse:"+path {
		m.Open()
		h.menu, h.menuPath = m, path
	}
	r.rebuildPanel(h)
	output, id := h.output, panelSurfaceID(h.id)
	r.mu.Unlock()
	r.publishSurface(output, id)
}

// overlayIdleGets swaps in the idle getters that read live walls state, and
// says why Lock is unavailable while no locker is configured, since the option
// is otherwise greyed out without a reason.
func overlayIdleGets(r *Registry, locker string, entries []settings.Entry) []settings.Entry {
	if r == nil {
		return entries
	}
	snap := r.wallsSnapshot
	for i := range entries {
		switch entries[i].Path {
		case "idle.after":
			if strings.TrimSpace(locker) == "" {
				entries[i].Describe += " Lock needs a Locker: set it under Lock, e.g. sysc-lock."
			}
			entries[i].Get = func(c config.Config) string {
				return settings.WhenIdleMode(c.Idle.Lock, snap.EnabledAtLogin())
			}
		case "idle.delay":
			entries[i].Get = func(c config.Config) string {
				if settings.WhenIdleMode(c.Idle.Lock, snap.EnabledAtLogin()) == "nothing" {
					return ""
				}
				return settings.ConciseDuration(settings.WhenIdleDelay(c.Idle.Lock, snap.Timeout))
			}
		}
	}
	return entries
}

func settingsDimIdle(r *Registry, h *PanelHost, root *ui.Node) {
	if r == nil || h == nil || root == nil {
		return
	}
	locker := strings.TrimSpace(h.draft.Session.Locker)
	mode := settings.WhenIdleMode(h.draft.Idle.Lock, r.wallsSnapshot.EnabledAtLogin())
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if r.idleApplying && (strings.HasPrefix(n.Action, "pick:idle.after=") || n.Action == "set:idle.delay") {
			n.State |= ui.StateDisabled
			n.AriaDisabled = true
			n.Focusable = false
		}
		switch n.Action {
		case "pick:idle.after=lock":
			if locker == "" {
				n.State |= ui.StateDisabled
				n.AriaDisabled = true
				n.Focusable = false
			}
		case "pick:idle.after=screensaver":
			if !r.wallsSnapshot.ServiceAvailable {
				n.State |= ui.StateDisabled
				n.AriaDisabled = true
				n.Focusable = false
			}
		case "set:idle.delay":
			if mode == "nothing" {
				n.State |= ui.StateDisabled
				n.AriaDisabled = true
				n.Focusable = false
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
}

func (h *PanelHost) applyIdleSetting(r *Registry, path, value string) {
	if r == nil || h == nil {
		return
	}
	mode := settings.WhenIdleMode(h.draft.Idle.Lock, r.wallsSnapshot.EnabledAtLogin())
	delay := settings.WhenIdleDelay(h.draft.Idle.Lock, r.wallsSnapshot.Timeout)
	switch path {
	case "idle.after":
		mode = value
	case "idle.delay":
		tmp := h.draft
		e := h.set.ByPath("idle.delay")
		if e == nil || e.Set == nil {
			return
		}
		if err := e.Set(&tmp, value); err != nil {
			h.errLabel = err.Error()
			r.rebuildPanel(h)
			return
		}
		delay = tmp.Idle.Lock
	default:
		return
	}
	if r.idleApplying || r.lockerAcquired || r.wallsSnapshot.ActionPending {
		h.errLabel = "Wait for the current screensaver action to finish."
		r.rebuildPanel(h)
		return
	}
	service := r.wallsService
	var controller settings.IdleWalls
	if service != nil && !(r.wallsSnapshot.UnitKnown && !r.wallsSnapshot.UnitStale && r.wallsSnapshot.LoadState == "not-found") {
		controller = idleWallsAdapter{service: service}
	}
	before := h.draft
	previous := r.wallsSnapshot
	candidate := before
	staged := mode == "screensaver" && before.Idle.Lock > 0
	if staged {
		// Disarm and persist the lock before the screensaver can start.
		safe := before
		safe.Idle.Lock = 0
		if err := r.writeConfig(safe); err != nil {
			h.errLabel = err.Error()
			r.rebuildPanel(h)
			return
		}
		r.cfg.Idle.Lock = 0
		h.draft.Idle.Lock = 0
		r.pushIdleInputsLocked()
	}
	r.idleApplying = true
	r.rebuildPanel(h)
	go func() {
		err := settings.ApplyWhenIdle(mode, delay, &candidate, controller)
		r.mu.Lock()
		defer r.mu.Unlock()
		select {
		case <-r.closed:
			return
		default:
		}
		// A reopened Settings owns the current draft; the old window must not overwrite it.
		if current := r.panelHosts[PanelSettings]; current != nil {
			h = current
		} else {
			h.draft = r.cfg.Clone()
		}
		r.idleApplying = false
		if service != nil {
			r.wallsSnapshot = service.Snapshot()
		}
		if err == nil {
			current := h.draft
			current.Idle.Lock = candidate.Idle.Lock
			err = r.writeConfig(current)
			if err == nil {
				h.draft = current
				r.cfg.Idle.Lock = candidate.Idle.Lock
				r.pushIdleInputsLocked()
			} else if service != nil {
				// Restore the previous unit policy after a failed config write, off the owner.
				r.idleApplying = true
				go func(cause error) {
					rollback := service.ConfigureIdle(previous.EnabledAtLogin(), previous.Timeout)
					r.mu.Lock()
					defer r.mu.Unlock()
					select {
					case <-r.closed:
						return
					default:
					}
					if current := r.panelHosts[PanelSettings]; current != nil {
						h = current
					} else {
						h.draft = r.cfg.Clone()
					}
					r.idleApplying = false
					r.wallsSnapshot = service.Snapshot()
					if rollback == nil && staged {
						current := h.draft
						current.Idle.Lock = before.Idle.Lock
						rollback = r.writeConfig(current)
						if rollback == nil {
							h.draft = current
							r.cfg.Idle.Lock = before.Idle.Lock
							r.pushIdleInputsLocked()
						}
					}
					h.errLabel = errors.Join(cause, rollback).Error()
					if r.panelHosts[h.id] == h {
						r.rebuildPanel(h)
						r.publishSurface(h.output, panelSurfaceID(h.id))
					}
				}(err)
			}
		} else if staged {
			// Rearm the old lock only when the screensaver is confirmed disabled.
			snap := r.wallsSnapshot
			if controller == nil || (snap.UnitKnown && !snap.UnitStale && snap.UnitFileState == "disabled" && !snap.Running()) {
				current := h.draft
				current.Idle.Lock = before.Idle.Lock
				rollback := r.writeConfig(current)
				err = errors.Join(err, rollback)
				if rollback == nil {
					h.draft = current
					r.cfg.Idle.Lock = before.Idle.Lock
					r.pushIdleInputsLocked()
				}
			} else {
				err = errors.Join(err, fmt.Errorf("lock remains disabled until screensaver shutdown is confirmed"))
			}
		}
		if err != nil {
			h.errLabel = err.Error()
		} else {
			h.errLabel = ""
			delete(h.fields, "idle.delay")
		}
		h.set = r.settingsForLocked(h.draft)
		if r.panelHosts[h.id] == h {
			r.rebuildPanel(h)
			r.publishSurface(h.output, panelSurfaceID(h.id))
		}
	}()
}

func (h *PanelHost) persistDraft(r *Registry) {
	if r == nil {
		return
	}
	if h.id == PanelTerminalArt {
		blur := h.draft.TerminalArt.Blur
		// Persist only the picker edit against the latest config, off the owner.
		r.scheduleControl(h, func() error {
			_, err := r.updateConfig(func(cfg *config.Config, registryFor func(config.Config) *settings.Registry) error {
				return registryFor(*cfg).ByPath("terminal-art.blur").Set(cfg, strconv.Itoa(blur))
			})
			return err
		})
		return
	}
	if err := r.writeConfig(h.draft); err != nil {
		h.errLabel = err.Error()
		r.rebuildPanel(h)
		return
	}
	h.errLabel = ""
}

func (r *Registry) writeConfig(c config.Config) error {
	r.configWriteMu.Lock()
	defer r.configWriteMu.Unlock()
	return r.writeConfigLocked(c)
}

func (r *Registry) writeDebouncedSettingsChanges(h *PanelHost, changes []settingsWriteChange, revision uint64) (bool, error) {
	r.mu.Lock()
	path := r.configPath
	fallback := r.cfg.Clone()
	palettes := append([]theme.PaletteInfo(nil), r.palettes...)
	r.mu.Unlock()
	return r.writeSettingsChanges(h, changes, revision, path, fallback, palettes)
}

func applySettingsWriteChanges(cfg *config.Config, changes []settingsWriteChange, palettes []theme.PaletteInfo) error {
	var outputs []string
	for _, change := range changes {
		if rest, ok := strings.CutPrefix(change.path, "outputs."); ok {
			if i := strings.LastIndexByte(rest, '.'); i > 0 {
				outputs = append(outputs, rest[:i])
			}
		}
	}
	registryFor := func(c config.Config) *settings.Registry {
		return settings.DefaultFor(c, settings.WithCustomPalettes(settings.CustomPalettesFrom(palettes)), settings.WithOutputs(outputs))
	}
	for _, change := range changes {
		entry := registryFor(*cfg).ByPath(change.path)
		if entry == nil || entry.Set == nil {
			return fmt.Errorf("settings: %q is no longer available", change.path)
		}
		var err error
		if change.reset && entry.Reset != nil {
			err = entry.Reset(cfg)
		} else {
			err = entry.Set(cfg, change.value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Registry) writeSettingsChanges(h *PanelHost, changes []settingsWriteChange, revision uint64, path string, fallback config.Config, palettes []theme.PaletteInfo) (bool, error) {
	// Take configWriteMu first. The worker never takes Registry.mu while it
	// holds either write lock, so reloads can invalidate its revision safely.
	r.configWriteMu.Lock()
	defer r.configWriteMu.Unlock()
	r.settingsWriteMu.Lock()
	defer r.settingsWriteMu.Unlock()
	if h.settingsWriteRevision != revision {
		return false, nil
	}
	if path == "" {
		h.settingsWriteChanges = nil
		return true, nil
	}
	cfg, err := config.LoadRequired(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = fallback
	} else if err != nil {
		return true, err
	}
	if err := applySettingsWriteChanges(&cfg, changes, palettes); err != nil {
		return true, err
	}
	if err := r.writeConfigLocked(cfg); err != nil {
		return true, err
	}
	h.settingsWriteChanges = nil
	r.settingsWriteGeneration++
	if r.reloads != nil {
		r.settingsWriteReloads = append(r.settingsWriteReloads, settingsWriteReload{
			generation: r.settingsWriteGeneration,
			config:     cfg.Clone(),
		})
	}
	return true, nil
}

// writeConfigLocked is writeConfig while configWriteMu is held by a config
// transaction or writeConfig itself.
func (r *Registry) writeConfigLocked(c config.Config) error {
	if r.configPath == "" {
		return nil
	}
	if err := config.Write(r.configPath, c); err != nil {
		return err
	}
	if r.reloads != nil {
		select {
		case r.reloads <- struct{}{}:
		default:
		}
	}
	return nil
}

// updateConfig applies one persisted edit against the latest file contents.
// The same mutex covers the read, mutation and write, and writeConfig uses it
// too so other in-process whole-config writes cannot land in the middle.
func (r *Registry) updateConfig(update func(*config.Config, func(config.Config) *settings.Registry) error) (config.Config, error) {
	r.mu.Lock()
	path, cfg := r.configPath, r.cfg
	palettes := append([]theme.PaletteInfo(nil), r.palettes...)
	r.mu.Unlock()

	r.configWriteMu.Lock()
	defer r.configWriteMu.Unlock()
	if path != "" {
		// LoadRequired refuses a file the shell cannot read, so a parse
		// failure is reported to the caller instead of the file being
		// written over with the in-memory copy. A file that is not there
		// keeps the live configuration, the way a reload does.
		loaded, err := config.LoadRequired(path)
		if errors.Is(err, os.ErrNotExist) {
			loaded = cfg
		} else if err != nil {
			return config.Config{}, err
		}
		cfg = loaded
	}
	cfg.Templates = maps.Clone(cfg.Templates)
	registryFor := func(cfg config.Config) *settings.Registry {
		return settings.DefaultFor(cfg, settings.WithCustomPalettes(settings.CustomPalettesFrom(palettes)))
	}
	if err := update(&cfg, registryFor); err != nil {
		return config.Config{}, err
	}
	if err := r.writeConfigLocked(cfg); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

// showSettingsSection moves Settings to section the way the rail does.
// Registry.mu is held.
func (h *PanelHost) showSettingsSection(r *Registry, section string) {
	h.invalidateSettingsBrowse()
	r.settingsSectionChangingLocked(h, section)
	h.section, h.settingsPage, h.settingsScrollTop = section, "", true
	// Choosing a section is leaving the search: its results would otherwise
	// stay over the section, or filter the application list.
	h.query = ""
	if h.search != nil {
		h.search.Clear()
	}
	r.rebuildPanel(h)
}
