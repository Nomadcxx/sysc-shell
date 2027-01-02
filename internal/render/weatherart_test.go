package render

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func paintedArt(t *testing.T, icon string, ground Color) []byte {
	t.Helper()
	c := newTestCanvas(t, 64, 64)
	style := testStyle
	style.ground = ground
	n := &ui.Node{Kind: ui.KindIcon, Icon: icon, IconSize: 64, Bounds: ui.Rect{W: 64, H: 64}}
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
		t.Fatal(err)
	}
	return c.Pix
}

// Every code the service documents has a picture, by day and by night.
func TestEveryWeatherCodePaintsAPicture(t *testing.T) {
	t.Parallel()
	dark := Color{R: 30, G: 30, B: 40, A: 255}
	for _, code := range []int{0, 1, 2, 3, 45, 48, 51, 56, 61, 65, 71, 75, 80, 85, 95, 99, -1} {
		for _, day := range []bool{true, false} {
			painted := false
			for _, b := range paintedArt(t, WeatherArt(code, day), dark) {
				painted = painted || b != 0
			}
			if !painted {
				t.Errorf("code %d, day %v painted nothing", code, day)
			}
		}
	}
}

func TestWeatherArtSuitsItsGround(t *testing.T) {
	t.Parallel()
	dark, light := paintedArt(t, WeatherArt(3, true), Color{R: 30, G: 30, B: 40, A: 255}), paintedArt(t, WeatherArt(3, true), Color{R: 240, G: 240, B: 250, A: 255})
	if string(dark) == string(light) {
		t.Fatal("a cloud paints the same on a light and a dark ground")
	}
}

// The measured width is what the layout reserves, so tracking has to be in it.
func TestTrackingIsMeasuredAndPainted(t *testing.T) {
	t.Parallel()
	r := NewTextRenderer(mustTestFace(t))
	plain := TextSpec{Size: 40, Weight: 400}
	tight := plain
	tight.Tracking = -45
	a, _, err := r.Measure("1234", plain, false)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := r.Measure("1234", tight, false)
	if err != nil {
		t.Fatal(err)
	}
	if b >= a {
		t.Fatalf("tracked width %d, plain %d", b, a)
	}
	mask, err := r.Raster("1234", tight, false)
	if err != nil {
		t.Fatal(err)
	}
	if mask.Alpha.Rect.Dx() > b {
		t.Fatalf("painted %d wide, measured %d", mask.Alpha.Rect.Dx(), b)
	}
	if int(theme.TextRoleCount) != textRoleCount {
		t.Fatalf("the painter knows %d text roles of %d", textRoleCount, theme.TextRoleCount)
	}
}

// Grouped rows keep their outer corners round and square off the shared ones.
func TestTightCornersAreTighterThanTheRest(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 60, 60)
	n := &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillContainerHigh, Radius: 20, TightCorners: ui.CornerBL | ui.CornerBR, Bounds: ui.Rect{W: 60, H: 60}}
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 3, 3); got.A != 0 {
		t.Errorf("round corner is filled: %+v", got)
	}
	if got := pixelAt(t, c, 3, 56); got.A == 0 {
		t.Error("tight corner is cut as round as the others")
	}
}
