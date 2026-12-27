package shell

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
)

// stepClock is a clock the fade's own goroutine may read while a test moves it.
type stepClock struct{ ns atomic.Int64 }

func (c *stepClock) now() time.Time      { return time.Unix(1000, c.ns.Load()) }
func (c *stepClock) add(d time.Duration) { c.ns.Add(int64(d)) }

// openShownPanel opens a panel and brings it to its settled, painted state.
func openShownPanel(t *testing.T, reg *Registry, id PanelID, clock *stepClock) *PanelHost {
	t.Helper()
	reg.cfg.Accessibility.ReducedMotion = false
	reg.animClock = clock.now
	if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1536, OutH: 864}); err != nil {
		t.Fatal(err)
	}
	drainAux(t, reg, 2)
	reg.mu.Lock()
	h := reg.panelHosts[id]
	w, hgt := h.surfaceSize()
	reg.mu.Unlock()
	if err := h.configureLocking(reg)(w, hgt, 120); err != nil {
		t.Fatal(err)
	}
	clock.add(5 * time.Second)
	return h
}

func TestClosingAPanelFadesItsSurface(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	clock := &stepClock{}
	h := openShownPanel(t, reg, PanelClock, clock)
	reg.mu.Lock()
	got, _, _ := h.panelReveal()
	reg.mu.Unlock()
	if got != 1 {
		t.Fatalf("settled panel opacity %v", got)
	}
	reg.ClosePanel(PanelClock)
	reqs := drainAux(t, reg, 2)
	upd := reqs[0].Update
	if upd == nil || upd.Keyboard == nil || *upd.Keyboard != keyboardNone || !upd.SetInputRegion || len(upd.InputRects) != 0 {
		t.Fatalf("a closing panel still takes input: %+v", reqs[0])
	}
	reg.mu.Lock()
	open := reg.panelHosts[PanelClock]
	reg.mu.Unlock()
	if open != nil {
		t.Fatal("the fading panel still counts as open")
	}
	if h.handle(reg)(wayland.Event{Kind: wayland.EventKeyPress, Key: 1}) {
		t.Fatal("the fading panel handled a key")
	}
	w, hgt := h.logicalW, h.logicalH
	if err := h.renderLocking(reg)(make([]byte, w*hgt*4), w, hgt, w*4); err != nil {
		t.Fatalf("painting the fade: %v", err)
	}
	// The clock is frozen, so the time limit is what ends this fade.
	select {
	case req := <-reg.aux:
		if req.Open != nil || req.Update != nil || req.ID != panelSurfaceID(PanelClock) {
			t.Fatalf("the fade ended with %+v", req)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the fade never closed its surface")
	}
}

func TestReopeningAFadingPanelKeepsTheNewSurface(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	clock := &stepClock{}
	openShownPanel(t, reg, PanelClock, clock)
	reg.ClosePanel(PanelClock)
	drainAux(t, reg, 2)
	if err := reg.OpenPanel(PanelClock, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1536, OutH: 864}); err != nil {
		t.Fatal(err)
	}
	drainAux(t, reg, 2)
	select {
	case req := <-reg.aux:
		t.Fatalf("the old fade touched the new surface: %+v", req)
	case <-time.After(panelExitLimit + 200*time.Millisecond):
	}
}

func TestAScreenshotEndsPanelFades(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	clock := &stepClock{}
	openShownPanel(t, reg, PanelClock, clock)
	reg.ClosePanel(PanelClock)
	drainAux(t, reg, 2)
	_ = reg.Screenshot("none")
	if req := drainAux(t, reg, 1)[0]; req.Update != nil || req.Open != nil || req.ID != panelSurfaceID(PanelClock) {
		t.Fatalf("screenshot left the fading panel up: %+v", req)
	}
}

func TestSessionPanelClosesAtOnce(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	clock := &stepClock{}
	openShownPanel(t, reg, PanelSession, clock)
	reg.ClosePanel(PanelSession)
	if req := drainAux(t, reg, 1)[0]; req.Update != nil {
		t.Fatalf("the session panel lingered: %+v", req)
	}
}

// Blur cannot fade, so it waits until the panel is there to be blurred behind.
func TestBlurWaitsForThePanelToShow(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.cfg.Theme.BlurBehind, reg.caps.Blur = true, true
	clock := &stepClock{}
	h := openShownPanel(t, reg, PanelClock, clock)
	key := panelSurfaceID(PanelClock)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if len(h.blurShape(reg)) == 0 {
		t.Fatal("a shown panel has no blur")
	}
	h.anim.TargetCurve(key, animVisible, 0, 0, time.Second, func(p float64) float64 { return p })
	clock.add(900 * time.Millisecond)
	if got := h.blurShape(reg); len(got) != 0 {
		t.Fatalf("an almost invisible panel is blurred: %v", got)
	}
}

func TestReducedMotionClosesAPanelAtOnce(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelClock, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1536, OutH: 864}); err != nil {
		t.Fatal(err)
	}
	drainAux(t, reg, 2)
	reg.ClosePanel(PanelClock)
	if req := drainAux(t, reg, 1)[0]; req.Update != nil {
		t.Fatalf("reduced motion still fades: %+v", req)
	}
}

// Opposite hues mix through grey, and a grey selection reads as disabled.
func TestSelectedFillKeepsItsColour(t *testing.T) {
	p := Palette{
		SurfaceContainerHighest: Color{R: 0x1a, G: 0x1b, B: 0x4a, A: 255},
		SecondaryContainer:      Color{R: 0x2b, G: 0x2d, B: 0x6e, A: 255}, OnSecondaryContainer: Color{R: 0xf3, G: 0xed, B: 0xf7, A: 255},
		Primary: Color{R: 0xff, G: 0xf5, B: 0x9b, A: 255}, OnPrimary: Color{R: 0x0e, G: 0x0e, B: 0x43, A: 255},
	}
	fill, _ := selectedPair(p)
	if got, want := saturation(theme.Color(fill)), saturation(theme.Color(p.Primary))/2; got < want {
		t.Fatalf("selected fill %+v is close to grey: spread %d, want %d", fill, got, want)
	}
}

// Three long profile names in one card keep their words over their glyphs.
func TestLongProfileNamesDropTheirGlyphs(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSession, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1536, OutH: 864}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSession]
	h.profiles, h.profilesOK = []string{"power-saver", "balanced", "performance"}, true
	h.place.Panel.W = 1200
	if !sessionProfileIconsFit(h) {
		t.Fatal("a wide card dropped its glyphs")
	}
	h.place.Panel.W = 300
	if sessionProfileIconsFit(h) {
		t.Fatal("a narrow card kept glyphs that cut its labels")
	}
}
