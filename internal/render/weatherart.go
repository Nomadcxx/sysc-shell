package render

import (
	"embed"
	"image"
	"image/png"
	"math"
	"strings"
	"sync"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/vector"
)

// weatherArtPrefix marks an icon name as an illustration: it paints in its own
// colours rather than the node's tone.
const weatherArtPrefix = "weather-art/"

// IconScallop is the twelve-point disc behind a hero illustration. It paints
// as a wash of the ink it sits with, so it follows whichever fill is under it.
const IconScallop = "scallop"

const (
	scallopAlpha  = 0.14
	scallopPoints = 12
)

//go:embed icons/weather/*.png
var weatherArtFS embed.FS

// WeatherArt is the illustration for a WMO code, as an icon name. It shares
// WeatherIconName's vocabulary, so there is no second condition table.
func WeatherArt(code int, isDay bool) string {
	return weatherArtPrefix + WeatherIconName(code, isDay)
}

// artCacheMax bounds each scaled cache. A surface draws a handful of sizes of
// at most ten pictures; output scales and text sizes are what add more.
const artCacheMax = 128

type artKey struct {
	name string
	size int
}

var (
	artMu      sync.Mutex
	artMasters = map[string]image.Image{}
	artScaled  = map[artKey]*ui.Image{}
	scallops   = map[int]*image.Alpha{}
)

// weatherArtImage is the named illustration at exactly this physical size. The
// masters are larger than anything the shell draws, so this only downsamples.
func weatherArtImage(name string, size int) (*ui.Image, error) {
	artMu.Lock()
	defer artMu.Unlock()
	key := artKey{name, size}
	if img := artScaled[key]; img != nil {
		return img, nil
	}
	master := artMasters[name]
	if master == nil {
		f, err := weatherArtFS.Open("icons/weather/" + name + ".png")
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if master, err = png.Decode(f); err != nil {
			return nil, err
		}
		artMasters[name] = master
	}
	scaled := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), master, master.Bounds(), xdraw.Src, nil)
	// RGBA is already premultiplied; the canvas wants B, G, R, A.
	for i := 0; i < len(scaled.Pix); i += 4 {
		scaled.Pix[i], scaled.Pix[i+2] = scaled.Pix[i+2], scaled.Pix[i]
	}
	img := &ui.Image{Width: size, Height: size, Stride: scaled.Stride, Pix: scaled.Pix}
	if len(artScaled) >= artCacheMax {
		clear(artScaled)
	}
	artScaled[key] = img
	return img, nil
}

// scallopMask is the disc's coverage at a physical size.
func scallopMask(size int) *image.Alpha {
	artMu.Lock()
	defer artMu.Unlock()
	if mask := scallops[size]; mask != nil {
		return mask
	}
	const steps = 360
	rast := vector.NewRasterizer(size, size)
	half := float64(size) / 2
	depth := half * 0.06
	for i := range steps {
		a := 2 * math.Pi * float64(i) / steps
		r := half - depth + depth*math.Cos(scallopPoints*a)
		x, y := float32(half+r*math.Cos(a)), float32(half+r*math.Sin(a))
		if i == 0 {
			rast.MoveTo(x, y)
		} else {
			rast.LineTo(x, y)
		}
	}
	rast.ClosePath()
	mask := image.NewAlpha(image.Rect(0, 0, size, size))
	rast.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	if len(scallops) >= artCacheMax {
		clear(scallops)
	}
	scallops[size] = mask
	return mask
}

// lightGround reports whether the nearest fill is a light one. On a surface
// that has painted none, the ink answers: dark ink only sits on light.
func lightGround(style Style) bool {
	if style.ground.A > 0 {
		return theme.Color(style.ground).Luminance() > 0.45
	}
	return theme.Color(style.Foreground).Luminance() < 0.4
}

// paintArt draws an illustration or the scallop, and reports whether the name
// was one. It has a set of masters for
// light grounds and one for dark, chosen by the fill the picture sits on.
func paintArt(c *Canvas, n *ui.Node, style Style, size int) (bool, error) {
	name, art := strings.CutPrefix(n.Icon, weatherArtPrefix)
	if !art && n.Icon != IconScallop {
		return false, nil
	}
	box := style.Scale120.PhysicalRect(n.Bounds)
	x, y := box.X+(box.W-size)/2, box.Y+(box.H-size)/2
	if !art {
		blendMask(c, scallopMask(size), x, y, withAlpha(style.Foreground, scallopAlpha))
		return true, nil
	}
	ground := "-dark"
	if lightGround(style) {
		ground = "-light"
	}
	img, err := weatherArtImage(name+ground, size)
	if err != nil {
		return true, err
	}
	paintImage(c, ui.Rect{X: x, Y: y, W: size, H: size}, img)
	return true, nil
}
