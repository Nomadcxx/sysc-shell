package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func waitControls(t *testing.T, reg *Registry) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		reg.mu.Lock()
		busy := false
		for _, q := range reg.controlWrites {
			busy = busy || q.running
		}
		reg.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("a control write never finished")
}

func TestControlWritesDoNotOverlapAndKeepTheNewest(t *testing.T) {
	reg, h, _ := openRebuildPanel(t, PanelControlCenter)
	keepInvalidationsDrained(t, reg)
	var ran []int // the queue runs one write at a time, which -race checks
	started, release := make(chan struct{}), make(chan struct{})
	reg.mu.Lock()
	reg.scheduleValue(h, "k", 1, func() error { close(started); <-release; ran = append(ran, 1); return nil })
	reg.mu.Unlock()
	<-started
	reg.mu.Lock()
	for i := 2; i <= 5; i++ {
		reg.scheduleValue(h, "k", i, func() error { ran = append(ran, i); return nil })
	}
	shown := reg.shownValue("k", 0)
	reg.mu.Unlock()
	close(release)
	waitControls(t, reg)
	if len(ran) != 2 || ran[0] != 1 || ran[1] != 5 || shown != 5 {
		t.Fatalf("ran %v showing %d, want [1 5] showing 5", ran, shown)
	}
}

func TestAControlShowsItsValueUntilThePollAgrees(t *testing.T) {
	reg, h, _ := openRebuildPanel(t, PanelControlCenter)
	keepInvalidationsDrained(t, reg)
	set := func(value int, err error) {
		reg.mu.Lock()
		reg.scheduleValue(h, "k", value, func() error { return err })
		reg.mu.Unlock()
		waitControls(t, reg)
	}
	check := func(step string, polled, want int) {
		t.Helper()
		reg.mu.Lock()
		defer reg.mu.Unlock()
		if got := reg.shownValue("k", polled); got != want {
			t.Errorf("%s: shows %d for a poll of %d, want %d", step, got, polled, want)
		}
	}
	set(70, nil)
	check("before the poll", 40, 70)
	check("the poll agrees", 70, 70)
	check("a later change elsewhere", 55, 55)
	set(80, nil)
	reg.mu.Lock()
	reg.forgetValues("k")
	reg.mu.Unlock()
	check("a volume key", 45, 45)
	set(90, nil)
	reg.mu.Lock()
	reg.controlWrites["k"].done = time.Now().Add(-controlWriteHold)
	reg.mu.Unlock()
	check("the hold ran out", 45, 45)
	set(95, errors.New("boom"))
	check("the write failed", 45, 45)
	if h.errLabel != "boom" {
		t.Errorf("error label = %q", h.errLabel)
	}
}

func TestVolumeAppliesWhileDragging(t *testing.T) {
	reg, h, handle := openRebuildPanel(t, PanelControlCenter)
	keepInvalidationsDrained(t, reg)
	dir := t.TempDir()
	// The release starts one more write, which must end before dir goes.
	t.Cleanup(func() { waitControls(t, reg) })
	log, bin := filepath.Join(dir, "log"), filepath.Join(dir, "wpctl")
	script := "#!/bin/sh\ncase $1 in get-volume) echo 'Volume: 0.40';; *) echo \"$*\" >> '" + log + "';; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	audio := services.NewAudio(time.Hour, bin)
	lease, err := audio.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	waitUntil := time.Now().Add(5 * time.Second)
	for _, ok := audio.CachedState(); !ok; _, ok = audio.CachedState() {
		if time.Now().After(waitUntil) {
			t.Fatal("the volume was never polled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rebuildLocked(reg, h, func() { reg.audio = audio; reg.sample = assetSample() })

	slider := func() *ui.Node { return pluginStoreFindAction(h.root, "cc:volume") }
	s := slider()
	y := float64(s.Bounds.Y + s.Bounds.H/2)
	at := func(percent int) float64 { return float64(s.Bounds.X) + float64(s.Bounds.W*percent)/100 }
	handle(wayland.Event{Kind: wayland.EventPointerPress, Button: btnLeft, X: at(45), Y: y})
	for p := 46; p <= 80; p++ {
		handle(wayland.Event{Kind: wayland.EventPointerMotion, X: at(p), Y: y})
	}
	waitControls(t, reg)
	raw, _ := os.ReadFile(log)
	lines := strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(raw)), "set-volume @DEFAULT_AUDIO_SINK@ ", ""))
	reg.mu.Lock()
	want, dragging := int(slider().Value), h.sliderDrag == slider()
	text := flatText(h.root)
	reg.mu.Unlock()
	if len(lines) == 0 || len(lines) > 10 || lines[len(lines)-1] != itoaPercent(want) || !dragging {
		t.Fatalf("writes while the button is held = %v, slider at %d, dragging %t", lines, want, dragging)
	}
	if !strings.Contains(text, itoaPercent(want)) {
		t.Errorf("the readout does not follow the drag to %d%%", want)
	}
	handle(wayland.Event{Kind: wayland.EventPointerRelease, Button: btnLeft, X: at(80), Y: y})
	reg.UpdateMetrics(assetSample())
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if got := int(slider().Value); got != want {
		t.Errorf("after release the slider fell back to %d, want %d", got, want)
	}
}

func itoaPercent(v int) string { return strconv.Itoa(v) + "%" }
