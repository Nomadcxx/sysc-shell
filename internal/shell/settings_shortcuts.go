package shell

import (
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/services/shortcuts"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

const (
	shortcutsSection      = "Shortcuts"
	shortcutsForgetAction = "shortcuts-forget:"
)

// shortcutStore reads and changes what apps were allowed; it serves nothing.
func (r *Registry) shortcutStore() *shortcuts.Provider {
	return shortcuts.New(shortcuts.Options{StatePath: r.shortcutsPath})
}

// shortcutsSettingsTree lists the apps that may use global shortcuts, each
// with its keys and a way to take them back.
func shortcutsSettingsTree(r *Registry, h *PanelHost) *ui.Node {
	m := h.metrics()
	var allowed []shortcuts.AppShortcuts
	if r != nil {
		allowed = r.shortcutStore().Allowed()
	}
	note := "These apps can use their keys in every window. An app you remove has to ask again; keys it already holds work until it closes."
	if len(allowed) == 0 {
		note = "No app has global shortcuts. When one asks for some, a window lets you choose, and it is listed here."
	}
	lead := settingsGroupCard(h, "Allowed apps", []*ui.Node{
		{Kind: ui.KindText, Text: h.say(note), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
	})
	cards := []*ui.Node{lead}
	width := settingsCardInner(h)
	for _, app := range allowed {
		name := shortcuts.Showable(desktopEntryValue(app.App, "Name"))
		if name == "" {
			name = shortcuts.Showable(app.App)
		}
		icon := &ui.Node{Kind: ui.KindIcon, Icon: "keyboard", IconSize: m.IconNormal}
		if image := r.lookupNotifyIcon(desktopEntryIcon(app.App)); image != nil {
			icon = &ui.Node{Kind: ui.KindImage, Image: image, ImageSize: m.IconNormal}
		}
		remove := &ui.Node{
			Kind: ui.KindButton, Text: h.say("Remove"), Action: shortcutsForgetAction + app.App,
			Name: h.say("Remove") + " " + name, Role: "button", Focusable: true,
			Height: m.CompactControl, Padding: m.ButtonPadding, Fill: ui.FillOutline, Shape: ui.ShapeMedium,
		}
		rows := []*ui.Node{{Kind: ui.KindRow, PinEnd: true, Width: width, Height: m.CompactControl, Children: []*ui.Node{
			{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{icon, {Kind: ui.KindText, Text: name, TextRole: theme.RoleLabel, MaxWidth: width / 2}}},
			remove,
		}}}
		for _, s := range app.Shortcuts {
			key := shortcuts.Label(s.Key)
			if key == "" {
				key = h.say("Not set")
			}
			rows = append(rows, &ui.Node{Kind: ui.KindRow, PinEnd: true, Width: width, Children: []*ui.Node{
				{Kind: ui.KindText, Text: s.Description, MaxWidth: width * 3 / 5},
				{Kind: ui.KindText, Text: key, TextRole: theme.RoleMono, MaxWidth: width / 3},
			}})
		}
		cards = append(cards, settingsGroupCard(h, "", rows))
	}
	return settingsBody(h, theme.MarginL, cards...)
}

// forgetShortcuts takes an app's keys back. Caller holds r.mu.
func (h *PanelHost) forgetShortcuts(r *Registry, action string) {
	h.errLabel = ""
	if r.shortcutStore().Forget(strings.TrimPrefix(action, shortcutsForgetAction)) != nil {
		h.errLabel = h.say("Couldn’t remove those shortcuts.")
	}
	r.rebuildPanel(h)
}
