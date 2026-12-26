package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/i18n"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// pluginsTree is Settings -> Plugins (store design U4): an Installed and
// Sources segment, Browse plugins, and the chosen page as settings group cards.
func pluginsTree(r *Registry, h *PanelHost) *ui.Node {
	if h.pluginManagerTab == "" {
		h.pluginManagerTab = "installed"
	}
	metrics := h.metrics()
	segments := &ui.Node{
		Kind: ui.KindSegmented, Key: "plugins-tab", Gap: theme.MarginXXS, Width: settingsBodyWidth(h),
		Height: metrics.CompactControl, Name: cardT(hostT(h), "plugins.view_name", "Plugins view"), Role: "radiogroup",
		Children: []*ui.Node{
			pluginManagerSegment(h, "installed", "Installed"),
			pluginManagerSegment(h, "sources", "Sources"),
		},
	}
	browse := pluginManagerButton("plugins-browse", cardT(hostT(h), "plugins.browse", "Browse plugins"), metrics)
	browse.Fill = ui.FillAccent
	browse.Children = []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: "search", IconSize: metrics.IconSmall},
		{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.browse", "Browse plugins")},
	}}}
	browse.Text = ""
	// The body scrolls; its bar keeps a lane at the right edge.
	store := &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: max(settingsBodyWidth(h)-theme.MarginM, 1), Height: metrics.StandardControl, Children: []*ui.Node{
		{Kind: ui.KindText, Text: h.say("Find and install plugins from the store"), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		browse,
	}}
	children := []*ui.Node{segments, store}
	switch {
	case r == nil:
		children = append(children, &ui.Node{Kind: ui.KindText, Text: h.say("Plugin store unavailable"), TextRole: theme.RoleCaption})
	case h.pluginManagerTab == "sources":
		children = append(children, pluginManagerSourcesTree(r, h, metrics)...)
	default:
		children = append(children, pluginManagerInstalledTree(r, h, metrics)...)
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginL, Children: children}
}

func pluginDirectoryLabel(r *Registry) string {
	tr := cfgT(r.cfg)
	if r == nil || r.plugins == nil || len(r.plugins.opts.Roots) == 0 {
		return cardT(tr, "plugins.directory", "Plugin directory")
	}
	var parts []string
	for _, root := range r.plugins.opts.Roots {
		parts = append(parts, root.Path)
	}
	return strings.Join(parts, " · ")
}

// pluginPanelSettingGroups is the first-party layout for plugin forms whose
// related controls benefit from sharing a card. Keys absent from a schema are
// skipped; headings omit empty groups.
var pluginPanelSettingGroups = []struct {
	PluginID string
	Title    string
	Keys     []string
}{
	{Title: "Capture", Keys: []string{"video_source", "show_cursor", "resolution", "frame_rate"}},
	{Title: "File", Keys: []string{"directory", "filename_pattern"}},
	{Title: "Video", Keys: []string{"video_codec", "video_qp", "color_range"}},
	{Title: "Audio", Keys: []string{"audio_source", "audio_codec", "audio_bitrate"}},
	{Title: "Replay", Keys: []string{"replay_enabled", "replay_duration", "replay_filename_pattern", "replay_storage"}},
	{Title: "Bar", Keys: []string{"hide_inactive"}},
	{PluginID: "org.sysc.aiusage", Title: "Providers", Keys: []string{
		"track_claude", "track_codex", "track_commandcode", "track_copilot", "track_ollama", "track_minimax", "track_opencode_go",
		"track_kimi", "track_zai", "track_deepseek", "track_alibaba", "track_synthetic",
		"commandcode_api_key", "ollama_api_key", "minimax_api_key", "opencode_go_api_key",
		"kimi_api_key", "zai_api_key", "deepseek_api_key", "alibaba_api_key", "synthetic_api_key",
	}},
	{PluginID: "org.sysc.aiusage", Title: "Usage", Keys: []string{"refresh_interval", "history_retention"}},
	{PluginID: "org.sysc.aiusage", Title: "Alerts", Keys: []string{
		"alerts_enabled", "warn_threshold", "critical_threshold", "alert_thresholds", "alert_window_scope", "alert_cooldown",
	}},
}

func pluginPanelSettings(r *Registry, h *PanelHost, pluginID string, schema []plugin.Setting) []*ui.Node {
	byKey := make(map[string]plugin.Setting, len(schema))
	for _, s := range schema {
		byKey[s.Key] = s
	}
	values := pluginSettingValues(r, pluginID, schema)
	var out []*ui.Node
	grouped := make(map[string]struct{}, len(schema))
	for _, g := range pluginPanelSettingGroups {
		if g.PluginID != "" && g.PluginID != pluginID {
			continue
		}
		var rows []*ui.Node
		for _, key := range g.Keys {
			s, ok := byKey[key]
			if !ok {
				continue
			}
			grouped[key] = struct{}{}
			if !plugin.SettingVisible(s, values) {
				continue
			}
			rows = append(rows, pluginSettingRow(r, h, pluginID, s))
		}
		if len(rows) == 0 {
			continue
		}
		out = append(out, monitorCard(h.metrics(), append([]*ui.Node{monitorCardTitle(g.Title, 0)}, rows...)))
	}
	var rows []*ui.Node
	for _, s := range schema {
		if _, ok := grouped[s.Key]; ok || !plugin.SettingVisible(s, values) {
			continue
		}
		rows = append(rows, pluginSettingRow(r, h, pluginID, s))
	}
	if len(rows) != 0 {
		out = append(out, monitorCard(h.metrics(), append([]*ui.Node{monitorCardTitle(cardT(hostT(h), "section.Settings", "Settings"), 0)}, rows...)))
	}
	return out
}

func pluginSettingValues(r *Registry, pluginID string, schema []plugin.Setting) map[string]any {
	out := make(map[string]any, len(schema))
	for _, s := range schema {
		if s.Default != nil {
			out[s.Key] = s.Default
		}
	}
	if r == nil || r.cfg.Plugins.Settings == nil {
		return out
	}
	if m := r.cfg.Plugins.Settings[pluginID]; m != nil {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// pluginSettingStoreKey is pluginID+"."+key for menus/fields shared by Settings
// and the recorder panel. action is "plugin-set:"+pluginID+":"+key.
func pluginSettingStoreKey(action string) string {
	rest, ok := strings.CutPrefix(action, "plugin-set:")
	if !ok {
		return ""
	}
	pluginID, key, ok := strings.Cut(rest, ":")
	if !ok || pluginID == "" || key == "" {
		return ""
	}
	return pluginID + "." + key
}

// pluginSecretKeySuffixes are the endings a credential is named with. A key
// that reads like a credential is masked even when the manifest does not
// declare it, so a manifest written before the declaration existed still
// keeps its key off the screen.
var pluginSecretKeySuffixes = []string{
	"_api_key", "_key", "_token", "_secret", "_password", "_cookie",
}

// pluginSettingIsSecret reports whether a plugin setting holds a credential.
// A declared secret is one; a name that reads as a credential is the other,
// because the mask is the only thing standing between a stored key and a
// screen share.
func pluginSettingIsSecret(s plugin.Setting) bool {
	if s.Secret {
		return true
	}
	if s.Type != plugin.SettingString {
		return false
	}
	for _, suffix := range pluginSecretKeySuffixes {
		if strings.HasSuffix(s.Key, suffix) {
			return true
		}
	}
	return false
}

func pluginSettingRow(r *Registry, h *PanelHost, pluginID string, s plugin.Setting) *ui.Node {
	raw := ""
	if r != nil && r.cfg.Plugins.Settings != nil {
		if m := r.cfg.Plugins.Settings[pluginID]; m != nil {
			if v, ok := m[s.Key]; ok {
				raw = fmt.Sprint(v)
			}
		}
	}
	if raw == "" && s.Default != nil {
		raw = fmt.Sprint(s.Default)
	}
	action := "plugin-set:" + pluginID + ":" + s.Key
	store := pluginID + "." + s.Key
	control := pluginSettingControl(h, s, raw, action, store)
	rowWidth := pluginSettingRowWidth(h)
	controlWidth := rowWidth * 2 / 5
	if controlWidth > rowWidth/2 {
		controlWidth = rowWidth / 2
	}
	fills := s.Type != plugin.SettingBool
	var value *ui.Node
	valueWidth := 0
	if s.Type == plugin.SettingInt {
		valueText := strconv.Itoa(int(control.Value))
		valueWidth = len(valueText) * 8
		if h != nil {
			if measured, _ := h.measureText()(valueText, ui.TextAttrs{Role: theme.RoleCaption, Tabular: true}); measured > 0 {
				valueWidth = measured
			}
		}
		value = &ui.Node{Kind: ui.KindText, Text: valueText, TextRole: theme.RoleCaption,
			Tone: ui.ToneSubtle, Tabular: true, CenterX: true, CenterY: true, Width: valueWidth}
		if controlWidth > 0 {
			control.Width = max(controlWidth-valueWidth-theme.MarginS, 1)
		}
	}
	if fills && controlWidth > 0 {
		if s.Type != plugin.SettingInt {
			control.Width = controlWidth
		}
	}
	label := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: s.Label, Name: s.Label},
	}}
	if s.Type == plugin.SettingBool {
		label.Children[0].Action = action
		label.Children[0].Focusable = true
		label.Children[0].Role = "switch"
		label.Children[0].Value = control.Value
	}
	if s.Description != "" {
		label.Children = append(label.Children, &ui.Node{Kind: ui.KindText, Text: s.Description, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	if rowWidth > 0 {
		label.Width = max(rowWidth-controlWidth-theme.MarginL, 0)
	}
	trailingChildren := []*ui.Node{control}
	if value != nil {
		trailingChildren = append(trailingChildren, value)
	}
	if control.Kind == ui.KindTextField {
		pill := pluginManagerButton("plugin-set-save:"+pluginID+":"+s.Key, h.say("Save"), h.metrics())
		pill.Name = "Save " + s.Label
		trailingChildren = append(trailingChildren, pill)
		if fills && controlWidth > 0 {
			pillWidth := 48 // token-exempt: fallback for "Save" + outline padding
			if measured, _ := h.measureText()(h.say("Save"), ui.TextAttrs{}); measured > 0 {
				pillWidth = measured + 2*h.metrics().ButtonPadding
			}
			control.Width = max(controlWidth-pillWidth-theme.MarginS, 1)
		}
	}
	trailing := &ui.Node{Kind: ui.KindRow, PinEnd: true, CenterY: true, Gap: theme.MarginS, Children: trailingChildren}
	if fills && controlWidth > 0 {
		trailing.Width = controlWidth
	}
	row := &ui.Node{Kind: ui.KindRow, PinEnd: true, CenterY: true, Gap: theme.MarginL, Children: []*ui.Node{label, trailing}}
	if s.Description == "" && control.Kind != ui.KindTextField {
		row.Height = h.metrics().StandardControl
	}
	return row
}

func pluginSettingRowWidth(h *PanelHost) int {
	if h == nil {
		return 0
	}
	if h.id == PanelSettings {
		return max(settingsBodyWidth(h)-2*h.metrics().CardPadding, 0)
	}
	if h.place.Panel.W > 0 {
		joints := h.place.Joints()
		return max(h.place.Panel.W-joints.Left-joints.Right-2*h.metrics().PanelPadding-2*h.metrics().CardPadding, 0)
	}
	return 0
}

func pluginSettingControl(h *PanelHost, s plugin.Setting, raw, action, store string) *ui.Node {
	switch s.Type {
	case plugin.SettingBool:
		v := 0.0
		if raw == "true" {
			v = 1
		}
		return &ui.Node{
			Kind: ui.KindToggle, Value: v, Action: action,
			Focusable: true, Name: s.Label, Role: "switch",
		}
	case plugin.SettingInt:
		n, _ := strconv.Atoi(raw)
		min, max := 0.0, 100.0
		if s.Min != nil {
			min = *s.Min
		}
		if s.Max != nil {
			max = *s.Max
		}
		return &ui.Node{
			Kind: ui.KindSlider, Value: float64(n), Min: min, Max: max, Step: 1,
			Action: action, Width: 160, Focusable: true, Name: s.Label, Role: "slider", // token-exempt: a plugin slider's track width, a measured control dimension rather than a ladder value
		}
	case plugin.SettingSelect:
		labels := make([]string, 0, len(s.Options))
		values := make([]string, 0, len(s.Options))
		for _, o := range s.Options {
			label := o.Label
			if label == "" {
				label = o.Value
			}
			labels = append(labels, label)
			values = append(values, o.Value)
		}
		idx := 0
		for i, v := range values {
			if v == raw {
				idx = i
				break
			}
		}
		if h == nil {
			m := NewMenu(labels, idx)
			m.values = values
			n := m.Node()
			n.Action = action
			n.Name = s.Label
			n.Height, n.Padding = h.metrics().StandardControl, theme.MarginS
			return n
		}
		if h.menus == nil {
			h.menus = map[string]*Menu{}
		}
		m := h.menus[store]
		if m == nil || !m.Opened() {
			m = NewMenu(labels, idx)
			m.values = values
			h.menus[store] = m
		}
		n := m.Node()
		n.Action = action
		n.Name = s.Label
		n.Height, n.Padding = h.metrics().StandardControl, theme.MarginS
		return n
	default:
		var f *ui.Field
		if h == nil {
			f = ui.NewField(raw)
		} else {
			if h.fields == nil {
				h.fields = map[string]*ui.Field{}
			}
			f = h.fields[store]
			if f == nil {
				f = ui.NewField(raw)
				h.fields[store] = f
			}
		}
		f.Masked = pluginSettingIsSecret(s)
		n := f.Node(s.Label)
		n.Action = action
		n.Width = 200
		n.Padding = h.metrics().ButtonPadding
		return n
	}
}

func pluginSettingValueFromNode(h *PanelHost, n *ui.Node) (any, bool) {
	if n == nil {
		return nil, false
	}
	switch n.Kind {
	case ui.KindToggle:
		return n.Value != 0, true
	case ui.KindSlider:
		return int(n.Value), true
	case ui.KindMenu:
		if n.Text != "" {
			return n.Text, true
		}
		if store := pluginSettingStoreKey(n.Action); store != "" && h != nil {
			if m := h.menus[store]; m != nil {
				return m.Value(), true
			}
		}
		return nil, false
	case ui.KindTextField:
		return n.Text, true
	default:
		return nil, false
	}
}

type pluginManagerRow struct {
	id        string
	candidate *plugin.Candidate
	listing   *store.Listing
}

func pluginManagerSegment(h *PanelHost, tab, label string) *ui.Node {
	label = cardT(hostT(h), "plugins.tab."+tab, label)
	m := h.metrics()
	n := &ui.Node{
		Kind: ui.KindButton, Action: "plugins-tab:" + tab, Name: label, Role: "radio", Focusable: true,
		Height: m.CompactControl, Padding: m.ButtonPadding, Children: []*ui.Node{{Kind: ui.KindText, Text: label}},
	}
	if h.pluginManagerTab == tab {
		n.State |= ui.StateSelected
	}
	return n
}

// pluginManagerButton is a text action sized from the density ladder, padded
// so its label never meets the pill's edge at any scale.
func pluginManagerButton(action, label string, metrics theme.Metrics) *ui.Node {
	return &ui.Node{
		Kind: ui.KindButton, Text: label, Action: action, Key: action, Name: label, Role: "button", Focusable: true,
		Height: metrics.CompactControl, Padding: metrics.ButtonPadding, Fill: ui.FillOutline, Shape: ui.ShapeMedium,
	}
}

// pluginManagerIconButton is a row action drawn as its symbol, the way the
// references show open, settings and remove beside a plugin's switch.
func pluginManagerIconButton(action, name, icon string, metrics theme.Metrics) *ui.Node {
	return &ui.Node{
		Kind: ui.KindButton, Action: action, Key: action, Name: name, Role: "button", Focusable: true,
		Width: metrics.IconButton, Height: metrics.IconButton, Shape: ui.ShapeCircle,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: icon, IconSize: metrics.IconSmall}},
	}
}

func pluginManagerInstalledTree(r *Registry, h *PanelHost, metrics theme.Metrics) []*ui.Node {
	inner := settingsCardInner(h)
	updates := pluginManagerUpdates(r.pluginStoreSnapshot.Listings)
	var lead []*ui.Node
	if len(updates) > 0 {
		lead = append(lead, &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: inner, Height: metrics.CompactControl, Children: []*ui.Node{
			settingsCardHeading(fmt.Sprintf(cardT(hostT(h), "plugins.updates", "Updates (%d)"), len(updates)), false),
			pluginManagerButton("plugins-update-all", cardT(hostT(h), "plugins.update_all", "Update all"), metrics),
		}})
	}
	var cards []*ui.Node
	if h.pluginManagerError != "" {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: h.pluginManagerError, Tone: ui.ToneError, MaxWidth: inner, Multiline: true})
	}
	// An update applied since, from here or from the store, needs no review.
	h.pluginUpdateAllNeedsConsent = slices.DeleteFunc(h.pluginUpdateAllNeedsConsent, func(key string) bool {
		listing, ok := pluginStoreFind(r.pluginStoreSnapshot.Listings, key)
		return !ok || !listing.UpdateAvailable
	})
	if len(h.pluginUpdateAllNeedsConsent) > 0 {
		lead = append(lead, &ui.Node{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.updates_review", "These updates need review"), TextRole: theme.RoleLabel})
		for _, key := range h.pluginUpdateAllNeedsConsent {
			listing, _ := pluginStoreFind(r.pluginStoreSnapshot.Listings, key)
			name := listing.Entry.LocalizedName(r.pluginsManagerLocale(h))
			if name == "" {
				name = listing.Entry.ID
			}
			lead = append(lead, &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: inner, Height: metrics.CompactControl, Children: []*ui.Node{
				{Kind: ui.KindText, Text: name},
				pluginManagerButton("plugins-review:"+key, cardT(hostT(h), "plugins.review", "Review"), metrics),
			}})
		}
	}
	if len(lead) > 0 {
		cards = append(cards, settingsGroupCard(h, "", lead))
	}
	rows := pluginManagerRows(r)
	var installed []*ui.Node
	if len(rows) >= pluginManagerFilterFrom {
		label := cardT(hostT(h), "plugins.filter", "Filter installed plugins")
		filter := pluginManagerSourceField(h, pluginManagerFilterAction, label)
		filter.Placeholder, filter.Width = label, inner
		installed = append(installed, filter)
		if words := strings.Fields(strings.ToLower(filter.Text)); len(words) > 0 {
			rows = slices.DeleteFunc(rows, func(row pluginManagerRow) bool { return !row.matches(words, r.pluginsManagerLocale(h)) })
			if len(rows) == 0 {
				installed = append(installed, &ui.Node{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.filter_empty", "No installed plugin matches. Try another word, or browse plugins."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: inner, Multiline: true})
			}
		}
	} else if len(rows) == 0 {
		installed = append(installed, &ui.Node{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.empty", "No plugins installed yet. Browse plugins to add one."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	for i, row := range rows {
		if i > 0 {
			installed = append(installed, &ui.Node{Kind: ui.KindSeparator, Width: inner})
		}
		installed = append(installed, pluginManagerInstalledRow(r, h, row, inner, metrics))
	}
	return append(cards, settingsGroupCard(h, cardT(hostT(h), "plugins.tab.installed", "Installed"), installed))
}

const (
	pluginManagerFilterAction = "plugins-filter"
	// pluginManagerFilterFrom is how many plugins make the list long enough
	// to need a filter.
	pluginManagerFilterFrom = 6
)

// matches reports whether every word appears in what the row says about the
// plugin, or in its id.
func (row pluginManagerRow) matches(words []string, locale string) bool {
	texts := []string{row.id, pluginManagerName(row, locale)}
	if row.candidate != nil {
		texts = append(texts, row.candidate.Manifest.Description)
	}
	if row.listing != nil {
		texts = append(texts, row.listing.Entry.LocalizedDescription(locale), pluginSourceLabel(row.listing.Source))
	}
	return settings.MatchWords(words, texts...)
}

func pluginManagerUpdates(listings []store.Listing) []store.Listing {
	seen := map[string]bool{}
	var out []store.Listing
	for _, listing := range listings {
		id := listing.Entry.ID
		if listing.UpdateAvailable && listing.Installed != nil && id != "" && !seen[id] {
			seen[id] = true
			out = append(out, listing)
		}
	}
	return out
}

func pluginManagerRows(r *Registry) []pluginManagerRow {
	byID := map[string]pluginManagerRow{}
	if r.plugins != nil {
		for _, candidate := range r.plugins.discovered().Plugins {
			id := candidate.Manifest.ID
			if id == "" {
				id = candidate.Dir
			}
			copy := candidate
			row := byID[id]
			row.id, row.candidate = id, &copy
			byID[id] = row
		}
	}
	for i := range r.pluginStoreSnapshot.Listings {
		listing := r.pluginStoreSnapshot.Listings[i]
		if listing.Installed == nil && listing.LocalDir == "" {
			continue
		}
		id := listing.Entry.ID
		row := byID[id]
		copy := listing
		row.id, row.listing = id, &copy
		byID[id] = row
	}
	rows := make([]pluginManagerRow, 0, len(byID))
	for _, row := range byID {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b pluginManagerRow) int {
		an, bn := pluginManagerName(a, r.pluginsManagerLocale(nil)), pluginManagerName(b, r.pluginsManagerLocale(nil))
		if order := strings.Compare(strings.ToLower(an), strings.ToLower(bn)); order != 0 {
			return order
		}
		return strings.Compare(a.id, b.id)
	})
	return rows
}

func pluginManagerName(row pluginManagerRow, locale string) string {
	if row.candidate != nil && row.candidate.Manifest.Name != "" {
		return row.candidate.Manifest.Name
	}
	if row.listing != nil && row.listing.Entry.LocalizedName(locale) != "" {
		return row.listing.Entry.LocalizedName(locale)
	}
	// A folder that failed discovery has no manifest to name it, so its row is
	// keyed by its path. The folder's own name is the plugin's id, or starts
	// with it when someone kept a copy beside it.
	return filepath.Base(row.id)
}

// pluginManagerDuplicates are the folders that declare the same plugin, when
// that is why row was rejected.
func pluginManagerDuplicates(row pluginManagerRow) []string {
	var dup plugin.DuplicateError
	if row.candidate != nil && errors.As(row.candidate.Err, &dup) {
		return dup.Dirs
	}
	return nil
}

// homePath shortens a path in the user's home to ~, as they would type it.
func homePath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return path
}

// pluginManagerInstalledRow is one plugin in the settings row anatomy: its
// icon and label column (name, source badge, version, description, Requires,
// provenance) with the row's actions and switch pinned to the end.
func pluginManagerInstalledRow(r *Registry, h *PanelHost, row pluginManagerRow, width int, metrics theme.Metrics) *ui.Node {
	id, name := row.id, pluginManagerName(row, r.pluginsManagerLocale(h))
	version, description, source, provenance := "", "", "local", ""
	var required []string
	if row.candidate != nil {
		version = row.candidate.Manifest.Version
		description = row.candidate.Manifest.Description
		required = row.candidate.Manifest.Requires
		source = string(row.candidate.Source)
	}
	listing := row.listing
	if listing != nil {
		if listing.Installed != nil {
			version = listing.Installed.Version
			source = listing.Installed.Source
		}
		if description == "" {
			description = listing.Entry.LocalizedDescription(r.pluginsManagerLocale(h))
		}
		if len(required) == 0 && listing.Resolution.Release != nil {
			required = listing.Resolution.Release.Requires.Commands
		}
		switch {
		case listing.LocalDir != "" && listing.Installed != nil:
			// Only when it stands in front of a store copy; the badge alone
			// says that a plugin is local.
			provenance = cardT(hostT(h), "plugins.override", "Your local copy is used instead of the store's.")
		case listing.Status == store.StatusUnlisted:
			provenance = "managed, unlisted"
		}
	}
	// A plugin in the user root already reads "Local" on its badge.
	if source == "" {
		source = "local"
	}
	badge := pluginSourceLabel(source)
	versionText := version
	if versionText != "" {
		versionText = "v" + versionText
	}

	expanded := h.pluginManagerExpanded[id]
	progress := r.pluginOps[id]

	// The row keeps what needs an answer: an update, a failure, an approval,
	// and the switch. The rest folds away under one button, because a line of
	// near-identical symbols made every plugin look like it needed attention.
	var actions []*ui.Node
	switch {
	case progress != "":
		// Nothing else can be asked of a plugin while the store works on it.
		actions = append(actions, &ui.Node{Kind: ui.KindText, Text: progress, TextRole: theme.RoleCaption, Tone: ui.ToneAccent, Role: "status"})
	case listing != nil && listing.UpdateAvailable:
		release := listing.Entry.Version
		if listing.Resolution.Release != nil {
			release = listing.Resolution.Release.Version
		}
		update := pluginManagerButton("plugins-update:"+id, fmt.Sprintf(cardT(hostT(h), "plugins.update_to", "Update to v%s"), release), metrics)
		update.Fill = ui.FillAccent
		actions = append(actions, update)
	}
	var status plugin.Status
	if row.candidate != nil && r.plugins != nil {
		status = r.plugins.status(id)
	}
	failing := row.candidate != nil && (row.candidate.Err != nil || status.Failure != "" ||
		status.State == plugin.StateFailed || status.State == plugin.StateDegraded || status.State == plugin.StateIncompatible)
	if failing && progress == "" {
		actions = append(actions, pluginManagerIconButton("plugin-retry:"+id, h.sayf("Retry %s", name), "refresh", metrics))
	}
	consent := pluginConsentLine(h, status.Consent)
	if consent.ask && progress == "" {
		actions = append(actions, pluginManagerButton("plugins-approve:"+id, cardT(hostT(h), "plugins.approve", "Approve"), metrics))
	}
	actions = append(actions, pluginManagerExpander(h, row, name, expanded, metrics))
	canToggle := listing != nil && listing.Installed != nil
	if row.candidate != nil && row.candidate.Err == nil {
		canToggle = true
	}
	if canToggle {
		value := 0.0
		if slices.Contains(r.cfg.Plugins.Enabled, id) {
			value = 1
		}
		actions = append(actions, &ui.Node{Kind: ui.KindToggle, Value: value, Action: "plugin-enable:" + id,
			Name: fmt.Sprintf(cardT(hostT(h), "plugins.enable", "Enable %s"), name), Role: "switch", Focusable: true})
	}
	// The actions are measured, not estimated: a guess that ran short at
	// 1.92 left the label column narrower than the tree built for it. When
	// they would leave the label less than a third of the row, they take a
	// line of their own under it.
	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS, Height: metrics.CompactControl, Children: actions}
	trailingW, _, err := ui.Measure(trailing, h.measureText())
	if err != nil {
		trailingW = width
	}
	lead0 := metrics.IconNormal + theme.MarginM
	labelW := width - lead0 - trailingW - theme.MarginL
	actionsBelow := labelW < width/3
	if actionsBelow {
		labelW = width - lead0
	}
	labelW = max(labelW, 1)

	// Name, source badge and version flow in the label column, each bounded
	// by it: a long name beside a long source name wraps instead of failing
	// the row.
	headingParts := []*ui.Node{
		{Kind: ui.KindText, Text: name, TextRole: theme.RoleLabel, MaxWidth: labelW},
		pluginSourceBadge(h.say(badge), labelW),
	}
	if status.Boundary == plugin.BoundaryLimited || status.Boundary == plugin.BoundaryNoLandlock {
		headingParts = append(headingParts, pluginStoreTag(cardT(hostT(h), "plugins.unconfined_badge", "Full access"), ui.FillContainerHighest, labelW))
	}
	if versionText != "" {
		headingParts = append(headingParts, &ui.Node{Kind: ui.KindText, Text: versionText, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: labelW})
	}
	heading := h.flowRows(headingParts, labelW, theme.MarginS)
	label := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Width: labelW, Children: []*ui.Node{heading}}
	if description != "" {
		label.Children = append(label.Children, h.wrappedText(description, theme.RoleCaption, ui.ToneSubtle, labelW, 2))
	}
	// Said on the folded row: a missing command, an unusual origin, and any
	// approval or boundary that is not the ordinary confined one.
	if missing := (plugin.Manifest{Requires: required}).MissingCommands(); len(missing) > 0 {
		label.Children = append(label.Children, h.wrappedText(
			fmt.Sprintf(cardT(hostT(h), "plugins.missing", "Needs %s, which is not installed."), strings.Join(missing, ", ")),
			theme.RoleCaption, ui.ToneError, labelW, 0))
	}
	if provenance != "" {
		label.Children = append(label.Children, &ui.Node{Kind: ui.KindText, Text: provenance, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle})
	}
	var details []string
	if len(required) > 0 {
		details = append(details, fmt.Sprintf(cardT(hostT(h), "plugins.requires", "Requires: %s"), strings.Join(required, ", ")))
	}
	if consent.text != "" {
		if status.Consent.State == plugin.ConsentApproved {
			details = append(details, consent.text)
		} else {
			label.Children = append(label.Children, h.wrappedText(consent.text, theme.RoleCaption, consent.tone, labelW, 0))
		}
	}
	signalAny := row.candidate != nil && row.candidate.Manifest.Filesystem != nil && row.candidate.Manifest.Filesystem.SignalAny
	if boundary := pluginBoundaryLine(h, status.Boundary, signalAny); boundary != "" {
		// What the boundary allows is a particular, under the fold. That there
		// is none stays on the row, as a badge rather than the same sentence
		// on every plugin.
		details = append(details, boundary)
	}
	if failing {
		detail := status.Failure
		if row.candidate.Err != nil {
			detail = row.candidate.Err.Error()
		}
		if dirs := pluginManagerDuplicates(row); len(dirs) > 0 {
			detail = cardT(hostT(h), "plugins.duplicate", "This plugin is installed more than once, so no copy runs. Delete the folders you do not want:")
			for _, dir := range dirs {
				detail += "\n" + homePath(dir)
			}
		}
		for _, line := range strings.Split(detail, "\n") {
			if line != "" {
				label.Children = append(label.Children, h.wrappedText(line, theme.RoleCaption, ui.ToneError, labelW, 0))
			}
		}
		if tail := pluginStderrTail(status.Stderr, 3); tail != "" {
			label.Children = append(label.Children, &ui.Node{Kind: ui.KindText, Text: tail, TextRole: theme.RoleCaption, Tone: ui.ToneError, MaxWidth: labelW, Multiline: true})
		}
	}
	if listing != nil && listing.Err != nil {
		label.Children = append(label.Children, &ui.Node{Kind: ui.KindText, Text: listing.Err.Error(), TextRole: theme.RoleCaption, Tone: ui.ToneError, MaxWidth: labelW, Multiline: true})
	}
	lead := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: "extension", IconSize: metrics.IconNormal},
		label,
	}}
	children := []*ui.Node{{Kind: ui.KindRow, PinEnd: true, Width: width, Children: []*ui.Node{lead, trailing}}}
	if actionsBelow {
		children = []*ui.Node{lead, h.flowRows(actions, width, theme.MarginXS)}
	}
	if expanded {
		if row.candidate != nil {
			values := pluginSettingValues(r, id, row.candidate.Manifest.Settings)
			for _, setting := range row.candidate.Manifest.Settings {
				if plugin.SettingVisible(setting, values) {
					children = append(children, pluginSettingRow(r, h, id, setting))
				}
			}
		}
		for _, line := range details {
			children = append(children, h.wrappedText(line, theme.RoleCaption, ui.ToneSubtle, width, 0))
		}
		if listing != nil && listing.Installed != nil && progress == "" && h.pluginManagerRemoveConfirm != id {
			var manage []*ui.Node
			if previous := listing.Installed.Previous; previous != nil {
				manage = append(manage, pluginManagerButton("plugins-rollback:"+id, fmt.Sprintf(cardT(hostT(h), "plugins.rollback_to", "Roll back to v%s"), previous.Version), metrics))
			}
			remove := pluginManagerButton("plugins-remove:"+id, cardT(hostT(h), "plugins.remove", "Remove"), metrics)
			remove.Name = fmt.Sprintf(cardT(hostT(h), "plugins.remove_name", "Remove %s"), name)
			manage = append(manage, remove)
			children = append(children, h.flowRows(manage, width, theme.MarginXS))
		}
	}
	if listing != nil && listing.Installed != nil && h.pluginManagerRemoveConfirm == id {
		children = append(children, pluginManagerConfirmRow(h,
			fmt.Sprintf(cardT(hostT(h), "plugins.remove_confirm", "Remove %s? Its settings and enabled state are kept."), name),
			"plugins-remove-cancel", "plugins-remove-confirm:"+id, width, metrics))
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginS, Children: children}
}

// pluginManagerExpander folds a plugin's settings and particulars in and out.
// It names what is inside, so a plugin with settings can be told from one
// without before it is opened.
func pluginManagerExpander(h *PanelHost, row pluginManagerRow, name string, expanded bool, metrics theme.Metrics) *ui.Node {
	label, icon := cardT(hostT(h), "plugins.details", "Details"), "chevron_right"
	if row.candidate != nil && len(row.candidate.Manifest.Settings) > 0 {
		label = cardT(hostT(h), "section.Settings", "Settings")
	}
	if expanded {
		icon = "expand_more"
	}
	n := pluginManagerButton("plugins-settings:"+row.id, "", metrics)
	n.Name = name + ": " + label
	n.Children = []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{
		{Kind: ui.KindText, Text: label},
		{Kind: ui.KindIcon, Icon: icon, IconSize: metrics.IconSmall},
	}}}
	return n
}

// pluginManagerConfirmRow asks about a removal in place, Cancel first.
func pluginManagerConfirmRow(h *PanelHost, question, cancel, confirm string, width int, metrics theme.Metrics) *ui.Node {
	buttons := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{
		pluginManagerButton(cancel, cardT(hostT(h), "common.cancel", "Cancel"), metrics),
		pluginManagerDestructive(confirm, cardT(hostT(h), "plugins.remove", "Remove"), metrics),
	}}
	buttonsW, _, err := ui.Measure(buttons, h.measureText())
	if err != nil {
		buttonsW = width / 2
	}
	return &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: width, Children: []*ui.Node{
		h.wrappedText(question, theme.RoleCaption, ui.ToneNormal, max(width-buttonsW-theme.MarginL, 1), 0),
		buttons,
	}}
}

// pluginConsentRow is what a manager row says about a copy's approval.
type pluginConsentRow struct {
	text string
	tone ui.Tone
	ask  bool
}

// pluginConsentLine states where a copy stands against its approval. An
// approved copy names the digest it was approved at; a changed or unrecorded
// one says what that means for it and offers to approve it as it is now.
func pluginConsentLine(h *PanelHost, v plugin.ConsentVerdict) pluginConsentRow {
	switch v.State {
	case plugin.ConsentApproved:
		return pluginConsentRow{text: fmt.Sprintf(cardT(hostT(h), "plugins.consent_approved", "Approved at %s"), digestPrefix(v.Digest)), tone: ui.ToneSubtle}
	case plugin.ConsentChanged:
		return pluginConsentRow{text: cardT(hostT(h), "plugins.consent_changed",
			"Changed since you approved it. It runs without its capabilities until you approve it again."), tone: ui.ToneError, ask: true}
	case plugin.ConsentLegacy:
		return pluginConsentRow{text: cardT(hostT(h), "plugins.consent_legacy",
			"Approved before approvals covered every file in a plugin. Approve its current contents to cover them all."), tone: ui.ToneSubtle, ask: true}
	case plugin.ConsentUnreadable:
		return pluginConsentRow{text: cardT(hostT(h), "plugins.consent_unreadable",
			"Your plugin approvals file could not be read, so this plugin runs without its capabilities. Repair or remove consent.json in the plugins folder."), tone: ui.ToneError}
	case plugin.ConsentUnrecorded:
		return pluginConsentRow{text: cardT(hostT(h), "plugins.consent_unrecorded",
			"This plugin was enabled before approvals were recorded. Approve its current contents to keep it enabled."), tone: ui.ToneSubtle, ask: true}
	}
	return pluginConsentRow{}
}

// pluginBoundaryLine states what a running plugin is held inside, in the
// words the consent card uses; a plugin started without the launcher says
// nothing, because nothing was applied to it. It never claims more than the
// kernel enforces: below the socket right a declared plugin can still reach
// the session and start programs outside its boundary through it.
func pluginBoundaryLine(h *PanelHost, b plugin.Boundary, signalAny bool) string {
	tr := hostT(h)
	signals := " " + cardT(tr, "plugins.boundary_signals", "It can also signal your other programs.")
	filesOnly := cardT(tr, "plugins.boundary_files_only", "Its own files are confined, but it can still reach your session (the compositor and session services) and start programs through them. Network access is not restricted.")
	switch b {
	case plugin.BoundaryConfined:
		line := cardT(tr, "plugins.boundary_confined", "Confined to its own files and the paths and sockets it declared. Network access is not restricted.")
		if signalAny {
			line += signals
		}
		return line
	case plugin.BoundaryFilesOnly:
		if signalAny {
			return filesOnly + signals
		}
		return filesOnly
	case plugin.BoundaryFilesUnscoped:
		return filesOnly + signals
	case plugin.BoundaryLimited:
		return cardT(tr, "plugins.boundary_limited", "Unconfined: it runs as your user with full file and network access.")
	case plugin.BoundaryNoLandlock:
		return cardT(tr, "plugins.boundary_no_landlock", "This kernel provides no filesystem confinement, so it runs with full file and network access.")
	}
	return ""
}

// digestPrefix is the short form of a content digest a person can compare.
func digestPrefix(digest string) string {
	digest = strings.TrimPrefix(digest, plugin.TreeDigestPrefix)
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

// approvePluginLocked records a copy as it is now, then restarts it so the
// next start holds the capabilities the approval restores. The store's worker
// does the file work; nothing here waits on it under Registry.mu.
func (r *Registry) approvePluginLocked(h *PanelHost, id string) {
	if r.pluginStore == nil || r.plugins == nil {
		h.pluginManagerError = "plugin store unavailable"
		r.rebuildPanel(h)
		return
	}
	c, ok := r.plugins.discovered().Lookup(id)
	if !ok {
		h.pluginManagerError = fmt.Sprintf("plugin %s is not installed", id)
		r.rebuildPanel(h)
		return
	}
	plugins := r.plugins
	r.startPluginOpLocked(h, id, cardT(hostT(h), "plugins.approving", "Approving…"), func() (<-chan error, error) {
		return r.pluginStore.Approve(c.Source, id)
	}, func() error { return plugins.retry(id) })
}

// startPluginOpLocked queues one store operation on a plugin and shows text on
// its row until the worker is done, so a slow download is not met with a
// second press. Each step in then runs after a success, off Registry.mu. The
// progress is the registry's: the operation outlives the panel that asked.
func (r *Registry) startPluginOpLocked(h *PanelHost, id, text string, start func() (<-chan error, error), then ...func() error) {
	if r.pluginOps[id] != "" {
		return
	}
	done, err := start()
	if err != nil {
		h.pluginManagerError = err.Error()
		r.rebuildPanel(h)
		return
	}
	if r.pluginOps == nil {
		r.pluginOps = map[string]string{}
	}
	r.pluginOps[id] = text
	r.rebuildPanel(h)
	go func() {
		var err error
		select {
		case err = <-done:
		case <-r.closed:
			return
		}
		for _, step := range then {
			if err == nil {
				err = step()
			}
		}
		r.mu.Lock()
		delete(r.pluginOps, id)
		current := r.panelHosts[PanelSettings]
		if current == nil {
			r.mu.Unlock()
			return
		}
		// The worker publishes a store failure on the plugin's own row.
		if listing, ok := pluginStoreListingForID(r.pluginStoreSnapshot.Listings, id); err != nil && (!ok || listing.Err == nil) {
			current.pluginManagerError = err.Error()
		}
		r.rebuildPanel(current)
		output, surface := current.output, panelSurfaceID(current.id)
		r.mu.Unlock()
		r.publishSurface(output, surface)
	}()
}

// pluginStderrTail is the last lines a failing plugin wrote, so a noisy
// process cannot push the rest of the page out of reach.
func pluginStderrTail(stderr []byte, lines int) string {
	text := strings.TrimRight(string(stderr), "\n")
	if text == "" {
		return ""
	}
	all := strings.Split(text, "\n")
	return strings.Join(all[max(len(all)-lines, 0):], "\n")
}

func pluginManagerDestructive(action, label string, metrics theme.Metrics) *ui.Node {
	n := pluginManagerButton(action, label, metrics)
	n.Fill = ui.FillErrorContainer
	return n
}

// pluginSourceLabel names a source the way both the store and Settings do.
func pluginSourceLabel(source string) string {
	switch source {
	case "sysc":
		return "Official"
	case "community":
		return "Community"
	case "", "user":
		return "Local"
	}
	return source
}

func pluginSourceBadge(label string, maxWidth int) *ui.Node {
	return pluginStoreTag(label, ui.FillSoft, maxWidth)
}

func pluginManagerSourcesTree(r *Registry, h *PanelHost, metrics theme.Metrics) []*ui.Node {
	inner := settingsCardInner(h)
	stateByName := make(map[string]store.SourceState, len(r.pluginStoreSnapshot.Sources))
	for _, state := range r.pluginStoreSnapshot.Sources {
		stateByName[state.Name] = state
	}
	sources := r.cfg.Plugins.EffectiveSources()
	rows := []*ui.Node{{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.sources_hint1", "Lower sources override higher ones when they offer the same plugin."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: inner, Multiline: true}}
	for _, source := range sources {
		rows = append(rows, pluginManagerSourceRow(h, source, stateByName[source.Name], inner, metrics))
		if h.pluginSourceRemoveConfirm == source.Name {
			rows = append(rows, pluginManagerConfirmRow(h,
				fmt.Sprintf(cardT(hostT(h), "plugins.source_remove_confirm", "Remove %s? Plugins installed from it stay, without further updates."), pluginSourceLabel(source.Name)),
				"plugins-source-remove-cancel", "plugins-source-remove-confirm:"+source.Name, inner, metrics))
		}
	}
	if h.pluginManagerError != "" {
		rows = append(rows, &ui.Node{Kind: ui.KindText, Text: h.pluginManagerError, Tone: ui.ToneError, MaxWidth: inner, Multiline: true})
	}
	rows = append(rows, &ui.Node{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.sources_hint2", "The same plugin offered by two sources appears once per source."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: inner, Multiline: true})

	fieldW := max((inner-theme.MarginS*2-settingsControlWidth(h)/2)/2, 1)
	name := pluginManagerSourceField(h, "plugins-source-name", cardT(hostT(h), "plugins.source_name", "Source name"))
	name.Width = fieldW
	url := pluginManagerSourceField(h, "plugins-source-url", cardT(hostT(h), "plugins.source_url", "Repository URL"))
	url.Width = fieldW
	add := []*ui.Node{
		{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.source_git_hint", "Any git repository with a catalog.json at its root."), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		{Kind: ui.KindRow, PinEnd: true, Width: inner, Children: []*ui.Node{
			{Kind: ui.KindRow, Gap: theme.MarginS, Children: []*ui.Node{name, url}},
			pluginManagerButton("plugins-source-add", cardT(hostT(h), "plugins.add_source", "Add source"), metrics),
		}},
	}
	if h.pluginSourceAddError != "" {
		add = append(add, h.wrappedText(h.pluginSourceAddError, theme.RoleCaption, ui.ToneError, inner, 0))
	}
	if h.pluginManagerSourceWarning {
		add = append(add, &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillContainerHighest, Shape: ui.ShapeMedium, Padding: metrics.CardPadding, Width: inner, Children: []*ui.Node{
			{Kind: ui.KindColumn, Gap: theme.MarginS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: h.say("Review source permissions"), TextRole: theme.RoleLabel, Tone: ui.ToneError},
				{Kind: ui.KindText, Text: h.say("Plugins from this source run as your user with full file and network access."), MaxWidth: inner - 2*metrics.CardPadding, Multiline: true},
				{Kind: ui.KindRow, PinEnd: true, Width: inner - 2*metrics.CardPadding, Height: metrics.CompactControl, Children: []*ui.Node{
					{Kind: ui.KindText, Text: ""},
					{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{
						pluginManagerButton("plugins-source-cancel", cardT(hostT(h), "common.cancel", "Cancel"), metrics),
						pluginManagerDestructive("plugins-source-confirm", cardT(hostT(h), "plugins.confirm", "Confirm"), metrics),
					}},
				}},
			}},
		}})
	}

	suggested := &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: inner, Height: metrics.StandardControl, Children: []*ui.Node{
		{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: h.say("Community catalog"), Tone: ui.ToneSubtle},
			{Kind: ui.KindText, Text: h.say("Third-party plugins reviewed by pull request"), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		}},
		{Kind: ui.KindText, Text: cardT(hostT(h), "plugins.not_published", "Not published yet"), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
	}}
	local := &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: inner, Height: metrics.StandardControl, Children: []*ui.Node{
		{Kind: ui.KindText, Text: pluginDirectoryLabel(r), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		pluginManagerButton("plugin-rescan", h.say("Rescan"), metrics),
	}}
	return []*ui.Node{
		settingsGroupCard(h, cardT(hostT(h), "plugins.tab.sources", "Sources"), rows),
		settingsGroupCard(h, cardT(hostT(h), "plugins.add_source", "Add source"), add),
		settingsGroupCard(h, cardT(hostT(h), "plugins.suggested", "Suggested"), []*ui.Node{suggested}),
		settingsGroupCard(h, cardT(hostT(h), "plugins.local_directory", "Local plugin directory"), []*ui.Node{local}),
	}
}

func pluginManagerSourceField(h *PanelHost, action, label string) *ui.Node {
	if h.fields == nil {
		h.fields = map[string]*ui.Field{}
	}
	field := h.fields[action]
	if field == nil {
		field = ui.NewField("")
		h.fields[action] = field
	}
	n := field.Node(label)
	n.Action = action
	n.Width = settingsControlWidth(h)
	settingsFieldInset(h, n)
	return n
}

func pluginManagerSourceRow(h *PanelHost, source config.PluginSource, state store.SourceState, width int, metrics theme.Metrics) *ui.Node {
	name := pluginSourceLabel(source.Name)
	kind := cardT(hostT(h), "plugins.kind.git", "Git")
	if strings.HasPrefix(source.URL, "file:") {
		kind = cardT(hostT(h), "plugins.kind.path", "Path")
	}
	status := cardT(hostT(h), "plugins.not_fetched", "Not fetched yet")
	tone := ui.ToneSubtle
	if !state.FetchedAt.IsZero() {
		status = fmt.Sprintf(cardT(hostT(h), "plugins.source_status", "%d plugins · last fetched %s"), state.Plugins, state.FetchedAt.Local().Format("2006-01-02 15:04"))
	}
	if state.Err != nil {
		tone = ui.ToneError
		if state.FetchedAt.IsZero() {
			status = "Error: " + state.Err.Error()
		} else {
			status = fmt.Sprintf("%d plugins · Stale: %s", state.Plugins, state.Err.Error())
		}
	}
	value := 0.0
	if source.Enabled {
		value = 1
	}
	actions := []*ui.Node{pluginManagerIconButton("plugins-source-refresh:"+source.Name, h.sayf("Refresh %s", name), "refresh", metrics)}
	if source.Name != "sysc" {
		actions = append(actions, pluginManagerIconButton("plugins-source-remove:"+source.Name, fmt.Sprintf(cardT(hostT(h), "plugins.remove_name", "Remove %s"), name), "delete", metrics))
	}
	actions = append(actions, &ui.Node{Kind: ui.KindToggle, Value: value, Action: "plugins-source-toggle:" + source.Name,
		Name: fmt.Sprintf(cardT(hostT(h), "plugins.enable", "Enable %s"), name), Role: "switch", Focusable: true})
	trailing := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS, Height: metrics.CompactControl, Children: actions}
	trailingW, _, err := ui.Measure(trailing, h.measureText())
	if err != nil {
		trailingW = width / 2
	}
	labelW := max(width-trailingW-theme.MarginL, 1)
	return &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: width, Children: []*ui.Node{
		{Kind: ui.KindColumn, Gap: theme.MarginXXS, Width: labelW, Children: []*ui.Node{
			{Kind: ui.KindText, Text: name, TextRole: theme.RoleLabel},
			{Kind: ui.KindText, Text: kind + " · " + source.URL, TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: labelW},
			{Kind: ui.KindText, Text: status, TextRole: theme.RoleCaption, Tone: tone, MaxWidth: labelW},
		}},
		trailing,
	}}
}

func (r *Registry) handlePluginManager(h *PanelHost, n *ui.Node) bool {
	if n == nil {
		return false
	}
	action := n.Action
	if strings.HasPrefix(action, "plugin") {
		// An error is about the last thing asked for, not everything after.
		h.pluginManagerError = ""
	}
	switch action {
	case "plugins-tab:installed":
		h.pluginManagerTab = "installed"
		h.pluginManagerError = ""
		r.rebuildPanel(h)
		return true
	case "plugins-tab:sources":
		h.pluginManagerTab = "sources"
		h.pluginManagerError, h.pluginSourceAddError = "", ""
		r.rebuildPanel(h)
		return true
	case "plugins-browse":
		r.openPluginStoreLocked(h, "", "")
		return true
	case "plugins-source-add":
		// Checked first: a warning about a source that cannot be added is a
		// question with no right answer.
		if _, _, ok := r.checkPluginSourceLocked(h); ok {
			h.pluginManagerSourceWarning = true
			r.rebuildPanel(h)
			h.focusByAction("plugins-source-cancel")
			h.revealFocusedNode()
		}
		return true
	case "plugins-source-confirm":
		r.confirmPluginSourceLocked(h)
		return true
	case "plugins-source-cancel":
		h.pluginManagerSourceWarning = false
		r.rebuildPanel(h)
		h.focusByAction("plugins-source-add")
		return true
	case "plugins-update-all":
		r.updateAllPluginsLocked(h)
		return true
	case "plugins-remove-cancel":
		id := h.pluginManagerRemoveConfirm
		h.pluginManagerRemoveConfirm = ""
		r.rebuildPanel(h)
		h.focusByAction("plugins-remove:" + id)
		return true
	case "plugins-source-remove-cancel":
		name := h.pluginSourceRemoveConfirm
		h.pluginSourceRemoveConfirm = ""
		r.rebuildPanel(h)
		h.focusByAction("plugins-source-remove:" + name)
		return true
	case "plugin-rescan":
		if r.plugins != nil {
			if err := r.plugins.syncEnabledLocked(); err != nil {
				h.pluginManagerError = err.Error()
			}
		}
		r.rebuildPanel(h)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-source-toggle:"); ok {
		enabled := false
		for _, source := range r.cfg.Plugins.EffectiveSources() {
			if source.Name == id {
				enabled = source.Enabled
				break
			}
		}
		r.setPluginSourceEnabledLocked(h, id, !enabled)
		return true
	}
	if _, ok := strings.CutPrefix(action, "plugins-source-refresh:"); ok {
		r.refreshPluginStoreLocked(h)
		return true
	}
	if name, ok := strings.CutPrefix(action, "plugins-source-remove:"); ok {
		h.pluginSourceRemoveConfirm = name
		r.rebuildPanel(h)
		h.focusByAction("plugins-source-remove-cancel")
		h.revealFocusedNode()
		return true
	}
	if name, ok := strings.CutPrefix(action, "plugins-source-remove-confirm:"); ok {
		h.pluginSourceRemoveConfirm = ""
		r.removePluginSourceLocked(h, name)
		return true
	}
	if key, ok := strings.CutPrefix(action, "plugins-review:"); ok {
		if _, found := pluginStoreFind(r.pluginStoreSnapshot.Listings, key); found {
			r.openPluginStoreLocked(h, key, "")
		} else {
			h.pluginManagerError = "plugin listing is no longer available"
			r.rebuildPanel(h)
		}
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-approve:"); ok {
		r.approvePluginLocked(h, id)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-update:"); ok {
		r.updatePluginLocked(h, id)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-rollback:"); ok {
		r.managePluginLocked(h, id, cardT(hostT(h), "plugins.rolling_back", "Rolling back…"), (*store.Store).Rollback)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-remove:"); ok {
		h.pluginManagerRemoveConfirm = id
		r.rebuildPanel(h)
		h.focusByAction("plugins-remove-cancel")
		h.revealFocusedNode()
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-remove-confirm:"); ok {
		h.pluginManagerRemoveConfirm = ""
		r.managePluginLocked(h, id, cardT(hostT(h), "plugins.removing", "Removing…"), (*store.Store).Remove)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugins-settings:"); ok {
		if h.pluginManagerExpanded == nil {
			h.pluginManagerExpanded = map[string]bool{}
		}
		h.pluginManagerExpanded[id] = !h.pluginManagerExpanded[id]
		r.rebuildPanel(h)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugin-retry:"); ok {
		if r.plugins == nil {
			return false
		}
		if err := r.plugins.retryLocked(id); err != nil {
			h.pluginManagerError = err.Error()
		}
		r.rebuildPanel(h)
		return true
	}
	if id, ok := strings.CutPrefix(action, "plugin-enable:"); ok {
		on := !slices.Contains(r.cfg.Plugins.Enabled, id)
		var err error
		if r.plugins != nil {
			err = r.plugins.enableLocked(id, on)
		} else {
			err = r.writePluginsLocked(pluginsWithEnabled(r.cfg.Plugins, id, on))
		}
		if err != nil {
			h.pluginManagerError = err.Error()
		}
		r.rebuildPanel(h)
		return true
	}
	if r.plugins == nil {
		return false
	}
	if rest, ok := strings.CutPrefix(action, "plugin-set-save:"); ok {
		pluginID, key, ok := strings.Cut(rest, ":")
		if !ok || h.fields == nil {
			return false
		}
		f := h.fields[pluginID+"."+key]
		if f == nil {
			return false
		}
		if err := r.plugins.applySettingLocked(pluginID, key, f.Text); err != nil {
			h.pluginManagerError = err.Error()
		}
		r.rebuildPanel(h)
		return true
	}
	if strings.HasPrefix(action, "plugin-set:") {
		pluginID, key, ok := strings.Cut(strings.TrimPrefix(action, "plugin-set:"), ":")
		if !ok {
			return false
		}
		value, ok := pluginSettingValueFromNode(h, n)
		if !ok {
			return false
		}
		if err := r.plugins.applySettingLocked(pluginID, key, value); err != nil {
			h.pluginManagerError = err.Error()
		}
		r.rebuildPanel(h)
		return true
	}
	return false
}

// managePluginLocked runs one of the store's by-id operations on a plugin.
func (r *Registry) managePluginLocked(h *PanelHost, id, text string, run func(*store.Store, string) (<-chan error, error)) {
	if r.pluginStore == nil {
		h.pluginManagerError = "plugin store unavailable"
		r.rebuildPanel(h)
		return
	}
	r.startPluginOpLocked(h, id, text, func() (<-chan error, error) { return run(r.pluginStore, id) })
}

// updatePluginLocked updates one plugin, or, when the update asks for more
// than the installed version has, opens the store at that question.
func (r *Registry) updatePluginLocked(h *PanelHost, id string) {
	if !r.queuePluginUpdateLocked(h, id) {
		return
	}
	listing, ok := pluginStoreListingForID(r.pluginStoreSnapshot.Listings, id)
	if !ok {
		return
	}
	r.openPluginStoreLocked(h, pluginStoreKey(listing), "")
	if storeHost := r.panelHosts[PanelPluginStore]; storeHost != nil {
		storeHost.pluginStoreBeginPrimary(r)
	}
}

// queuePluginUpdateLocked queues an update and reports whether it needs the
// owner's review first.
func (r *Registry) queuePluginUpdateLocked(h *PanelHost, id string) (review bool) {
	r.managePluginLocked(h, id, cardT(hostT(h), "plugins.updating", "Updating…"), func(s *store.Store, id string) (<-chan error, error) {
		done, err := s.Update(id, store.ReleaseRef{}, false)
		review = store.KindOf(err) == store.KindConsent
		return done, err
	})
	if review {
		h.pluginManagerError = ""
	}
	return review
}

func (r *Registry) updateAllPluginsLocked(h *PanelHost) {
	h.pluginUpdateAllNeedsConsent = nil
	var failed []string
	for _, listing := range pluginManagerUpdates(r.pluginStoreSnapshot.Listings) {
		if r.queuePluginUpdateLocked(h, listing.Entry.ID) {
			h.pluginUpdateAllNeedsConsent = append(h.pluginUpdateAllNeedsConsent, pluginStoreKey(listing))
		} else if h.pluginManagerError != "" {
			failed = append(failed, h.pluginManagerError)
			h.pluginManagerError = ""
		}
	}
	h.pluginManagerError = strings.Join(slices.Compact(failed), "\n")
	r.rebuildPanel(h)
}

func pluginStoreListingForID(listings []store.Listing, id string) (store.Listing, bool) {
	for _, listing := range listings {
		if listing.Entry.ID == id && listing.Installed != nil {
			return listing, true
		}
	}
	return store.Listing{}, false
}

func (r *Registry) refreshPluginStoreLocked(h *PanelHost) {
	if r.pluginStore == nil {
		h.pluginManagerError = "plugin store unavailable"
	} else if _, err := r.pluginStore.Refresh(); err != nil {
		h.pluginManagerError = err.Error()
	} else {
		h.pluginManagerError = ""
	}
	r.rebuildPanel(h)
}

// checkPluginSourceLocked reads the Add source fields. A value that cannot be
// used is reported under the fields, with the keyboard on the one to correct.
func (r *Registry) checkPluginSourceLocked(h *PanelHost) (name, sourceURL string, ok bool) {
	if field := h.fields["plugins-source-name"]; field != nil {
		name = strings.TrimSpace(field.Text)
	}
	if field := h.fields["plugins-source-url"]; field != nil {
		sourceURL = strings.TrimSpace(field.Text)
	}
	h.pluginSourceAddError = ""
	bad := "plugins-source-name"
	err := config.ValidatePluginSource(name, config.BuiltinPluginSource.URL)
	if err == nil {
		for _, source := range r.cfg.Plugins.EffectiveSources() {
			if source.Name == name {
				err = fmt.Errorf("source %q already exists", name)
			}
		}
	}
	if err == nil {
		bad, err = "plugins-source-url", config.ValidatePluginSource(name, sourceURL)
	}
	if err == nil {
		return name, sourceURL, true
	}
	h.pluginSourceAddError = err.Error()
	h.pluginManagerSourceWarning = false
	r.rebuildPanel(h)
	h.focusByAction(bad)
	return "", "", false
}

func (r *Registry) confirmPluginSourceLocked(h *PanelHost) {
	name, sourceURL, ok := r.checkPluginSourceLocked(h)
	if !ok {
		return
	}
	next := r.cfg.Plugins.Clone()
	next.Sources = append(next.Sources, config.PluginSource{Name: name, URL: sourceURL, Enabled: true})
	if err := r.writePluginsLocked(next); err != nil {
		h.pluginManagerError = err.Error()
		r.rebuildPanel(h)
		return
	}
	h.pluginManagerError = ""
	h.pluginManagerSourceWarning = false
	for _, key := range []string{"plugins-source-name", "plugins-source-url"} {
		if h.fields[key] != nil {
			h.fields[key].Clear()
		}
	}
	r.refreshPluginStoreLocked(h)
}

func (r *Registry) setPluginSourceEnabledLocked(h *PanelHost, name string, enabled bool) {
	next := r.cfg.Plugins.Clone()
	found := false
	for i := range next.Sources {
		if next.Sources[i].Name == name {
			next.Sources[i].Enabled = enabled
			found = true
			break
		}
	}
	if !found && name == config.BuiltinPluginSource.Name {
		next.Sources = append(next.Sources, config.PluginSource{Name: name, Enabled: enabled})
		found = true
	}
	if !found {
		h.pluginManagerError = "source is no longer configured"
		r.rebuildPanel(h)
		return
	}
	if err := r.writePluginsLocked(next); err != nil {
		h.pluginManagerError = err.Error()
		r.rebuildPanel(h)
		return
	}
	h.pluginManagerError = ""
	r.refreshPluginStoreLocked(h)
}

func (r *Registry) removePluginSourceLocked(h *PanelHost, name string) {
	if name == config.BuiltinPluginSource.Name {
		return
	}
	next := r.cfg.Plugins.Clone()
	filtered := next.Sources[:0]
	for _, source := range next.Sources {
		if source.Name != name {
			filtered = append(filtered, source)
		}
	}
	next.Sources = filtered
	if err := r.writePluginsLocked(next); err != nil {
		h.pluginManagerError = err.Error()
		r.rebuildPanel(h)
		return
	}
	h.pluginManagerError = ""
	r.refreshPluginStoreLocked(h)
}

func (r *Registry) pluginsManagerLocale(h *PanelHost) string {
	if h != nil {
		return settingsLocale(h)
	}
	return i18n.Resolve(r.cfg.Session.Language)
}

// showInstalledPlugin opens Settings at one plugin with its details unfolded.
// Registry.mu is held.
func (h *PanelHost) showInstalledPlugin(r *Registry, id string) {
	h.pluginManagerTab = "installed"
	if h.pluginManagerExpanded == nil {
		h.pluginManagerExpanded = map[string]bool{}
	}
	h.pluginManagerExpanded[id] = true
	delete(h.fields, pluginManagerFilterAction)
	h.showSettingsSection(r, "Plugins")
	if h.focusByAction("plugins-settings:" + id) {
		h.revealFocusedNode()
	}
}
