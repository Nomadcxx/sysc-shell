package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func TestOsdPositionMarginsBottomCenter(t *testing.T) {
	t.Parallel()
	m := osdMargins("bottom-center", ui.Rect{W: 1920, H: 1080}, ui.Rect{W: 220, H: 64}, 40, 8, "bottom")
	if m.Bottom != 48 {
		t.Fatalf("bottom = %d, want 48", m.Bottom)
	}
	if m.Left != (1920-220)/2 {
		t.Fatalf("left = %d, want centred", m.Left)
	}
}

func TestOsdPositionAllNineTokens(t *testing.T) {
	t.Parallel()
	output := ui.Rect{W: 1920, H: 1080}
	size := ui.Rect{W: 220, H: 64}
	tokens := []string{
		"top-left", "top-center", "top-right",
		"center-left", "center", "center-right",
		"bottom-left", "bottom-center", "bottom-right",
	}
	for _, pos := range tokens {
		m := osdMargins(pos, output, size, 40, 8, "bottom")
		box := osdBox(pos, output, size, m)
		if box.X < 0 || box.Y < 0 || box.X+box.W > output.W || box.Y+box.H > output.H {
			t.Fatalf("%s box %+v escapes output", pos, box)
		}
	}
}

func TestOsdTimerResetsOnRepeat(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.osd.hideFor = 50 * time.Millisecond
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	reg.OSD().Show(OSDView{Kind: "audio", Level: 40})
	_ = drainAux(t, reg, 1)
	time.Sleep(30 * time.Millisecond)
	reg.OSD().Show(OSDView{Kind: "audio", Level: 45})
	if !reg.OSD().Visible() {
		t.Fatal("timer must reset on repeated change")
	}
}

func TestDNDOSDUsesCurrentStateWhenApplied(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.notify.onDND = nil // Exercise a delayed publication without spawning its callback.
	reg.setDND(true)
	reg.OSD().Show(OSDView{Kind: osdDND, On: false})

	reg.mu.Lock()
	view := reg.osd.view
	reg.mu.Unlock()
	if view.Kind != osdDND || !view.On {
		t.Fatalf("DND OSD = %+v, want the current enabled state", view)
	}
}

func TestOsdShownOnEveryOutputWithBar(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.setTestBar(1, &Bar{conn: "DP-1"})
	reg.setTestBar(2, &Bar{conn: "DP-2"})
	reg.OSD().Show(OSDView{Kind: "audio", Level: 50})
	reqs := drainAux(t, reg, 2)
	seen := map[string]bool{}
	for _, req := range reqs {
		if req.Open == nil {
			t.Fatalf("expected open, got %+v", req)
		}
		seen[req.Open.ID] = true
	}
	if !seen["osd:1"] || !seen["osd:2"] {
		t.Fatalf("osd ids = %v", seen)
	}
}

func TestOsdStepStepsAndShows(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "$*" >> "` + log + `"
if [ "$1" = get-volume ]; then
  echo "Volume: 0.40"
fi
`
	bin := filepath.Join(dir, "wpctl")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := newPanelRegistry(t)
	reg.setAudio(services.NewAudio(time.Second, bin))
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	if err := reg.OSDStep("audio", "up"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// wpctl takes the sign as a suffix; see wpctlStep. This assertion still
	// named the prefix form the fix in ff1cd5d removed.
	if !strings.Contains(string(raw), "set-volume @DEFAULT_AUDIO_SINK@ 5%+") {
		t.Fatalf("wpctl log = %q", raw)
	}
	reqs := drainAux(t, reg, 1)
	if reqs[0].Open == nil || reqs[0].Open.ID != "osd:1" {
		t.Fatalf("osd aux = %+v", reqs[0])
	}
}

func TestOsdReducedMotionFadesWithoutMoving(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistryWithoutBridge(t) // already reduced-motion
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	drainInvalidations(reg)
	reg.OSD().Show(OSDView{Kind: "audio", Level: 20})
	_ = drainAux(t, reg, 1)

	// Reduced motion removes the translation, not the transition: the OSD
	// fades in place rather than sliding from the bar edge.
	if got := reg.OSD().slidePx(); got != 0 {
		t.Errorf("OSD slid %d px under reduced motion, want an opacity-only change", got)
	}
	// The OSD shares the panel scheduling path, so it must also stop asking
	// for frames once its value settles rather than running a timer of its
	// own.
	//
	// The frame loop publishes its settling frame on the tick that first
	// sees the animation settled, and that tick lands after the fade's
	// nominal length plus the tick grid plus whatever delay the scheduler
	// adds. A loaded runner can miss a tick by more than the margin a fixed
	// window leaves, and the settling frame then arrives inside the quiet
	// window and reads as a leak. The check waits for the reveal loop to
	// retire instead, and drains the invalidation channel while it waits so
	// a full buffer cannot hold the loop open past the fade.
	reg.mu.Lock()
	osdAnim := reg.OSD().anim
	reg.mu.Unlock()
	if osdAnim == nil {
		t.Fatal("the OSD has no animator")
	}
	seen := 0
	drain := func() {
		for {
			select {
			case inv := <-reg.Invalidations():
				if inv.SurfaceID != "" {
					seen++
				}
			default:
				return
			}
		}
	}
	fadeDeadline := time.Now().Add(5 * time.Second)
	for osdAnim.running.Load() {
		drain()
		if time.Now().After(fadeDeadline) {
			t.Fatal("the OSD reveal loop outlived its fade")
		}
		time.Sleep(time.Millisecond)
	}
	// The loop publishes its settling frame before it retires, so what
	// arrived with it is already in the channel once the flag is down.
	drain()
	if seen == 0 {
		t.Fatal("reduced motion produced no invalidations; the OSD never appeared")
	}
	if got := countSurfaceInvalidations(reg, 100*time.Millisecond); got != 0 {
		t.Fatalf("OSD still invalidating %d times after the fade settled", got)
	}
}

func TestOsdExternalChangeWithoutTestLease(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vol"), []byte("0.40\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
if [ "$1" = get-volume ]; then printf 'Volume: %s\n' "$(cat '` + dir + `/vol')"; fi
`
	bin := filepath.Join(dir, "wpctl")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := newPanelRegistry(t)
	reg.setAudio(services.NewAudio(15*time.Millisecond, bin))
	reg.setTestBar(1, &Bar{conn: "DP-1"})
	reg.setTestBar(2, &Bar{conn: "DP-2"})
	time.Sleep(40 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "vol"), []byte("0.70\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case req := <-reg.AuxRequests():
			if req.Open != nil {
				seen[req.Open.ID] = true
			}
		case <-deadline:
			t.Fatalf("osd surfaces = %v, want osd:1 and osd:2 without a test-held lease", seen)
		}
	}
}

func TestOsdRenderReflectsMeterLevel(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	m := newOSDManager(reg, 0)
	paint := func(level int) []byte {
		reg.mu.Lock()
		m.view, m.theme = OSDView{Kind: osdAudio, Level: level}, reg.panelTheme()
		reg.mu.Unlock()
		pix := make([]byte, osdWidth*osdHeight*4)
		if err := m.render(pix, osdWidth, osdHeight, osdWidth*4); err != nil {
			t.Fatal(err)
		}
		return pix
	}
	a, b := paint(0), paint(100)
	for i := range a {
		if a[i] != b[i] {
			return
		}
	}
	t.Fatal("meter rendered identically at zero and full level")
}

func TestConfigErrorOSDLayoutsAtUnitAndFractionalScale(t *testing.T) {
	reg := newPanelRegistry(t)
	m := newOSDManager(reg, 0)
	reg.mu.Lock()
	m.theme = reg.panelTheme()
	reg.mu.Unlock()
	for _, scale120 := range []int{120, 150} {
		w, h := osdWidth*scale120/120, osdHeight*scale120/120
		pixels := make([]byte, w*h*4)
		m.view = OSDView{Kind: osdConfigError}
		if err := m.render(pixels, w, h, w*4); err != nil {
			t.Fatalf("scale %d render: %v", scale120, err)
		}
		painted := false
		for i := 3; i < len(pixels); i += 4 {
			if pixels[i] != 0 {
				painted = true
				break
			}
		}
		if !painted {
			t.Fatalf("scale %d config-error OSD painted no content", scale120)
		}
	}
}

func TestOsdRevealPublishesMultipleFrames(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Accessibility.ReducedMotion = false
	reg := NewRegistry(cfg)
	t.Cleanup(reg.Close)
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	drainInvalidations(reg)
	reg.OSD().Show(OSDView{Kind: "audio", Level: 20})
	_ = drainAux(t, reg, 1)
	if got := countSurfaceInvalidations(reg, 80*time.Millisecond); got < 2 {
		t.Fatalf("reveal produced %d invalidations, want at least 2", got)
	}
}

func TestOsdShowReleasesLockBeforeAux(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	for i := 0; i < 8; i++ {
		reg.aux <- wayland.AuxRequest{}
	}
	go reg.OSD().Show(OSDView{Kind: "audio", Level: 10})
	time.Sleep(30 * time.Millisecond)
	locked := make(chan struct{})
	go func() {
		reg.mu.Lock()
		close(locked)
		reg.mu.Unlock()
	}()
	select {
	case <-locked:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Show held mu while blocked on a full aux channel")
	}
	for i := 0; i < 9; i++ {
		<-reg.aux
	}
}

func TestOsdHideReleasesLockBeforeAux(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	reg.OSD().Show(OSDView{Kind: "audio", Level: 10})
	_ = drainAux(t, reg, 1)
	for i := 0; i < 8; i++ {
		reg.aux <- wayland.AuxRequest{}
	}
	go reg.osd.hideAll()
	time.Sleep(30 * time.Millisecond)
	locked := make(chan struct{})
	go func() {
		reg.mu.Lock()
		close(locked)
		reg.mu.Unlock()
	}()
	select {
	case <-locked:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("hideAll held mu while blocked on a full aux channel")
	}
	for i := 0; i < 9; i++ {
		<-reg.aux
	}
}

func osdBox(pos string, output, size ui.Rect, m Margins) ui.Rect {
	box := ui.Rect{X: m.Left, W: size.W, H: size.H, Y: m.Top}
	if strings.HasPrefix(pos, "bottom") {
		box.Y = output.H - m.Bottom - size.H
	}
	return box
}

// A side bar spends its thickness horizontally. Placing a card against the
// screen edge instead of the bar put it on top of the bar and swallowed the
// clicks meant for the bar's widgets (#112).
func TestOsdClearsTheBarOnEveryEdge(t *testing.T) {
	t.Parallel()
	output := ui.Rect{W: 1920, H: 1080}
	size := ui.Rect{W: osdWidth, H: osdHeight}
	const zone, pad = 48, 8
	tokens := []string{
		"top-left", "top-center", "top-right",
		"center-left", "center", "center-right",
		"bottom-left", "bottom-center", "bottom-right",
	}
	for _, edge := range []string{"top", "right", "bottom", "left"} {
		for _, pos := range tokens {
			m := osdMargins(pos, output, size, zone, pad, edge)
			box := osdBox(pos, output, size, m)
			switch edge {
			case "left":
				if box.X < zone {
					t.Fatalf("%s on a left bar sits at x=%d, want >= %d", pos, box.X, zone)
				}
			case "right":
				if box.X+box.W > output.W-zone {
					t.Fatalf("%s on a right bar ends at x=%d, want <= %d", pos, box.X+box.W, output.W-zone)
				}
			case "top":
				if box.Y < zone {
					t.Fatalf("%s on a top bar sits at y=%d, want >= %d", pos, box.Y, zone)
				}
			case "bottom":
				if box.Y+box.H > output.H-zone {
					t.Fatalf("%s on a bottom bar ends at y=%d, want <= %d", pos, box.Y+box.H, output.H-zone)
				}
			}
		}
	}
}

// A side bar's last configure is its 48x1080 strip, not the screen. Sizing
// the card against that pinned it to the left edge, over the bar (#112).
func TestOsdSizesAgainstTheLogicalOutput(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	bar := &Bar{conn: "DP-1"}
	bar.theme = Theme{BarEdge: "left"}
	bar.setOutputSize(1920, 1080)
	bar.configured.set, bar.configured.width, bar.configured.height = true, 48, 1080
	reg.setTestBar(1, bar)
	reg.OSD().Show(OSDView{Kind: "audio", Level: 50})
	reqs := drainAux(t, reg, 1)
	spec := reqs[0].Open
	if spec == nil {
		t.Fatalf("osd aux = %+v", reqs[0])
	}
	box := osdBox("bottom-center", ui.Rect{W: 1920, H: 1080}, ui.Rect{W: osdWidth, H: osdHeight}, Margins{Left: int(spec.MarginLeft), Bottom: int(spec.MarginBottom)})
	if box.X < 48 {
		t.Fatalf("card sits at x=%d, over a 48 px left bar", box.X)
	}
	if want := (1920 - osdWidth) / 2; box.X < want || box.X > want+exclusiveBarZone(bar) {
		t.Fatalf("card x = %d, want the output centre %d clear of a left bar", box.X, want)
	}
	if spec.InputRects == nil || len(spec.InputRects) != 0 {
		t.Fatalf("input rects = %v, want none so bar widgets keep their clicks", spec.InputRects)
	}
}

// A theme change reaches the OSD animator even while the OSD is hidden, and a
// running reveal keeps the capped fade under reduced motion.
func TestOSDRethemeAppliesMotion(t *testing.T) {
	t.Parallel()
	m := &OSDManager{theme: DefaultTheme()}
	m.anim = newAnimator(nil, false, m.theme.Motion)
	anim := m.anim
	m.anim.Target("osd:1", animVisible, 1)

	next := DefaultTheme()
	next.Motion = render.MotionSet{
		Durations: theme.BaseMotion.AtSpeed(25),
		Reduced:   true,
	}
	m.retheme(next)

	if m.anim != anim {
		t.Fatal("retheme replaced the OSD animator")
	}
	if !m.anim.reduced {
		t.Fatal("reduced motion did not reach the OSD animator")
	}
	v := m.anim.values[animKey{node: "osd:1", channel: animVisible}]
	if v.spring != nil {
		t.Fatal("reduced motion kept a spring on OSD visibility")
	}
	if v.dur > reducedPanelCap {
		t.Fatalf("OSD fade = %v, want the reduced cap", v.dur)
	}
}

// The reveal loop asks for the cap on every tick, so a theme reload that
// changes it reaches a reveal already in flight. The animator clock is frozen,
// so the reveal can neither settle nor publish a terminal frame: a second
// publish can only come from the reloaded cap.
func TestOSDRevealUsesReloadedCap(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Accessibility.ReducedMotion = false
	reg := NewRegistry(cfg)
	t.Cleanup(reg.Close)
	reg.setTestBar(1, &Bar{conn: "eDP-1"})
	m := reg.OSD()
	frozen := time.Unix(500, 0)
	reg.mu.Lock()
	m.hideFor = time.Hour // the hide timer must not supply a frame of its own
	_, _, _ = m.prepareShow(OSDView{Kind: osdAudio, Level: 20})
	m.anim.now = func() time.Time { return frozen }
	m.anim.Target(osdAnimKey, animVisible, 0)
	m.anim.Target(osdAnimKey, animVisible, 1)
	m.anim.motion.FrameCap = time.Hour
	stop := m.stopAnim
	reg.mu.Unlock()
	drainAuxQueue(reg)
	drainInvalidations(reg)

	done := make(chan struct{})
	go func() { defer close(done); m.revealLoop() }()
	t.Cleanup(func() {
		m.stopOnce.Do(func() { close(stop) })
		<-done
	})
	if got := awaitSurfaceInvalidations(reg, 1, 2*time.Second); got != 1 {
		t.Fatalf("opening frame: %d invalidations", got)
	}
	reg.mu.Lock()
	next := reg.panelTheme()
	next.Motion.Durations.FrameCap = time.Second / 120
	_ = m.retheme(next)
	reg.mu.Unlock()
	if got := awaitSurfaceInvalidations(reg, 1, 2*time.Second); got != 1 {
		t.Fatal("a reveal in flight kept the cap it started with")
	}
}

// A message longer than the usual card widens it; it is never cut while the
// surface has room (sysc-2510).
func TestOSDCardFitsItsText(t *testing.T) {
	reg := newPanelRegistry(t)
	m := newOSDManager(reg, 0)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	m.theme = reg.panelTheme()
	if err := m.ensureText(); err != nil {
		t.Fatal(err)
	}
	for _, scale := range []ui.Scale120{120, 150} {
		for _, text := range []string{"Microphone started", "Microphone stopped", "Microphone and camera stopped"} {
			m.view = OSDView{Kind: osdPrivacy, Text: text}
			body := m.cardBody(scale)
			root, _, err := m.layoutView(scale, body)
			if err != nil {
				t.Fatal(err)
			}
			style := m.theme.PanelStyle()
			style.Scale120 = scale
			w, _, err := m.text.Measure(text, render.SpecFor(style, ui.TextAttrs{}), false)
			if err != nil {
				t.Fatal(err)
			}
			label := root.Children[0].Children[1]
			if scale.Physical(label.Bounds.W) < w || label.Bounds.X+label.Bounds.W > body.X+body.W {
				t.Errorf("%q at %d: label %+v holds %d px in body %+v", text, scale, label.Bounds, w, body)
			}
		}
	}
	m.view = OSDView{Kind: osdAudio, Level: 40}
	for pos, x := range map[string]int{"bottom-left": 8, "bottom-center": 118, "top-right": 228} {
		reg.cfg.Panels.OSD = pos
		if got := m.cardBody(120); got.X != x || got.W != osdCardWidth-16 {
			t.Errorf("%s: volume card at %+v, want x %d", pos, got, x)
		}
	}
}
