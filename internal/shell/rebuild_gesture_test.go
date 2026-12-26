package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// openRebuildPanel opens a configured panel and returns its input handler.
func openRebuildPanel(t *testing.T, id PanelID) (*Registry, *PanelHost, func(wayland.Event) bool) {
	t.Helper()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	panel := drainAux(t, reg, 2)[1].Open
	if err := panel.Callbacks.Configure(int(panel.Width), int(panel.Height), 120); err != nil {
		t.Fatal(err)
	}
	h := reg.panelHosts[id]
	settleHostAnimation(reg, h)
	return reg, h, h.handle(reg)
}

func rebuildLocked(reg *Registry, h *PanelHost, change func()) {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	change()
	reg.rebuildPanel(h)
}

// The dashboard is rebuilt by every sample pass, so a click whose press and
// release straddle one must still land.
func TestSampleTickKeepsAClickInProgress(t *testing.T) {
	reg, h, handle := openRebuildPanel(t, PanelControlCenter)
	rebuildLocked(reg, h, func() { reg.sample = assetSample() })
	tab := pluginStoreFindAction(h.root, "section:weather")
	x, y := float64(tab.Bounds.X+tab.Bounds.W/2), float64(tab.Bounds.Y+tab.Bounds.H/2)
	handle(wayland.Event{Kind: wayland.EventPointerPress, Button: btnLeft, X: x, Y: y})
	reg.UpdateMetrics(assetSample())
	handle(wayland.Event{Kind: wayland.EventPointerRelease, Button: btnLeft, X: x, Y: y})
	if h.section != "weather" {
		t.Fatalf("section = %q after a click across a sample tick, want weather", h.section)
	}
}

func TestSampleTickKeepsASliderDrag(t *testing.T) {
	reg, h, handle := openRebuildPanel(t, PanelControlCenter)
	stubWpctl(t, reg, "0.40")
	rebuildLocked(reg, h, func() { reg.sample = assetSample() })
	s := pluginStoreFindAction(h.root, "cc:volume")
	y := float64(s.Bounds.Y + s.Bounds.H/2)
	at := func(quarters int) float64 { return float64(s.Bounds.X + s.Bounds.W*quarters/4) }
	handle(wayland.Event{Kind: wayland.EventPointerPress, Button: btnLeft, X: at(1), Y: y})
	handle(wayland.Event{Kind: wayland.EventPointerMotion, X: at(2), Y: y})
	dragged := pluginStoreFindAction(h.root, "cc:volume").Value
	reg.UpdateMetrics(assetSample())
	if got := pluginStoreFindAction(h.root, "cc:volume"); got.Value != dragged || h.sliderDrag != got {
		t.Fatalf("after a tick the slider reads %v (dragging the live node: %t), want %v", got.Value, h.sliderDrag == got, dragged)
	}
	handle(wayland.Event{Kind: wayland.EventPointerMotion, X: at(3), Y: y})
	if got := pluginStoreFindAction(h.root, "cc:volume").Value; got <= dragged {
		t.Fatalf("motion after the tick left the slider at %v, want more than %v", got, dragged)
	}
}

// A press must not survive onto a control that now means something else.
func TestRebuildDropsAPressWhoseControlChanged(t *testing.T) {
	reg, h, _ := openRebuildPanel(t, PanelControlCenter)
	for _, change := range []func(n *ui.Node){
		func(n *ui.Node) { n.Name = "Renamed" },
		func(n *ui.Node) { n.Action = "gone" },
	} {
		tab := pluginStoreFindAction(h.root, "section:weather")
		h.pressed = tab.StableKey()
		h.pointer.setPress(h.pressed)
		change(tab)
		rebuildLocked(reg, h, func() {})
		if h.pressed != "" || h.pointer.press != "" {
			t.Fatalf("press %q survived a control that changed", h.pressed)
		}
	}
}

func TestSampleTickKeepsTheDashboardScroll(t *testing.T) {
	reg, h, handle := openRebuildPanel(t, PanelControlCenter)
	rebuildLocked(reg, h, func() { h.section = "settings" })
	view := keyedScroll(h.root, controlCentreViewportKey)
	x, y := float64(view.Bounds.X+view.Bounds.W/2), float64(view.Bounds.Y+view.Bounds.H/2)
	handle(wayland.Event{Kind: wayland.EventPointerMotion, X: x, Y: y})
	handle(wayland.Event{Kind: wayland.EventPointerAxis, X: x, Y: y, AxisValue: 200})
	want := keyedScroll(h.root, controlCentreViewportKey).ScrollOffset
	if want == 0 {
		t.Fatal("the settings page did not scroll")
	}
	reg.UpdateMetrics(assetSample())
	if got := keyedScroll(h.root, controlCentreViewportKey).ScrollOffset; got != want {
		t.Fatalf("scroll = %d after a sample tick, want %d", got, want)
	}
	// Another page starts at its top.
	rebuildLocked(reg, h, func() { h.section = "monitor" })
	if got := keyedScroll(h.root, controlCentreViewportKey).ScrollOffset; got != 0 {
		t.Fatalf("a new page opened scrolled to %d", got)
	}
}

func TestPluginQuickActionIsNamedAfterItsService(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, theme: DefaultTheme()}
	action := pluginQuickAction{pluginID: "org.x.vpn", serviceID: "vpn", icon: "wifi", label: "Work VPN", running: true, hasStatus: true, status: activeServiceStatus()}
	for width, want := range map[int]string{240: "Work VPN On", 90: "Work VPN"} {
		n := ccPluginQuickAction(h, width, action)
		if got := treeText(n); got != want || n.Name != "Work VPN: On" || !n.State.Has(ui.StateSelected) {
			t.Errorf("at %d the quick action reads %q (name %q), want %q", width, got, n.Name, want)
		}
	}
}

func activeServiceStatus() v1.ServiceStatus { return v1.ServiceStatus{State: v1.ServiceStateActive} }
