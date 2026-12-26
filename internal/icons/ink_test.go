package icons

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// twoTone draws a left half in one colour and a right half in another.
func twoTone(t *testing.T, left, right string) *ui.Image {
	t.Helper()
	img := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="6" height="10" fill="`+left+`"/><rect x="6" width="4" height="10" fill="`+right+`"/></svg>`), 10, 10)
	if img == nil {
		t.Fatal("fixture did not draw")
	}
	return img
}

func TestMarkInkFindsTheTextColouredParts(t *testing.T) {
	const kde = `<style>.ColorScheme-Text { color:#232629; } .ColorScheme-NegativeText { color:#da4453; }</style><path fill="currentColor"/>`
	for _, tc := range []struct {
		name, path, svg, left, right string
		inkLeft, inkRight            bool
	}{
		{"KDE text and red cross", "/x/network-off.svg", kde, "#232629", "#da4453", true, false},
		{"GNOME symbolic", "/x/audio-symbolic.svg", "", "#2e3436", "#2e3436", true, true},
		{"symbolic with a warning part", "/x/battery-symbolic.svg", "", "#2e3436", "#ff7800", true, false},
		{"coloured symbolic", "/x/record-symbolic.svg", "", "#e01b24", "#e01b24", false, false},
		{"an app's own dark icon", "/x/steam.svg", "", "#101010", "#ffffff", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := twoTone(t, tc.left, tc.right)
			markInk(img, tc.path, []byte(tc.svg))
			at := func(x int) bool { return img.Ink != nil && img.Ink[5*img.Width+x] != 0 }
			if at(2) != tc.inkLeft || at(8) != tc.inkRight {
				t.Fatalf("ink = %t, %t, want %t, %t", at(2), at(8), tc.inkLeft, tc.inkRight)
			}
		})
	}
}

func TestComposeKeepsInkUnderAndOverABadge(t *testing.T) {
	symbolic := twoTone(t, "#2e3436", "#2e3436")
	markInk(symbolic, "/x/a-symbolic.svg", nil)
	picture := twoTone(t, "#3366cc", "#3366cc")
	if got := compose(symbolic, picture); got.Ink[0] == 0 || got.Ink[9*got.Width+9] != 0 {
		t.Fatal("a picture badge took the text colour, or the icon under it lost it")
	}
	if got := compose(picture, symbolic); got.Ink[0] != 0 || got.Ink[9*got.Width+9] == 0 {
		t.Fatal("a symbolic badge lost the text colour, or the picture under it took it")
	}
	if symbolic.Ink[9*symbolic.Width+9] == 0 {
		t.Fatal("composing changed a published icon")
	}
}
