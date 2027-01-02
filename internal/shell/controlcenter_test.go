package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/icons"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

func renderText(n *ui.Node) string {
	if n == nil {
		return ""
	}
	parts := []string{n.Text, n.ValueText}
	for _, child := range n.Children {
		parts = append(parts, renderText(child))
	}
	return strings.Join(parts, " ")
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestControlCentreNameAndFlushPlacement(t *testing.T) {
	id, err := parsePanelName("control-center")
	if err != nil {
		t.Fatalf("parsePanelName(control-center): %v", err)
	}
	if got := id.String(); got != "control-center" {
		t.Fatalf("String() = %q, want control-center", got)
	}

	cfg := config.Default()
	cfg.Panels.Gap = 19 // The fused panel ignores a configured floating gap.
	r := NewRegistry(cfg)
	t.Cleanup(r.Close)
	withTestBar(t, r, 1, cfg)
	if err := r.OpenPanelByName("control-center"); err != nil {
		t.Fatal(err)
	}

	r.mu.Lock()
	h := r.panelHosts[id]
	if h == nil {
		r.mu.Unlock()
		t.Fatal("control centre did not create a panel host")
	}
	place := h.place
	section := h.section
	rootKind := h.root.Kind
	leaseCount := len(h.leases)
	joints := place.Joints()
	spec := r.panelSpec(h, place.Margins())
	r.mu.Unlock()

	if place.Panel != (ui.Rect{W: 700, H: 564}) {
		t.Errorf("panel size = %+v, want 700x564", place.Panel)
	}
	if place.Gap != 0 {
		t.Errorf("gap = %d, want 0", place.Gap)
	}
	if got := place.Margins(); got.Top != place.BarZone-1 || got.Left != (place.Output.W-place.Panel.W)/2 {
		t.Errorf("margins = %+v, want flush and centred", got)
	}
	if section != "home" {
		t.Errorf("initial section = %q, want home", section)
	}
	if rootKind != ui.KindRow {
		t.Errorf("root kind = %v, want row", rootKind)
	}
	if leaseCount != 9 {
		t.Errorf("leases = %d, want CPU, memory, temperature, GPU, battery, root filesystem, network, block and clock", leaseCount)
	}
	if joints != (Joints{Left: 12, Right: 12}) || spec.Width != 724 {
		t.Errorf("joints = %+v, drawn width = %d, want 12 each side and 724", joints, spec.Width)
	}
}

func TestControlCentrePanelOpaqueHintMatchesExpandedSilhouette(t *testing.T) {
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)

	for _, tc := range []struct {
		name       string
		fillet     int
		wantOpaque bool
	}{
		{name: "fillet-expanded", fillet: 12, wantOpaque: false},
		{name: "plain opaque panel", fillet: 0, wantOpaque: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &PanelHost{
				id:    PanelControlCenter,
				theme: DefaultTheme(),
				place: Placement{
					BarEdge:  "top",
					BarShape: "attached",
					Output:   ui.Rect{W: 1000, H: 800},
					Padding:  16,
					Panel:    ui.Rect{W: 700, H: 564},
					Fillet:   tc.fillet,
				},
			}
			spec := r.panelSpec(h, h.place.Margins())
			if got := spec.Callbacks.OpaqueBackground; got != tc.wantOpaque {
				t.Fatalf("OpaqueBackground = %t, want %t (joints %+v)", got, tc.wantOpaque, h.place.Joints())
			}
		})
	}
}

func TestControlCentreRevealFollowsSurfaceAnimator(t *testing.T) {
	for _, tc := range []struct {
		name    string
		edge    string
		reduced bool
		wantY   int
	}{
		{name: "top", edge: "top", wantY: -panelSlidePx},
		{name: "bottom", edge: "bottom", wantY: panelSlidePx},
		{name: "reduced", edge: "top", reduced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(0, 0)
			h := &PanelHost{id: PanelControlCenter, theme: DefaultTheme(), place: Placement{
				BarEdge: tc.edge, BarShape: "attached", Fillet: 12,
				Output: ui.Rect{W: 1000, H: 800}, Padding: 16, Panel: ui.Rect{W: 700, H: 564},
			}}
			h.anim = newAnimator(func() time.Time { return now }, tc.reduced, h.theme.Motion)
			h.anim.Target(panelSurfaceID(h.id), animVisible, 1)

			opacity, _, offsetY := h.panelReveal()
			fillet, _, _ := h.revealJoints(opacity)
			if opacity != 0 || offsetY != tc.wantY || fillet != 0 {
				t.Fatalf("initial reveal = opacity %v offset %d joint %d, want 0, %d, 0", opacity, offsetY, fillet, tc.wantY)
			}
			if tc.reduced {
				// Reduced motion keeps the capped eased fade, which lands
				// exactly on its endpoint at the cap.
				now = now.Add(reducedPanelCap)
			} else {
				// A spring arrives at its exact endpoint on the physics
				// lattice, later than the token it is derived from.
				for i := 0; i < 4000; i++ {
					opacity, _, _ = h.panelReveal()
					if opacity == 1 {
						break
					}
					now = now.Add(springStep)
				}
			}
			opacity, _, offsetY = h.panelReveal()
			fillet, _, _ = h.revealJoints(opacity)
			if opacity != 1 || offsetY != 0 || fillet != 12 {
				t.Fatalf("settled reveal = opacity %v offset %d joint %d, want 1, 0, 12", opacity, offsetY, fillet)
			}
		})
	}
}

func TestWordmarkRightClickOpensControlCentre(t *testing.T) {
	widgets := buildWidgets([]config.Item{{ID: "wordmark"}}, 6, standardMetrics())
	if len(widgets) != 1 {
		t.Fatalf("buildWidgets = %d widgets, want 1", len(widgets))
	}
	mark := widgets[0].node
	if mark.Kind != ui.KindWordmark || mark.Action != panelControlCenterAction ||
		mark.Name != "Control centre" || mark.Role != "button" {
		t.Fatalf("wordmark = %+v, want the accessible control-centre action", mark)
	}
	if got := buildWidgets([]config.Item{{ID: "control-center"}}, 6, standardMetrics()); len(got) != 0 {
		t.Fatalf("standalone control-center built %d widgets, want none", len(got))
	}
	for _, id := range config.KnownItemIDs() {
		if id == "control-center" {
			t.Fatal("standalone control-center remains in the configuration vocabulary")
		}
	}
	for _, item := range config.Default().Bar.Right {
		if item.ID == "control-center" {
			t.Fatal("default right section still carries the redundant trigger")
		}
	}

	r := newPanelRegistry(t)
	cb, err := r.NewHost(7, "DP-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := cb.Configure(1536, 44, 120); err != nil {
		t.Fatal(err)
	}
	bar := r.bars[7]
	if err := bar.Layout(1536, 44); err != nil {
		t.Fatal(err)
	}
	target := bar.actionBounds(panelControlCenterAction)
	if target.W == 0 {
		t.Fatal("laid-out wordmark has no control-centre action bounds")
	}
	drainAuxQueue(r)
	if clickButton(bar, target.X+target.W/2, target.Y+target.H/2, buttonLeft) {
		t.Fatal("left-click on the wordmark must stay inert")
	}
	if !clickButton(bar, target.X+target.W/2, target.Y+target.H/2, buttonRight) {
		t.Fatal("right-click on the wordmark did not activate")
	}
	_ = drainAux(t, r, 2)
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	r.mu.Unlock()
	if h == nil {
		t.Fatal("right-click did not open the control centre")
	}
	if want := target.X + target.W/2; h.place.AnchorX != want {
		t.Errorf("anchor = %d, want wordmark centre %d", h.place.AnchorX, want)
	}
}

func TestControlCentreRailKeepsDisabledDestinationsAddressable(t *testing.T) {
	root := controlCentreTree(nil, &PanelHost{section: "home"})
	if len(root.Children) != 2 {
		t.Fatalf("control centre has %d regions, want rail and body", len(root.Children))
	}
	rail := root.Children[0]
	var entries []*ui.Node
	for _, n := range rail.Children {
		if n.Kind == ui.KindButton {
			entries = append(entries, n)
		}
	}
	if len(entries) != len(ccSections) {
		t.Fatalf("rail has %d entries, want one per section (%d)", len(entries), len(ccSections))
	}
	if entries[0].Name != "Home" || !entries[0].State.Has(ui.StateSelected) {
		t.Errorf("first entry = %+v, want selected Home", entries[0])
	}
	media := entries[1]
	if media.Name != "Media" || media.Action != "section:media" ||
		!media.Focusable || media.State.Has(ui.StateDisabled) {
		t.Errorf("enabled Media entry = %+v", media)
	}
	var network *ui.Node
	for _, entry := range entries {
		if entry.Name == "Network" {
			network = entry
			break
		}
	}
	if network == nil {
		t.Fatal("Network destination missing from rail")
	}
	if network.Name != "Network" || network.Action != "section:network" ||
		!network.Focusable || network.State.Has(ui.StateDisabled) {
		t.Errorf("enabled Network entry = %+v", network)
	}
	if got := len(ui.Focusables(rail)); got != len(ccSections) {
		t.Errorf("focusable rail entries = %d, want all %d including unavailable destinations",
			got, len(ccSections))
	}
}

func TestControlCentreFocusListsRailBeforeBodyControls(t *testing.T) {
	focus := ui.Focusables(controlCentreTree(nil, &PanelHost{section: "home"}))
	if len(focus) <= len(ccSections) {
		t.Fatalf("focus ring has %d nodes, want the rail and body controls", len(focus))
	}
	for i, section := range ccSections {
		want := section.Label
		if !section.Enabled {
			want += " — not available yet"
		}
		if got := focus[i]; got.Role != "tab" || got.Name != want {
			t.Fatalf("focus %d = %+v, want rail section %q", i, got, section.Label)
		}
	}
	if got := focus[len(ccSections)]; got.Role == "tab" {
		t.Fatalf("first body focus = %+v, want the rail prefix to end", got)
	}
}

func TestControlCentreRetargetKeepsOneSelectedPageAndRailFocus(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{BarEdge: "top", BarZone: 40}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, r, 2)

	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.panelHosts[PanelControlCenter]
	now := time.Unix(0, 0)
	h.anim = newAnimator(func() time.Time { return now }, false, h.theme.Motion)

	activateSection := func(action string) {
		t.Helper()
		for i, n := range h.focus {
			if n.Action == action {
				h.roving.Set(i)
				if !h.activate(r) {
					t.Fatalf("%s did not activate", action)
				}
				return
			}
		}
		t.Fatalf("no focusable %s", action)
	}
	activateSection("section:audio")
	if got := h.focused().Action; got != "section:audio" {
		t.Fatalf("focus moved to %q after page swap", got)
	}
	const pageKey = "control-centre-page"
	if page := findNode(h.root, func(n *ui.Node) bool { return n.Key == pageKey }); page == nil {
		t.Fatal("selected page has no stable animation wrapper")
	}
	if !h.anim.has(pageKey, animVisible) {
		t.Fatal("page swap did not target the surface animator")
	}
	// Half of the transition actually under test, not half of Medium. This
	// fixture turns reduced motion on, so the page fade resolves to the capped
	// Short rather than to Medium; once Medium reached 300 ms, Medium/2 landed
	// exactly on that fade's final instant, the value read a settled 1, and the
	// next swap legitimately restarted it from 0. Asking the animator keeps the
	// probe mid-flight whatever the tokens underneath are re-based to.
	now = now.Add(h.anim.duration(animVisible, true) / 2)
	before := h.anim.Value(pageKey, animVisible)
	activateSection("section:monitor")
	if got := h.anim.Value(pageKey, animVisible); got != before {
		t.Fatalf("mid-transition retarget jumped from %v to %v", before, got)
	}
	pages := 0
	var selected *ui.Node
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if n.Key == pageKey {
			pages++
			selected = n
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(h.root)
	if pages != 1 || selected == nil || !strings.Contains(renderText(selected), "Network") {
		t.Fatalf("selected page count/text = %d/%q, want one Monitor page", pages, renderText(selected))
	}
}

func TestControlCentreEscapeClosesRoot(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{BarEdge: "top", BarZone: 40}); err != nil {
		t.Fatal(err)
	}
	panel := drainAux(t, r, 2)[1].Open
	if !panel.Callbacks.Handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyEsc}) {
		t.Fatal("Escape did not report the root close")
	}
	r.mu.Lock()
	_, open := r.panelHosts[PanelControlCenter]
	r.mu.Unlock()
	if open {
		t.Fatal("Escape left the control centre open")
	}
}

func TestControlCentreHeaderAndBodyComposition(t *testing.T) {
	root := controlCentreTree(nil, &PanelHost{section: "audio"})
	if len(root.Children) != 2 || len(root.Children[1].Children) != 2 {
		t.Fatalf("control centre composition = %+v, want rail beside header and body", root)
	}
	// The header sits in a wrapper that pads it by the focus ring's reach.
	header := root.Children[1].Children[0].Children[0]
	if header.Height != 40 || len(header.Children) != 2 || header.Children[0].Text != "Audio" {
		t.Fatalf("header = %+v, want a 40px Audio header", header)
	}
	want := map[string]string{
		"Settings":   "cc:settings",
		"Power menu": "cc:power",
		"Close":      "cc:close",
	}
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if action, ok := want[n.Name]; ok {
			if n.Action != action || !n.Focusable {
				t.Errorf("%s control = %+v", n.Name, n)
			}
			delete(want, n.Name)
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(header)
	if len(want) != 0 {
		t.Errorf("header is missing controls: %v", want)
	}
	if body := root.Children[1].Children[1]; body.Kind != ui.KindScroll || len(body.Children) != 1 {
		t.Errorf("body = %+v, want one scroll viewport", body)
	}
}

func homeMeasure(scale int) func(string, ui.TextAttrs) (int, int) {
	return func(s string, attrs ui.TextAttrs) (int, int) {
		base := 19
		switch attrs.Role {
		case theme.RoleCaption:
			base = 15
		case theme.RoleTitle:
			base = 22
		}
		return len([]rune(s)) * 8 * scale / 100, (base*scale + 99) / 100
	}
}

func TestControlCentreHomeFitsTheViewportWithoutScrolling(t *testing.T) {
	for _, scale := range []int{75, 100, 125, 150} {
		t.Run(fmt.Sprintf("font-scale-%d", scale), func(t *testing.T) {
			cfg := config.Default()
			cfg.Theme.FontScale = scale
			h := &PanelHost{id: PanelControlCenter, section: "home", theme: ThemeFrom(cfg, cfg.Bar)}
			h.place = panelPlacementFor(h, 1920, 1080)
			nightLight := services.NewNightLight(services.NightLightOptions{ReducedMotion: true})
			nightLight.Schedule(services.NightLightSchedule{Mode: services.NightLightAlways, NightK: 4000, DayK: 6500})
			nightLight.GammaEvent(wayland.GammaEvent{Global: 1, State: wayland.GammaReady})
			r := &Registry{sample: fixtureSnapshot(), reading: observedWeather(),
				nightLight: nightLight,
				mediaState: services.MediaState{Available: true, Title: "A very long track title that will not fit", Artist: "An equally long artist name", Identity: "mpv",
					Status: services.PlaybackPlaying, CanPause: true, LengthUS: 100, PositionUS: 25}}
			root := controlCentreTree(r, h)
			viewport := root.Children[1].Children[1]
			home := viewport.Children[0]
			if home.Height > viewport.Height {
				t.Fatalf("Home is %d tall in a %d viewport: it would scroll", home.Height, viewport.Height)
			}
			body := ccBodyWidth(h)
			if err := ui.LayoutColumn(home, ui.Rect{W: body, H: viewport.Height}, homeMeasure(scale)); err != nil {
				t.Fatal(err)
			}
			pageBottom := home.Bounds.Y + home.Bounds.H
			walkNodes(home, func(n *ui.Node) {
				b := n.Bounds
				if b.X < home.Bounds.X || b.X+b.W > home.Bounds.X+body || b.Y < home.Bounds.Y || b.Y+b.H > pageBottom {
					t.Errorf("%s %q at %+v leaves the page %+v", n.Kind, n.Name+n.Text, b, home.Bounds)
				}
			})
			// Nothing may leave its own card: the page-wide check above passes
			// when a card's content spills into the gap beside or below it.
			for _, name := range []string{"Now playing", "System"} {
				card := findByName(home, name)
				walkNodes(card, func(n *ui.Node) {
					b, c := n.Bounds, card.Bounds
					if b.W == 0 && n.Kind == ui.KindMeter {
						t.Errorf("%s: meter %q has no width", name, n.Name)
					}
					if b.X < c.X || b.X+b.W > c.X+c.W || b.Y < c.Y || b.Y+b.H > c.Y+c.H {
						t.Errorf("%s: %s %q at %+v leaves its card %+v", name, n.Kind, n.Name+n.Text, b, c)
					}
				})
			}
			split := home.Children[2]
			right := split.Children[1]
			if got := right.Bounds.X + right.Bounds.W; got != home.Bounds.X+body {
				t.Errorf("right column ends at %d, want the body edge %d", got, home.Bounds.X+body)
			}
		})
	}
}

func TestControlCentreHomeRowTable(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	home := ccHome(&Registry{}, h)
	if home.Gap != theme.MarginM || len(home.Children) != 5 {
		t.Fatalf("Home = %d blocks gap %d, want 5 blocks gap MarginM", len(home.Children), home.Gap)
	}
	want := []int{ccHomeTopH, ccHomeToggleH, ccHomeSplitH, ccHomeSliderH, ccHomeSliderH}
	for i, child := range home.Children {
		if child.Height != want[i] {
			t.Errorf("Home block %d height = %d, want %d", i, child.Height, want[i])
		}
	}
	if ccHomeHeight(theme.Metrics{}, 2) != 460 || home.Height != 460 {
		t.Fatalf("Home height = %d (ccHomeHeight(theme.Metrics{}, 2)=%d), want 460", home.Height, ccHomeHeight(theme.Metrics{}, 2))
	}
}

func TestHomeToggleRowHoldsFourPills(t *testing.T) {
	r := &Registry{externalInhibitors: []services.ScreenSaverInhibitor{{App: "mpv", Cookie: 1}}}
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	row := ccHome(r, h).Children[1]
	if row.Kind != ui.KindRow || row.Gap != theme.MarginM || len(row.Children) != 4 {
		t.Fatalf("toggle row = %+v, want four pills in a MarginM row", row)
	}
	actions := map[string]string{"Caffeine": "cc:caffeine-preset", "Wallpaper": "cc:wallpaper",
		"Terminal Art": "cc:terminal-art", "Screensaver": "settings-section:Screensaver"}
	for name, action := range actions {
		n := findByName(row, name)
		if n == nil || n.Action != action {
			t.Errorf("%s = %+v, want action %s", name, n, action)
			continue
		}
		if name == "Caffeine" {
			if n.Kind != ui.KindMenu || n.Role != "combobox" || !n.Focusable || n.Shape != ui.ShapeStadium {
				t.Errorf("Caffeine = %+v, want an accessible stadium menu", n)
			}
		} else if n.Kind != ui.KindButton || n.Shape != ui.ShapeStadium {
			t.Errorf("%s = %+v, want a stadium button", name, n)
		}
	}
	// The idle-held list rides on the Caffeine pill's tooltip: the page has no
	// row to spare for it.
	if caffeine := findByName(row, "Caffeine"); !strings.Contains(caffeine.Tooltip, "Idle held: mpv") {
		t.Errorf("Caffeine tooltip = %q, want the idle-held list", caffeine.Tooltip)
	}
}

func TestControlCentrePluginQuickActionUsesServiceStatusAndDispatches(t *testing.T) {
	const pluginID = "org.sysc.lidguard"
	reg := bindServiceTestPlugin(t, pluginID, true)
	waitPluginState(t, reg.plugins, pluginID, plugin.StateRunning)
	if err := reg.PluginAction(pluginID, "lid-guard", "toggle"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		status, ok := reg.plugins.serviceStatus(pluginID, "lid-guard")
		return ok && status.State == v1.ServiceStateActive
	})
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	root := ccHome(reg, h)
	const action = "cc:plugin-service:org.sysc.lidguard:lid-guard:toggle"
	quick := findNode(root, func(n *ui.Node) bool { return n.Action == action })
	if quick == nil {
		t.Fatal("Control Center did not render the declared Lid Guard quick action")
	}
	label := findNode(quick, func(n *ui.Node) bool { return n.Kind == ui.KindText })
	if quick.Kind != ui.KindButton || label == nil || label.Text != "Lid Guard" || quick.Name != "Lid Guard: On" || !quick.State.Has(ui.StateSelected) || quick.State.Has(ui.StateDisabled) {
		t.Fatalf("active quick action = %+v, want an enabled selected On pill", quick)
	}
	if !h.activateControlCentre(reg, quick) {
		t.Fatal("Control Center did not dispatch the declared service action")
	}
	waitFor(t, func() bool {
		status, ok := reg.plugins.serviceStatus(pluginID, "lid-guard")
		return ok && status.Revision > 2
	})
}

func TestControlCentreQuickActionStatusLabelsAndAvailability(t *testing.T) {
	const pluginID = "org.sysc.lidguard"
	reg := bindServiceTestPlugin(t, pluginID, true)
	waitPluginState(t, reg.plugins, pluginID, plugin.StateRunning)
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	const quickName = "Lid Guard: "
	const action = "cc:plugin-service:org.sysc.lidguard:lid-guard:toggle"

	check := func(name, text string, state v1.ServiceState, busy, disabled, selected bool, revision uint64) {
		t.Helper()
		slot := pluginSlotForTest(t, reg.plugins, pluginID)
		reg.plugins.mu.Lock()
		session := slot.session
		reg.plugins.mu.Unlock()
		reg.plugins.acceptServiceStatus(slot, session, &v1.ServiceStatus{
			ServiceID: "lid-guard", State: state, Busy: busy, Revision: revision,
		})
		root := ccHome(reg, h)
		button := findNode(root, func(n *ui.Node) bool { return n.Name == quickName+name })
		if button == nil {
			t.Fatalf("Control Center has no %s quick action", name)
		}
		label := findNode(button, func(n *ui.Node) bool { return n.Kind == ui.KindText })
		if label == nil || label.Text != text || button.State.Has(ui.StateDisabled) != disabled || button.State.Has(ui.StateSelected) != selected {
			t.Errorf("%s quick action = %+v label=%+v, want text %q disabled=%t selected=%t", name, button, label, text, disabled, selected)
		}
		if name == "On" && label != nil && label.Tone != ui.ToneNormal {
			t.Errorf("active quick action label tone = %d, want normal foreground on the accent fill", label.Tone)
		}
		if name == "Unavailable" || name == "Error" {
			if button.Fill != ui.FillErrorContainer || label == nil || label.Tone != ui.ToneNormal {
				t.Errorf("%s quick action = %+v label=%+v, want error-container fill with paired foreground", name, button, label)
			}
		}
		if disabled && button.Action != "" {
			t.Errorf("disabled %s quick action retained action %q", name, button.Action)
		}
		if disabled && strings.Contains(button.Tooltip, "Activate") {
			t.Errorf("disabled %s quick action tooltip invites activation: %q", name, button.Tooltip)
		}
		if name == "Working" && !strings.Contains(button.Tooltip, "changing state") {
			t.Errorf("busy quick action tooltip = %q, want changing-state feedback", button.Tooltip)
		}
		if !disabled && button.Action != action {
			t.Errorf("enabled %s quick action action = %q, want %q", name, button.Action, action)
		}
	}

	check("Checking", "Checking", v1.ServiceStateUnknown, false, true, false, 1)
	check("Off", "Lid Guard", v1.ServiceStateInactive, false, false, false, 2)
	check("On", "Lid Guard", v1.ServiceStateActive, false, false, true, 3)
	check("Working", "Working", v1.ServiceStateUnknown, true, true, false, 4)
	check("Unavailable", "Unavailable", v1.ServiceStateUnavailable, false, true, false, 5)
	check("Error", "Error", v1.ServiceStateError, false, true, false, 6)

	disabled := bindServiceTestPlugin(t, pluginID, false)
	if quick := findNode(ccHome(disabled, h), func(n *ui.Node) bool { return strings.HasPrefix(n.Name, quickName) }); quick != nil {
		t.Fatalf("disabled plugin still contributed a Control Center action: %+v", quick)
	}
}

func TestControlCentreErrorQuickActionRequiresDetailsAndRefresh(t *testing.T) {
	action := pluginQuickAction{
		pluginID: "org.sysc.lidguard", serviceID: "lid-guard", label: "Lid Guard",
		icon: "laptop", action: "toggle", running: true, hasStatus: true,
		status: v1.ServiceStatus{
			State: v1.ServiceStateError, Message: "systemd returned an unknown Lid Guard service state.",
		},
	}
	quick := ccPluginQuickAction(&PanelHost{theme: DefaultTheme()}, 240, action)
	if !quick.State.Has(ui.StateDisabled) || quick.Action != "" {
		t.Fatalf("error quick action = %+v, want a disabled control", quick)
	}
	if strings.Contains(quick.Tooltip, "Activate") {
		t.Errorf("error quick action tooltip invites activation: %q", quick.Tooltip)
	}
	for _, want := range []string{"systemd returned an unknown Lid Guard service state.", "details", "refresh"} {
		if !strings.Contains(strings.ToLower(quick.Tooltip), strings.ToLower(want)) {
			t.Errorf("error quick action tooltip missing %q: %q", want, quick.Tooltip)
		}
	}
}

func TestHomeShowsDashesBeforeTheFirstSample(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	got := renderText(ccHome(&Registry{}, h))
	if strings.Contains(got, "0%") {
		t.Error("Home rendered 0% before a sample landed: stale must read as a dash")
	}
	if !strings.Contains(got, "—") {
		t.Error("Home rendered no dash for an unsampled value")
	}
}

func TestHomeWeatherSummaryFollowsNightAndFailureStates(t *testing.T) {
	falseValue := false
	night := services.Reading{
		Observed: true, Temperature: 18, Unit: services.UnitCelsius, Code: 0,
		IsDay: &falseValue, FetchedAt: time.Now().Add(-90 * time.Minute),
		FailedSince: time.Now().Add(-30 * time.Minute),
	}
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	summary := findNode(ccHome(&Registry{reading: night}, h), func(n *ui.Node) bool {
		return n.Kind == ui.KindText && strings.Contains(n.Text, "18")
	})
	if summary == nil || !strings.Contains(summary.Text, string(render.WeatherIcon(0, false))) ||
		summary.Tone != ui.ToneNormal || !strings.Contains(summary.Text, "1h") {
		t.Fatalf("night stale summary = %+v, want night glyph, normal tone and age", summary)
	}

	failed := findNode(ccHome(&Registry{reading: services.Reading{FailedSince: time.Now()}}, h), func(n *ui.Node) bool {
		return n.Kind == ui.KindText && n.Text == "weather unavailable"
	})
	if failed == nil || failed.Tone != ui.ToneError {
		t.Fatalf("failed summary = %+v, want error tone", failed)
	}
}

func TestControlCentreHomeQuickAccessControlsAreSeparated(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	quick := ccHome(&Registry{}, h).Children[1]
	if quick.Kind != ui.KindRow || quick.Gap != theme.MarginM || len(quick.Children) != 4 {
		t.Fatalf("quick access = %+v, want four controls in a MarginM-gap row", quick)
	}
	for _, name := range []string{"Caffeine", "Wallpaper", "Terminal Art", "Screensaver"} {
		n := findByName(quick, name)
		if n == nil || n.Shape != ui.ShapeStadium || !n.Focusable {
			t.Errorf("%s = %+v, want independent capsule control", name, n)
			continue
		}
		if name == "Caffeine" {
			if n.Kind != ui.KindMenu || n.Role != "combobox" {
				t.Errorf("Caffeine = %+v, want an accessible preset menu", n)
			}
		} else if n.Kind != ui.KindButton {
			t.Errorf("%s = %+v, want an independent capsule button", name, n)
		}
	}
	if segmented := findNode(quick, func(n *ui.Node) bool { return n.Kind == ui.KindSegmented }); segmented != nil {
		t.Fatalf("quick access still uses joined segmented chrome: %+v", segmented)
	}
}

func TestControlCentreHomeRadialResourcesPreserveSampleState(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	r := &Registry{sample: fixtureSnapshot()}
	home := ccHome(r, h)
	gauges := findAllKind(home, ui.KindRadialGauge)
	if len(gauges) != 4 {
		t.Fatalf("radial gauges = %d, want CPU, memory, temperature and GPU", len(gauges))
	}
	want := []struct {
		value     float64
		valueText string
		name      string
	}{
		{value: .42, valueText: "42%", name: "CPU usage"},
		{value: .25, valueText: "25%", name: "Memory usage"},
		{value: .65, valueText: "65°C", name: "CPU temperature"},
		{value: .7, valueText: "70%", name: "GPU usage"},
	}
	for i, gauge := range gauges {
		if gauge.Width != ccGaugeSize || gauge.Height != ccGaugeSize || gauge.Absent || gauge.Value != want[i].value || gauge.ValueText != want[i].valueText || gauge.Name != want[i].name || gauge.Icon != "" {
			t.Errorf("sampled gauge %d = %+v, want %+v", i, gauge, want[i])
		}
	}
	for _, value := range []string{"42%", "25%", "65°C", "70%"} {
		if !strings.Contains(renderText(home), value) {
			t.Errorf("resource values %q omit %s", renderText(home), value)
		}
	}

	absent := findAllKind(ccHome(&Registry{}, h), ui.KindRadialGauge)
	if len(absent) != 4 {
		t.Fatalf("unsampled gauges = %d, want four absent gauges", len(absent))
	}
	for i, gauge := range absent {
		if !gauge.Absent || gauge.Value != 0 {
			t.Errorf("unsampled gauge %d = %+v, want absent zero", i, gauge)
		}
	}

	zero := fixtureSnapshot()
	zero.CPU.Usage.Fraction = 0
	zero.Memory.Memory.UsedBytes = 0
	zero.Thermal.Celsius = 0
	zero.GPU.GPUs[0].Usage.Fraction = 0
	zeroHome := ccHome(&Registry{sample: zero}, h)
	for _, gauge := range findAllKind(zeroHome, ui.KindRadialGauge) {
		if gauge.Absent || gauge.Value != 0 {
			t.Errorf("valid zero gauge = %+v, want present zero", gauge)
		}
	}
	if got := strings.Count(renderText(zeroHome), "0%"); got != 3 {
		t.Fatalf("valid zero values = %q, want three 0%% labels", renderText(zeroHome))
	}

	for id, icon := range map[string]string{"cpu": "sysmon-cpu", "memory": "sysmon-memory"} {
		got, ok := render.GaugeIconName(id)
		if !ok || got != icon {
			t.Fatalf("%s gauge icon = %q/%v, want %q", id, got, ok, icon)
		}
	}
}

func TestControlCentreHomeTemperatureGaugeCarriesCelsiusValueText(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	gauges := findAllKind(ccHome(&Registry{sample: fixtureSnapshot()}, h), ui.KindRadialGauge)
	if len(gauges) != 4 {
		t.Fatalf("radial gauges = %d, want CPU, memory, temperature and GPU", len(gauges))
	}
	if got := gauges[2].ValueText; got != "65°C" {
		t.Fatalf("temperature gauge ValueText = %q, want 65°C", got)
	}
}

func TestControlCentreHomeSystemGaugesFitInsideCardBounds(t *testing.T) {
	for _, scale := range []int{75, 100, 125, 150} {
		t.Run(fmt.Sprintf("font-scale-%d", scale), func(t *testing.T) {
			cfg := config.Default()
			cfg.Theme.FontScale = scale
			h := &PanelHost{id: PanelControlCenter, section: "home", theme: ThemeFrom(cfg, cfg.Bar)}
			h.place = panelPlacementFor(h, 1920, 1080)
			home := ccHome(&Registry{sample: fixtureSnapshot()}, h)
			measure := func(s string, attrs ui.TextAttrs) (int, int) {
				base := 19
				switch attrs.Role {
				case theme.RoleCaption:
					base = 15
				case theme.RoleTitle:
					base = 22
				}
				height := (base*scale + 99) / 100
				return len([]rune(s)) * 8 * scale / 100, height
			}
			if err := ui.LayoutColumn(home, ui.Rect{W: ccBodyWidth(h), H: home.Height}, measure); err != nil {
				t.Fatal(err)
			}

			system := findByName(home, "System")
			m := h.metrics()
			wantH := m.Text(ccHomeSplitH) - m.Text(ccHomeWeatherH) - ccHomeGap
			if system == nil || system.Kind != ui.KindCapsule || system.Bounds.H != wantH || system.Role != "group" {
				t.Fatalf("system card = %+v, want fixed accessible %dpx card", system, wantH)
			}
			inner := ui.Rect{
				X: system.Bounds.X + system.Padding,
				Y: system.Bounds.Y + system.Padding,
				W: system.Bounds.W - 2*system.Padding,
				H: system.Bounds.H - 2*system.Padding,
			}
			content := system.Children[0]
			contentHeight, err := ui.ContentHeight(content, inner.W, measure)
			if err != nil {
				t.Fatal(err)
			}
			if contentHeight > inner.H {
				t.Errorf("system content height = %d, outside padded card height %d", contentHeight, inner.H)
			}
			row := content.Children[0]
			if row.Kind != ui.KindRow || len(row.Children) != 4 || row.Gap != theme.MarginM {
				t.Fatalf("system row = %+v, want four slots with %dpx gaps", row, theme.MarginM)
			}
			for i, slot := range row.Children {
				slotW := (inner.W - 3*theme.MarginM) / 4
				if scale <= 100 && slotW != 77 {
					t.Errorf("slot width = %d, want 77 at the normal text size", slotW)
				}
				if slot.Kind != ui.KindColumn || slot.Bounds.W != slotW || slot.Bounds.X != inner.X+i*(slotW+theme.MarginM) {
					t.Errorf("slot %d = %+v, want %dpx slot at index position", i, slot, slotW)
				}
				gauge := findKind(slot, ui.KindRadialGauge)
				if gauge == nil || gauge.Width != ccGaugeSize || gauge.Height != ccGaugeSize || gauge.Action != "" || gauge.Focusable {
					t.Errorf("slot %d gauge = %+v, want display-only 40px ring", i, gauge)
				}
			}
			var checkBounds func(*ui.Node)
			checkBounds = func(node *ui.Node) {
				if node == nil {
					return
				}
				if node.Bounds.X < inner.X || node.Bounds.Y < inner.Y ||
					node.Bounds.X+node.Bounds.W > inner.X+inner.W ||
					node.Bounds.Y+node.Bounds.H > inner.Y+inner.H {
					t.Errorf("system descendant bounds = %+v, outside padded card content %+v", node.Bounds, inner)
				}
				for _, child := range node.Children {
					checkBounds(child)
				}
			}
			checkBounds(content)
		})
	}
}

func TestControlCentreHomeMarksInvalidThermalAndGPUUnavailable(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	snap := fixtureSnapshot()
	snap.Thermal.Valid = false
	snap.GPU.GPUs[0].Usage.Valid = false
	gauges := findAllKind(ccHome(&Registry{sample: snap}, h), ui.KindRadialGauge)
	if len(gauges) != 4 {
		t.Fatalf("radial gauges = %d, want four", len(gauges))
	}
	if gauges[0].Absent || gauges[1].Absent {
		t.Fatal("valid CPU and memory readings became unavailable")
	}
	if !gauges[2].Absent || !gauges[3].Absent {
		t.Fatalf("invalid thermal/GPU readings = %+v, want absent", gauges[2:])
	}
	if got := renderText(ccHome(&Registry{sample: snap}, h)); strings.Contains(got, "65°C") || strings.Contains(got, "70%") {
		t.Fatalf("invalid thermal/GPU values remained visible: %q", got)
	}
}

func TestHomeUsesTheRegistryIdentitySnapshot(t *testing.T) {
	r := &Registry{controlIdentity: ccIdentity{
		Name: "Nomad", Account: "nomadx@pony", Uptime: 2 * time.Hour,
	}}
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	got := renderText(ccHome(r, h))
	for _, want := range []string{"Nomad", "nomadx@pony", "2 hours"} {
		if !strings.Contains(got, want) {
			t.Errorf("Home text %q is missing cached identity %q", got, want)
		}
	}
}

func TestHomeIdentityIncludesCircularProfileFallback(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	home := ccHome(&Registry{}, h)
	avatar := findNode(home.Children[0], func(n *ui.Node) bool {
		return n.Width == ccAvatarSize && n.Height == ccAvatarSize && n.Shape == ui.ShapeCircle
	})
	if avatar == nil || avatar.Kind != ui.KindCapsule {
		t.Fatalf("identity avatar = %+v, want circular fallback", avatar)
	}
	icon := findNode(avatar, func(n *ui.Node) bool { return n.Kind == ui.KindIcon })
	if icon == nil || icon.Icon != "person" {
		t.Fatalf("fallback icon = %+v, want person", icon)
	}
}

func TestHomeIdentityUsesDecodedProfileImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "face.png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	source := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			source.Set(x, y, color.RGBA{R: 0xff, A: 0xff})
		}
	}
	if err := png.Encode(file, source); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	worker := icons.NewWorker(icons.NewResolver("", nil), nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = worker.Run(ctx) }()
	key := icons.Square(path, ccAvatarSize)
	if _, _, err := worker.Request(key); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := worker.Lookup(key); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("profile image did not decode")
		}
		time.Sleep(time.Millisecond)
	}

	r := &Registry{controlIdentity: ccIdentity{ImagePath: path}, trayIcons: worker}
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme(), scale120: 120}
	avatar := findNode(ccHome(r, h).Children[0], func(n *ui.Node) bool {
		return n.Width == ccAvatarSize && n.Height == ccAvatarSize && n.Shape == ui.ShapeCircle
	})
	if avatar == nil || avatar.Kind != ui.KindImage || avatar.Image == nil {
		t.Fatalf("identity avatar = %+v, want decoded circular image", avatar)
	}
}

func TestFailedProfileImageIsRemembered(t *testing.T) {
	key := icons.Square("/tmp/unsupported.face", ccAvatarSize)
	r := &Registry{controlIdentity: ccIdentity{ImagePath: key.Name}}
	r.applyTrayIcon(key, nil)
	if _, ok := r.controlAvatarFailed[key]; !ok {
		t.Fatal("failed profile decode was not remembered")
	}
}

func TestHomeUnavailableControlsAreDisabledAndBatteryIsAReadout(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	home := ccHome(&Registry{}, h)
	for _, name := range []string{"Mute", "Power profile", "Volume"} {
		n := findByName(home, name)
		if n == nil || !n.State.Has(ui.StateDisabled) {
			t.Errorf("unavailable %s = %+v, want disabled", name, n)
		}
	}
	if findByName(home, "Brightness") != nil || !treeHasText(home, "No adjustable display found") {
		t.Error("Brightness with no adjustable display should say so in place of its slider")
	}
	battery := findNode(home, func(n *ui.Node) bool {
		return n.Kind == ui.KindCapsule && strings.Contains(renderText(n), "Battery")
	})
	if battery == nil || battery.Focusable || battery.Action != "" || battery.Stroke != 0 || battery.Fill != ui.FillContainerHigh {
		t.Errorf("battery = %+v, want a filled non-actionable readout", battery)
	}
}

func TestHomeDNDControlUpdatesMemorySynchronously(t *testing.T) {
	r := &Registry{notify: newNotifyState()}
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	n := findByName(ccHome(r, h), "Do not disturb")
	if !h.activateControlCentre(r, n) {
		t.Fatal("DND control was not handled")
	}
	if _, on := r.notify.dndState(time.Time{}); !on {
		t.Fatal("DND control did not update the in-memory state")
	}
}

func TestHomeWallpaperControlOpensTheExistingPanel(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	n := findByName(h.root, "Wallpaper")
	if !h.activateControlCentre(r, n) {
		r.mu.Unlock()
		t.Fatal("Wallpaper control was not handled")
	}
	_, controlOpen := r.panelHosts[PanelControlCenter]
	_, wallpaperOpen := r.panelHosts[PanelWallpaper]
	r.mu.Unlock()
	if controlOpen || !wallpaperOpen {
		t.Fatalf("after Wallpaper: control open=%v wallpaper open=%v", controlOpen, wallpaperOpen)
	}
}

func TestHomeTerminalArtControlOpensItsPanel(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	n := findByName(h.root, "Terminal Art")
	if n == nil || n.Action != "cc:terminal-art" {
		r.mu.Unlock()
		t.Fatalf("Terminal Art control = %+v", n)
	}
	if !h.activateControlCentre(r, n) {
		r.mu.Unlock()
		t.Fatal("Terminal Art control was not handled")
	}
	_, controlOpen := r.panelHosts[PanelControlCenter]
	_, artOpen := r.panelHosts[PanelTerminalArt]
	_, wallpaperOpen := r.panelHosts[PanelWallpaper]
	r.mu.Unlock()
	if controlOpen || !artOpen || wallpaperOpen {
		t.Fatalf("after Terminal Art: control=%v art=%v wallpaper=%v", controlOpen, artOpen, wallpaperOpen)
	}
}

func TestWeatherPageKeepsTodayAndFourForecastSlots(t *testing.T) {
	r := &Registry{}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}
	page := ccWeather(r, h)
	if page.Height != ccPageH || page.Gap != theme.MarginL || len(page.Children) != 2 {
		t.Fatalf("weather page = %+v, want a Today block above the forecast strip", page)
	}
	if page.Children[0].Height != ccTodayH || page.Children[1].Height != ccForecastH || len(page.Children[1].Children) != 4 {
		t.Fatalf("weather blocks = %+v, want Today plus four stable forecast cells", page.Children)
	}
	if got := renderText(page.Children[1]); strings.Count(got, ccDash) < 4 {
		t.Errorf("empty forecast = %q, want a dash in every stable slot", got)
	}
}

func TestWeatherPageUsesTheHeroInformationBudget(t *testing.T) {
	r := &Registry{reading: observedWeather()}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}
	today := ccWeather(r, h).Children[0]
	if today.Kind != ui.KindCapsule || today.Height != ccTodayH {
		t.Fatalf("Today card = %+v, want the full hero card", today)
	}
	stack := today.Children[0]
	if stack.Kind != ui.KindStack || len(stack.Children) < 1 || stack.Children[0].Kind != ui.KindEffect || stack.Children[0].Key != weatherTodayEffectKey {
		t.Fatalf("Today content = %+v, want the stable effect-first hero stack", stack)
	}
	texts := collectTooltipLines(today)
	// Same budget as the standalone hero: the facts survive on the meta line.
	for _, want := range []string{"18°C", "Clear", "Low 6°", "High 22°", "feels 10°C", "10.4 km/h NE", "62%"} {
		if !hasLine(texts, want) {
			t.Fatalf("Today texts %q are missing %q", texts, want)
		}
	}
	for _, forbidden := range []string{"Temperature max", "Temperature min", "UV index", "Timezone", "Sunrise", "Sunset", "Precip chance", "Elevation"} {
		if hasLine(texts, forbidden) {
			t.Fatalf("Today texts %q still contain retired field %q", texts, forbidden)
		}
	}
}

func TestWeatherUpdateRebuildsAnOpenControlCentre(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	h.section = "weather"
	r.rebuildPanel(h)
	r.mu.Unlock()
	r.UpdateWeather(services.Reading{Observed: true, Temperature: 23, Unit: services.UnitCelsius})
	r.mu.Lock()
	got := renderText(h.root)
	r.mu.Unlock()
	if !strings.Contains(got, "23°C") {
		t.Fatalf("weather update left the control centre stale: %q", got)
	}
}

func TestHomeRebuildsForClockAndMetricUpdates(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	before := h.root
	r.mu.Unlock()
	now := time.Date(2026, 9, 10, 13, 45, 0, 0, time.UTC)
	r.UpdateClock(now)
	r.mu.Lock()
	afterClock := h.root
	clockText := renderText(h.root)
	r.mu.Unlock()
	if afterClock == before || !strings.Contains(clockText, "13:45") {
		t.Fatalf("clock update left Home stale: %q", clockText)
	}
	r.UpdateMetrics(services.Snapshot{CollectedAt: now})
	r.mu.Lock()
	afterMetrics := h.root
	r.mu.Unlock()
	if afterMetrics == afterClock {
		t.Fatal("metric update did not rebuild Home")
	}
}

func TestAudioPageHasNoDevicePicker(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "audio", theme: DefaultTheme()}
	got := renderText(ccAudio(&Registry{}, h))
	for _, banned := range []string{"Output device", "Sink", "Device"} {
		if strings.Contains(got, banned) {
			t.Errorf("audio page drew %q: the service reports level and mute only", banned)
		}
	}
	for _, want := range []string{"Output", "Volume", "Input", "Audio mixer"} {
		if !strings.Contains(got, want) {
			t.Errorf("audio page %q is missing %q", got, want)
		}
	}
}

func TestControlCentreNativePagesFillTheBody(t *testing.T) {
	r := &Registry{notify: newNotifyState(), now: time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		section string
		want    []string
	}{
		{section: "audio", want: []string{"Volume", "Input", "Audio mixer"}},
		{section: "monitor", want: []string{"CPU", "Memory", "Temperature", "GPU", "Storage", "Network", "Disk I/O"}},
		{section: "network", want: []string{"Network", "Wi-Fi", "Ethernet"}},
		{section: "power", want: []string{"Battery", "Power profile", "Power menu"}},
		{section: "calendar", want: []string{"September 2026", "Previous month", "Next month"}},
		{section: "notifications", want: []string{"Do not disturb", "Clear all", "No notifications"}},
	} {
		t.Run(tc.section, func(t *testing.T) {
			h := &PanelHost{id: PanelControlCenter, section: tc.section, theme: DefaultTheme()}
			page := ccPage(r, h)
			if page.Height != 480 {
				t.Errorf("%s page height = %d, want the full 480px body", tc.section, page.Height)
			}
			got := renderText(page)
			for _, want := range tc.want {
				if !strings.Contains(got, want) && findByName(page, want) == nil {
					t.Errorf("%s page %q is missing %q", tc.section, got, want)
				}
			}
		})
	}
}

func TestControlCentreNotificationsClearAllUsesServiceScopes(t *testing.T) {
	r := &Registry{notify: newNotifyState(), notifySender: &fakeNotifySender{}}
	h := &PanelHost{id: PanelControlCenter, section: "notifications", theme: DefaultTheme()}
	if n := findByName(ccNotifications(r, h), "Clear all"); n == nil || n.Action != "" || !n.State.Has(ui.StateDisabled) {
		t.Fatalf("Clear all with nothing to clear = %+v, want it disabled", n)
	}
	r.notify.history = append(r.notify.history, protocol.HistoryEntry{ID: 1, Summary: "Hello"})
	h.root = ccNotifications(r, h)
	h.focus = ui.Focusables(h.root)
	h.roving.Count = len(h.focus)
	for i, n := range h.focus {
		if n.Name == "Clear all" {
			h.roving.Set(i)
			break
		}
	}
	if !h.activate(r) {
		t.Fatal("control centre clear action was not handled")
	}
	got := r.notifySender.(*fakeNotifySender).cmds
	if len(got) != 2 || got[0].Kind != protocol.CommandDismissAll || got[1].Kind != protocol.CommandHistoryClear {
		t.Fatalf("clear commands = %+v, want dismiss-all then history.clear", got)
	}
}

func TestControlCentreNotificationCardsKeepNotificationImages(t *testing.T) {
	iconPath := filepath.Join(t.TempDir(), "app-icon.png")
	writeLauncherPNG(t, iconPath)
	decoded := make(chan *ui.Image, 1)
	worker := icons.NewWorker(icons.NewResolver("", nil), func(key icons.Key, image *ui.Image) {
		if key.Name == iconPath {
			decoded <- image
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = worker.Run(ctx) }()
	key := icons.Square(iconPath, notifyIconRaster)
	if _, _, err := worker.Request(key); err != nil {
		t.Fatal(err)
	}
	var appIcon *ui.Image
	select {
	case appIcon = <-decoded:
	case <-time.After(time.Second):
		t.Fatal("app icon was not decoded")
	}
	if appIcon == nil {
		t.Fatal("app icon did not decode")
	}

	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	r.trayIcons = worker
	n := note(71, "active")
	n.AppIcon = iconPath
	n.Image = notificationTestImage(t, 2, 2, color.RGBA{R: 0x90, A: 0xff})
	r.applyNotify(snap(1, n))
	history := protocol.HistoryEntry{ID: 72, AppName: n.AppName, AppIcon: iconPath, Timestamp: n.Timestamp, Image: n.Image}
	r.applyNotify(delta(1, 2, protocol.Delta{Kind: protocol.DeltaHistoryAdded, History: &history}))

	h := &PanelHost{id: PanelControlCenter, section: "notifications", theme: DefaultTheme()}
	r.mu.Lock()
	want := r.notificationRasterLocked(n.Image)
	page := ccNotifications(r, h)
	r.mu.Unlock()
	if want == nil || want == appIcon {
		t.Fatal("notification raster did not differ from the cached app icon")
	}
	var leadImages []*ui.Image
	var visit func(*ui.Node)
	visit = func(node *ui.Node) {
		if node.Kind == ui.KindImage && node.Name == n.AppName {
			leadImages = append(leadImages, node.Image)
		}
		for _, child := range node.Children {
			visit(child)
		}
	}
	visit(page)
	if len(leadImages) != 2 {
		t.Fatalf("notification lead images = %d, want active and history cards", len(leadImages))
	}
	for _, got := range leadImages {
		if got != want {
			t.Fatal("control centre replaced notification artwork with the app icon")
		}
	}
}

func TestCalendarPageUsesTheHostMonthDelta(t *testing.T) {
	r := &Registry{now: time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC)}
	h := &PanelHost{id: PanelControlCenter, section: "calendar", monthDelta: 1, theme: DefaultTheme()}
	if got := renderText(ccCalendar(r, h)); !strings.Contains(got, "October 2026") {
		t.Fatalf("calendar monthDelta was ignored: %q", got)
	}
}

func TestControlCentreLoadsPowerProfilesForItsOwnHost(t *testing.T) {
	r := newPanelRegistry(t)
	r.lookPath = func(string) (string, error) { return "/usr/bin/powerprofilesctl", nil }
	r.runArgvOutput = func([]string) (string, error) { return starredPowerProfilesList, nil }
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		h := r.panelHosts[PanelControlCenter]
		loaded := h != nil && h.profilesOK && h.profileActive == "balanced"
		r.mu.Unlock()
		if loaded {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("control centre never adopted the power profile list")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNotificationUpdateRebuildsAnOpenControlCentre(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	h.section = "notifications"
	r.rebuildPanel(h)
	r.mu.Unlock()
	r.applyNotify(snap(1, note(1, "Mailbox")))
	r.mu.Lock()
	got := renderText(h.root)
	r.mu.Unlock()
	if !strings.Contains(got, "Mailbox") {
		t.Fatalf("notification update left the control centre stale: %q", got)
	}
}

func TestControlCentrePagesLayOutAtTheContractSize(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{BarEdge: "top", BarZone: 40}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, r, 2)
	for _, section := range []string{"home", "audio", "privacy", "monitor", "power", "weather", "calendar", "notifications"} {
		t.Run(section, func(t *testing.T) {
			r.mu.Lock()
			defer r.mu.Unlock()
			h := r.panelHosts[PanelControlCenter]
			h.section = section
			r.rebuildPanel(h)
			size := panelTargetSize(PanelControlCenter)
			if err := h.configure(size.W, size.H, int(ui.ScaleUnit)); err != nil {
				t.Fatalf("%s does not lay out at %dx%d: %v", section, size.W, size.H, err)
			}
			assertLaidOut(t, PanelControlCenter, h.root)
		})
	}
}

// The rail is one fixed column beside the body. Every destination has to land
// inside the panel's padded height: Settings is last, so it is the one a spacing
// change pushes past the edge.
func TestControlCentreRailFitsThePanel(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{BarEdge: "top", BarZone: 40}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, r, 2)
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.panelHosts[PanelControlCenter]
	size := panelTargetSize(PanelControlCenter)
	if err := h.configure(size.W, size.H, int(ui.ScaleUnit)); err != nil {
		t.Fatal(err)
	}
	rail := h.root.Children[0]
	limit := h.root.Bounds.Y + h.root.Bounds.H - ccPanelPad
	for _, entry := range rail.Children {
		if entry.Kind != ui.KindButton {
			continue
		}
		if got := entry.Bounds.Y + entry.Bounds.H; got > limit {
			t.Errorf("rail %q ends at %d, past the padded panel edge %d", entry.Name, got, limit)
		}
	}
}

func TestHomeWeatherCardCarriesTheWeatherEffect(t *testing.T) {
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	var effects []*ui.Node
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n.Kind == ui.KindEffect {
			effects = append(effects, n)
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(ccHome(&Registry{reading: observedWeather()}, h))
	if len(effects) != 1 || effects[0].Key != weatherHomeEffectKey {
		t.Fatalf("Home effects = %+v, want one %q scene", effects, weatherHomeEffectKey)
	}

	effects = nil
	walk(ccHome(&Registry{}, h))
	if len(effects) != 0 {
		t.Fatalf("Home without a reading has effects %+v, want none", effects)
	}
}

func TestControlCentreShowsCommandFailuresInline(t *testing.T) {
	r := &Registry{notify: newNotifyState()}
	for _, section := range []string{"home", "power"} {
		h := &PanelHost{id: PanelControlCenter, section: section, theme: DefaultTheme(), errLabel: "command failed"}
		if got := renderText(ccPage(r, h)); !strings.Contains(got, "command failed") {
			t.Errorf("%s page hid the command failure: %q", section, got)
		}
	}
}

func TestControlCentreHeaderRoutesPanelsAndClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action string
		want   PanelID
		closed bool
	}{
		{name: "settings", action: "cc:settings", want: PanelSettings},
		{name: "power", action: "cc:power", want: PanelPower},
		{name: "close", action: "cc:close", closed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPanelRegistry(t)
			if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
				t.Fatal(err)
			}
			r.mu.Lock()
			h := r.panelHosts[PanelControlCenter]
			for i, n := range h.focus {
				if n.Action == tc.action {
					h.roving.Set(i)
					break
				}
			}
			if !h.activate(r) {
				r.mu.Unlock()
				t.Fatalf("%s did not activate", tc.action)
			}
			_, controlOpen := r.panelHosts[PanelControlCenter]
			_, targetOpen := r.panelHosts[tc.want]
			r.mu.Unlock()
			if controlOpen || (!tc.closed && !targetOpen) {
				t.Errorf("after %s: control open=%v target open=%v", tc.action, controlOpen, targetOpen)
			}
		})
	}
}

func TestCaffeineTogglesThroughTheRegistryHook(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	started := make(chan struct{})
	released := make(chan struct{})
	r.startInhibit = func() (io.Closer, error) {
		close(started)
		return closerFunc(func() error { close(released); return nil }), nil
	}
	r.setCaffeine(h, true)
	r.mu.Unlock()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("caffeine never started the idle inhibit")
	}
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		on := r.inhibit != nil
		r.mu.Unlock()
		if on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("started inhibit was not retained")
		}
		time.Sleep(time.Millisecond)
	}
	r.mu.Lock()
	r.setCaffeine(h, false)
	r.mu.Unlock()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("turning caffeine off did not release the inhibit")
	}
}

func TestCaffeineHoldIsReleasedOnClose(t *testing.T) {
	r := NewRegistry(config.Default())
	released := false
	r.mu.Lock()
	r.inhibit = closerFunc(func() error { released = true; return nil })
	r.mu.Unlock()
	r.Close()
	if !released {
		t.Fatal("the idle inhibit outlived the shell")
	}
}

func TestCaffeinePresetValues(t *testing.T) {
	options, values := caffeinePresetOptions(nil)
	wantOptions := []string{"Off", "15m", "30m", "1h", "2h", "4h", "8h", "Indefinite"}
	wantValues := []string{"off", "15m", "30m", "1h", "2h", "4h", "8h", "indefinite"}
	if !slices.Equal(options, wantOptions) || !slices.Equal(values, wantValues) {
		t.Fatalf("preset options/values = %v / %v, want %v / %v", options, values, wantOptions, wantValues)
	}
	wantDurations := []time.Duration{0, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 0}
	wantActive := []bool{false, true, true, true, true, true, true, true}
	for i, value := range values {
		got, ok := caffeinePresetFor(value)
		if !ok || got.duration != wantDurations[i] || got.active != wantActive[i] {
			t.Errorf("preset %q = %+v, %v; want duration %s active %v", value, got, ok, wantDurations[i], wantActive[i])
		}
	}
	if _, ok := caffeinePresetFor("unexpected"); ok {
		t.Fatal("unknown preset was accepted")
	}
}

func TestCaffeineRemainingMinutes(t *testing.T) {
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(2 * time.Minute)
	for _, tc := range []struct {
		name string
		now  time.Time
		want int
	}{
		{name: "exact minutes", now: now, want: 2},
		{name: "partial minute rounds up", now: now.Add(time.Nanosecond), want: 2},
		{name: "under one minute", now: deadline.Add(-time.Second), want: 1},
		{name: "at deadline", now: deadline, want: 0},
		{name: "after deadline", now: deadline.Add(time.Second), want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := caffeineRemainingMinutes(deadline, tc.now); got != tc.want {
				t.Fatalf("remaining minutes = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCaffeinePresetStateAndTimerReplacement(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	r.startInhibit = func() (io.Closer, error) {
		return closerFunc(func() error { close(released); return nil }), nil
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	r.setCaffeinePreset(h, "15m")
	firstDeadline, firstTimer := r.inhibitUntil, r.inhibitTimer
	r.mu.Unlock()
	if firstDeadline.IsZero() || firstTimer == nil {
		t.Fatal("15m did not install a wall-clock deadline and timer")
	}
	waitUntil := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		started := r.inhibit != nil
		r.mu.Unlock()
		if started {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatal("timed preset did not start its inhibitor")
		}
		time.Sleep(time.Millisecond)
	}
	r.mu.Lock()
	r.setCaffeinePreset(h, "30m")
	secondDeadline, secondTimer := r.inhibitUntil, r.inhibitTimer
	if !secondDeadline.After(firstDeadline) || secondTimer == nil || secondTimer == firstTimer {
		r.mu.Unlock()
		t.Fatalf("replacement deadline/timer = %v / %p; first was %v / %p", secondDeadline, secondTimer, firstDeadline, firstTimer)
	}
	if firstTimer.Stop() {
		r.mu.Unlock()
		t.Fatal("replacement left the first expiry timer running")
	}
	r.mu.Unlock()

	r.caffeineTimerExpired(firstDeadline)
	r.mu.Lock()
	if !r.inhibitWanted || !r.inhibitUntil.Equal(secondDeadline) {
		r.mu.Unlock()
		t.Fatal("stale timer expired the replacement preset")
	}
	r.setCaffeinePreset(h, "indefinite")
	if r.inhibitTimer != nil || !r.inhibitUntil.IsZero() || !r.inhibitWanted {
		r.mu.Unlock()
		t.Fatal("Indefinite retained a timer or lost the inhibit")
	}
	r.setCaffeinePreset(h, "off")
	r.mu.Unlock()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("Off did not release the inhibitor")
	}
}

func TestCaffeineExpiresOnResumeAndKeepsExternalInhibitors(t *testing.T) {
	r := newPanelRegistry(t)
	released := false
	r.SetExternalInhibitors([]services.ScreenSaverInhibitor{{App: "mpv", Cookie: 1}})
	now := time.Now().Round(0)
	r.mu.Lock()
	r.inhibitWanted = true
	r.inhibitDuration = 15 * time.Minute
	r.inhibitUntil = now.Add(-time.Second)
	r.inhibit = closerFunc(func() error { released = true; return nil })
	r.mu.Unlock()

	// The resume handler feeds current wall time through UpdateClock.
	r.UpdateClock(now)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inhibitWanted || !r.inhibitUntil.IsZero() || r.inhibitTimer != nil || !released {
		t.Fatalf("expired Caffeine state = wanted %v, deadline %v, timer %v, released %v", r.inhibitWanted, r.inhibitUntil, r.inhibitTimer, released)
	}
	if len(r.externalInhibitors) != 1 || r.externalInhibitors[0].App != "mpv" {
		t.Fatalf("external inhibitors changed during Caffeine expiry: %+v", r.externalInhibitors)
	}
}

func TestCaffeineCloseStopsExpiryTimer(t *testing.T) {
	r := NewRegistry(config.Default())
	r.inhibitTimer = time.AfterFunc(time.Hour, func() {})
	timer := r.inhibitTimer
	r.Close()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inhibitTimer != nil || timer.Stop() {
		t.Fatal("Registry.Close left the Caffeine expiry timer running")
	}
}

func TestCaffeineTimerExpiresWithoutClockUpdate(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	deadline := time.Now().Round(0).Add(-time.Second)
	r.mu.Lock()
	r.inhibitWanted = true
	r.inhibitDuration = 15 * time.Minute
	r.inhibitUntil = deadline
	r.inhibit = closerFunc(func() error { close(released); return nil })
	r.inhibitTimer = time.AfterFunc(time.Hour, func() {})
	r.mu.Unlock()

	r.caffeineTimerExpired(deadline)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("expiry timer did not release the inhibitor")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inhibitWanted || !r.inhibitUntil.IsZero() || r.inhibitTimer != nil {
		t.Fatalf("timer expiry left Caffeine active: wanted %v, deadline %v, timer %v", r.inhibitWanted, r.inhibitUntil, r.inhibitTimer)
	}
}

func TestCaffeineTimedStartFailureClearsDeadline(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	r.startInhibit = func() (io.Closer, error) {
		close(started)
		return nil, errors.New("caffeine denied")
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	r.setCaffeinePreset(h, "15m")
	timer := r.inhibitTimer
	r.mu.Unlock()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed Caffeine did not attempt inhibitor startup")
	}
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		cleared := !r.inhibitWanted && r.inhibitDuration == 0 && r.inhibitUntil.IsZero() && r.inhibitTimer == nil
		label := h.errLabel
		r.mu.Unlock()
		if cleared && label == "caffeine denied" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("failed start did not clear timer and preset: cleared=%v error=%q", cleared, label)
		}
		time.Sleep(time.Millisecond)
	}
	if timer == nil || timer.Stop() {
		t.Fatal("failed startup left its expiry timer running")
	}
}

func TestCaffeineControlCentreMenu(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.panelHosts[PanelControlCenter]
	menu := findAction(h.root, "cc:caffeine-preset")
	if menu == nil || menu.Kind != ui.KindMenu || menu.Role != "combobox" || menu.Name != "Caffeine" || !menu.Focusable {
		t.Fatalf("Caffeine menu = %+v, want a focusable accessible combobox", menu)
	}
	model := h.menus["cc:caffeine-preset"]
	if model == nil || !slices.Equal(model.options, []string{"Off", "15m", "30m", "1h", "2h", "4h", "8h", "Indefinite"}) ||
		!slices.Equal(model.values, []string{"off", "15m", "30m", "1h", "2h", "4h", "8h", "indefinite"}) {
		t.Fatalf("Caffeine menu options = %+v, want all eight presets", model)
	}
}

func TestCaffeineMenuSelection(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	r.startInhibit = func() (io.Closer, error) {
		started <- struct{}{}
		return closerFunc(func() error { return nil }), nil
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	for i, node := range h.focus {
		if node.Action == "cc:caffeine-preset" {
			h.roving.Set(i)
			break
		}
	}
	if !h.activate(r) || h.menu == nil || !h.menu.Opened() {
		r.mu.Unlock()
		t.Fatal("activating Caffeine did not open its preset menu")
	}
	if !h.keyInput(r, ui.KeyInput{Code: keyDown}) || !h.keyInput(r, ui.KeyInput{Code: keyEnter}) {
		r.mu.Unlock()
		t.Fatal("keyboard selection did not commit the next Caffeine preset")
	}
	if !r.inhibitWanted || r.inhibitDuration != 15*time.Minute || r.inhibitUntil.IsZero() {
		r.mu.Unlock()
		t.Fatalf("selected preset state = wanted %v, duration %s, deadline %v", r.inhibitWanted, r.inhibitDuration, r.inhibitUntil)
	}
	r.mu.Unlock()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("selecting 15m did not start the inhibitor")
	}
}

func TestCaffeineRemainingInMenu(t *testing.T) {
	r := newPanelRegistry(t)
	if err := r.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	h := r.panelHosts[PanelControlCenter]
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	r.now = now
	r.inhibitWanted = true
	r.inhibitDuration = 30 * time.Minute
	r.inhibitUntil = now.Add(8*time.Minute + 30*time.Second)
	r.rebuildPanel(h)
	menu := findAction(h.root, "cc:caffeine-preset")
	if menu == nil || !strings.Contains(menu.Text, "9m") || !menu.State.Has(ui.StateSelected) {
		r.mu.Unlock()
		t.Fatalf("timed Caffeine menu = %+v, want rounded remaining minutes", menu)
	}
	r.inhibitDuration = 0
	r.inhibitUntil = time.Time{}
	r.rebuildPanel(h)
	menu = findAction(h.root, "cc:caffeine-preset")
	if menu == nil || !strings.Contains(menu.Text, "Indefinite") || !menu.State.Has(ui.StateSelected) {
		r.mu.Unlock()
		t.Fatalf("Indefinite Caffeine menu = %+v, want no countdown", menu)
	}
	r.inhibitWanted = false
	r.rebuildPanel(h)
	menu = findAction(h.root, "cc:caffeine-preset")
	if menu == nil || !strings.Contains(menu.Text, "Off") || menu.State.Has(ui.StateSelected) {
		r.mu.Unlock()
		t.Fatalf("Off Caffeine menu = %+v, want Off", menu)
	}
	r.mu.Unlock()
}

func TestPanelSectionValidationPrecedesMutation(t *testing.T) {
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	call := r.HandlePanelByName

	if err := r.OpenPanelByName("control-center"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	original := r.panelHosts[PanelControlCenter]
	r.mu.Unlock()
	// "session" is a panel name but not a control-centre section since
	// network joined ccSections; both must be rejected without mutation.
	for _, section := range []string{"session", "nope"} {
		if err := call("open", "control-center", section); err == nil {
			t.Errorf("section %q was accepted", section)
		}
		r.mu.Lock()
		got := r.panelHosts[PanelControlCenter]
		selected := got.section
		r.mu.Unlock()
		if got != original || selected != "home" {
			t.Fatalf("rejected section %q changed host or selection", section)
		}
	}
	if err := call("open", "control-center", "audio"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	selected := r.panelHosts[PanelControlCenter].section
	r.mu.Unlock()
	if selected != "audio" {
		t.Errorf("selected section = %q, want audio", selected)
	}
	if err := call("open", "control-center", ""); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	selected = r.panelHosts[PanelControlCenter].section
	r.mu.Unlock()
	if selected != "home" {
		t.Errorf("omitted section selected %q, want home", selected)
	}

	if err := call("open", "settings", "Appearance"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	settingsSection := r.panelHosts[PanelSettings].section
	r.mu.Unlock()
	if settingsSection != "Appearance" {
		t.Errorf("settings section = %q, want Appearance", settingsSection)
	}
}

func TestCCProfileImagePathUsesAccountPrecedence(t *testing.T) {
	home := t.TempDir()
	accounts := t.TempDir()
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("image"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	account := filepath.Join(accounts, "nomadx")
	write(account)
	if got := ccProfileImagePath(home, "nomadx", accounts); got != account {
		t.Fatalf("AccountsService fallback = %q, want %q", got, account)
	}

	face := filepath.Join(home, ".face")
	write(face)
	if got := ccProfileImagePath(home, "nomadx", accounts); got != face {
		t.Fatalf(".face precedence = %q, want %q", got, face)
	}

	icon := filepath.Join(home, ".face.icon")
	write(icon)
	if got := ccProfileImagePath(home, "nomadx", accounts); got != icon {
		t.Fatalf(".face.icon precedence = %q, want %q", got, icon)
	}
}

func TestCCProfileImagePathRejectsDirectoriesAndMissingFiles(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".face.icon"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ccProfileImagePath(home, "nomadx", t.TempDir()); got != "" {
		t.Fatalf("profile image = %q, want no regular source", got)
	}
}

func TestCCAvatarKeepsCircularGeometryForImageAndFallback(t *testing.T) {
	image := &ui.Image{Width: 1, Height: 1, Stride: 4, Pix: []byte{0xff, 0xff, 0xff, 0xff}}
	for name, tc := range map[string]struct {
		image *ui.Image
		kind  ui.Kind
	}{
		"decoded":  {image: image, kind: ui.KindImage},
		"fallback": {kind: ui.KindCapsule},
	} {
		t.Run(name, func(t *testing.T) {
			got := ccAvatarNode(tc.image)
			if got.Kind != tc.kind || got.Width != 56 || got.Height != 56 || got.Shape != ui.ShapeCircle {
				t.Fatalf("avatar = %+v, want %v 56x56 circle", got, tc.kind)
			}
			if tc.image == nil {
				icon := findNode(got, func(n *ui.Node) bool { return n.Kind == ui.KindIcon })
				if icon == nil || icon.Icon != "person" {
					t.Fatalf("fallback = %+v, want person glyph", icon)
				}
			}
		})
	}
}

func TestTheWeatherPageCarriesTheDayRange(t *testing.T) {
	r := &Registry{reading: services.Reading{
		Observed: true, Temperature: 18, Unit: services.UnitCelsius, Code: 0,
		FetchedAt: time.Now(),
		Daily: []services.Day{
			{Date: "2026-09-15", Code: 0, High: 22, Low: 6, Sunrise: "2026-09-15T06:12", Sunset: "2026-09-15T18:44"},
		},
	}}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}
	page := ccWeather(r, h)
	var texts []string
	var walk func(n *ui.Node)
	walk = func(n *ui.Node) {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(page)
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "Low 6°") || !strings.Contains(joined, "High 22°") {
		t.Fatalf("the Today card lost the day range: %q", texts)
	}
}

func TestTheWeatherPageNamesAFailedReading(t *testing.T) {
	r := &Registry{reading: services.Reading{FailedSince: time.Now()}}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}
	page := ccWeather(r, h)
	var texts []string
	var walk func(n *ui.Node)
	walk = func(n *ui.Node) {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(page)
	if !strings.Contains(strings.Join(texts, "\n"), "weather unavailable") {
		t.Fatalf("a failed reading rendered dashes instead of the failure: %q", texts)
	}
}

func TestTheWeatherPageMarksAStaleReading(t *testing.T) {
	r := &Registry{reading: services.Reading{
		Observed: true, Temperature: 18, Unit: services.UnitCelsius, Code: 0,
		FetchedAt: time.Now().Add(-90 * time.Minute), FailedSince: time.Now().Add(-30 * time.Minute),
	}}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}
	page := ccWeather(r, h)
	var texts []string
	var walk func(n *ui.Node)
	walk = func(n *ui.Node) {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(page)
	if !strings.Contains(strings.Join(texts, "\n"), "1h") {
		t.Fatalf("a stale reading does not show its age: %q", texts)
	}
}

// The Control Centre hero shows night through the effect form, the same way
// the standalone panel does. The glyph it used to rely on is gone by design.
func TestTheWeatherPageUsesTheNocturnalForm(t *testing.T) {
	night := false
	r := &Registry{reading: services.Reading{
		Observed: true, Temperature: 18, Unit: services.UnitCelsius, Code: 0,
		IsDay: &night, FetchedAt: time.Now(),
	}}
	h := &PanelHost{id: PanelControlCenter, section: "weather", theme: DefaultTheme()}

	effect := findNode(ccWeather(r, h), func(n *ui.Node) bool { return n.Kind == ui.KindEffect })
	if effect == nil || effect.Effect.Daylight != 0 {
		t.Fatalf("night Control Centre hero effect = %+v, want the nocturnal form", effect)
	}
}

// TestControlCentreSettingsPageLinksIntoThePanel is D7: the standalone panel
// stays the complete surface and the centre gets a shortcut. The centre's body
// is roughly 480 logical pixels once the rail takes its 56, so rendering one
// settings tree into both would size-constrain every future section for no
// gain.
func TestControlCentreSettingsPageLinksIntoThePanel(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelControlCenter]
	if _, ok := ccSectionFor("settings"); !ok {
		reg.mu.Unlock()
		t.Fatal("the rail has no settings destination")
	}
	h.section = "settings"
	reg.rebuildPanel(h)
	link := byAction(h.root, "settings-section:Wallpaper")
	if link == nil {
		reg.mu.Unlock()
		t.Fatal("the settings page carries no link to the Wallpaper section")
	}
	h.setFocus(link)
	h.activate(reg)
	settingsHost := reg.panelHosts[PanelSettings]
	_, controlCentreOpen := reg.panelHosts[PanelControlCenter]
	reg.mu.Unlock()

	if controlCentreOpen {
		t.Fatal("settings navigation left the control centre open")
	}
	if settingsHost == nil {
		t.Fatal("the link did not open the settings panel")
	}
	if settingsHost.section != "Wallpaper" {
		t.Fatalf("settings opened at %q, want the requested section", settingsHost.section)
	}
}

// TestControlCentreMeasuredRowsFitTheirContainers guards the fit rather than
// the heights. The quick tiles and the forecast slots were each sized to fill
// their container exactly at the old gap, so moving the ladder overflows the
// row and configure() refuses the child. TestControlCentreHomeRowTable
// proves the bands are the right height; nothing proved they still fit across.
//
// Every term is derived here. A literal width would be the same drift this
// guards against.
func TestControlCentreMeasuredRowsFitTheirContainers(t *testing.T) {
	t.Parallel()
	h := &PanelHost{id: PanelControlCenter, section: "home", theme: DefaultTheme()}
	body := ccBodyWidth(h)

	home := ccHome(&Registry{}, h)
	for _, tc := range []struct {
		name string
		row  *ui.Node
	}{{"top", home.Children[0]}, {"toggle", home.Children[1]}} {
		used := (len(tc.row.Children) - 1) * tc.row.Gap
		for _, c := range tc.row.Children {
			used += c.Width
		}
		if used > body {
			t.Errorf("%s row uses %dpx across a %dpx body", tc.name, used, body)
		}
	}
	split := home.Children[2]
	left, right := split.Children[0], split.Children[1]
	if used := left.Width + split.Gap + right.Width; used > body {
		t.Errorf("Home split uses %dpx across a %dpx body", used, body)
	}
	for i, row := range right.Children {
		if len(row.Children) != 2 {
			t.Fatalf("quick tile row %d holds %d tiles, want 2", i, len(row.Children))
		}
		if used := row.Children[0].Width + row.Gap + row.Children[1].Width; used > right.Width {
			t.Errorf("quick tile row %d uses %dpx in a %dpx column", i, used, right.Width)
		}
	}

	forecast := ccWeather(&Registry{}, h).Children[1]
	used := max(len(forecast.Children)-1, 0) * forecast.Gap
	for _, day := range forecast.Children {
		used += day.Width
	}
	if used > body {
		t.Errorf("forecast uses %dpx across a %dpx body", used, body)
	}
}

// withCalendarPlugin stands in for a running org.sysc.calendar: a plugin host
// holding one slot whose store was loaded from state, the way ensure loads it.
func withCalendarPlugin(t *testing.T, r *Registry, state string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ccCalendarPluginID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.StateFileName), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := plugin.OpenStore(root, ccCalendarPluginID)
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in has no runtime to stop, so a registry's Close must see
	// whatever host it held before.
	prev := r.plugins
	t.Cleanup(func() { r.plugins = prev })
	r.plugins = &pluginHost{r: r, slots: map[string]*pluginSlot{ccCalendarPluginID: {store: store}}}
}

const calendarSnapshotState = `{"control_center":{"generated":"2026-09-10T10:00:00Z","sources":2,` +
	`"days":{"2026-09-12":3,"2026-09-15":1,"2026-09-30":5},"upcoming":[` +
	`{"start":"2026-09-12T09:00:00Z","summary":"Standup","calendar":"Work"},` +
	`{"start":"2026-09-15","summary":"Rent","all_day":true},` +
	`{"start":"2026-09-30T18:30:00Z","summary":"Dinner","calendar":"Home"}]}}`

func TestCalendarPageRendersPluginSnapshotEvents(t *testing.T) {
	t.Parallel()
	r := &Registry{now: time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC)}
	withCalendarPlugin(t, r, calendarSnapshotState)
	h := &PanelHost{id: PanelControlCenter, section: "calendar", theme: DefaultTheme()}
	page := ccCalendar(r, h)
	got := renderText(page)
	for _, want := range []string{"Standup", "Open calendar", "Work"} {
		if !strings.Contains(got, want) {
			t.Fatalf("calendar page lost snapshot content %q: %q", want, got)
		}
	}
	// Three events on the 12th, one on the 15th, five capped at three on the
	// 30th: seven accent dots in all.
	dots := 0
	for _, n := range findAllKind(page, ui.KindCapsule) {
		if n.Fill == ui.FillAccent && len(n.Children) == 0 {
			dots++
		}
	}
	if dots != 7 {
		t.Fatalf("calendar page drew %d event dots, want 7", dots)
	}
}

func TestCalendarPageRebuildsWhenPluginPublishes(t *testing.T) {
	reg := newPanelRegistryWithoutBridge(t)
	reg.now = time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC)
	state, err := plugin.OpenStore(t.TempDir(), ccCalendarPluginID)
	if err != nil {
		t.Fatal(err)
	}
	var stateDoc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(calendarSnapshotState), &stateDoc); err != nil {
		t.Fatal(err)
	}
	oldSnapshot := json.RawMessage(strings.Replace(string(stateDoc[ccCalendarStateKey]), "Standup", "Old standup", 1))
	newSnapshot := json.RawMessage(strings.Replace(string(stateDoc[ccCalendarStateKey]), "Standup", "Updated standup", 1))
	if err := state.Set(context.Background(), ccCalendarStateKey, oldSnapshot); err != nil {
		t.Fatal(err)
	}
	host := &pluginHost{r: reg, slots: map[string]*pluginSlot{
		ccCalendarPluginID: {store: state},
	}}
	reg.mu.Lock()
	reg.plugins = host
	reg.mu.Unlock()
	t.Cleanup(func() {
		reg.mu.Lock()
		if reg.plugins == host {
			reg.plugins = nil
		}
		reg.mu.Unlock()
	})
	if err := reg.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	reg.mu.Lock()
	if err := reg.selectPanelSectionLocked(PanelControlCenter, "calendar"); err != nil {
		reg.mu.Unlock()
		t.Fatal(err)
	}
	h := reg.panelHosts[PanelControlCenter]
	before := renderText(h.root)
	reg.mu.Unlock()
	if !strings.Contains(before, "Old standup") {
		t.Fatalf("initial calendar page = %q, want the stored snapshot", before)
	}
	for len(reg.invalidations) > 0 {
		<-reg.invalidations
	}

	runtime := plugin.NewRuntime(plugin.Candidate{Manifest: plugin.Manifest{ID: ccCalendarPluginID}}, plugin.RuntimeOptions{})
	env := host.callEnv(ccCalendarPluginID, runtime, state)
	env.Granted = []plugin.Capability{plugin.CapStateWrite}
	params, err := json.Marshal(v1.StateSetParams{Key: ccCalendarStateKey, Value: newSnapshot})
	if err != nil {
		t.Fatal(err)
	}
	reply := plugin.NewDispatcher(env).Handle(context.Background(), &v1.HostCall{
		ID: "calendar-snapshot", Call: v1.CallStateSet, Params: params,
	})
	if !reply.OK {
		t.Fatalf("state.set reply = %+v", reply)
	}
	want := wayland.Invalidation{Global: 7, SurfaceID: panelSurfaceID(PanelControlCenter)}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case inv := <-reg.invalidations:
			if inv != want {
				t.Fatalf("calendar invalidation = %+v, want %+v", inv, want)
			}
			reg.mu.Lock()
			got := renderText(h.root)
			reg.mu.Unlock()
			if strings.Contains(got, "Updated standup") {
				return
			}
		case <-timer.C:
			reg.mu.Lock()
			got := renderText(h.root)
			reg.mu.Unlock()
			t.Fatalf("calendar page remained stale after state.set: %q", got)
		}
	}
}

const privacySnapshotFixture = `{"schema":1,"available":true,"generated_at":"2026-10-20T12:00:00Z","catalog_rev":"r1","overall":{"grade":"red","findings":1,"high":1},"network":{"vpn":{"state":"unknown","default_route_via_tunnel":false,"dns_contained":false,"ipv6_contained":true,"defects":[]},"telemetry_connections_unknown":true},"categories":[{"id":"browser","name":"Browser","grade":"red","installed":[{"id":"chrome","name":"Google Chrome","grade":"red"}],"installed_shown":1,"installed_total":1,"installed_truncated":false,"worst":{"id":"chrome","name":"Google Chrome","grade":"red"}}],"categories_shown":1,"categories_total":1,"categories_truncated":false,"findings":[{"id":"browser.chrome","severity":"high","grade":"red","category":"browser","title":"Google Chrome","summary":"Catalogue risk","actions":[]}],"findings_shown":1,"findings_total":1,"findings_truncated":false,"reduced":[{"fact":"network.telemetry","effect":"Live endpoint attribution is unavailable."}],"reduced_shown":1,"reduced_total":1,"reduced_truncated":false}`
const privacyUnavailableSnapshotFixture = `{"schema":1,"available":false,"reason":"privacybit was not found","generated_at":"2026-10-20T12:00:00Z","overall":{"grade":"unknown"},"network":{"vpn":{"state":"unknown","defects":[]},"telemetry_connections_unknown":true},"categories":[],"categories_shown":0,"categories_total":0,"categories_truncated":false,"findings":[],"findings_shown":0,"findings_total":0,"findings_truncated":false,"reduced":[],"reduced_shown":0,"reduced_total":0,"reduced_truncated":false}`

func TestParsePrivacySnapshotAcceptsBoundedAvailableAndUnavailableStates(t *testing.T) {
	t.Parallel()

	got, err := parseCCPrivacySnapshot([]byte(privacySnapshotFixture))
	if err != nil {
		t.Fatalf("parse available snapshot: %v", err)
	}
	if !got.Available || got.Overall.Grade != "red" || len(got.Categories) != 1 || !got.Network.TelemetryConnectionsUnknown {
		t.Fatalf("parsed snapshot lost audit state: %+v", got)
	}

	got, err = parseCCPrivacySnapshot([]byte(privacyUnavailableSnapshotFixture))
	if err != nil {
		t.Fatalf("parse unavailable snapshot: %v", err)
	}
	if got.Available || got.Overall.Grade != "unknown" || got.Reason == "" || got.Hint != "" {
		t.Fatalf("unavailable state was not explicit and unknown: %+v", got)
	}
}

func TestParsePrivacySnapshotRejectsInvalidOrUnboundedStates(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"empty":         "",
		"malformed":     "{",
		"future schema": strings.Replace(privacySnapshotFixture, `"schema":1`, `"schema":2`, 1),
		"invalid grade": strings.Replace(privacySnapshotFixture, `"overall":{"grade":"red"`, `"overall":{"grade":"excellent"`, 1),
		"category hides installed app grade": strings.Replace(privacySnapshotFixture,
			`"name":"Browser","grade":"red","installed"`, `"name":"Browser","grade":"green","installed"`, 1),
		"category hides unknown worst app": strings.Replace(privacySnapshotFixture,
			`"worst":{"id":"chrome","name":"Google Chrome","grade":"red"}`,
			`"worst":{"id":"chrome","name":"Google Chrome","grade":"unknown"}`, 1),
		"overall hides red category": strings.Replace(privacySnapshotFixture,
			`"overall":{"grade":"red"`, `"overall":{"grade":"amber"`, 1),
		"overall hides unknown category": strings.Replace(privacySnapshotFixture,
			`"name":"Browser","grade":"red","installed"`, `"name":"Browser","grade":"unknown","installed"`, 1),
		"overall hides red sandbox": strings.Replace(
			strings.ReplaceAll(strings.Replace(privacySnapshotFixture,
				`"overall":{"grade":"red"`, `"overall":{"grade":"amber"`, 1),
				`"grade":"red"`, `"grade":"green"`),
			`,"network":`, `,"sandbox":{"applicable":true,"grade":"red"},"network":`, 1),
		"invalid sandbox grade": strings.Replace(privacySnapshotFixture,
			`,"network":`, `,"sandbox":{"applicable":true,"grade":"perfect"},"network":`, 1),
		"telemetry false": strings.Replace(privacySnapshotFixture, `"telemetry_connections_unknown":true`, `"telemetry_connections_unknown":false`, 1),
		"bad list count":  strings.Replace(privacySnapshotFixture, `"findings_shown":1`, `"findings_shown":6`, 1),
		"oversized":       strings.Repeat("x", 128*1024+1),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCCPrivacySnapshot([]byte(raw)); err == nil {
				t.Fatal("invalid snapshot was accepted")
			}
		})
	}
}

func TestPrivacySnapshotReaderTreatsMissingPluginStateAsUnavailable(t *testing.T) {
	t.Parallel()

	if got, err := ccPrivacySnapshotFor(nil); got != nil || err != nil {
		t.Fatalf("nil registry produced a snapshot or error: snapshot=%+v err=%v", got, err)
	}
	if got, err := ccPrivacySnapshotFor(&Registry{}); got != nil || err != nil {
		t.Fatalf("registry without plugin state produced a snapshot or error: snapshot=%+v err=%v", got, err)
	}

	r := &Registry{}
	withPrivacyPlugin(t, r, `{"control_center":`+privacySnapshotFixture+`}`)
	got, err := ccPrivacySnapshotFor(r)
	if err != nil || got == nil || !got.Available || got.Overall.Grade != "red" {
		t.Fatalf("valid running-plugin state was not read: %+v", got)
	}
}

func withPrivacyPlugin(t *testing.T, r *Registry, state string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ccPrivacyPluginID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.StateFileName), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := plugin.OpenStore(root, ccPrivacyPluginID)
	if err != nil {
		t.Fatal(err)
	}
	prev := r.plugins
	t.Cleanup(func() { r.plugins = prev })
	r.plugins = &pluginHost{r: r, slots: map[string]*pluginSlot{ccPrivacyPluginID: {store: store}}}
}

func TestPrivacyPageKeepsCaptureRowsAndShowsUnavailableAudit(t *testing.T) {
	t.Parallel()

	h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
	page := ccPrivacy(nil, h)
	if len(page.Children) != 2 {
		t.Fatalf("privacy page has %d cards, want capture activity and one audit summary", len(page.Children))
	}
	got := renderText(page)
	for _, want := range []string{
		"Capture activity", "Microphone", "Camera", "Screen sharing",
		"Privacy audit", "Unrated", "No audit result is available", "Open full audit",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("privacy page lost %q: %q", want, got)
		}
	}
	for _, stale := range []string{"Saved report", "Run scan", "Categories", "Google Chrome"} {
		if strings.Contains(got, stale) {
			t.Fatalf("privacy summary repeats full audit detail %q: %q", stale, got)
		}
	}
	if button := findAction(page, "cc:privacy-open"); button == nil || button.Name == "" {
		t.Fatalf("full audit button = %+v", button)
	}
}

func TestPrivacyPageDistinguishesUnreadableAuditStateFromMissingPluginState(t *testing.T) {
	t.Parallel()

	h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
	r := &Registry{now: time.Date(2026, time.October, 20, 12, 1, 0, 0, time.UTC)}
	unsupported := strings.Replace(privacySnapshotFixture, `"schema":1`, `"schema":2`, 1)
	withPrivacyPlugin(t, r, `{"control_center":`+unsupported+`}`)

	got := renderText(ccPrivacy(r, h))
	for _, want := range []string{"Unrated", "Audit status could not be read", "Open full audit"} {
		if !strings.Contains(got, want) {
			t.Errorf("unreadable privacy state lost %q: %q", want, got)
		}
	}
	if strings.Contains(got, "Check that the Privacybit plugin is enabled") {
		t.Fatalf("unreadable state was diagnosed as a disabled plugin: %q", got)
	}

	missing := renderText(ccPrivacy(nil, h))
	if !strings.Contains(missing, "Check that the Privacybit plugin is enabled") {
		t.Fatalf("missing plugin state lost its enable guidance: %q", missing)
	}
}

func TestPrivacyGradePresentationUsesWordsAndThemeFills(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		grade string
		word  string
		fill  ui.Fill
		icon  string
	}{
		{"green", "Good", ui.FillAccent, "verified_user"},
		{"amber", "Review", ui.FillOutline, "gpp_maybe"},
		{"red", "Risky", ui.FillErrorContainer, "remove_moderator"},
		{"unknown", "Unrated", ui.FillSoft, "shield"},
		{"future", "Unrated", ui.FillSoft, "shield"},
	} {
		raw := strings.ReplaceAll(privacySnapshotFixture, `"grade":"red"`, `"grade":"`+tc.grade+`"`)
		r := &Registry{now: time.Date(2026, time.October, 20, 12, 1, 0, 0, time.UTC)}
		withPrivacyPlugin(t, r, `{"control_center":`+raw+`}`)
		h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
		page := ccPrivacy(r, h)
		chip := findNode(page, func(n *ui.Node) bool { return n.Key == "privacy-grade" })
		if chip == nil || chip.Kind != ui.KindCapsule || chip.Fill != tc.fill || !strings.Contains(renderText(chip), tc.word) {
			t.Errorf("grade %q chip = %+v, want %q on fill %v", tc.grade, chip, tc.word, tc.fill)
			continue
		}
		if len(chip.Children) != 1 || chip.Children[0].Kind != ui.KindRow {
			t.Errorf("grade %q capsule content = %+v, want one row child", tc.grade, chip.Children)
		}
		icon := findNode(chip, func(n *ui.Node) bool { return n.Kind == ui.KindIcon })
		if icon == nil || icon.Icon != tc.icon {
			t.Errorf("grade %q icon = %+v, want %q", tc.grade, icon, tc.icon)
		}
	}
}

func TestPrivacyPageRendersSnapshotTotalsAndCoverageLimits(t *testing.T) {
	t.Parallel()

	raw := strings.Replace(privacySnapshotFixture, `"categories_total":1,"categories_truncated":false`,
		`"categories_total":10,"categories_truncated":true`, 1)
	raw = strings.Replace(raw, `"overall":{"grade":"red","findings":1,"high":1}`, `"overall":{"grade":"red","findings":7,"high":1}`, 1)
	raw = strings.Replace(raw, `"findings_total":1,"findings_truncated":false`,
		`"findings_total":7,"findings_truncated":true`, 1)
	r := &Registry{now: time.Date(2026, time.October, 20, 12, 1, 0, 0, time.UTC)}
	withPrivacyPlugin(t, r, `{"control_center":`+raw+`}`)
	h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
	page := ccPrivacy(r, h)
	got := renderText(page)
	for _, want := range []string{"Privacy audit", "Risky", "Updated", "coverage limits", "Open full audit"} {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			t.Errorf("privacy summary lost %q: %q", want, got)
		}
	}
	for _, notWant := range []string{"Browser", "Google Chrome", "VPN", "7 findings", "1 high"} {
		if strings.Contains(got, notWant) {
			t.Errorf("privacy summary showed detailed audit field %q: %q", notWant, got)
		}
	}
}

func TestPrivacyPageShowsPluginUnavailableReasonWithoutHint(t *testing.T) {
	t.Parallel()
	r := &Registry{}
	withPrivacyPlugin(t, r, `{"control_center":`+privacyUnavailableSnapshotFixture+`}`)
	h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
	got := renderText(ccPrivacy(r, h))
	for _, want := range []string{"Unrated", "privacybit was not found"} {
		if !strings.Contains(got, want) {
			t.Errorf("unavailable privacy card lost %q: %q", want, got)
		}
	}
	if strings.Contains(got, "Install privacybit") {
		t.Fatalf("unavailable privacy card showed the obsolete install hint: %q", got)
	}
}

func TestPrivacyPageDowngradesStaleSnapshotToUnrated(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		now  time.Time
		want string
	}{
		{"old", time.Date(2026, time.October, 20, 12, 20, 0, 0, time.UTC), "Last scan"},
		{"future", time.Date(2026, time.October, 20, 11, 59, 0, 0, time.UTC), "future"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Registry{now: tc.now}
			withPrivacyPlugin(t, r, `{"control_center":`+privacySnapshotFixture+`}`)
			h := &PanelHost{id: PanelControlCenter, section: "privacy", theme: DefaultTheme()}
			page := ccPrivacy(r, h)
			got := renderText(page)
			for _, want := range []string{"Unrated", tc.want} {
				if !strings.Contains(got, want) {
					t.Errorf("stale privacy card lost %q: %q", want, got)
				}
			}
			if !strings.Contains(got, "Open full audit") {
				t.Errorf("stale summary lost route to full audit: %q", got)
			}
			for _, notWant := range []string{"Browser", "7 findings", "Risky"} {
				if strings.Contains(got, notWant) {
					t.Errorf("stale privacy card presented current details %q: %q", notWant, got)
				}
			}
		})
	}
}

func TestPrivacyPageOpenAuditUsesCurrentOutputAndReportsMissingPlugin(t *testing.T) {
	t.Run("current output", func(t *testing.T) {
		const manifest = `{"schema":1,"id":"org.sysc.privacy","name":"Privacybit","version":"1.0.0","protocol":{"major":1,"minor":8},"exec":"bin/sysc-plugin-timer","capabilities":["panels"],"widgets":[{"id":"bar"}],"panels":[{"id":"panel","width":620,"height":720,"placement":"attached"}]}`
		reg := bindManifestPlugin(t, "ok", ccPrivacyPluginID, manifest, []string{ccPrivacyPluginID})
		newHosts(t, reg, map[uint32]string{7: "DP-1"})
		waitPluginText(t, reg.bars[7], "hello")
		if err := reg.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
			t.Fatal(err)
		}
		reg.mu.Lock()
		h := reg.panelHosts[PanelControlCenter]
		if !h.activateControlCentre(reg, &ui.Node{Action: "cc:privacy-open"}) {
			reg.mu.Unlock()
			t.Fatal("Open full audit action was not handled")
		}
		reg.mu.Unlock()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			reg.plugins.mu.Lock()
			panel := reg.plugins.panel
			reg.plugins.mu.Unlock()
			if panel != nil && panel.Plugin == ccPrivacyPluginID {
				if panel.Entry != "panel" || panel.Output != "DP-1" || panel.Generation != 7 {
					t.Fatalf("opened privacy panel = %+v", panel)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("Control Centre did not open the privacy panel")
	})

	t.Run("missing plugin has visible error", func(t *testing.T) {
		reg := newPanelRegistry(t)
		newHosts(t, reg, map[uint32]string{7: "DP-1"})
		if err := reg.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
			t.Fatal(err)
		}
		reg.mu.Lock()
		h := reg.panelHosts[PanelControlCenter]
		if !h.activateControlCentre(reg, &ui.Node{Action: "cc:privacy-open"}) {
			reg.mu.Unlock()
			t.Fatal("Open full audit action was not handled")
		}
		reg.mu.Unlock()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			reg.mu.Lock()
			got := h.errLabel
			reg.mu.Unlock()
			if strings.Contains(got, "Privacybit plugin is unavailable") {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("missing plugin did not produce a visible error")
	})
}

// A plugin that is not running publishes nothing, whatever it left on disk:
// the page takes the no-snapshot path rather than showing a stale month.
func TestCalendarPageIgnoresAStoppedPluginsState(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", root)
	dir := filepath.Join(root, "sysc-shell", "plugins", ccCalendarPluginID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.StateFileName), []byte(calendarSnapshotState), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Registry{now: time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC)}
	h := &PanelHost{id: PanelControlCenter, section: "calendar", theme: DefaultTheme()}
	if got := renderText(ccCalendar(r, h)); strings.Contains(got, "Open calendar") {
		t.Fatalf("calendar page read a stopped plugin's state: %q", got)
	}
}

// The month grid is a grid: every weekday and day cell is the same width, the
// seven columns sit at the same x in the header and every week, the grid spans
// the card's content width, and each label is centred in its cell. The content
// test above passed while every cell collapsed to its digits and packed left.
func TestCalendarPageGridColumnsAlign(t *testing.T) {
	t.Parallel()
	measure := func(s string, attrs ui.TextAttrs) (int, int) {
		if attrs.Role == theme.RoleTitle {
			return len([]rune(s)) * 9, 22
		}
		return len([]rune(s)) * 8, 19
	}
	cases := []struct {
		name     string
		now      time.Time
		weeks    int
		snapshot bool
	}{
		{"four weeks", time.Date(2026, time.February, 10, 12, 0, 0, 0, time.UTC), 4, false},
		{"five weeks", time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC), 5, false},
		{"six weeks", time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC), 6, false},
		{"five weeks with events", time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC), 5, true},
		{"six weeks with events", time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC), 6, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := &Registry{now: c.now}
			if c.snapshot {
				withCalendarPlugin(t, r, calendarSnapshotState)
			}
			h := &PanelHost{id: PanelControlCenter, section: "calendar", theme: DefaultTheme()}
			page := ccCalendar(r, h)
			if err := ui.LayoutColumn(page, ui.Rect{W: ccBodyWidth(h), H: ccPageH}, measure); err != nil {
				t.Fatal(err)
			}
			card := page.Children[0]
			inner := ui.Rect{
				X: card.Bounds.X + card.Padding, Y: card.Bounds.Y + card.Padding,
				W: card.Bounds.W - 2*card.Padding, H: card.Bounds.H - 2*card.Padding,
			}
			rows := card.Children[0].Children
			if len(rows) < 2+c.weeks {
				t.Fatalf("card holds %d rows, want the nav, the header and %d weeks", len(rows), c.weeks)
			}
			grid := rows[1 : 2+c.weeks]
			header := grid[0].Children
			if len(header) != 7 {
				t.Fatalf("header holds %d cells, want 7", len(header))
			}
			cellW := header[0].Bounds.W
			if span := header[6].Bounds.X + cellW - header[0].Bounds.X; span > inner.W || inner.W-span > theme.MarginXS {
				t.Errorf("grid spans %dpx of a %dpx card, want within one gap", span, inner.W)
			}
			for ri, row := range grid {
				if len(row.Children) != 7 {
					t.Fatalf("row %d holds %d cells, want 7", ri, len(row.Children))
				}
				for ci, cell := range row.Children {
					if cell.Bounds.W != cellW || cell.Bounds.X != header[ci].Bounds.X {
						t.Errorf("row %d cell %d at x=%d w=%d, want x=%d w=%d",
							ri, ci, cell.Bounds.X, cell.Bounds.W, header[ci].Bounds.X, cellW)
					}
					label := cell.Children[0].Children[0]
					// Today's number sits in a filled pill.
					if label.Kind == ui.KindCapsule {
						label = findNode(label, func(n *ui.Node) bool { return n.Kind == ui.KindText })
					}
					if label.Kind != ui.KindText {
						t.Fatalf("row %d cell %d leads with %s, want its label", ri, ci, label.Kind)
					}
					labelMid, cellMid := label.Bounds.X+label.Bounds.W/2, cell.Bounds.X+cell.Bounds.W/2
					if d := labelMid - cellMid; d < -2 || d > 2 {
						t.Errorf("row %d cell %d label centre x=%d, cell centre x=%d", ri, ci, labelMid, cellMid)
					}
					content := cell.Children[0].Children
					last := content[len(content)-1]
					top, bottom := content[0].Bounds.Y-cell.Bounds.Y, cell.Bounds.Y+cell.Bounds.H-(last.Bounds.Y+last.Bounds.H)
					if d := top - bottom; d < -1 || d > 1 {
						t.Errorf("row %d cell %d content sits %dpx from the top and %dpx from the bottom", ri, ci, top, bottom)
					}
				}
			}
			var inside func(*ui.Node)
			inside = func(n *ui.Node) {
				b := n.Bounds
				if b.X < inner.X || b.Y < inner.Y || b.X+b.W > inner.X+inner.W || b.Y+b.H > inner.Y+inner.H {
					t.Errorf("%s %q at %+v leaves the card's content box %+v", n.Kind, n.Text, b, inner)
				}
				for _, child := range n.Children {
					inside(child)
				}
			}
			for _, row := range rows {
				inside(row)
			}
		})
	}
}

// The calendar page painted at the desktop's 1.0 and the laptop's 1.25, with
// and without the plugin. The PNGs are for the eye; SYSC_CALENDAR_PNG_DIR
// keeps them somewhere other than a temp directory.
func TestCalendarPageRendersToPNG(t *testing.T) {
	dir := os.Getenv("SYSC_CALENDAR_PNG_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	for _, scale120 := range []int{120, 150} {
		for _, events := range []bool{false, true} {
			name := fmt.Sprintf("calendar-%d-events-%v", scale120, events)
			t.Run(name, func(t *testing.T) {
				reg := newPanelRegistry(t)
				if err := reg.OpenPanel(PanelControlCenter, 7, Trigger{}); err != nil {
					t.Fatal(err)
				}
				panel := drainAux(t, reg, 2)[1].Open
				h := reg.panelHosts[PanelControlCenter]
				settleHostAnimation(reg, h)
				reg.mu.Lock()
				reg.now = time.Date(2026, time.September, 10, 12, 0, 0, 0, time.Local)
				if events {
					withCalendarPlugin(t, reg, calendarSnapshotState)
				}
				h.section = "calendar"
				reg.rebuildPanel(h)
				reg.mu.Unlock()
				s := ui.Scale120(scale120)
				w, hgt := int(panel.Width), int(panel.Height)
				if err := panel.Callbacks.Configure(w, hgt, scale120); err != nil {
					t.Fatal(err)
				}
				pw, ph := s.Physical(w), s.Physical(hgt)
				pix := make([]byte, pw*ph*4)
				if err := panel.Callbacks.Render(pix, pw, ph, pw*4); err != nil {
					t.Fatal(err)
				}
				writeCardPNG(t, filepath.Join(dir, name+".png"), pix, pw, ph)
			})
		}
	}
}

func TestHomeBrightnessRowsPairTwoDisplaysAndStackMore(t *testing.T) {
	m := DefaultTheme().Metrics
	one := ccBrightnessRows(m, services.BrightnessState{Level: 60}, true, nil, 596, nil)
	if len(one) != 1 || findByName(one[0], "Brightness") == nil {
		t.Fatalf("single display rows = %d, want one Brightness row", len(one))
	}
	two := []services.DisplayInfo{{ID: "a", Label: "eDP-1", Level: 50, OK: true}, {ID: "b", Label: "DP-1", Level: 70, OK: true}}
	paired := ccBrightnessRows(m, services.BrightnessState{}, false, two, 596, nil)
	if len(paired) != 1 || paired[0].Kind != ui.KindRow || len(paired[0].Children) != 2 {
		t.Fatalf("two displays = %+v, want one row holding two sliders", paired)
	}
	for _, d := range two {
		if findNode(paired[0], func(n *ui.Node) bool { return n.Action == "cc:brightness:"+d.ID }) == nil {
			t.Errorf("paired row lacks %s", d.ID)
		}
	}
	column := &ui.Node{Kind: ui.KindColumn, Children: paired}
	if err := ui.LayoutColumn(column, ui.Rect{W: 596, H: ccHomeSliderH}, homeMeasure(150)); err != nil {
		t.Fatalf("paired sliders do not lay out at 150%% font scale: %v", err)
	}
	walkNodes(column, func(n *ui.Node) {
		if b := n.Bounds; b.X < 0 || b.X+b.W > 596 || b.Y < 0 || b.Y+b.H > ccHomeSliderH {
			t.Errorf("%s %q at %+v leaves the 596x%d row", n.Kind, n.Name+n.Text, b, ccHomeSliderH)
		}
	})
	three := append(two, services.DisplayInfo{ID: "c", Label: "HDMI-1", Level: 40, OK: true})
	stacked := ccBrightnessRows(m, services.BrightnessState{}, false, three, 596, nil)
	if len(stacked) != 3 {
		t.Fatalf("three displays gave %d rows, want one per display", len(stacked))
	}
	if h := ccHomeHeight(theme.Metrics{}, 1+len(stacked)); h <= 480 {
		t.Fatalf("three displays should exceed the viewport and scroll; height %d", h)
	}
}

// panelPlacementFor places a host's panel at the size it opens with on one
// output, for a test that builds the tree without opening the panel.
func panelPlacementFor(h *PanelHost, outW, outH int) Placement {
	size := panelSizeFor(h.id, outW, outH, h.metrics())
	return Placement{Panel: size, Output: ui.Rect{W: outW, H: outH}}
}
