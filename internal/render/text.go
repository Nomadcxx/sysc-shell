// Package render shapes text and rasterises it into alpha coverage masks.
// All sizes are physical pixels: the caller applies the fractional scale
// (base * scale120 / 120) before shaping, and never upscales a mask.
package render

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"sync"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

var fontCache sync.Map // [32]byte content hash -> *font.Font

// ParseFace parses OpenType font data, reusing the parsed font for identical
// data and returning a fresh face each call.
//
// go-text documents *font.Font as read-only and safe for concurrent use, and
// *font.Face as NOT safe: a face carries mutable cmap and extents caches. Only
// the font may be cached, so every caller gets its own face.
func ParseFace(data []byte) (*font.Face, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("render: empty font data")
	}

	key := sha256.Sum256(data)
	if cached, ok := fontCache.Load(key); ok {
		return font.NewFace(cached.(*font.Font)), nil
	}

	loader, err := ot.NewLoader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("render: load font: %w", err)
	}
	parsed, err := font.NewFont(loader)
	if err != nil {
		return nil, fmt.Errorf("render: parse font: %w", err)
	}

	actual, _ := fontCache.LoadOrStore(key, parsed)
	return font.NewFace(actual.(*font.Font)), nil
}

// Mask is a rasterised run: alpha coverage plus the metrics needed to place it.
type Mask struct {
	// Alpha is the coverage image, sized to the run's advance and line box.
	Alpha *image.Alpha
	// Color is an optional premultiplied B,G,R,A raster of colour glyphs
	// (bitmap emoji). Same geometry as Alpha. Paint blits it without tinting.
	Color *ui.Image
	// Baseline is the distance in pixels from the mask's top edge to the baseline.
	Baseline int
	// Advance is the pen advance of the run in pixels. The mask is sized to
	// this advance, so it equals the alpha image width.
	Advance int
}

// TextRenderer shapes and rasterises single-script horizontal runs for one face.
//
// A renderer owns its face and shaper, neither of which is safe for concurrent
// use. Give every goroutine that draws its own renderer.
type TextRenderer struct {
	face    *font.Face
	fontMap *FontMap
	shaper  shaping.HarfbuzzShaper
	// material is this renderer's own face for the embedded icon subset,
	// parsed on first use. materialErr latches a parse failure so a broken
	// embed is reported once rather than retried every frame.
	material    *font.Face
	materialErr error
	project     *font.Face
	projectErr  error
	// raster caches rasterised runs. Repainting re-rasterised every string on
	// every frame, which was 15 percent of a bar repaint for text that had not
	// changed since the frame before.
	//
	// A cached mask cannot outlive its face: a renderer is paired with one font
	// map for its whole life, and every surface builds a new renderer when its
	// fonts change. Painters only read a mask, which is what makes handing the
	// same one to every caller safe.
	raster map[rasterKey]Mask
	// rasterOrder is insertion order, for evicting the oldest half once the
	// cache fills. A shell's working set is a few dozen strings; the bound is
	// there for text that keeps changing, such as a window title.
	rasterOrder []rasterKey
	// shaped retains immutable runs for measurement, truncation and painting.
	// Changing fields must not retain an unbounded history of long prefixes.
	shaped     map[rasterKey][]shapedFaceRun
	shapedCost int
	// scratch holds offscreen canvases for group opacity, largest first. A
	// panel repaints many frames of the same subtree, so a buffer a previous
	// frame grew is exactly the size the next one wants; without it every
	// frame would allocate the node's box afresh.
	//
	// It holds canvases rather than byte slices so a steady-state frame
	// allocates nothing at all: the canvas header is as much of a per-frame
	// cost as the pixels are, and one group repainted every frame would
	// otherwise heap-allocate a header every time.
	//
	// It lives here for the same reason the raster cache does: a renderer
	// already belongs to one surface and one goroutine, and it outlives the
	// frames. Buffers nest, because a group-opacity node may contain another,
	// so this is a free list rather than a single buffer.
	scratch []*Canvas
}

// rasterKey identifies one rasterised run. Every field changes the pixels:
// tabular alters digit advances alone, so it has to be part of the key or a
// tabular clock and a proportional one would share a mask.
type rasterKey struct {
	projectIcon bool
	text        string
	spec        TextSpec
	tabular     bool
}

// rasterCacheMax bounds one renderer's cached runs.
const rasterCacheMax = 256

// ponytail: charge text bytes plus glyph count, and cap entries too. Flushing
// the cache at 64K units bounds it to a few MB; use LRU only if churn warrants it.
const shapeCacheBudget = 64 * 1024

// cachedRaster returns a previously rasterised run.
func (r *TextRenderer) cachedRaster(key rasterKey) (Mask, bool) {
	m, ok := r.raster[key]
	return m, ok
}

// storeRaster caches one run, evicting the oldest half when full. Dropping a
// batch keeps eviction off the common path: it happens once per rasterCacheMax
// misses rather than on every insertion.
func (r *TextRenderer) storeRaster(key rasterKey, m Mask) {
	if r.raster == nil {
		r.raster = make(map[rasterKey]Mask, rasterCacheMax)
	}
	if _, ok := r.raster[key]; ok {
		return
	}
	if len(r.rasterOrder) >= rasterCacheMax {
		half := len(r.rasterOrder) / 2
		for _, old := range r.rasterOrder[:half] {
			delete(r.raster, old)
		}
		r.rasterOrder = append(r.rasterOrder[:0], r.rasterOrder[half:]...)
	}
	r.raster[key] = m
	r.rasterOrder = append(r.rasterOrder, key)
}

// scratchMax bounds one renderer's free offscreen canvases.
const scratchMax = 8

// takeScratch returns a zeroed canvas of exactly w by h pixels. The caller owns
// it until putScratch returns it.
//
// The pixels are cleared here rather than by the caller because the offscreen
// must start transparent: it holds a group of nodes whose combined alpha is the
// group's, not a stack of earlier frames. Clearing is proportional to the box,
// which is the least work the composite can do.
func (r *TextRenderer) takeScratch(w, h int) (*Canvas, error) {
	need := w * h * 4
	if r == nil {
		return NewCanvas(make([]byte, need), w, h, w*4)
	}
	for i, c := range r.scratch {
		// Eligibility is the allocation, not the header: the header carries
		// whichever box was drawn last, while Pix keeps the full capacity the
		// canvas grew to. Slicing Pix down would throw that capacity away and
		// the next larger frame would have to grow it again.
		if len(c.Pix) < need {
			continue
		}
		r.scratch = append(r.scratch[:i], r.scratch[i+1:]...)
		c.Width, c.Height, c.Stride = w, h, w*4
		clear(c.Pix[:need])
		return c, nil
	}
	return NewCanvas(make([]byte, need), w, h, w*4)
}

// putScratch returns a canvas taken by takeScratch. Canvases beyond scratchMax
// are dropped so a tree that nests deeply once cannot pin the memory.
func (r *TextRenderer) putScratch(c *Canvas) {
	if r == nil || c == nil || len(r.scratch) >= scratchMax {
		return
	}
	r.scratch = append(r.scratch, c)
}

func NewTextRenderer(face *font.Face) *TextRenderer {
	return &TextRenderer{face: face}
}

// NewTextRendererWithFontMap builds a renderer that resolves a face for every
// rune and shapes adjacent runes with the same resolved face together.
func NewTextRendererWithFontMap(fontMap *FontMap) *TextRenderer {
	if fontMap == nil {
		return &TextRenderer{}
	}
	return &TextRenderer{face: fontMap.Primary(), fontMap: fontMap}
}

// tabularFigures is the OpenType feature that gives every digit the same
// advance. Applied per call, because only some runs want it.
var tabularFigures = []shaping.FontFeature{{Tag: ot.MustNewTag("tnum"), Value: 1}}

// Shape lays out one run at the given physical pixel size. When tabular is
// set, digits shape with equal advances.
func (r *TextRenderer) Shape(text string, spec TextSpec, tabular bool) (shaping.Output, error) {
	if r == nil || r.face == nil {
		return shaping.Output{}, fmt.Errorf("render: nil face")
	}
	face := r.face
	if r.fontMap != nil && text != "" {
		face = r.fontMap.Face([]rune(text)[0], spec.Face())
	}
	return r.shapeFace(face, text, spec.Size, tabular)
}

func (r *TextRenderer) shapeFace(face *font.Face, text string, size int, tabular bool) (shaping.Output, error) {
	if face == nil {
		return shaping.Output{}, fmt.Errorf("render: nil face")
	}
	if size <= 0 {
		return shaping.Output{}, fmt.Errorf("render: size %d is not positive", size)
	}

	runes := []rune(text)
	script := runScript(runes)
	input := shaping.Input{
		Text:      runes,
		RunStart:  0,
		RunEnd:    len(runes),
		Direction: scriptDirection(script),
		Face:      face,
		Size:      fixed.I(size),
		Script:    script,
		Language:  language.NewLanguage("und"),
	}
	if tabular {
		input.FontFeatures = tabularFigures
	}
	if size <= 0xffff {
		face.SetPpem(uint16(size), uint16(size))
	}
	return r.shaper.Shape(input), nil
}

type shapedFaceRun struct {
	face      *font.Face
	runeStart int
	output    shaping.Output
}

func (r *TextRenderer) shapeRuns(text string, spec TextSpec, tabular bool) ([]shapedFaceRun, error) {
	if r == nil || r.face == nil {
		return nil, fmt.Errorf("render: nil face")
	}
	key := rasterKey{text: text, spec: spec, tabular: tabular}
	if runs, ok := r.shaped[key]; ok {
		// Bitmap strike selection belongs to the requested size even when a
		// different-sized measurement used the same face since this shape.
		if spec.Size > 0 && spec.Size <= 0xffff {
			for _, run := range runs {
				run.face.SetPpem(uint16(spec.Size), uint16(spec.Size))
			}
		}
		return runs, nil
	}
	fontRuns := []Run{{Face: r.face, Text: text}}
	if r.fontMap != nil {
		fontRuns = r.fontMap.SplitRuns(text, spec.Face())
		if text == "" {
			fontRuns = []Run{{Face: r.face}}
		}
	}
	shaped := make([]shapedFaceRun, 0, len(fontRuns))
	runeStart := 0
	for _, run := range fontRuns {
		out, err := r.shapeFace(run.Face, run.Text, spec.Size, tabular)
		if err != nil {
			return nil, err
		}
		shaped = append(shaped, shapedFaceRun{
			face: run.Face, runeStart: runeStart, output: out,
		})
		runeStart += len([]rune(run.Text))
	}
	track(shaped, spec)
	cost := len(text)
	for _, run := range shaped {
		cost += len(run.output.Glyphs)
	}
	if cost <= shapeCacheBudget {
		if r.shaped == nil || len(r.shaped) >= rasterCacheMax || r.shapedCost+cost > shapeCacheBudget {
			r.shaped = make(map[rasterKey][]shapedFaceRun)
			r.shapedCost = 0
		}
		// A short prefix may share an arbitrarily large editor buffer.
		key.text = strings.Clone(text)
		r.shaped[key] = shaped
		r.shapedCost += cost
	}
	return shaped, nil
}

// track spaces a shaped run by the spec's tracking. Every glyph but the last
// carries it: after the last there is nothing to space, and a negative value
// there would cut the glyph off at the mask's edge.
func track(runs []shapedFaceRun, spec TextSpec) {
	if spec.Tracking == 0 {
		return
	}
	step := fixed.Int26_6(math.Round(float64(spec.Size*spec.Tracking) * 64 / 1000))
	for i := range runs {
		out := &runs[i].output
		n := len(out.Glyphs)
		if i == len(runs)-1 {
			n--
		}
		for g := range max(n, 0) {
			out.Glyphs[g].Advance += step
			out.Advance += step
		}
	}
}

func shapedMetrics(runs []shapedFaceRun) (advance fixed.Int26_6, width, height, baseline int) {
	var ascent, descent fixed.Int26_6
	for _, run := range runs {
		advance += run.output.Advance
		ascent = max(ascent, run.output.LineBounds.Ascent)
		descent = min(descent, run.output.LineBounds.Descent)
	}
	return advance, advance.Ceil(), ascent.Ceil() + (-descent).Ceil(), ascent.Ceil()
}

// Measure reports the advance width and line height of a run in pixels.
func (r *TextRenderer) Measure(text string, spec TextSpec, tabular bool) (int, int, error) {
	runs, err := r.shapeRuns(text, spec, tabular)
	if err != nil {
		return 0, 0, err
	}
	_, w, h, _ := shapedMetrics(runs)
	return w, h, nil
}

// Raster shapes a run and draws its glyphs into an alpha mask, plus a colour
// layer when the run contains bitmap emoji. The tabular flag must match the
// one measurement used, or the drawn run and the space reserved for it would
// disagree.
func (r *TextRenderer) Raster(text string, spec TextSpec, tabular bool) (Mask, error) {
	key := rasterKey{text: text, spec: spec, tabular: tabular}
	if mask, ok := r.cachedRaster(key); ok {
		return mask, nil
	}
	runs, err := r.shapeRuns(text, spec, tabular)
	if err != nil {
		return Mask{}, err
	}
	mask, err := rasterRuns(runs, spec.Size)
	if err != nil {
		return Mask{}, err
	}
	r.storeRaster(key, mask)
	return mask, nil
}

// rasterRuns draws already-shaped runs into an alpha mask. It is separate from
// Raster so a caller that shapes through one specific face -- an icon name
// through the Material subset -- reuses the same rasterisation.
func rasterRuns(runs []shapedFaceRun, size int) (Mask, error) {
	_, w, h, baseline := shapedMetrics(runs)
	if w <= 0 || h <= 0 {
		return Mask{}, fmt.Errorf("render: run measures %dx%d", w, h)
	}

	rast := vector.NewRasterizer(w, h)
	var colorImg *ui.Image

	lineX := fixed.Int26_6(0)
	for _, run := range runs {
		scale := float32(size) / float32(run.face.Upem())
		penX := fixed.Int26_6(0)
		for _, g := range run.output.Glyphs {
			originX := float32(lineX+penX+g.XOffset) / 64
			originY := float32(baseline) - float32(g.YOffset)/64
			if bm, ok := run.face.GlyphDataBitmap(g.GlyphID); ok {
				if colorImg == nil {
					colorImg = &ui.Image{Width: w, Height: h, Stride: w * 4, Pix: make([]byte, w*h*4)}
				}
				_ = blitGlyphBitmap(colorImg, bm, g, lineX+penX, baseline)
				penX += g.Advance
				continue
			}
			outline, err := glyphOutline(run.face, g.GlyphID)
			if err != nil {
				return Mask{}, err
			}
			addOutline(rast, outline, originX, originY, scale)
			penX += g.Advance
		}
		lineX += run.output.Advance
	}

	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	rast.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})

	return Mask{Alpha: mask, Color: colorImg, Baseline: baseline, Advance: w}, nil
}

// glyphOutline returns the vector outline for a glyph.
func glyphOutline(face *font.Face, gid font.GID) (font.GlyphOutline, error) {
	outline, ok := face.GlyphDataOutline(gid)
	if !ok {
		return font.GlyphOutline{}, fmt.Errorf("render: glyph %d has no vector outline", gid)
	}
	return outline, nil
}

// outlineFrom classifies glyph data. Vector outlines still rasterise into the
// alpha mask. Bitmap glyphs are painted separately by blitGlyphBitmap.
func outlineFrom(data font.GlyphData, gid font.GID) (font.GlyphOutline, error) {
	switch data := data.(type) {
	case font.GlyphOutline:
		return data, nil
	case nil:
		return font.GlyphOutline{}, fmt.Errorf("render: glyph %d has no data", gid)
	default:
		return font.GlyphOutline{}, fmt.Errorf("render: glyph %d has unsupported %T data", gid, data)
	}
}

func blitGlyphBitmap(dst *ui.Image, bm font.GlyphBitmap, g shaping.Glyph, pen fixed.Int26_6, baseline int) error {
	src, err := decodeGlyphBitmap(bm)
	if err != nil {
		return err
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return fmt.Errorf("render: empty bitmap")
	}
	dw := g.Width.Round()
	dh := (-g.Height).Round()
	if dw <= 0 {
		dw = sw
	}
	if dh <= 0 {
		dh = sh
	}
	left := (pen + g.XOffset + g.XBearing).Round()
	top := baseline - (g.YOffset + g.YBearing).Round()
	for y := 0; y < dh; y++ {
		dy := top + y
		if dy < 0 || dy >= dst.Height {
			continue
		}
		sy := sb.Min.Y + y*sh/dh
		for x := 0; x < dw; x++ {
			dx := left + x
			if dx < 0 || dx >= dst.Width {
				continue
			}
			px := color.NRGBAModel.Convert(src.At(sb.Min.X+x*sw/dw, sy)).(color.NRGBA)
			if px.A == 0 {
				continue
			}
			a := uint32(px.A)
			off := dy*dst.Stride + dx*4
			dst.Pix[off+0] = byte(uint32(px.B) * a / 255)
			dst.Pix[off+1] = byte(uint32(px.G) * a / 255)
			dst.Pix[off+2] = byte(uint32(px.R) * a / 255)
			dst.Pix[off+3] = px.A
		}
	}
	return nil
}

func decodeGlyphBitmap(bm font.GlyphBitmap) (image.Image, error) {
	switch bm.Format {
	case font.PNG:
		return png.Decode(bytes.NewReader(bm.Data))
	default:
		// ponytail: CBDT PNG is what Noto Color Emoji ships; COLR/SVG/raw bitmaps stay tofu.
		return nil, fmt.Errorf("render: bitmap format %d", bm.Format)
	}
}

// addOutline appends a glyph's segments to the rasterizer. Font units grow up,
// so Y is negated; the origin is the glyph's pen position on the baseline.
func addOutline(rast *vector.Rasterizer, outline font.GlyphOutline, originX, originY, scale float32) {
	if len(outline.Segments) == 0 {
		return // a blank glyph such as a space
	}
	px := func(p ot.SegmentPoint) (float32, float32) {
		return originX + p.X*scale, originY - p.Y*scale
	}
	for _, seg := range outline.Segments {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			rast.MoveTo(px(seg.Args[0]))
		case ot.SegmentOpLineTo:
			rast.LineTo(px(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := px(seg.Args[0])
			x2, y2 := px(seg.Args[1])
			rast.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := px(seg.Args[0])
			x2, y2 := px(seg.Args[1])
			x3, y3 := px(seg.Args[2])
			rast.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	rast.ClosePath()
}

// runScript returns the script of the first strong rune in the run.
func runScript(runes []rune) language.Script {
	for _, r := range runes {
		if s := language.LookupScript(r); s.Strong() {
			return s
		}
	}
	return language.Latin
}

// scriptDirection maps a script to its horizontal direction. The proof
// qualifies Latin and Arabic; paragraph-level bidi is a later milestone.
func scriptDirection(s language.Script) di.Direction {
	switch s {
	case language.Arabic, language.Hebrew:
		return di.DirectionRTL
	default:
		return di.DirectionLTR
	}
}
