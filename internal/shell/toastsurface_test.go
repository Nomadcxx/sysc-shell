package shell

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/niri"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// toastRequests records every request a toast host makes with its output, which
// the stock harness drops.
type toastRequests struct{ all []wayland.AuxRequest }

func (q *toastRequests) opened() []uint32 {
	var out []uint32
	for _, req := range q.all {
		if req.Open != nil {
			out = append(out, req.Output)
		}
	}
	slices.Sort(out)
	return out
}

func (q *toastRequests) closed() []uint32 {
	var out []uint32
	for _, req := range q.all {
		if req.Open == nil && req.Update == nil {
			out = append(out, req.Output)
		}
	}
	slices.Sort(out)
	return out
}

func (q *toastRequests) lastSpec(t *testing.T) *wayland.AuxSpec {
	t.Helper()
	for _, req := range slices.Backward(q.all) {
		if req.Open != nil {
			return req.Open
		}
	}
	t.Fatal("no toast surface was opened")
	return nil
}

func recordedToasts(t *testing.T, globals map[string]uint32) (*Registry, *toastHost, *toastRequests) {
	t.Helper()
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	keepInvalidationsDrained(t, r)
	h := newToastHost(r, &hostHarness{})
	q := &toastRequests{}
	h.request = func(req wayland.AuxRequest) { q.all = append(q.all, req) }
	r.toasts = h
	r.SyncToastOutputs(globals)
	return r, h, q
}

// answer plays the compositor's reply to an open: the output size, then the
// strip's first configure.
func answer(t *testing.T, spec *wayland.AuxSpec, width, height int) {
	t.Helper()
	spec.Callbacks.OutputSize(width, height)
	if err := spec.Callbacks.Configure(int(spec.Width), height, 120); err != nil {
		t.Fatal(err)
	}
}

// answerOpens makes h's compositor answer every open at once, for tests that are
// about the cards and not about when their surface appears. It answers inside
// the request, so it runs with Registry.mu held as the host's own code does.
func answerOpens(h *toastHost, width, height, scale120 int) {
	request := h.request
	h.request = func(req wayland.AuxRequest) {
		request(req)
		if req.Open == nil {
			return
		}
		connector := strings.TrimPrefix(req.Open.ID, toastSurfaceID(""))
		h.outputSize(connector, width, height)
		h.configure(connector, int(req.Open.Width), height, scale120)
	}
}

// openToast is the spec of the surface h opened last.
func openToast(t testing.TB, h *toastHost) *wayland.AuxSpec {
	t.Helper()
	hh := h.harness()
	hh.mu.Lock()
	defer hh.mu.Unlock()
	if len(hh.opens) == 0 {
		t.Fatal("no toast surface was opened")
	}
	return hh.opens[len(hh.opens)-1]
}

func fillsOutput(connector string, width, height float64) niri.Snapshot {
	return niri.Snapshot{
		FocusedOutput: connector,
		Windows:       []niri.Window{{ID: 10, Focused: true, HasLayout: true, TileW: width, TileH: height}},
	}
}

// An empty overlay strip still sits above a fullscreen window, so the
// compositor has to draw every frame instead of showing the game's own buffer.
// The surface therefore exists only while there is a card to show.
func TestToastSurfaceExistsOnlyWhileACardIsUp(t *testing.T) {
	r, _, q := recordedToasts(t, map[string]uint32{"eDP-1": 5, "HDMI-A-1": 9})
	if got := q.opened(); len(got) != 0 {
		t.Fatalf("opened on %v with no notifications", got)
	}

	r.applyNotify(snap(1, note(1, "one")))
	if got := q.opened(); !slices.Equal(got, []uint32{5, 9}) {
		t.Fatalf("first card opened on %v, want both outputs", got)
	}
	r.applyNotify(snap(2, note(1, "one"), note(2, "two")))
	if got := q.opened(); len(got) != 2 {
		t.Fatalf("a second card opened another surface: %v", got)
	}
	if got := q.closed(); len(got) != 0 {
		t.Fatalf("closed %v while cards were up", got)
	}

	r.applyNotify(snap(3))
	if got := q.closed(); !slices.Equal(got, []uint32{5, 9}) {
		t.Fatalf("last card closed %v, want both outputs", got)
	}
	sent := len(q.all)
	r.applyNotify(snap(4))
	if len(q.all) != sent {
		t.Fatalf("sent %+v to closed surfaces", q.all[sent:])
	}

	r.applyNotify(snap(5, note(3, "three")))
	if got := q.opened(); !slices.Equal(got, []uint32{5, 5, 9, 9}) {
		t.Fatalf("a later card opened on %v, want each output again", got)
	}
}

func TestSuppressingEveryCardClosesTheToastSurface(t *testing.T) {
	for name, set := range map[string]func(r *Registry, on bool){
		"dnd": func(r *Registry, on bool) {
			r.setDND(on)
			r.mu.Lock()
			defer r.mu.Unlock()
			r.toasts.recompute() // as every control that sets it does
		},
		"centre": func(r *Registry, on bool) { r.setCenterOpenForTest(on) },
	} {
		t.Run(name, func(t *testing.T) {
			r, h, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
			r.applyNotify(snap(1, note(1, "one")))
			answer(t, q.lastSpec(t), 1920, 1080)

			set(r, true)
			if got := q.closed(); !slices.Equal(got, []uint32{5}) {
				t.Fatalf("closed = %v, want the surface with nothing to show", got)
			}
			set(r, false)
			if got := q.opened(); len(got) != 2 {
				t.Fatalf("opened = %v, want the card's surface back", got)
			}
			answer(t, q.lastSpec(t), 1920, 1080)
			if got := h.visible["eDP-1"]; !slices.Equal(got, []uint32{1}) {
				t.Fatalf("visible = %v, want the held card", got)
			}
		})
	}
}

// The strip used to be where the host learned the output's size. With none
// open, a card arriving over a fullscreen window must still be held.
func TestFullscreenWindowHoldsAToastWithNoSurfaceOpen(t *testing.T) {
	r, h, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
	bar := &Bar{conn: "eDP-1"}
	bar.setOutputSize(1920, 1080)
	r.setTestBar(5, bar)

	r.UpdateNiri(fillsOutput("eDP-1", 1920, 1080))
	r.applyNotify(snap(1, note(1, "one")))
	if got := q.opened(); len(got) != 0 {
		t.Fatalf("opened on %v over a fullscreen window", got)
	}
	if got := r.aggregatePresentation(1, h.viewFor(1)); got != protocol.PresentationSuppressed {
		t.Fatalf("presentation = %q, want suppressed", got)
	}

	r.UpdateNiri(fillsOutput("eDP-1", 960, 540))
	if got := q.opened(); !slices.Equal(got, []uint32{5}) {
		t.Fatalf("opened on %v after fullscreen ended, want eDP-1", got)
	}
	answer(t, q.lastSpec(t), 1920, 1080)
	if got := h.visible["eDP-1"]; !slices.Equal(got, []uint32{1}) {
		t.Fatalf("visible = %v, want the held card", got)
	}

	r.UpdateNiri(fillsOutput("eDP-1", 1920, 1080))
	if got := q.closed(); !slices.Equal(got, []uint32{5}) {
		t.Fatalf("closed = %v, want the surface gone over a fullscreen window", got)
	}
	r.UpdateNiri(fillsOutput("eDP-1", 1920, 1080))
	if got := q.opened(); len(got) != 1 {
		t.Fatalf("opened = %v, want the held card to stay closed", got)
	}
}

// With no surface open nothing reports the old output's loss, so the host has
// to notice the new global itself.
func TestToastSurfaceFollowsAnOutputToItsNewGlobal(t *testing.T) {
	r, _, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
	r.SyncToastOutputs(map[string]uint32{"eDP-1": 7})
	r.applyNotify(snap(1, note(1, "one")))
	if got := q.opened(); !slices.Equal(got, []uint32{7}) {
		t.Fatalf("opened on %v, want the output's current global", got)
	}

	r.SyncToastOutputs(map[string]uint32{"eDP-1": 8})
	if got := q.opened(); !slices.Equal(got, []uint32{7, 8}) {
		t.Fatalf("opened on %v, want the card moved to the new global", got)
	}
}

// The Wayland side can still be inside a callback of a strip the host has
// closed and replaced. Taking that size as the new strip's would send it input
// rectangles before its first configure, which fails the surface.
func TestClosedToastSurfaceCannotSpeakForItsReplacement(t *testing.T) {
	r, h, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
	r.applyNotify(snap(1, note(1, "one")))
	old := q.lastSpec(t)
	answer(t, old, 1920, 1080)
	r.applyNotify(snap(2))
	r.applyNotify(snap(3, note(2, "two")))
	replacement := q.lastSpec(t)
	if replacement == old {
		t.Fatal("the second card did not open a new surface")
	}

	reopened := len(q.all)
	answer(t, old, 1920, 1080)
	const width, height = 404, 1080
	pixels := make([]byte, width*4*height)
	pixels[0] = 0xff
	if err := old.Callbacks.Render(pixels, width, height, width*4); err != nil {
		t.Fatal(err)
	}
	if pixels[0] != 0 {
		t.Fatal("a closed surface kept what was in its buffer")
	}
	if old.Callbacks.Handle(wayland.Event{Kind: wayland.EventPointerPress, Button: buttonLeft, X: 200, Y: 40}) {
		t.Fatal("a closed surface took a click")
	}
	if got := old.Callbacks.BlurShape(); len(got) != 0 {
		t.Fatalf("a closed surface kept a blur region: %+v", got)
	}
	old.OnDrop()
	if len(q.all) != reopened {
		t.Fatalf("a closed surface caused requests: %+v", q.all[reopened:])
	}

	answer(t, replacement, 1920, 1080)
	if got := h.visible["eDP-1"]; !slices.Equal(got, []uint32{2}) {
		t.Fatalf("visible = %v, want the new card on the new surface", got)
	}
}

// The compositor closing the strip, or refusing to open it, must not cost the
// output its later notifications.
func TestToastSurfaceReopensAfterTheCompositorDropsIt(t *testing.T) {
	r, _, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
	r.applyNotify(snap(1, note(1, "one")))
	q.lastSpec(t).OnDrop()
	if got := q.closed(); len(got) != 0 {
		t.Fatalf("closed %v again after the compositor did", got)
	}
	r.applyNotify(snap(2, note(1, "one"), note(2, "two")))
	if got := q.opened(); !slices.Equal(got, []uint32{5, 5}) {
		t.Fatalf("opened on %v, want a fresh surface", got)
	}
}

func TestSlideFrameSkipsAClosedToastSurface(t *testing.T) {
	r, h, q := recordedToasts(t, map[string]uint32{"eDP-1": 5})
	now := time.Unix(100, 0)
	h.anim = newAnimator(func() time.Time { return now }, false, DefaultTheme().Motion)
	r.applyNotify(snap(1, note(1, "one")))
	answer(t, q.lastSpec(t), 1920, 1080)
	r.mu.Lock()
	h.noteTargets("eDP-1", []uint32{1}, []ui.Rect{{Y: 100, W: 300, H: 80}})
	h.noteTargets("eDP-1", []uint32{1}, []ui.Rect{{Y: 10, W: 300, H: 80}})
	r.mu.Unlock()
	if h.anim.Settled() {
		t.Fatal("the card is not sliding")
	}

	r.applyNotify(snap(2))
	if !h.anim.Settled() {
		t.Fatal("closing the surface left its card's slide running")
	}
	sent := len(q.all)
	h.publishSlideFrame()
	if len(q.all) != sent {
		t.Fatalf("a slide frame sent %+v to a closed surface", q.all[sent:])
	}
}
