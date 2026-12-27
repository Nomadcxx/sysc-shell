package shell

import (
	"slices"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland/layershell"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// TestEveryPanelPlacement: Settings, the launcher and the clipboard float;
// every other panel attaches, unless the bar paints islands or the output has
// no bar, when it detaches.
func TestEveryPanelPlacement(t *testing.T) {
	t.Parallel()
	floating := map[PanelID]bool{PanelSettings: true, PanelLauncher: true, PanelClipboard: true}
	for _, surface := range []struct {
		name, style, shape string
		bar, detached      bool
	}{
		{"frosted attached", "frosted", "attached", true, false},
		{"solid floating", "solid", "floating", true, false},
		{"islands", "islands", "attached", true, true},
		{"no bar", "frosted", "attached", false, true},
	} {
		for id := PanelClock; id <= PanelClipboard; id++ {
			if id == PanelPlugin {
				continue // needs a running plugin; its placement is the default path
			}
			cfg := config.Default()
			cfg.Accessibility.ReducedMotion = true
			cfg.Bar.Style, cfg.Bar.Shape = surface.style, surface.shape
			cfg.Bar.Left, cfg.Bar.Center, cfg.Bar.Right = nil, nil, nil
			reg := newPanelRegistry(t)
			reg.cfg = cfg
			reg.tokens = theme.Fallback
			if surface.bar {
				withTestBar(t, reg, 7, cfg)
			}
			if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
				t.Fatalf("%s %s: %v", surface.name, id, err)
			}
			reg.mu.Lock()
			h := reg.panelHosts[id]
			place := h.place
			reg.mu.Unlock()
			wantFloat := floating[id]
			wantDetached := surface.detached && !wantFloat
			if place.CenterY != wantFloat || place.Detached != wantDetached {
				t.Errorf("%s %s: CenterY %v Detached %v, want %v %v",
					surface.name, id, place.CenterY, place.Detached, wantFloat, wantDetached)
			}
			if place.Attached() != (!wantFloat && !wantDetached) {
				t.Errorf("%s %s: Attached %v", surface.name, id, place.Attached())
			}
			if wantDetached && id != PanelClipboard && place.Gap != theme.MarginS {
				t.Errorf("%s %s: detached gap %d, want %d", surface.name, id, place.Gap, theme.MarginS)
			}
		}
	}
}

// TestJointsFollowTheBarsStraightEdge is Task 12 on a 1920 output: a joint is
// the fillet unless the bar's straight edge ends sooner, and on an attached
// bar a panel too near the screen edge snaps flush to it.
func TestJointsFollowTheBarsStraightEdge(t *testing.T) {
	t.Parallel()
	base := Placement{
		BarEdge: "top", BarZone: 40, Padding: 8, Fillet: 12,
		BarShape: "attached", BarGap: 4, BarRadius: 12,
		Output: ui.Rect{W: 1920, H: 1080}, Panel: ui.Rect{W: 340, H: 400},
	}
	for _, tc := range []struct {
		name  string
		edit  func(*Placement)
		want  Joints
		wantX int
	}{
		{"centred", func(*Placement) {}, Joints{Left: 12, Right: 12}, (1920 - 340) / 2},
		{"near the left edge", func(p *Placement) { p.AnchorX = 60 }, Joints{FlushLeft: true, Right: 12}, 0},
		{"right-aligned", func(p *Placement) { p.Align = "right" }, Joints{Left: 12, FlushRight: true}, 1920 - 340},
		{"right-aligned on a floating bar", func(p *Placement) {
			p.Align, p.BarShape = "right", "floating"
		}, Joints{Left: 12}, 1920 - 340 - 8},
		{"right-aligned on 1366", func(p *Placement) {
			p.Align, p.Output.W, p.Panel.W = "right", 1366, 380
		}, Joints{Left: 12, FlushRight: true}, 1366 - 380},
		{"floating panel", func(p *Placement) { p.CenterY = true }, Joints{}, (1920 - 340) / 2},
		{"detached panel", func(p *Placement) { p.Detached = true }, Joints{}, (1920 - 340) / 2},
	} {
		p := base
		tc.edit(&p)
		if got := p.Joints(); got != tc.want {
			t.Errorf("%s: joints %+v, want %+v", tc.name, got, tc.want)
		}
		if got := p.Margins().Left; got != tc.wantX {
			t.Errorf("%s: x %d, want %d", tc.name, got, tc.wantX)
		}
	}
}

func TestSidePanelUsesUprightBodyAndVerticalJoints(t *testing.T) {
	for _, edge := range []string{"left", "right"} {
		t.Run(edge, func(t *testing.T) {
			place := Placement{
				BarEdge: edge, BarZone: 60, Padding: 8, AnchorY: 20,
				Fillet: 12, BarShape: "attached", BarRadius: 12,
				Output: ui.Rect{W: 1536, H: 864}, Panel: ui.Rect{W: 380, H: 300},
			}
			if got, want := place.Joints(), (Joints{FlushLeft: true, Right: 12}); got != want {
				t.Fatalf("joints = %+v, want %+v", got, want)
			}
			h := &PanelHost{id: PanelSession, theme: DefaultTheme(), place: place}
			w, hgt := h.surfaceSize()
			if w != 392 || hgt != 312 {
				t.Fatalf("surface size = %dx%d, want 392x312", w, hgt)
			}
			wantBody := ui.Rect{W: 380, H: 300}
			if edge == "right" {
				wantBody.X = 12
			}
			if got := h.surfaceBody(w, hgt); got != wantBody {
				t.Fatalf("surface body = %+v, want %+v", got, wantBody)
			}
			wantOutputBody := ui.Rect{X: 60, Y: 0, W: 380, H: 300}
			if edge == "right" {
				wantOutputBody.X = 1536 - 60 - 380
			}
			if got := place.Rect(); got != wantOutputBody {
				t.Fatalf("output body = %+v, want %+v", got, wantOutputBody)
			}
		})
	}
}

func TestSidePanelSpecAnchorsAndRegionsMatchItsBody(t *testing.T) {
	for _, edge := range []string{"left", "right"} {
		t.Run(edge, func(t *testing.T) {
			cfg := config.Default()
			cfg.Theme.BlurBehind = true
			reg := newPanelRegistry(t)
			reg.cfg = cfg
			place := Placement{
				BarEdge: edge, BarZone: 60, Padding: 8, AnchorY: 20,
				Fillet: 12, BarShape: "attached", BarRadius: 12,
				Output: ui.Rect{W: 1536, H: 864}, Panel: ui.Rect{W: 380, H: 300},
			}
			h := &PanelHost{id: PanelSession, theme: DefaultTheme(), place: place}
			spec := reg.panelSpec(h, place.Margins())
			wantAnchor := uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorLeft)
			if edge == "right" {
				wantAnchor = uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorRight)
			}
			if spec.Anchor != wantAnchor {
				t.Errorf("anchor = %d, want %d", spec.Anchor, wantAnchor)
			}
			wantBody := ui.Rect{X: 60, Y: 0, W: 380, H: 300}
			if edge == "right" {
				wantBody.X = 1536 - 60 - 380
			}
			if spec.BlurRegion == nil || *spec.BlurRegion != wantBody {
				t.Errorf("blur region = %v, want output body %+v", spec.BlurRegion, wantBody)
			}
			wantInput := ui.Rect{W: 380, H: 300}
			if edge == "right" {
				wantInput.X = 12
			}
			if len(spec.InputRects) != 1 || spec.InputRects[0] != wantInput {
				t.Errorf("input rects = %+v, want local body %+v", spec.InputRects, wantInput)
			}
			if spec.Width != 392 || spec.Height != 312 {
				t.Errorf("surface size = %dx%d, want 392x312", spec.Width, spec.Height)
			}
		})
	}
}

// TestFlushPanelSurface: a flush panel's surface holds its one joint and the
// screen-edge wedge past its far edge, and only its body takes input.
func TestFlushPanelSurface(t *testing.T) {
	t.Parallel()
	for _, edge := range []string{"top", "bottom"} {
		h := &PanelHost{id: PanelSession, theme: DefaultTheme(), place: Placement{
			BarEdge: edge, BarZone: 40, Padding: 8, Fillet: 12, Align: "right",
			BarShape: "attached", Output: ui.Rect{W: 1366, H: 768}, Panel: ui.Rect{W: 380, H: 300},
		}}
		w, hgt := h.surfaceSize()
		if w != 392 || hgt != 312 {
			t.Fatalf("%s: surface %dx%d, want 392x312", edge, w, hgt)
		}
		want := ui.Rect{X: 12, W: 380, H: 300}
		if edge == "bottom" {
			want.Y = 12
		}
		if got := h.surfaceBody(w, hgt); got != want {
			t.Errorf("%s: body %+v, want %+v", edge, got, want)
		}
		r := NewRegistry(config.Default())
		spec := r.panelSpec(h, h.place.Margins())
		r.Close()
		if len(spec.InputRects) != 1 || spec.InputRects[0] != want {
			t.Errorf("%s: input %+v, want the body %+v", edge, spec.InputRects, want)
		}
		if spec.MarginLeft != 1366-380-12 {
			t.Errorf("%s: margin left %d, want %d", edge, spec.MarginLeft, 1366-380-12)
		}
	}
}

// TestAttachedPanelJoinsTheBarAsOneGround is Task 13: no rim on an attached
// panel (Settings, floating, keeps its), a 1 px tuck under an opaque bar with
// the body at the surface's attached edge, and a blur shape over body, joints
// and screen-edge wedge that frosts only with a frosted bar.
func TestAttachedPanelJoinsTheBarAsOneGround(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, style string, blur bool, id PanelID) (*Registry, *PanelHost) {
		cfg := config.Default()
		cfg.Accessibility.ReducedMotion = true
		cfg.Bar.Style = style
		cfg.Bar.Left, cfg.Bar.Center, cfg.Bar.Right = nil, nil, nil
		reg := newPanelRegistry(t)
		reg.cfg = cfg
		reg.tokens = theme.Fallback
		reg.caps.Blur = blur
		withTestBar(t, reg, 7, cfg)
		if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1366, OutH: 768}); err != nil {
			t.Fatal(err)
		}
		reg.mu.Lock()
		h := reg.panelHosts[id]
		reg.mu.Unlock()
		settleHostAnimation(reg, h) // the joints grow in with the reveal
		return reg, h
	}

	reg, session := open(t, "solid", false, PanelSession)
	reg.mu.Lock()
	if rim := session.rootStyle(session.paintTheme(), reg.cfg.Theme.BlurBehind).Rim; rim.A != 0 {
		t.Errorf("attached session rim %+v, want none", rim)
	}
	if got := session.place.Margins().Top; got != 39 {
		t.Errorf("top margin %d, want tucked 1 px under the 40 px bar", got)
	}
	w, hgt := session.surfaceSize()
	if body := session.surfaceBody(w, hgt); body.Y != 0 {
		t.Errorf("body starts at y=%d, want 0 on the attached edge", body.Y)
	}
	if got := session.blurShape(reg); got != nil {
		t.Errorf("solid bar: blur %v, want none", got)
	}
	reg.mu.Unlock()

	reg, settings := open(t, "solid", false, PanelSettings)
	reg.mu.Lock()
	if rim := settings.rootStyle(settings.paintTheme(), reg.cfg.Theme.BlurBehind).Rim; rim.A == 0 {
		t.Error("floating settings lost its rim")
	}
	reg.mu.Unlock()

	reg, session = open(t, "frosted", true, PanelSession)
	settleHostAnimation(reg, session)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	j := session.place.Joints()
	if !j.FlushRight || j.Left == 0 {
		t.Fatalf("session joints %+v, want flush right with a left joint", j)
	}
	w, hgt = session.surfaceSize()
	body := session.surfaceBody(w, hgt)
	session.scale120 = 150
	want := ui.BlurStrips(ui.SurfaceShape{
		Body: body, Radius: session.theme.Radius, AttachEdge: "top", Scale: 150,
		JointLeft: j.Left, EdgeFillet: session.place.Fillet, EdgeRight: true,
	})
	got := session.blurShape(reg)
	if len(got) == 0 || !slices.Equal(got, want) {
		t.Errorf("frosted blur %v, want the silhouette %v", got, want)
	}
	if session.place.Overlap != 0 {
		t.Errorf("translucent frosted bar: overlap %d, want none", session.place.Overlap)
	}
}

// TestPanelBlurPrefersTheCompositor is Task 14: with blur-behind on, a
// compositor that blurs replaces the screen capture.
func TestPanelBlurPrefersTheCompositor(t *testing.T) {
	t.Parallel()
	for _, capable := range []bool{false, true} {
		cfg := config.Default()
		cfg.Accessibility.ReducedMotion = true
		cfg.Theme.BlurBehind = true
		cfg.Bar.Style = "solid"
		reg := newPanelRegistry(t)
		reg.cfg = cfg
		reg.caps.Blur = capable
		if err := reg.OpenPanel(PanelSettings, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
			t.Fatal(err)
		}
		reqs := drainAux(t, reg, 2)
		spec := reqs[1].Open
		if capable && spec.BlurRegion != nil {
			t.Errorf("capable compositor: capture %+v, want none", spec.BlurRegion)
		}
		if !capable && spec.BlurRegion == nil {
			t.Error("no compositor blur: the capture fallback is gone")
		}
		settleHostAnimation(reg, reg.panelHosts[PanelSettings])
		shape := spec.Callbacks.BlurShape()
		if capable != (len(shape) > 0) {
			t.Errorf("capable=%v: blur shape %v", capable, shape)
		}
	}
}
