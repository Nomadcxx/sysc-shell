package icons

import (
	"bytes"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// svgTextColour finds the colour KDE-style themes give their text class.
var svgTextColour = regexp.MustCompile(`\.ColorScheme-Text\s*\{[^}]*?color:\s*#([0-9a-fA-F]{6})\b`)

// markInk records which pixels of a symbolic icon are in the icon theme's text
// colour. A theme fixes that colour for its own light or dark background, so
// painted as it comes a light theme's icon is near-black on a dark bar. Red,
// green and accent parts carry meaning and keep their colours.
func markInk(img *ui.Image, path string, svg []byte) {
	if img == nil {
		return
	}
	ink, ok := svgInk(img, path, svg)
	if !ok {
		return
	}
	marks := make([]byte, img.Width*img.Height)
	for y := range img.Height {
		for x := range img.Width {
			p := img.Pix[y*img.Stride+x*4:][:4]
			alpha := int(p[3])
			near := alpha > 0
			for i := range 3 {
				near = near && abs(int(p[i])-int(ink[i])*alpha/255) <= 2+24*alpha/255
			}
			if near {
				marks[y*img.Width+x] = 1
			}
		}
	}
	img.Ink = marks
}

// svgInk is a symbolic icon's text colour, in the raster's BGR order. An icon
// that names no text class but is a symbolic one by the freedesktop suffix has
// it as its commonest colour, unless that is a real colour rather than a grey.
func svgInk(img *ui.Image, path string, svg []byte) (ink [3]byte, ok bool) {
	if m := svgTextColour.FindSubmatch(svg); m != nil && bytes.Contains(svg, []byte("currentColor")) {
		var rgb [3]byte
		if _, err := hex.Decode(rgb[:], m[1]); err != nil {
			return ink, false
		}
		return [3]byte{rgb[2], rgb[1], rgb[0]}, true
	}
	if !strings.HasSuffix(path, "-symbolic.svg") {
		return ink, false
	}
	counts := map[[3]byte]int{}
	for y := range img.Height {
		for x := range img.Width {
			if p := img.Pix[y*img.Stride+x*4:][:4]; p[3] == 255 {
				colour := [3]byte(p[:3])
				counts[colour]++
				if counts[colour] > counts[ink] || !ok {
					ink, ok = colour, true
				}
			}
		}
	}
	const greyish = 40
	return ink, ok && max(ink[0], ink[1], ink[2])-min(ink[0], ink[1], ink[2]) < greyish
}

func abs(v int) int { return max(v, -v) }
