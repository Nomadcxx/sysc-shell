package shell

import "github.com/Nomadcxx/sysc-shell/internal/ui"

// Scroll keys for the bodies that had none. A key is what lets an offset
// cross a rebuild, and several of these panels rebuild on every sample pass.
const (
	ccNotificationsScrollKey = "control-centre-notifications"
	audioScrollKey           = "audio-body"
	bluetoothScrollKey       = "bluetooth-body"
	networkScrollKey         = "network-body"
	notificationsScrollKey   = "notifications-body"
	pluginSettingsScrollKey  = "plugin-settings-body"
)

// carriedScrollKeys are the scrolls whose offset lives only in the tree.
// Settings, onboarding and the store keep theirs on the host.
var carriedScrollKeys = []string{
	controlCentreViewportKey, ccNotificationsScrollKey, audioScrollKey, bluetoothScrollKey,
	networkScrollKey, notificationsScrollKey, pluginSettingsScrollKey,
	weatherBodyKey, weatherHoursKey,
}

// panelGesture is what the pointer is part-way through when a tree is
// replaced. Data arrives while a button is held, so a rebuild must not end a
// click or a drag whose control is still there.
type panelGesture struct {
	pressed       *ui.Node
	slider        *ui.Node
	sliderDragged bool
	scroll        *ui.Node
	strip         stripDrag
	field         *ui.Field
	section       string
	scrolls       map[string]int
}

func (h *PanelHost) takeGesture() panelGesture {
	g := panelGesture{
		slider: h.sliderDrag, sliderDragged: h.sliderDragged, scroll: h.scrollDrag, strip: h.stripDrag, field: h.fieldDrag,
		section: h.builtSection, scrolls: map[string]int{},
	}
	if h.pressed != "" {
		for _, n := range h.focus {
			if n != nil && n.StableKey() == h.pressed {
				g.pressed = n
				break
			}
		}
	}
	for _, key := range carriedScrollKeys {
		if s := keyedScroll(h.root, key); s != nil && s.ScrollOffset > 0 {
			g.scrolls[key] = s.ScrollOffset
		}
	}
	if h.id == PanelPlugin {
		noteKeyedScrolls(h.root, g.scrolls)
	}
	h.sliderDrag, h.scrollDrag, h.fieldDrag = nil, nil, nil
	h.sliderDragged = false
	h.stripDrag = stripDrag{}
	h.drag.Cancel()
	h.pressed = ""
	h.pointer.setPress("")
	return g
}

// noteKeyedScrolls records every scroll a plugin gave a key, since the shell
// cannot list a plugin's keys ahead of time.
func noteKeyedScrolls(n *ui.Node, offsets map[string]int) {
	if n == nil {
		return
	}
	if n.Kind == ui.KindScroll && n.Key != "" && n.ScrollOffset > 0 {
		offsets[n.Key] = n.ScrollOffset
	}
	for _, c := range n.Children {
		noteKeyedScrolls(c, offsets)
	}
}

// restoreScrolls runs before layout, which clamps an offset the new content
// is too short for. A different section starts at its top.
func (h *PanelHost) restoreScrolls(g panelGesture) {
	h.builtSection = h.section
	if g.section != h.section {
		return
	}
	for key, offset := range g.scrolls {
		if s := keyedScroll(h.root, key); s != nil && s.ScrollOffset == 0 {
			s.ScrollOffset = offset
		}
	}
}

// restoreGesture hands the gesture to the same control in the new tree. The
// name and action must match as well as the key: a press on a button that has
// come to say something else is not a press on the new one.
func (h *PanelHost) restoreGesture(g panelGesture) {
	if n := h.sameControl(g.pressed); n != nil {
		h.pressed = n.StableKey()
		h.pointer.setPress(h.pressed)
	}
	if n := h.sameControl(g.slider); n != nil {
		n.Value = min(max(g.slider.Value, n.Min), n.Max)
		h.sliderDrag, h.sliderDragged = n, g.sliderDragged
	}
	if g.scroll != nil && g.scroll.Key != "" {
		h.scrollDrag = keyedScroll(h.root, g.scroll.Key)
	}
	if g.strip.node != nil {
		if n := keyedScroll(h.root, g.strip.node.Key); n != nil {
			h.stripDrag = stripDrag{node: n, x: g.strip.x, offset: g.strip.offset}
		}
	}
	if g.field != nil && h.fieldFor(h.focused()) == g.field {
		h.fieldDrag = g.field
	}
}

func (h *PanelHost) sameControl(old *ui.Node) *ui.Node {
	if old == nil || old.StableKey() == "" {
		return nil
	}
	for _, n := range h.focus {
		if n != nil && n.StableKey() == old.StableKey() && n.Kind == old.Kind &&
			n.Name == old.Name && n.Action == old.Action && !n.State.Has(ui.StateDisabled) {
			return n
		}
	}
	return nil
}
