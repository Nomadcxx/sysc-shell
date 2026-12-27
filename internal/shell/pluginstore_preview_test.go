package shell

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/icons"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/plugin/catalog"
)

// A preview that finishes decoding must repaint the store: its cards are built
// lazily by the grid, so they are not in the panel's retained tree.
func TestPluginStoreShowsADownloadedPreview(t *testing.T) {
	sha := strings.Repeat("a", 64)
	path := filepath.Join(t.TempDir(), sha)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 9))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	timer := modelListing("org.sysc.timer", "Timer", "sysc", "utilities", "1.4.0")
	timer.Entry.Screenshot = &catalog.Screenshot{URL: "https://example.com/t.webp", SHA256: sha}
	state := store.State{
		Sources:  []store.SourceState{{Name: "sysc", FetchedAt: time.Now()}},
		Listings: []store.Listing{timer},
		Media:    map[string]store.MediaState{sha: {Path: path}},
	}
	reg, host, _ := openPluginStoreTestPanel(t, state, ui.Rect{W: 1600, H: 1000})
	h := &pluginHost{r: reg}
	h.images = icons.NewWorker(icons.FileResolver{}, h.applyPluginImage)
	reg.mu.Lock()
	reg.plugins = h
	before := host.root
	reg.rebuildPanel(host)
	listing := pluginStoreCardNode(reg, host, timer, 240) // what the grid builds when it paints
	reg.mu.Unlock()
	if hasStampedImage(listing) {
		t.Fatal("preview was ready before it was decoded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	reg.mu.Lock()
	before = host.root
	reg.mu.Unlock()
	go h.images.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		reg.mu.Lock()
		rebuilt := host.root != before
		shown := hasStampedImage(pluginStoreCardNode(reg, host, timer, 240))
		reg.mu.Unlock()
		if rebuilt && shown {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the store never repainted with its preview")
}
