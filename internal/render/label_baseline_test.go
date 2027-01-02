package render

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// Two labels in boxes of one height share a baseline whether or not either
// has a descender.
func TestButtonLabelsShareABaseline(t *testing.T) {
	text := NewTextRenderer(mustTestFace(t))
	spec := textSpec(testStyle, &ui.Node{})
	box := ui.Rect{W: 200, H: 40}
	baseline := func(value string) int {
		mask, err := text.Raster(value, spec, false)
		if err != nil {
			t.Fatal(err)
		}
		top, _, _ := inkRows(mask)
		return labelLineBox(mask, box, text, spec, value).Y - top + mask.Baseline
	}
	if a, b := baseline("Clear unpinned"), baseline("Clear all"); a != b {
		t.Errorf("baselines %d and %d, want one", a, b)
	}
}
