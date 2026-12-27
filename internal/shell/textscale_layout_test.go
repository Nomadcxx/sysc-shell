package shell

import (
	"fmt"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

var textScalePanels = []PanelID{
	PanelClock, PanelMonitor, PanelSession, PanelSettings, PanelLauncher, PanelNotifications,
	PanelWallpaper, PanelAudio, PanelControlCenter, PanelNetwork, PanelBluetooth, PanelWeather,
	PanelClipboard, PanelPluginStore, PanelTerminalArt, PanelOnboarding, PanelKeyboardLayout, PanelPower,
}

// The same rule as density: text set larger must never fail a page's layout,
// because that closes the panel. The small output bounds the panels below the
// size the text asks for, which is where fixed columns used to overflow.
func TestPagesLayOutAtEveryTextScale(t *testing.T) {
	for _, out := range []ui.Rect{{W: 1920, H: 1080}, {W: 1366, H: 768}} {
		for _, scale := range []int{125, 150, 200} {
			t.Run(fmt.Sprintf("%dx%d/%d", out.W, out.H, scale), func(t *testing.T) {
				for _, id := range textScalePanels {
					panelLaysOutAtTextScale(t, id, out, scale)
				}
			})
		}
	}
}

func panelLaysOutAtTextScale(t *testing.T, id PanelID, out ui.Rect, scale int) {
	t.Helper()
	reg := newPanelRegistryWithoutBridge(t)
	defer reg.Close()
	reg.cfg.Bar.FontSize = reg.cfg.Bar.FontSize * scale / 100
	reg.cfg.Theme.Composition.FontScale = scale
	keepInvalidationsDrained(t, reg)
	if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: out.W, OutH: out.H}); err != nil {
		t.Fatalf("%v: %v", id, err)
	}
	panel := drainAux(t, reg, 2)[1].Open
	h := reg.panelHosts[id]
	settleHostAnimation(reg, h)
	if h.metrics().TextScale != scale {
		t.Fatalf("%v: text scale = %d, want %d", id, h.metrics().TextScale, scale)
	}
	sections := []string{""}
	switch id {
	case PanelControlCenter:
		sections = controlCentreSectionIDs()
	case PanelSettings:
		sections = settingsSections
	}
	for _, section := range sections {
		reg.mu.Lock()
		if section != "" {
			h.section = section
		}
		reg.rebuildPanel(h)
		reg.mu.Unlock()
		if err := panel.Callbacks.Configure(int(panel.Width), int(panel.Height), 120); err != nil {
			t.Errorf("%v %s: %v", id, section, err)
		}
	}
}

// The normal text size and anything smaller keep the density's own sizes.
func TestTextScaleKeepsNormalSizes(t *testing.T) {
	base, _ := theme.MetricsFor(theme.DensityDefault)
	for _, scale := range []int{0, 75, 100} {
		got := base.ForText(scale)
		got.TextScale = 0
		if got != base {
			t.Errorf("scale %d changed the metrics: %+v", scale, got)
		}
		for _, id := range textScalePanels {
			if a, b := panelSizeFor(id, 1920, 1080, base.ForText(scale)), panelSizeFor(id, 1920, 1080, base); a != b {
				t.Errorf("%v at %d%% = %v, want %v", id, scale, a, b)
			}
		}
	}
	for _, id := range textScalePanels {
		got := panelSizeFor(id, 1366, 768, base.ForText(200))
		normal := panelSizeFor(id, 1366, 768, base)
		if got.W < normal.W || got.H < normal.H {
			t.Errorf("%v shrank at 200%%: %v from %v", id, got, normal)
		}
	}
}

// A panel left open while the text scale changes is sized again.
func TestOpenPanelResizesWithTextScale(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelMonitor, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelMonitor]
	before := h.place.Panel
	h.theme.Metrics = h.theme.Metrics.ForText(150)
	reg.repositionPanelsLocked(7)
	if h.place.Panel.W <= before.W || h.place.Panel.H <= before.H {
		t.Fatalf("panel stayed %v after the text grew from %v", h.place.Panel, before)
	}
}

// A short choice is shown whole only while every label fits its share.
func TestChoiceBecomesMenuWhenLabelsDoNotFit(t *testing.T) {
	entry := func(options ...string) settings.Entry {
		return settings.Entry{Path: "x", Label: "X", Kind: settings.KindEnum, Options: options,
			Get: func(config.Config) string { return options[0] }}
	}
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	if e := entry("one", "two", "three"); !settingsSegments(h, e) || settingsDropdown(h, e) {
		t.Error("short labels should stay a segmented control")
	}
	long := "a label far too long for a quarter of the control column"
	if e := entry(long, long+" 2", long+" 3", long+" 4"); settingsSegments(h, e) || !settingsDropdown(h, e) {
		t.Error("labels that do not fit should become a menu")
	}
}
