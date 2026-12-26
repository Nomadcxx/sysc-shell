package wallpaper

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseList(t *testing.T) {
	got := ParseList("effect fire 0\neffect fire-text 1\neffect rain 0\ntheme  nord nord,default\ntheme  dracula\nversion 1.0.3\n")
	// Text effects need artwork the shell no longer supplies, so the catalog
	// never offers them.
	if !slices.Equal(got.Effects, []string{"fire", "rain"}) {
		t.Fatalf("effects = %v, want fire and rain without the text effect", got.Effects)
	}
	if !slices.Equal(got.Themes, []string{"nord", "dracula"}) {
		t.Fatalf("themes = %v", got.Themes)
	}
}

func TestParseListEmptyIsNotACatalog(t *testing.T) {
	if got := ParseList("usage: sysc-terminal\n"); len(got.Effects) != 0 {
		t.Fatalf("help text parsed as catalog: %+v", got)
	}
}

func TestTerminalBlurCapability(t *testing.T) {
	for _, input := range []string{"capability blur 64\n", "capability blur -1\n", "capability blur nope\n", "capability blur 1000\n", ""} {
		got := ParseList("effect fire 0\n" + input)
		want := 0
		if input == "capability blur 64\n" {
			want = 64
		}
		if got.BlurMax != want {
			t.Fatalf("%q: blur limit %d, want %d", input, got.BlurMax, want)
		}
	}
}

// sysc-terminal prints one line when it cannot start. Without it the panel
// could only say that the process exited.
func TestAFailedTerminalLaunchSaysWhy(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sysc-terminal")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'wayland: timed out waiting for first configured frame' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &gslapperEngine{
		dir: dir, spawn: spawnDetached, readyWait: 5 * time.Second, poll: 10 * time.Millisecond,
		owned: map[string]Process{}, sockets: map[string]string{},
	}
	err := e.launch("DP-1", filepath.Join(dir, "t.sock"), []string{bin})
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for first configured frame") {
		t.Fatalf("launch error = %v, want the reason sysc-terminal printed", err)
	}
}

func TestHeadBufferIsBounded(t *testing.T) {
	b := &headBuffer{}
	for range 100 {
		if n, err := b.Write(make([]byte, 1000)); n != 1000 || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if len(b.buf) != headBufferMax {
		t.Fatalf("kept %d bytes, want %d", len(b.buf), headBufferMax)
	}
}
