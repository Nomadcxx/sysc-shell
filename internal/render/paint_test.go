package render

import (
	"bytes"
	"image"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/go-text/typesetting/language"
)

const (
	canvasW = 240
	canvasH = 48
)

var testStyle = Style{
	Roles: [ui.PaintRoleCount]Color{
		ui.PaintPrimaryContainer:     {R: 0x30, G: 0x45, B: 0x60, A: 0xff},
		ui.PaintSecondaryContainer:   {R: 0x4a, G: 0x44, B: 0x58, A: 0xff},
		ui.PaintOnSecondaryContainer: {R: 0xe8, G: 0xde, B: 0xf8, A: 0xff},
	},
	Size:       16,
	Scale120:   ui.ScaleUnit,
	Body:       ui.Rect{W: canvasW, H: canvasH},
	Background: Color{R: 0x10, G: 0x14, B: 0x18, A: 0xff},
	Foreground: Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	Track:      Color{R: 0x30, G: 0x34, B: 0x38, A: 0xff},
	Accent:     Color{R: 0x00, G: 0x80, B: 0xff, A: 0xff},
	Secondary:  Color{R: 0xb0, G: 0x50, B: 0xd0, A: 0xff},
	Tertiary:   Color{R: 0x30, G: 0xc0, B: 0xb0, A: 0xff},
	Warning:    Color{R: 0xff, G: 0xb3, B: 0x00, A: 0xff},
	AccentOn:   Color{R: 0xff, G: 0x60, B: 0x00, A: 0xff},
	OnPrimary:  Color{R: 0x11, G: 0x22, B: 0x33, A: 0xff},
	Error:      Color{R: 0xcc, G: 0x22, B: 0x22, A: 0xff},
	OnError:    Color{R: 0xff, G: 0xee, B: 0xee, A: 0xff},
	// Capsule is the high container the bar's pills and the panels' cards
	// share; ContainerHighest is the level a control resting on one of those
	// needs in order to separate.
	Capsule:          Color{R: 0x3a, G: 0x41, B: 0x49, A: 0xff},
	ContainerHighest: Color{R: 0x46, G: 0x4e, B: 0x58, A: 0xff},
	Container:        Color{R: 0x1f, G: 0x7a, B: 0xb5, A: 0xff},
	// OnAccent is the accent's paired foreground. ResolveTheme sets it from
	// OnPrimary, so the fixture holds the same token rather than inventing a
	// state no assembled style can be in.
	OnAccent:       Color{R: 0x11, G: 0x22, B: 0x33, A: 0xff},
	OnContainer:    Color{R: 0x0b, G: 0x10, B: 0x16, A: 0xff},
	Outline:        Color{R: 0x73, G: 0x7d, B: 0x89, A: 0xff},
	OutlineVariant: Color{R: 0x59, G: 0x61, B: 0x6b, A: 0xff},
}

func TestPaintKeepsColorEmojiUntinted(t *testing.T) {
	t.Parallel()
	m := newSystemMap(t)
	const glyph = '👋'
	m.inner.SetScript(language.LookupScript(glyph))
	resolved := m.inner.ResolveFace(glyph)
	if resolved == nil {
		t.Skip("system font set has no emoji fallback")
	}
	gid, ok := resolved.NominalGlyph(glyph)
	if !ok {
		t.Skip("resolved emoji face has no nominal glyph")
	}
	if _, ok := resolved.GlyphDataBitmap(gid); !ok {
		t.Skip("resolved emoji face has no bitmap glyph")
	}

	c := newTestCanvas(t, 64, 48)
	ink := Color{R: 0xff, G: 0x00, B: 0xff, A: 0xff}
	err := paintTextColor(c, string(glyph), ui.Rect{X: 4, Y: 4, W: 56, H: 40},
		NewTextRendererWithFontMap(m), testStyle, TextSpec{Size: 32, Weight: 400}, false, ink, false)
	if err != nil {
		t.Fatal(err)
	}
	// Magenta notdef coverage has G≈0. A real 👋 bitmap has skin/yellow (G>0).
	for i := 0; i+3 < len(c.Pix); i += 4 {
		if c.Pix[i+1] > 40 && c.Pix[i+3] > 40 {
			return
		}
	}
	t.Fatal("emoji painted as tinted notdef; no un-tinted colour pixel")
}

func TestStickyNoteFillPairsKeepTextContrastInDarkAndLightPalettes(t *testing.T) {
	toRender := func(value string) Color {
		t.Helper()
		parsed, err := theme.ParseColor(value)
		if err != nil {
			t.Fatal(err)
		}
		return Color{R: parsed.R, G: parsed.G, B: parsed.B, A: parsed.A}
	}
	toTheme := func(value Color) theme.Color {
		return theme.Color{R: value.R, G: value.G, B: value.B, A: value.A}
	}
	fills := []ui.Fill{ui.FillNoteSun, ui.FillNoteMint, ui.FillNoteSky, ui.FillNoteRose, ui.FillNoteLilac}
	for _, palette := range theme.PaletteNames() {
		for _, mode := range []string{"dark", "light"} {
			tokens, ok := theme.NamedPalette(palette, mode, false)
			if !ok {
				t.Fatalf("palette %q disappeared", palette)
			}
			style := Style{
				Capsule: toRender(tokens.SurfaceContainerHigh), Foreground: toRender(tokens.OnSurface),
				Accent: toRender(tokens.Primary), Secondary: toRender(tokens.Secondary),
				Tertiary: toRender(tokens.Tertiary), Error: toRender(tokens.Error),
			}
			for _, fill := range fills {
				background, foreground := fillPair(style, fill, style.Capsule)
				if ratio := theme.ContrastRatio(toTheme(foreground), toTheme(background)); ratio < theme.TextRatio(false) {
					t.Errorf("%s/%s fill %d contrast %.2f:1, want at least %.1f:1", palette, mode, fill, ratio, theme.TextRatio(false))
				}
			}
		}
	}
}

func TestPaintFillsOnlyTheRoundedBody(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 100, 44)
	for i := range c.Pix {
		c.Pix[i] = 0xff
	}
	style := testStyle
	style.Body = ui.Rect{X: 4, Y: 4, W: 92, H: 40}
	style.Radius = 12
	r := NewTextRenderer(mustTestFace(t))
	root := &ui.Node{Kind: ui.KindRow}
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}

	transparent := Color{}
	for _, p := range []image.Point{{X: 0, Y: 0}, {X: 50, Y: 2}, {X: 4, Y: 4}, {X: 95, Y: 4}} {
		if got := pixelAt(t, c, p.X, p.Y); got != transparent {
			t.Errorf("gap/corner pixel %v = %+v, want transparent", p, got)
		}
	}
	for _, p := range []image.Point{{X: 16, Y: 4}, {X: 50, Y: 20}, {X: 4, Y: 16}, {X: 95, Y: 16}} {
		if got := pixelAt(t, c, p.X, p.Y); got != style.Background {
			t.Errorf("body pixel %v = %+v, want %+v", p, got, style.Background)
		}
	}
}

func TestClippedNodeKeepsDescendantPaintInsideItsBounds(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 50, 50)
	root := &ui.Node{Kind: ui.KindCapsule, Bounds: ui.Rect{X: 2, Y: 2, W: 20, H: 20}, ClipBounds: true,
		Children: []*ui.Node{{Kind: ui.KindCapsule, Fill: ui.FillAccent, Bounds: ui.Rect{X: 2, Y: 12, W: 20, H: 20}}}}
	if err := paintNode(c, root, nil, testStyle, 16); err != nil {
		t.Fatal(err)
	}
	inside := (16*c.Stride + 10*4) + 3
	outside := (28*c.Stride + 10*4) + 3
	if c.Pix[inside] == 0 || c.Pix[outside] != 0 {
		t.Fatalf("clipped subtree alpha inside/outside = %d/%d, want paint only inside", c.Pix[inside], c.Pix[outside])
	}
}

// An attached panel squares the bar edge so its rounded top does not punch a
// wallpaper seam between the bar and the body.
func TestPaintSquaresTheAttachedEdge(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 100, 44)
	style := testStyle
	style.Body = ui.Rect{X: 4, Y: 4, W: 92, H: 40}
	style.Radius = 12
	style.AttachEdge = "top"
	if err := Paint(c, &ui.Node{Kind: ui.KindRow}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 4, 4); got != style.Background {
		t.Fatalf("attached top-left = %+v, want opaque body %+v", got, style.Background)
	}
	if got := pixelAt(t, c, 4, 43); got == style.Background {
		t.Fatal("bottom-left should stay rounded, not square")
	}
}

func TestPaintKeepsChildrenInsideTheRoundedBody(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 100, 44)
	style := testStyle
	style.Body = ui.Rect{X: 4, Y: 4, W: 92, H: 40}
	style.Radius = 12
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind: ui.KindMeter, Bounds: style.Body, Value: 1,
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 4, 4); got != (Color{}) {
		t.Fatalf("child repainted rounded corner %+v, want transparent", got)
	}
	if got := pixelAt(t, c, 16, 24); got != style.Accent {
		t.Fatalf("child inside rounded body = %+v, want accent %+v", got, style.Accent)
	}
}

func TestPaintClearsPixelsFromThePreviousBody(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 100, 44)
	r := NewTextRenderer(mustTestFace(t))
	root := &ui.Node{Kind: ui.KindRow}
	style := testStyle
	style.Body = ui.Rect{W: 100, H: 44}
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}
	style.Body = ui.Rect{X: 4, Y: 4, W: 92, H: 40}
	style.Radius = 12
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 0, 0); got != (Color{}) {
		t.Fatalf("old background pixel = %+v, want transparent", got)
	}
}

func TestPaintScalesRoundedBodyToBufferPixels(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 150, 66)
	r := NewTextRenderer(mustTestFace(t))
	style := testStyle
	style.Scale120 = 180
	style.Body = ui.Rect{X: 4, Y: 4, W: 92, H: 40}
	style.Radius = 12
	if err := Paint(c, &ui.Node{Kind: ui.KindRow}, r, style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 75, 30); got != style.Background {
		t.Fatalf("scaled body centre = %+v, want %+v", got, style.Background)
	}
	if got := pixelAt(t, c, 6, 6); got != (Color{}) {
		t.Fatalf("scaled rounded corner = %+v, want transparent", got)
	}
}

func newTestCanvas(t *testing.T, w, h int) *Canvas {
	t.Helper()
	stride := w * 4
	c, err := NewCanvas(make([]byte, stride*h), w, h, stride)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pixelAt reads one canvas pixel. Opaque colours survive premultiplication
// unchanged, so the test can compare against the style colours directly.
func pixelAt(t *testing.T, c *Canvas, x, y int) Color {
	t.Helper()
	i := y*c.Stride + x*4
	return Color{B: c.Pix[i], G: c.Pix[i+1], R: c.Pix[i+2], A: c.Pix[i+3]}
}

func paintStackTo(t *testing.T, children ...*ui.Node) []byte {
	return paintStackToStyle(t, testStyle, children...)
}

func paintStackToStyle(t *testing.T, style Style, children ...*ui.Node) []byte {
	t.Helper()
	c := newTestCanvas(t, 20, 20)
	stack := &ui.Node{Kind: ui.KindStack, Bounds: ui.Rect{W: 20, H: 20}, Children: children}
	if err := paintNode(c, stack, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), c.Pix...)
}

func hasIntermediateValues(pix []byte) bool {
	for i := 0; i+3 < len(pix); i += 4 {
		for _, value := range pix[i : i+3] {
			if value != 0 && value != 0xff {
				return true
			}
		}
	}
	return false
}

func TestEffectStackPaintsBeforeForeground(t *testing.T) {
	t.Parallel()
	const width, height = 64, 64
	style := testStyle
	effect := &ui.Node{
		Kind:        ui.KindEffect,
		Bounds:      ui.Rect{W: width, H: height},
		Radius:      12,
		Effect:      rainSpec(7),
		EffectPhase: .25,
	}
	foreground := &ui.Node{
		Kind:   ui.KindText,
		Text:   "FG",
		Bounds: ui.Rect{X: 20, Y: 20, W: 24, H: 24},
	}

	paint := func(children ...*ui.Node) *Canvas {
		t.Helper()
		c := newTestCanvas(t, width, height)
		stack := &ui.Node{Kind: ui.KindStack, Bounds: ui.Rect{W: width, H: height}, Children: children}
		if err := paintNode(c, stack, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}

	composed := paint(effect, foreground)
	if got := pixelAt(t, composed, 8, 32); got == (Color{}) {
		t.Fatal("effect did not paint in the area outside the foreground")
	}

	foregroundOnly := paint(foreground)
	for y := foreground.Bounds.Y; y < foreground.Bounds.Y+foreground.Bounds.H; y++ {
		for x := foreground.Bounds.X; x < foreground.Bounds.X+foreground.Bounds.W; x++ {
			want := pixelAt(t, foregroundOnly, x, y)
			if want != style.Foreground {
				continue
			}
			if got := pixelAt(t, composed, x, y); got != want {
				t.Fatalf("foreground pixel (%d,%d) = %+v, want legible foreground %+v", x, y, got, want)
			}
			return
		}
	}
	t.Fatal("foreground text had no opaque raster pixel")
}

func TestEffectStackClipsOutsideRoundedMask(t *testing.T) {
	t.Parallel()
	const size = 64
	c := newTestCanvas(t, size, size)
	fillEffectSentinel(c)
	cornerBefore := pixelAt(t, c, 0, 0)
	centerBefore := pixelAt(t, c, size/2, size/2)
	stack := &ui.Node{
		Kind:   ui.KindStack,
		Bounds: ui.Rect{W: size, H: size},
		Children: []*ui.Node{{
			Kind:   ui.KindEffect,
			Bounds: ui.Rect{W: size, H: size},
			Radius: 12,
			Effect: rainSpec(7),
		}},
	}

	if err := paintNode(c, stack, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 0, 0); got != cornerBefore {
		t.Fatalf("rounded effect corner = %+v, want unchanged %+v", got, cornerBefore)
	}
	if got := pixelAt(t, c, size/2, size/2); got == centerBefore {
		t.Fatalf("rounded effect centre = %+v, want painted pixel", got)
	}
}

func TestStackScrimDarkensWhatIsBeneathIt(t *testing.T) {
	t.Parallel()
	// The scrim is an ordinary child rather than a property, so its presence,
	// extent and order are visible in the tree.
	bright := &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillContainerHighest, Bounds: ui.Rect{W: 20, H: 20}}
	scrim := &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillScrim, Bounds: ui.Rect{W: 20, H: 20}}
	style := testStyle
	style.Scrim = Color{A: 0xff}

	withScrim := paintStackToStyle(t, style, bright, scrim)
	without := paintStackToStyle(t, style, bright)

	if bytes.Equal(withScrim, without) {
		t.Fatal("the scrim child changed nothing")
	}
}

func TestBackgroundImageInAStackSamplesSmoothly(t *testing.T) {
	t.Parallel()
	// A card background is one decoded image scaled to whatever the card
	// measures. Nearest sampling bands visibly across a large flat area.
	src := &ui.Image{Width: 2, Height: 1, Stride: 8, Pix: []byte{
		0, 0, 0, 0xff,
		0xff, 0xff, 0xff, 0xff,
	}}
	img := &ui.Node{Kind: ui.KindImage, Image: src, Background: true, Bounds: ui.Rect{W: 32, H: 4}}
	out := paintStackTo(t, img)
	if !hasIntermediateValues(out) {
		t.Error("the background banded; it is not using the smooth path")
	}
}

func TestNodeOpacityCompositesOverlappingChildrenAsOneGroup(t *testing.T) {
	t.Parallel()
	style := testStyle
	c := newTestCanvas(t, 20, 20)
	fillRect(c, ui.Rect{W: 20, H: 20}, style.Background)
	stack := &ui.Node{Kind: ui.KindStack, Opacity: 50, Bounds: ui.Rect{W: 20, H: 20}, Children: []*ui.Node{
		{Kind: ui.KindRow, Fill: ui.FillAccent, Bounds: ui.Rect{W: 20, H: 20}},
		{Kind: ui.KindRow, Fill: ui.FillError, Bounds: ui.Rect{W: 20, H: 20}},
	}}
	if err := paintNode(c, stack, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
		t.Fatal(err)
	}
	got := pixelAt(t, c, 10, 10)
	want := overlay(style.Background, style.Error, 0.5)
	if got != want {
		t.Fatalf("group opacity pixel = %+v, want one 50%% composite %+v", got, want)
	}
}

// litPixels counts pixels that took the foreground text colour.
func litPixels(c *Canvas, fg Color) int {
	n := 0
	for i := 0; i+3 < len(c.Pix); i += 4 {
		if c.Pix[i] == fg.B && c.Pix[i+1] == fg.G && c.Pix[i+2] == fg.R && c.Pix[i+3] == fg.A {
			n++
		}
	}
	return n
}

func TestDirectButtonLabelIsCentred(t *testing.T) {
	t.Parallel()
	const w, h = 120, 40
	c := newTestCanvas(t, w, h)
	style := testStyle
	style.Body = ui.Rect{W: w, H: h}
	button := &ui.Node{Kind: ui.KindButton, Text: "Kill", Bounds: style.Body}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{button}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}

	minX, minY, maxX, maxY := w, h, -1, -1
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if pixelAt(t, c, x, y).R < 0x80 {
				continue
			}
			minX, minY = min(minX, x), min(minY, y)
			maxX, maxY = max(maxX, x), max(maxY, y)
		}
	}
	if maxX < 0 {
		t.Fatal("button painted no label ink")
	}
	if dx := absInt((minX + maxX) - w + 1); dx > 3 {
		t.Fatalf("label x bounds %d..%d are not centred in width %d", minX, maxX, w)
	}
	if dy := absInt((minY + maxY) - h + 1); dy > 3 {
		t.Fatalf("label y bounds %d..%d are not centred in height %d", minY, maxY, h)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func paintSingleText(t *testing.T, bold, italic, underline bool) *Canvas {
	t.Helper()
	c := newTestCanvas(t, 240, 48)
	style := testStyle
	style.Body = ui.Rect{W: 240, H: 48}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind: ui.KindText, Text: "level", Bounds: ui.Rect{X: 4, Y: 4, W: 220, H: 40},
		Bold: bold, Italic: italic, Underline: underline,
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPaintTextUnderlineAddsItsOwnRule(t *testing.T) {
	t.Parallel()
	fg := testStyle.Foreground
	plain := litPixels(paintSingleText(t, false, false, false), fg)
	under := litPixels(paintSingleText(t, false, false, true), fg)
	if under <= plain {
		t.Fatalf("underline ink %d <= plain %d; rule was not painted", under, plain)
	}
}

// TestPaintTextWeightAndSlantAskForAFace replaces an earlier check that
// counted ink. Bold and italic used to be synthesized -- a re-blend at a
// one-pixel offset and a sheared mask -- so they always changed the pixels
// even when the family had no such cut. They are face requests now, so the
// thing to assert is the request: whether the pixels differ depends on what
// the font set actually holds, which a unit test must not depend on.
func TestPaintTextWeightAndSlantAskForAFace(t *testing.T) {
	t.Parallel()
	base := SpecFor(testStyle, ui.TextAttrs{})
	bold := SpecFor(testStyle, ui.TextAttrs{Bold: true})
	italic := SpecFor(testStyle, ui.TextAttrs{Italic: true})

	if bold.Weight <= base.Weight {
		t.Errorf("bold weight %d, want heavier than %d", bold.Weight, base.Weight)
	}
	if !italic.Italic || base.Italic {
		t.Errorf("italic = %v, plain = %v", italic.Italic, base.Italic)
	}
	// The request is what reaches the font map, so the three must not collapse
	// onto one cache entry.
	if bold.Face() == base.Face() || italic.Face() == base.Face() {
		t.Error("bold or italic resolved the same face request as plain text")
	}
}

func TestPaintTextRoleReachesTheSpec(t *testing.T) {
	t.Parallel()
	style := testStyle
	style.Type = TypeSet{Family: "Fixture"}
	style.Type.Roles[theme.RoleBody] = TextSpec{Family: "Fixture", Size: 14, Weight: 400}
	style.Type.Roles[theme.RoleTitle] = TextSpec{Family: "Fixture", Size: 20, Weight: 600}
	style.Type.Roles[theme.RoleMono] = TextSpec{Family: "Mono", Size: 13, Weight: 400}

	for _, tc := range []struct {
		role   theme.TextRole
		size   int
		weight int
		family string
	}{
		{theme.RoleBody, 14, 400, "Fixture"},
		{theme.RoleTitle, 20, 600, "Fixture"},
		{theme.RoleMono, 13, 400, "Mono"},
	} {
		got := SpecFor(style, ui.TextAttrs{Role: tc.role})
		if got.Size != tc.size || got.Weight != tc.weight || got.Family != tc.family {
			t.Errorf("%s = %+v, want size %d weight %d family %q",
				tc.role, got, tc.size, tc.weight, tc.family)
		}
	}
}

// TestMeasureAndPaintResolveTheSameSpec is the invariant the role table exists
// for: a label measured as body text and painted as a medium-weight label
// reserves the wrong width and then ellipsizes text that fits.
func TestMeasureAndPaintResolveTheSameSpec(t *testing.T) {
	t.Parallel()
	style := testStyle
	style.Type = TypeSet{Family: "Fixture"}
	style.Type.Roles[theme.RoleBody] = TextSpec{Family: "Fixture", Size: 14, Weight: 400}
	style.Type.Roles[theme.RoleLabel] = TextSpec{Family: "Fixture", Size: 14, Weight: 500}

	button := &ui.Node{Kind: ui.KindButton, Text: "Apply"}
	// Layout asks through TextAttrsOf; paint asks through textSpec.
	measured := SpecFor(style, ui.TextAttrsOf(button))
	painted := textSpec(style, button)
	if measured != painted {
		t.Fatalf("measure resolved %+v, paint resolved %+v", measured, painted)
	}
	// And a button labels itself, so it is not measured as body text.
	if measured.Weight != 500 {
		t.Errorf("button label weight = %d, want the label role's 500", measured.Weight)
	}
}

// paintTree lays out and paints the proof fixture, returning the tree.
func paintTree(t *testing.T, c *Canvas, style Style) *ui.Node {
	t.Helper()

	r := NewTextRenderer(mustTestFace(t))
	measure := func(s string, tabular ui.TextAttrs) (int, int) {
		w, h, err := r.Measure(s, TextSpec{Size: style.Size, Weight: 400}, tabular.Tabular)
		if err != nil {
			t.Fatal(err)
		}
		return w, h
	}

	root := &ui.Node{
		Kind:    ui.KindRow,
		Padding: 8,
		Gap:     8,
		Children: []*ui.Node{
			{Kind: ui.KindText, Text: "sysc-shell"},
			{Kind: ui.KindMeter, Width: 60, Value: 0.5},
			{Kind: ui.KindButton, Text: "Go", Padding: 4, Fill: ui.FillAccent, Action: "toggle-meter"},
		},
	}
	if err := ui.Layout(root, ui.Rect{W: canvasW, H: canvasH}, measure); err != nil {
		t.Fatal(err)
	}
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBackdropPaintsBeneathTheRootFill(t *testing.T) {
	t.Parallel()
	// The root fill is translucent, so the backdrop must show through it.
	style := testStyle
	style.SurfaceOpacity = 0x80
	style.Backdrop = solid(4, 4, 0xff, 0x00, 0x00, 0xff)

	with := newTestCanvas(t, canvasW, canvasH)
	paintTree(t, with, style)

	style.Backdrop = nil
	without := newTestCanvas(t, canvasW, canvasH)
	paintTree(t, without, style)

	if bytes.Equal(with.Pix, without.Pix) {
		t.Fatal("the backdrop changed nothing; it is not being composited")
	}
}

func TestOpaqueRootHidesTheBackdrop(t *testing.T) {
	t.Parallel()
	// The backdrop paints beneath the root fill, so an opaque root covers it
	// completely. Anything of it surviving means the compositing order is wrong.
	style := testStyle
	style.SurfaceOpacity = 0xff
	style.Backdrop = solid(4, 4, 0xff, 0x00, 0x00, 0xff)

	with := newTestCanvas(t, canvasW, canvasH)
	paintTree(t, with, style)

	style.Backdrop = nil
	without := newTestCanvas(t, canvasW, canvasH)
	paintTree(t, without, style)

	if !bytes.Equal(with.Pix, without.Pix) {
		t.Error("an opaque root fill must hide the backdrop entirely")
	}
}

func TestPaintFillsBackground(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	paintTree(t, c, testStyle)

	for _, p := range []image.Point{{X: 0, Y: 0}, {X: canvasW - 1, Y: canvasH - 1}, {X: 0, Y: canvasH - 1}} {
		if got := pixelAt(t, c, p.X, p.Y); got != testStyle.Background {
			t.Errorf("pixel %v = %+v, want the background %+v", p, got, testStyle.Background)
		}
	}
}

func TestPaintMeterTrackAndFill(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	root := paintTree(t, c, testStyle)
	meter := root.Children[1].Bounds

	if got := pixelAt(t, c, meter.X+4, meter.Y+meter.H/2); got != testStyle.Accent {
		t.Errorf("filled meter pixel = %+v, want the accent %+v", got, testStyle.Accent)
	}
	if got := pixelAt(t, c, meter.X+meter.W-8, meter.Y+meter.H/2); got != testStyle.Roles[ui.PaintSecondaryContainer] {
		t.Errorf("unfilled meter pixel = %+v, want the tonal track", got)
	}
}

func TestPaintButtonTogglesColor(t *testing.T) {
	t.Parallel()

	off := newTestCanvas(t, canvasW, canvasH)
	root := paintTree(t, off, testStyle)
	button := root.Children[2].Bounds
	// A button is a stadium, so its corners are transparent; the fill is read
	// at the centre.
	cx, cy := button.X+button.W/2, button.Y+button.H/2
	if got := pixelAt(t, off, cx, cy); got != testStyle.Accent {
		t.Errorf("untoggled button pixel = %+v, want the accent %+v", got, testStyle.Accent)
	}

	on := newTestCanvas(t, canvasW, canvasH)
	toggled := testStyle
	toggled.Toggled = true
	paintTree(t, on, toggled)
	if got := pixelAt(t, on, cx, cy); got != testStyle.AccentOn {
		t.Errorf("toggled button pixel = %+v, want %+v", got, testStyle.AccentOn)
	}
}

func TestPaintToggleKnobUsesAccentForeground(t *testing.T) {
	t.Parallel()

	style := testStyle
	style.Accent = Color{R: 0xf0, G: 0x60, B: 0x9f, A: 0xff}
	style.AccentOn = style.Accent // The palette's error and primary colors can match.
	style.OnAccent = Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	n := &ui.Node{Kind: ui.KindToggle, Value: 1, Bounds: ui.Rect{X: 20, Y: 8, W: 52, H: 32}}
	c := newTestCanvas(t, 88, 48)
	paintToggle(c, n, style)

	knob := ui.ToggleKnob
	pad := (n.Bounds.H - knob) / 2
	x := n.Bounds.X + n.Bounds.W - pad - knob/2
	y := n.Bounds.Y + n.Bounds.H/2
	if got := pixelAt(t, c, x, y); got != style.OnAccent {
		t.Fatalf("on-toggle knob = %+v, want accent foreground %+v", got, style.OnAccent)
	}
}

// A button paints its label in OnPrimary: the fill is the Primary token, so
// the text token paired with it is the only legible choice (launcher D11).
func TestPaintButtonTextUsesOnPrimary(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	root := paintTree(t, c, testStyle)
	button := root.Children[2].Bounds
	label := ui.Rect{X: button.X + 4, Y: button.Y + 4, W: button.W - 8, H: button.H - 8}
	for y := label.Y; y < label.Y+label.H; y++ {
		for x := label.X; x < label.X+label.W; x++ {
			if pixelAt(t, c, x, y) == testStyle.OnPrimary {
				return
			}
		}
	}
	t.Fatal("button label painted no OnPrimary pixel")
}

func TestPaintButtonFillFollowsToneAndKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		node ui.Node
		want Color
	}{
		{name: "primary", node: ui.Node{Kind: ui.KindButton, Text: "Start", Fill: ui.FillAccent}, want: testStyle.Accent},
		{name: "destructive", node: ui.Node{Kind: ui.KindButton, Text: "Reset", Tone: ui.ToneError, Fill: ui.FillError}, want: testStyle.Error},
		{name: "drag handle", node: ui.Node{Kind: ui.KindDragSource}, want: Color{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCanvas(t, 60, 40)
			n := tc.node
			n.Bounds = ui.Rect{X: 10, Y: 8, W: 32, H: 24}
			if err := paintNode(c, &n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
				t.Fatal(err)
			}
			centerX, centerY := n.Bounds.X+n.Bounds.W/2, n.Bounds.Y+n.Bounds.H/2
			if got := pixelAt(t, c, centerX, centerY); got != tc.want {
				t.Errorf("center fill = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPaintSubtleButtonHasGhostFill(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 60, 40)
	n := &ui.Node{
		Kind: ui.KindButton, Tone: ui.ToneSubtle,
		Bounds: ui.Rect{X: 10, Y: 8, W: 32, H: 24},
	}
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 26, 20); got != (Color{}) {
		t.Errorf("ghost button fill = %+v, want transparent", got)
	}
}

func TestPaintDefaultButtonDoesNotFillTheLabel(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	style := testStyle
	style.Body = ui.Rect{W: canvasW, H: canvasH}
	btn := &ui.Node{Kind: ui.KindButton, Text: "", Bounds: ui.Rect{X: 20, Y: 10, W: 80, H: 24}}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{btn}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, btn.Bounds.X+1, btn.Bounds.Y+1); got != style.Background {
		t.Fatalf("unfilled button corner = %+v, want the body %+v", got, style.Background)
	}
}

func TestPaintErrorFillButtonUsesTheErrorToken(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	style := testStyle
	style.Body = ui.Rect{W: canvasW, H: canvasH}
	btn := &ui.Node{
		Kind: ui.KindButton, Text: "Record", Fill: ui.FillError, Padding: 4,
		Bounds: ui.Rect{X: 20, Y: 10, W: 80, H: 24},
	}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{btn}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	cx, cy := btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2
	if got := pixelAt(t, c, cx, cy); got != style.Error && got != style.OnPrimary {
		t.Fatalf("error chip center = %+v, want error %+v or OnPrimary", got, style.Error)
	}
}

func TestPaintPaddedRowUsesTheCardFill(t *testing.T) {
	t.Parallel()

	style := testStyle
	style.Shapes.Card = 6
	row := &ui.Node{
		Kind: ui.KindRow, Padding: 6, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Bounds: ui.Rect{X: 10, Y: 8, W: 20, H: 20},
	}
	c := newTestCanvas(t, 40, 36)
	if err := paintNode(c, row, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 20, 18); got != style.Capsule {
		t.Errorf("padded row fill = %+v, want capsule %+v", got, style.Capsule)
	}
	if got := pixelAt(t, c, 11, 13); got != style.Capsule {
		t.Errorf("card corner pixel = %+v, want the rounded card fill %+v", got, style.Capsule)
	}
}

func TestPaintPaddedUnstyledRowRemainsUnfilled(t *testing.T) {
	t.Parallel()

	row := &ui.Node{Kind: ui.KindRow, Padding: 8, Bounds: ui.Rect{X: 10, Y: 8, W: 20, H: 20}}
	c := newTestCanvas(t, 40, 36)
	if err := paintNode(c, row, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 20, 18); got != (Color{}) {
		t.Errorf("unstyled padded row fill = %+v, want transparent", got)
	}
}

func TestPaintDrawsTextPixels(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	root := paintTree(t, c, testStyle)
	label := root.Children[0].Bounds

	for y := label.Y; y < label.Y+label.H; y++ {
		for x := label.X; x < label.X+label.W; x++ {
			if pixelAt(t, c, x, y) != testStyle.Background {
				return
			}
		}
	}
	t.Fatal("no text pixel differs from the background")
}

func TestPaintScalesToPhysicalPixels(t *testing.T) {
	t.Parallel()

	// scale120 = 180 is a 1.5x fractional scale.
	style := testStyle
	style.Scale120 = 180

	c := newTestCanvas(t, canvasW*3/2, canvasH*3/2)
	r := NewTextRenderer(mustTestFace(t))
	measure := func(s string, tabular ui.TextAttrs) (int, int) {
		w, h, err := r.Measure(s, TextSpec{Size: style.Size, Weight: 400}, tabular.Tabular)
		if err != nil {
			t.Fatal(err)
		}
		return w, h
	}
	root := &ui.Node{
		Kind:     ui.KindRow,
		Padding:  8,
		Children: []*ui.Node{{Kind: ui.KindMeter, Width: 60, Value: 1}},
	}
	if err := ui.Layout(root, ui.Rect{W: canvasW, H: canvasH}, measure); err != nil {
		t.Fatal(err)
	}
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}

	meter := root.Children[0].Bounds
	// The meter's logical right edge maps to 1.5x in buffer pixels.
	physicalRight := (meter.X+meter.W)*180/120 - 1
	// Read inside the rounded cap, clear of its antialiased edge.
	if got := pixelAt(t, c, physicalRight-2, (meter.Y+meter.H/2)*180/120); got != testStyle.Accent {
		t.Errorf("scaled meter pixel at x=%d = %+v, want the accent %+v", physicalRight, got, testStyle.Accent)
	}
	// One pixel past the scaled edge must still be background.
	if got := pixelAt(t, c, physicalRight+1, (meter.Y+meter.H/2)*180/120); got != testStyle.Background {
		t.Errorf("pixel past the scaled meter = %+v, want the background", got)
	}
}

func TestPaintClipsFillsToCanvas(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	fillRect(c, ui.Rect{X: canvasW - 4, Y: canvasH - 4, W: 100, H: 100}, testStyle.Accent)
	fillRect(c, ui.Rect{X: -10, Y: -10, W: 12, H: 12}, testStyle.AccentOn)

	if got := pixelAt(t, c, canvasW-1, canvasH-1); got != testStyle.Accent {
		t.Errorf("bottom-right pixel = %+v, want the accent", got)
	}
	if got := pixelAt(t, c, 1, 1); got != testStyle.AccentOn {
		t.Errorf("top-left pixel = %+v, want the toggled accent", got)
	}
	if got := pixelAt(t, c, 3, 3); got == testStyle.AccentOn {
		t.Error("fill wrote past the clipped rectangle")
	}
}

func TestPaintClipsGlyphsToCanvas(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	r := NewTextRenderer(mustTestFace(t))
	mask, err := r.Raster("sysc-shell", TextSpec{Size: 16, Weight: 400}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Straddle both edges; neither may panic or write outside the canvas.
	blendMask(c, mask.Alpha, canvasW-4, canvasH-4, testStyle.Foreground)
	blendMask(c, mask.Alpha, -mask.Alpha.Bounds().Dx()+4, -4, testStyle.Foreground)
}

func TestPaintCanvasRejectsInvalidGeometry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		pix                   int
		width, height, stride int
	}{
		{"zero width", 0, 0, 48, 0},
		{"negative height", 4 * 48, 1, -1, 4},
		{"stride below row", 240 * 48 * 4, 240, 48, 240*4 - 4},
		{"buffer too short", 240*48*4 - 1, 240, 48, 240 * 4},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewCanvas(make([]byte, tc.pix), tc.width, tc.height, tc.stride); err == nil {
				t.Fatal("NewCanvas accepted invalid geometry")
			}
		})
	}
}

func TestPaintRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, canvasW, canvasH)
	r := NewTextRenderer(mustTestFace(t))
	root := &ui.Node{Kind: ui.KindRow}

	noScale := testStyle
	noScale.Scale120 = 0
	noSize := testStyle
	noSize.Size = 0

	tests := []struct {
		name  string
		c     *Canvas
		root  *ui.Node
		text  *TextRenderer
		style Style
	}{
		{"nil canvas", nil, root, r, testStyle},
		{"nil root", c, nil, r, testStyle},
		{"nil renderer", c, root, nil, testStyle},
		{"zero scale", c, root, r, noScale},
		{"zero size", c, root, r, noSize},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := Paint(tc.c, tc.root, tc.text, tc.style); err == nil {
				t.Fatal("Paint accepted invalid input")
			}
		})
	}
}

// A graph paints a column per sample, taller for larger values, and leaves the
// unfilled part of the box alone.
// paintGraphNode paints one graph node and, beside it, the same node marked
// absent. Paint fills the surface first, so "painted" means a pixel that
// differs from that reference, not a pixel with alpha.
func paintGraphNode(t *testing.T, style Style, n *ui.Node, cw, ch int) (c, bg *Canvas) {
	t.Helper()
	paint := func(node *ui.Node) *Canvas {
		cv := newTestCanvas(t, cw, ch)
		s := style
		s.Body = ui.Rect{W: cw, H: ch}
		if err := Paint(cv, &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{node}}, NewTextRenderer(mustTestFace(t)), s); err != nil {
			t.Fatalf("Paint: %v", err)
		}
		return cv
	}
	absent := *n
	absent.Absent = true
	return paint(n), paint(&absent)
}

func graphPainted(t *testing.T, c, bg *Canvas, x, y int) bool {
	return pixelAt(t, c, x, y) != pixelAt(t, bg, x, y)
}

func TestGraphLineStaysInsideItsBox(t *testing.T) {
	t.Parallel()
	for _, scale := range []ui.Scale120{ui.ScaleUnit, 150, 240} {
		style := testStyle
		style.Scale120 = scale
		box := ui.Rect{X: 10, Y: 10, W: 40, H: 20}
		n := &ui.Node{Kind: ui.KindGraph, Width: box.W, Values: []float64{0, 1, 0, 1},
			SecondValues: []float64{1, 0, 1, 0}, Bounds: box}
		c, bg := paintGraphNode(t, style, n, 120, 90)
		phys := scale.PhysicalRect(box)
		inside := 0
		for y := 0; y < c.Height; y++ {
			for x := 0; x < c.Width; x++ {
				if !graphPainted(t, c, bg, x, y) {
					continue
				}
				if x < phys.X || x >= phys.X+phys.W || y < phys.Y || y >= phys.Y+phys.H {
					t.Fatalf("scale %d painted (%d,%d) outside %v", scale, x, y, phys)
				}
				inside++
			}
		}
		if inside == 0 {
			t.Fatalf("scale %d painted nothing", scale)
		}
	}
}

func TestGraphMarksTheNewestSampleWithTheToneColour(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tone ui.Tone
		want Color
	}{
		{ui.ToneNormal, testStyle.Accent},
		{ui.ToneActivity, testStyle.Tertiary},
		{ui.ToneError, testStyle.Error},
	} {
		// One full sample: the dot centre is inset 1.5px from the top-right corner.
		n := &ui.Node{Kind: ui.KindGraph, Width: 40, Values: []float64{1}, Tone: tc.tone,
			Bounds: ui.Rect{W: 40, H: 20}}
		c, _ := paintGraphNode(t, testStyle, n, 40, 20)
		if got := pixelAt(t, c, 37, 1); got != tc.want {
			t.Errorf("tone %d dot = %v, want %v", tc.tone, got, tc.want)
		}
	}
}

func TestGraphDrawsNewestOnTheRight(t *testing.T) {
	t.Parallel()
	n := &ui.Node{Kind: ui.KindGraph, Width: 40, Values: []float64{0, 0, 0, 1}, Bounds: ui.Rect{W: 40, H: 20}}
	c, bg := paintGraphNode(t, testStyle, n, 40, 20)
	if !graphPainted(t, c, bg, 37, 1) {
		t.Error("the newest full sample painted nothing in the top-right corner")
	}
	if graphPainted(t, c, bg, 2, 2) {
		t.Error("the oldest zero sample painted in the top-left corner")
	}
	if got := pixelAt(t, c, 20, 19); got != testStyle.Track && !graphPainted(t, c, bg, 20, 19) {
		t.Error("the baseline is missing from the lower edge")
	}
}

func TestAnEmptyGraphPaintsNothing(t *testing.T) {
	t.Parallel()
	n := &ui.Node{Kind: ui.KindGraph, Width: 40, Bounds: ui.Rect{W: 40, H: 20}}
	c, bg := paintGraphNode(t, testStyle, n, 40, 20)
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			if graphPainted(t, c, bg, x, y) {
				t.Fatalf("a graph with no samples painted (%d,%d)", x, y)
			}
		}
	}
}

// accentPixels counts the pixels in the box painted with the accent colour.
func accentPixels(c *Canvas, want Color, box ui.Rect) int {
	count := 0
	for y := box.Y; y < box.Y+box.H; y++ {
		for x := box.X; x < box.X+box.W; x++ {
			i := y*c.Stride + x*4
			if (Color{B: c.Pix[i], G: c.Pix[i+1], R: c.Pix[i+2], A: c.Pix[i+3]}) == want {
				count++
			}
		}
	}
	return count
}

// A meter with no reading paints nothing at all. An empty track would be
// pixel-identical to a genuine zero, so a failed collector would render as an
// idle machine.
func TestAnAbsentMeterPaintsNothing(t *testing.T) {
	t.Parallel()

	const w, h = 40, 20
	c := newTestCanvas(t, w, h)
	style := testStyle
	style.Body = ui.Rect{W: w, H: h}

	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind:   ui.KindMeter,
		Width:  w,
		Value:  0,
		Absent: true,
		Bounds: ui.Rect{X: 0, Y: 0, W: w, H: h},
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatalf("Paint: %v", err)
	}

	box := ui.Rect{X: 0, Y: 0, W: w, H: h}
	if got := accentPixels(c, style.Roles[ui.PaintSecondaryContainer], box); got != 0 {
		t.Errorf("an absent meter painted %d track pixels, want none", got)
	}
	if got := accentPixels(c, style.Accent, box); got != 0 {
		t.Errorf("an absent meter painted %d fill pixels, want none", got)
	}
	// A genuine zero still paints its track, which is what makes the two
	// distinguishable.
	root.Children[0].Absent = false
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatalf("Paint: %v", err)
	}
	if got := accentPixels(c, style.Roles[ui.PaintSecondaryContainer], box); got == 0 {
		t.Error("a zero meter painted no track, so absent and zero look alike")
	}
}

// An absent graph paints nothing even when values are still attached.
func TestAnAbsentGraphPaintsNothing(t *testing.T) {
	t.Parallel()

	const w, h = 40, 20
	c := newTestCanvas(t, w, h)
	style := testStyle
	style.Body = ui.Rect{W: w, H: h}

	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind:   ui.KindGraph,
		Width:  4,
		Values: []float64{1, 1},
		Absent: true,
		Bounds: ui.Rect{X: 0, Y: 0, W: 4, H: h},
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatalf("Paint: %v", err)
	}
	if got := accentPixels(c, style.Accent, ui.Rect{X: 0, Y: 0, W: 4, H: h}); got != 0 {
		t.Fatalf("an absent graph painted %d pixels, want none", got)
	}
}

// Text reporting a failure paints in the error colour, not the foreground, so
// a failed reading is distinguishable at a glance.
func TestErrorToneTextPaintsInTheErrorColour(t *testing.T) {
	t.Parallel()

	canvas := newTestCanvas(t, 80, 20)
	style := testStyle
	style.Body = ui.Rect{W: 80, H: 20}
	r := NewTextRenderer(mustTestFace(t))
	style.Foreground = Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	style.Error = Color{R: 0xff, G: 0x40, B: 0x40, A: 0xff}

	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind:   ui.KindText,
		Text:   "-",
		Tone:   ui.ToneError,
		Bounds: ui.Rect{X: 0, Y: 0, W: 80, H: 20},
	}}}
	if err := Paint(canvas, root, r, style); err != nil {
		t.Fatalf("Paint: %v", err)
	}

	// The error colour has a low green channel; the foreground is white. Any
	// painted pixel must therefore be redder than it is green.
	var sawErrorPixel bool
	for i := 0; i+3 < len(canvas.Pix); i += 4 {
		red, green := canvas.Pix[i+2], canvas.Pix[i+1]
		if red > 0 && red > green {
			sawErrorPixel = true
			break
		}
	}
	if !sawErrorPixel {
		t.Fatal("error-tone text painted no pixel in the error colour")
	}
}

// capsuleStyle adds the three capsule fills to the shared test style, each
// distinct so a sampled pixel names exactly one of them.
func capsuleStyle() Style {
	s := testStyle
	s.Capsule = Color{R: 0x18, G: 0x1a, B: 0x1d, A: 0xff}
	s.Container = Color{R: 0x11, G: 0x83, B: 0xa2, A: 0xff}
	s.OnContainer = Color{R: 0x0a, G: 0x0b, B: 0x11, A: 0xff}
	s.ErrorContainer = Color{R: 0x93, G: 0x00, B: 0x0a, A: 0xff}
	s.OnErrorContainer = Color{R: 0xff, G: 0xda, B: 0xd6, A: 0xff}
	return s
}

func TestPaintCapsuleFill(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, canvasW, canvasH)
	style := capsuleStyle()
	r := NewTextRenderer(mustTestFace(t))

	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{
		{Kind: ui.KindCapsule, Padding: 8, Bounds: ui.Rect{X: 10, Y: 8, W: 60, H: 32}},
		{Kind: ui.KindCapsule, Fill: ui.FillAccent, Bounds: ui.Rect{X: 90, Y: 12, W: 20, H: 20}},
		{Kind: ui.KindCapsule, Fill: ui.FillContainer, Bounds: ui.Rect{X: 130, Y: 12, W: 20, H: 20}},
	}}
	if err := Paint(c, root, r, style); err != nil {
		t.Fatal(err)
	}

	if got := pixelAt(t, c, 40, 24); got != style.Capsule {
		t.Errorf("default capsule centre = %+v, want Capsule %+v", got, style.Capsule)
	}
	if got := pixelAt(t, c, 100, 22); got != style.Accent {
		t.Errorf("accent dot centre = %+v, want Accent %+v", got, style.Accent)
	}
	if got := pixelAt(t, c, 140, 22); got != style.Container {
		t.Errorf("container dot centre = %+v, want Container %+v", got, style.Container)
	}
	// Between the two dots is bar body, not pill.
	if got := pixelAt(t, c, 120, 22); got != style.Background {
		t.Errorf("gap between dots = %+v, want Background %+v", got, style.Background)
	}
}

// A pill's numeral must be legible on its own fill, so the capsule supplies the
// matching foreground to its subtree rather than each caller tagging a tone.
func TestCapsuleGivesItsChildTheMatchingForeground(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fill ui.Fill
		want func(Style) Color
	}{
		{"accent", ui.FillAccent, func(s Style) Color { return s.OnAccent }},
		{"container", ui.FillContainer, func(s Style) Color { return s.OnContainer }},
		{"containerHighest", ui.FillContainerHighest, func(s Style) Color { return s.Foreground }},
		{"error", ui.FillError, func(s Style) Color { return s.OnError }},
		{"errorContainer", ui.FillErrorContainer, func(s Style) Color { return s.OnErrorContainer }},
		{"soft", ui.FillSoft, func(s Style) Color { return s.Foreground }},
		{"default", ui.FillNone, func(s Style) Color { return s.Foreground }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			style := capsuleStyle()
			if got := capsuleForeground(style, tc.fill); got != tc.want(style) {
				t.Fatalf("foreground for %v = %+v, want %+v", tc.fill, got, tc.want(style))
			}
		})
	}
}

func TestPaintScrollDrawsAThumbWhenContentOverflows(t *testing.T) {
	t.Parallel()
	const w, h = 120, 80
	c := newTestCanvas(t, w, h)
	style := testStyle
	style.Body = ui.Rect{W: w, H: h}
	style.Radius = 0
	measure := func(s string, _ ui.TextAttrs) (int, int) {
		if s == "tall" {
			return 80, 400
		}
		return 8, 16
	}
	root := &ui.Node{Kind: ui.KindScroll, Padding: 8, Children: []*ui.Node{
		{Kind: ui.KindText, Text: "tall"},
	}}
	if err := ui.LayoutColumn(root, ui.Rect{W: w, H: h}, measure); err != nil {
		t.Fatal(err)
	}
	if root.ContentH <= h-16 {
		t.Fatalf("fixture ContentH = %d, want overflow", root.ContentH)
	}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	found := false
	for y := 8; y < h-8; y++ {
		if pixelAt(t, c, w-10, y) == style.Foreground {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("overflowing scroll painted no foreground thumb on the right")
	}
}

func TestPaintStrokesTheRimWhenSet(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 100, 80)
	style := testStyle
	style.Body = ui.Rect{X: 8, Y: 8, W: 84, H: 64}
	style.Radius = 0
	// Rim, not Outline: every surface carries the outline token for its
	// controls, so gating the panel edge on Outline would rim the bar too.
	style.Rim = Color{R: 0xaa, G: 0xbb, B: 0xcc, A: 0xff}
	if err := Paint(c, &ui.Node{Kind: ui.KindRow}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 8, 40); got != style.Rim {
		t.Fatalf("left rim = %+v, want the rim %+v", got, style.Rim)
	}
	if got := pixelAt(t, c, 50, 40); got != style.Background {
		t.Fatalf("interior = %+v, want body %+v", got, style.Background)
	}
}

func TestPaintTextFieldIsAStadiumOnCapsule(t *testing.T) {
	t.Parallel()
	const w, h = 120, 48
	c := newTestCanvas(t, w, h)
	style := capsuleStyle()
	style.Body = ui.Rect{W: w, H: h}
	style.Track = Color{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind: ui.KindTextField, Padding: 8, Bounds: ui.Rect{X: 4, Y: 8, W: 112, H: 32},
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 60, 24); got != style.Capsule {
		t.Fatalf("well centre = %+v, want Capsule %+v", got, style.Capsule)
	}
	if got := pixelAt(t, c, 4, 8); got != style.Background {
		t.Fatalf("stadium corner = %+v, want Background %+v", got, style.Background)
	}
}

func TestPaintSearchFieldDrawsALeadingMark(t *testing.T) {
	t.Parallel()
	const w, h = 120, 48
	c := newTestCanvas(t, w, h)
	style := capsuleStyle()
	style.Body = ui.Rect{W: w, H: h}
	style.Outline = Color{R: 0xaa, G: 0x99, B: 0xcc, A: 0xff}
	field := ui.Rect{X: 4, Y: 8, W: 112, H: 32}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
		Kind: ui.KindTextField, Name: "Search", Padding: 8, Bounds: field,
	}}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	// The glyph is antialiased, so it is ink anywhere in its box rather than a
	// run of exactly-Foreground pixels.
	glyph := ui.Rect{
		X: field.X + searchGlyphInset, Y: field.Y + (field.H-searchGlyphSize)/2,
		W: searchGlyphSize, H: searchGlyphSize,
	}
	if inked(t, c, glyph, style.Capsule) == 0 {
		t.Fatal("search field painted no leading mark")
	}
	// Clear of the stadium cap. The band is taken inside the field's own
	// border, which crosses this region too, so what is measured is the
	// leftmost ink that is not the boundary stroke.
	band := ui.Rect{X: field.X + 5, Y: field.Y + field.H/2 - 4, W: searchGlyphInset - 7, H: 8}
	if got := inked(t, c, band, style.Capsule); got != 0 {
		t.Fatalf("%d inked pixels inside the stadium cap; the mark is crowding the corner", got)
	}
	if got := pixelAt(t, c, 60, 24); got != style.Capsule {
		t.Fatalf("search well = %+v, want Capsule %+v", got, style.Capsule)
	}
}

// inked counts pixels in a box that differ from the well behind them.
func inked(t *testing.T, c *Canvas, box ui.Rect, well Color) int {
	t.Helper()
	n := 0
	for y := box.Y; y < box.Y+box.H; y++ {
		for x := box.X; x < box.X+box.W; x++ {
			if !nearlyEqualColor(pixelAt(t, c, x, y), well, 2) {
				n++
			}
		}
	}
	return n
}

func TestSearchGlyphIsALensAndADiagonalHandle(t *testing.T) {
	t.Parallel()
	const size, stroke = 24, 2
	mask := SearchGlyphMask(size, stroke)
	at := func(x, y int) int { return int(mask.AlphaAt(x, y).A) }

	// A lens, not a disc: the centre of the circle is empty.
	if got := at(10, 10); got != 0 {
		t.Errorf("lens centre alpha = %d, want a ring with a clear middle", got)
	}
	// The ring itself carries ink at the circle's left extreme.
	if got := at(4, 10); got == 0 {
		t.Error("lens ring painted nothing on its left edge")
	}
	// The handle runs to the lower right, and nothing runs horizontally from
	// the lens at its own height.
	if got := at(19, 19); got == 0 {
		t.Error("handle painted nothing on the diagonal")
	}
	if got := at(19, 10); got != 0 {
		t.Errorf("alpha %d to the right of the lens; the handle is horizontal", got)
	}
	// Antialiased rather than a hard staircase: the ring's outer edge carries
	// partial coverage somewhere along its arc.
	partial := false
	for y := 0; y < size && !partial; y++ {
		for x := 0; x < size; x++ {
			if a := at(x, y); a > 0 && a < 255 {
				partial = true
				break
			}
		}
	}
	if !partial {
		t.Error("glyph has no partially covered pixels; it is not antialiased")
	}
}

// A search well that holds a query grows a trailing clear glyph. Empty, it
// must not: an affordance that does nothing is worse than none.
func TestPaintSearchFieldDrawsATrailingClearOnlyWhenItHasText(t *testing.T) {
	t.Parallel()
	const w, h = 240, 48
	style := capsuleStyle()
	style.Body = ui.Rect{W: w, H: h}
	field := ui.Rect{X: 4, Y: 8, W: 232, H: 32}

	paint := func(t *testing.T, text string) (*Canvas, ui.Rect) {
		t.Helper()
		c := newTestCanvas(t, w, h)
		n := &ui.Node{
			Kind: ui.KindTextField, Name: "Search", Padding: 8,
			Bounds: field, Text: text, Cursor: len(text),
		}
		root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{n}}
		if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
			t.Fatal(err)
		}
		return c, SearchClearBox(n)
	}

	c, box := paint(t, "firefox")
	if box.W == 0 {
		t.Fatal("a field holding a query reserved no clear box")
	}
	if inked(t, c, box, style.Capsule) == 0 {
		t.Fatalf("nothing painted in the clear box %+v", box)
	}

	empty, emptyBox := paint(t, "")
	if emptyBox.W != 0 {
		t.Fatalf("an empty well reserved a clear box %+v", emptyBox)
	}
	if got := inked(t, empty, box, style.Capsule); got != 0 {
		t.Fatalf("%d inked pixels where the clear glyph would go; an empty well drew one", got)
	}
}

// The glyph is a cross drawn corner to corner: ink on both diagonals, none in
// the middle of an arm's neighbourhood off the diagonal.
func TestClearGlyphIsACross(t *testing.T) {
	t.Parallel()
	const size, stroke = 24, 2
	mask := ClearGlyphMask(size, stroke)
	at := func(x, y int) int { return int(mask.AlphaAt(x, y).A) }

	if got := at(12, 12); got == 0 {
		t.Error("the arms do not meet at the centre")
	}
	for _, p := range []struct{ x, y int }{{7, 7}, {17, 17}, {17, 7}, {7, 17}} {
		if got := at(p.x, p.y); got == 0 {
			t.Errorf("arm end (%d,%d) painted nothing", p.x, p.y)
		}
	}
	// Off both diagonals, midway along the box edge.
	if got := at(12, 3); got != 0 {
		t.Errorf("alpha %d above the crossing; a cross has nothing there", got)
	}
	partial := false
	for y := 0; y < size && !partial; y++ {
		for x := 0; x < size; x++ {
			if a := at(x, y); a > 0 && a < 255 {
				partial = true
				break
			}
		}
	}
	if !partial {
		t.Error("glyph has no partially covered pixels; it is not antialiased")
	}
}

// The two glyphs share a cache. Keyed on size and stroke alone, whichever was
// rasterised first would be handed back for both.
func TestGlyphMasksDoNotShareACacheEntry(t *testing.T) {
	t.Parallel()
	if SearchGlyphMask(24, 2) == ClearGlyphMask(24, 2) {
		t.Fatal("the magnifier and the cross came back as the same mask")
	}
}

// --- Catalogue chrome -------------------------------------------------------

// paintChromeNode lays a single node out at a fixed box and paints it against a
// filled background, so a test can read the resolved fill straight off the
// canvas. The background stands in for the panel the control rests on.
func paintChromeNode(t *testing.T, n *ui.Node, style Style) *Canvas {
	t.Helper()
	const w, h = 200, 60
	c := newTestCanvas(t, w, h)
	fillRect(c, ui.Rect{W: w, H: h}, style.Background)

	r := NewTextRenderer(mustTestFace(t))
	measure := func(s string, tabular ui.TextAttrs) (int, int) {
		tw, th, err := r.Measure(s, TextSpec{Size: style.Size, Weight: 400}, tabular.Tabular)
		if err != nil {
			t.Fatal(err)
		}
		return tw, th
	}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{n}}
	if err := ui.Layout(root, ui.Rect{W: w, H: h}, measure); err != nil {
		t.Fatal(err)
	}
	if err := paintNode(c, n, r, style, style.Size); err != nil {
		t.Fatal(err)
	}
	return c
}

func centreOf(n *ui.Node) (int, int) {
	return n.Bounds.X + n.Bounds.W/2, n.Bounds.Y + n.Bounds.H/2
}

// fillPointOf is a point inside the node's chrome but clear of its centred
// label, so a test reads the resolved fill rather than an antialiased glyph.
// At the vertical midpoint a stadium's corner inset is zero, so this sits just
// inside the left edge and past any boundary stroke.
func fillPointOf(n *ui.Node) (int, int) {
	return n.Bounds.X + 4, n.Bounds.Y + n.Bounds.H/2
}

func TestRoundedButtonFillAndHoverHavePartialCoverageAtFractionalScale(t *testing.T) {
	t.Parallel()
	paint := func(state ui.Interaction) *Canvas {
		c := newTestCanvas(t, 80, 48)
		style := testStyle
		style.Scale120 = 150
		n := &ui.Node{
			Kind: ui.KindButton, Bounds: ui.Rect{X: 4, Y: 4, W: 32, H: 24},
			State: state,
		}
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, tc := range []struct {
		name  string
		state ui.Interaction
	}{
		{"fill", 0},
		{"hover", ui.StateHovered},
	} {
		c := paint(tc.state)
		partial := 0
		for i := 3; i < len(c.Pix); i += 4 {
			if c.Pix[i] > 0 && c.Pix[i] < 0xff {
				partial++
			}
		}
		if partial == 0 {
			t.Errorf("%s has no partial-alpha edge pixels", tc.name)
		}
	}
}

func TestButtonGradientUsesAQuietSemanticRampInsideTheRoundedMask(t *testing.T) {
	t.Parallel()
	n := &ui.Node{
		Kind: ui.KindButton, Bounds: ui.Rect{X: 4, Y: 4, W: 48, H: 24},
		Gradient: ui.GradientPaint{
			Stops: [4]ui.GradientStop{
				{At: 0, Role: ui.PaintSecondary},
				{At: 1, Role: ui.PaintPrimary},
			},
			Count: 2,
		},
	}
	style := testStyle
	style.Scale120 = 150
	c := newTestCanvas(t, 96, 48)
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
		t.Fatal(err)
	}
	box := style.Scale120.PhysicalRect(n.Bounds)
	if got := pixelAt(t, c, box.X, box.Y); got.A != 0 {
		t.Fatalf("gradient escaped rounded corner: %+v", got)
	}
	left := pixelAt(t, c, box.X+box.H/2, box.Y+box.H/2)
	right := pixelAt(t, c, box.X+box.W-box.H/2-1, box.Y+box.H/2)
	if left == right {
		t.Fatalf("gradient collapsed to one colour: %+v", left)
	}
	if colorDistance(left, style.ContainerHighest) >= colorDistance(style.Secondary, style.ContainerHighest) {
		t.Fatalf("secondary end is not restrained: fill %+v, secondary %+v, got %+v", style.ContainerHighest, style.Secondary, left)
	}
	if colorDistance(right, style.ContainerHighest) >= colorDistance(style.Accent, style.ContainerHighest) {
		t.Fatalf("primary end is not restrained: fill %+v, primary %+v, got %+v", style.ContainerHighest, style.Accent, right)
	}
}

func TestSelectedButtonForegroundContrastsAcrossTheGradient(t *testing.T) {
	t.Parallel()
	parse := func(s string) Color {
		t.Helper()
		c, err := theme.ParseColor(s)
		if err != nil {
			t.Fatal(err)
		}
		return Color{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	style := testStyle
	style.Accent = parse(theme.Fallback.Primary)
	style.Secondary = parse(theme.Fallback.Secondary)
	style.OnPrimary = parse(theme.Fallback.OnPrimary)
	n := &ui.Node{Gradient: ui.GradientPaint{
		Stops: [4]ui.GradientStop{
			{At: 0, Role: ui.PaintSecondary},
			{At: 1, Role: ui.PaintPrimary},
		},
		Count: 2,
	}}
	stops := quietChromeGradient(resolveGradient(n, style), style.Accent)
	toTheme := func(c Color) theme.Color { return theme.Color{R: c.R, G: c.G, B: c.B, A: c.A} }
	for i := 0; i <= 100; i++ {
		fill := sampleStops(stops, float64(i)/100)
		if got := theme.ContrastRatio(toTheme(style.OnPrimary), toTheme(fill)); got < theme.TextRatio(false) {
			t.Fatalf("gradient sample %d contrast = %.2f:1, want at least %.1f:1", i, got, theme.TextRatio(false))
		}
	}
}

func TestZeroGradientKeepsTheSolidChromePath(t *testing.T) {
	t.Parallel()
	n := &ui.Node{Kind: ui.KindButton, Text: "Lock", Height: 40, Width: 120, Padding: 12}
	c := paintChromeNode(t, n, testStyle)
	fx, fy := fillPointOf(n)
	if got := pixelAt(t, c, fx, fy); got != testStyle.ContainerHighest {
		t.Fatalf("zero gradient fill = %+v, want %+v", got, testStyle.ContainerHighest)
	}
}

func TestHiddenScrollbarPaintsNoPixels(t *testing.T) {
	t.Parallel()
	paint := func(hidden bool) *Canvas {
		c := newTestCanvas(t, 80, 80)
		n := &ui.Node{
			Kind: ui.KindVirtualList, HideScrollbar: hidden,
			Bounds: ui.Rect{X: 4, Y: 4, W: 48, H: 48}, ContentH: 400,
		}
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got := litPixels(paint(true), testStyle.Track); got != 0 {
		t.Fatalf("hidden scrollbar painted %d track pixels", got)
	}
	if got := litPixels(paint(false), testStyle.Track); got == 0 {
		t.Fatal("visible overflowing scrollbar painted no track pixels")
	}
}

// A scrollbar placed in the gutter beyond its view's bounds must still paint:
// the view's own clip covers its children, not its bar.
func TestGutterScrollbarPaintsOutsideItsView(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 80, 80)
	n := &ui.Node{
		Kind: ui.KindVirtualList, ScrollbarGap: 4,
		Bounds: ui.Rect{X: 4, Y: 4, W: 48, H: 48}, ContentH: 400,
	}
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	bar := ui.ScrollBar(n)
	if bar.X < n.Bounds.X+n.Bounds.W {
		t.Fatalf("bar %+v is inside the view %+v", bar, n.Bounds)
	}
	if got := pixelAt(t, c, bar.X+bar.W/2, bar.Y+bar.H-4); got != testStyle.Track {
		t.Fatalf("gutter track pixel = %+v, want %+v", got, testStyle.Track)
	}
}

// overlay is the colour the painter must produce when it composites src over
// dst at the given alpha, following the canvas's own blend.
func overlay(dst, src Color, alpha float64) Color {
	a := uint32(math.Round(float64(src.A) * alpha))
	if a == 255 {
		return src
	}
	inv := 255 - a
	ch := func(s, d uint8) uint8 { return byte(uint32(s)*a/255 + uint32(d)*inv/255) }
	return Color{R: ch(src.R, dst.R), G: ch(src.G, dst.G), B: ch(src.B, dst.B), A: ch(src.A, dst.A)}
}

func TestIdleButtonIsAStadiumOnTheHighestContainer(t *testing.T) {
	t.Parallel()
	n := &ui.Node{Kind: ui.KindButton, Text: "Lock", Height: 40, Width: 120,
		Padding: 12, Action: "session:lock"}
	c := paintChromeNode(t, n, testStyle)

	fx, fy := fillPointOf(n)
	if got := pixelAt(t, c, fx, fy); got != testStyle.ContainerHighest {
		t.Errorf("idle fill = %+v, want the highest container %+v", got, testStyle.ContainerHighest)
	}
	if n.Bounds.H != 40 {
		t.Errorf("button height = %d, want 40", n.Bounds.H)
	}
	// A stadium rounds to half its short side, so the box corner keeps whatever
	// the panel painted rather than a square of control fill.
	if got := pixelAt(t, c, n.Bounds.X, n.Bounds.Y); got != testStyle.Background {
		t.Errorf("corner = %+v, want the untouched panel %+v", got, testStyle.Background)
	}
}

// nearlyEqualColor reports whether two colours match within a per-channel
// tolerance. An antialiased edge pixel is a blend by construction: on a
// stadium's left extreme the true midline falls between two pixel centres, so
// the outermost pixel of the boundary is a fraction short of full coverage no
// matter how the shape is drawn.
func nearlyEqualColor(a, b Color, tol int) bool {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) <= tol && d(a.G, b.G) <= tol && d(a.B, b.B) <= tol && d(a.A, b.A) <= tol
}

func colorDistance(a, b Color) int {
	d := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B) + d(a.A, b.A)
}

func TestOutlinedButtonKeepsParentFillAndDrawsABoundary(t *testing.T) {
	t.Parallel()
	n := &ui.Node{Kind: ui.KindButton, Text: "Reboot", Height: 40, Width: 120,
		Padding: 12, Fill: ui.FillOutline, Action: "session:reboot"}
	c := paintChromeNode(t, n, testStyle)

	fx, fy := fillPointOf(n)
	if got := pixelAt(t, c, fx, fy); got != testStyle.Background {
		t.Errorf("outlined fill = %+v, want the parent fill %+v", got, testStyle.Background)
	}
	if got := pixelAt(t, c, fx, fy); got == testStyle.Accent {
		t.Error("outlined control filled with Primary; idle chrome must not read as selected")
	}
	_, cy := centreOf(n)
	// The boundary sits on the left edge at the vertical midpoint, where the
	// stadium's inset is zero.
	if got := pixelAt(t, c, n.Bounds.X, cy); !nearlyEqualColor(got, testStyle.Outline, 3) {
		t.Errorf("boundary = %+v, want Outline %+v", got, testStyle.Outline)
	}
}

func TestSelectedControlsUseSecondaryContainerPair(t *testing.T) {
	t.Parallel()
	for _, mode := range compositionModes() {
		for _, kind := range []string{"segment", "rail item", "dropdown option"} {
			t.Run(mode.name+"/"+kind, func(t *testing.T) {
				style := mode.style
				selected := &ui.Node{
					Kind: ui.KindButton, Text: "Balanced", State: ui.StateSelected,
					Bounds: ui.Rect{X: 8, Y: 8, W: 180, H: 40}, Padding: 12,
				}
				root := selected
				switch kind {
				case "segment":
					selected.Text = ""
					selected.Children = []*ui.Node{{Kind: ui.KindText, Text: "Balanced", Bounds: selected.Bounds}}
					root = &ui.Node{Kind: ui.KindSegmented, Children: []*ui.Node{selected}}
				case "rail item":
					// Selection must still outrank an explicitly declared fill.
					selected.Fill, selected.FillRole, selected.InkRole = ui.FillRole, ui.PaintPrimary, ui.PaintOnPrimary
				case "dropdown option":
					selected.Kind, selected.State, selected.Value = ui.KindText, 0, 1
					selected.Bounds.Y = 44
					root = &ui.Node{Kind: ui.KindMenu, Text: "Balanced", Padding: 12,
						Bounds: ui.Rect{X: 8, Y: 8, W: 180, H: 32}, Children: []*ui.Node{selected}}
				}
				c := newTestCanvas(t, 200, 100)
				text := NewTextRenderer(mustTestFace(t))
				if err := paintNode(c, root, text, style, style.Size); err != nil {
					t.Fatal(err)
				}
				if err := paintMenuOverlays(c, root, text, style, style.Size); err != nil {
					t.Fatal(err)
				}
				x, y := fillPointOf(selected)
				if got, want := pixelAt(t, c, x, y), style.Roles[ui.PaintSecondaryContainer]; got != want {
					t.Errorf("selected fill = %+v, want SecondaryContainer %+v", got, want)
				}
				if litPixels(c, style.Roles[ui.PaintOnSecondaryContainer]) == 0 {
					t.Error("selected label has no OnSecondaryContainer pixel")
				}
			})
		}
	}
}

func TestDestructiveOutlinedUsesTheErrorPair(t *testing.T) {
	t.Parallel()
	rest := &ui.Node{Kind: ui.KindButton, Text: "Power off", Height: 40, Width: 140,
		Padding: 12, Fill: ui.FillOutline, Tone: ui.ToneError, Action: "session:poweroff"}
	c := paintChromeNode(t, rest, testStyle)
	fx, fy := fillPointOf(rest)
	_, cy := centreOf(rest)

	// Destructive controls are error-toned outlines at rest, not solid red.
	if got := pixelAt(t, c, fx, fy); got != testStyle.Background {
		t.Errorf("resting fill = %+v, want the parent fill, not a red block", got)
	}
	if got := pixelAt(t, c, rest.Bounds.X, cy); !nearlyEqualColor(got, testStyle.Error, 3) {
		t.Errorf("boundary = %+v, want Error %+v", got, testStyle.Error)
	}

	hovered := *rest
	hovered.State = ui.StateHovered
	hc := paintChromeNode(t, &hovered, testStyle)
	hx, hy := fillPointOf(&hovered)
	want := overlay(testStyle.Background, testStyle.Error, hoverLayerAlpha)
	if got := pixelAt(t, hc, hx, hy); got != want {
		t.Errorf("hovered destructive = %+v, want an Error state layer %+v", got, want)
	}

	filled := &ui.Node{Kind: ui.KindButton, Text: "Power off", Height: 40, Width: 140,
		Padding: 12, Fill: ui.FillError, Action: "session:poweroff"}
	fc := paintChromeNode(t, filled, testStyle)
	if litPixels(fc, testStyle.OnError) == 0 {
		t.Error("an Error-filled control does not label itself in OnError")
	}
}

func TestStateLayersCompositeThePairedForeground(t *testing.T) {
	t.Parallel()
	base := ui.Node{Kind: ui.KindButton, Text: "Lock", Height: 40, Width: 120,
		Padding: 12, Action: "session:lock"}
	fill, fg := testStyle.ContainerHighest, testStyle.Foreground

	for _, tc := range []struct {
		name  string
		state ui.Interaction
		hover float64
		press float64
		want  Color
	}{
		{"idle", 0, 0, 0, fill},
		{"hover", ui.StateHovered, 0, 0, overlay(fill, fg, hoverLayerAlpha)},
		{"hover halfway", ui.StateHovered, 0.5, 0, overlay(fill, fg, hoverLayerAlpha/2)},
		{"pressed", ui.StatePressed, 0, 0, overlay(fill, fg, pressedLayerAlpha)},
		{"pressed halfway", ui.StatePressed, 0, 0.5, overlay(fill, fg, pressedLayerAlpha/2)},
		{"press ramps from hover", ui.StatePressed | ui.StateHovered, 1, 0.5, overlay(fill, fg, hoverLayerAlpha)},
		// A settled press is stronger than a settled hover.
		{"pressed while hovered", ui.StatePressed | ui.StateHovered, 1, 1, overlay(fill, fg, pressedLayerAlpha)},
		{"disabled", ui.StateDisabled, 0, 0, fill},
	} {
		n := base
		n.State = tc.state
		n.HoverProgress = tc.hover
		n.PressProgress = tc.press
		c := paintChromeNode(t, &n, testStyle)
		fx, fy := fillPointOf(&n)
		if got := pixelAt(t, c, fx, fy); got != tc.want {
			t.Errorf("%s fill = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestDisabledLowersForegroundEmphasis(t *testing.T) {
	t.Parallel()
	base := ui.Node{Kind: ui.KindButton, Text: "Lock", Height: 40, Width: 120,
		Padding: 12, Action: "session:lock"}
	idle := base
	c := paintChromeNode(t, &idle, testStyle)
	full := litPixels(c, testStyle.Foreground)
	if full == 0 {
		t.Fatal("idle label is not painted in the foreground")
	}

	off := base
	off.State = ui.StateDisabled
	dc := paintChromeNode(t, &off, testStyle)
	// Lower emphasis, not absent: the label still has to be readable.
	if got := litPixels(dc, testStyle.Foreground); got >= full {
		t.Errorf("disabled label paints %d full-strength pixels, want fewer than %d", got, full)
	}
	if litPixels(dc, testStyle.ContainerHighest) == 0 {
		t.Error("disabled control lost its fill entirely")
	}
}

func TestCapsuleAndCardShareTheHighContainer(t *testing.T) {
	t.Parallel()
	// One continuous surface carries the bar and the panels, so a pill and a
	// card are the same fill; only the radius differs. A capsule is sized by
	// its child, so each of these carries one label and the assertions sample
	// the far side of the pill, clear of the glyphs.
	style := testStyle
	style.Radius = 12
	label := func(s string) []*ui.Node { return []*ui.Node{{Kind: ui.KindText, Text: s}} }
	rightOf := func(n *ui.Node) (int, int) {
		return n.Bounds.X + n.Bounds.W - 8, n.Bounds.Y + n.Bounds.H/2
	}

	pill := &ui.Node{Kind: ui.KindCapsule, Width: 100, Children: label("CPU")}
	pc := paintChromeNode(t, pill, style)
	px, py := rightOf(pill)
	if got := pixelAt(t, pc, px, py); got != style.Capsule {
		t.Errorf("capsule fill = %+v, want the high container %+v", got, style.Capsule)
	}

	card := &ui.Node{Kind: ui.KindCapsule, Width: 160, Radius: 12,
		Fill: ui.FillContainerHigh, Children: label("Battery")}
	cc := paintChromeNode(t, card, style)
	cx, cy := rightOf(card)
	if got := pixelAt(t, cc, cx, cy); got != style.Capsule {
		t.Errorf("card fill = %+v, want the same high container %+v", got, style.Capsule)
	}

	// A card keeps the theme's rounded-rectangle radius instead of clamping to
	// a stadium. Four rows down from the top the card's corner inset is 3 px
	// while a stadium of the same height has cut 14 px away, so this point
	// separates the two shapes rather than merely proving something painted.
	corner := func(n *ui.Node) (int, int) { return n.Bounds.X + 5, n.Bounds.Y + 4 }
	ccx, ccy := corner(card)
	if got := pixelAt(t, cc, ccx, ccy); got != style.Capsule {
		t.Errorf("card corner = %+v, want the card radius, not a stadium", got)
	}
	// A button of the same box is the contrast: it clamps to a stadium, whose
	// corner has cut this point away.
	button := &ui.Node{Kind: ui.KindButton, Width: 160, Height: 60, Padding: 12,
		Text: "Battery", Action: "battery"}
	bc := paintChromeNode(t, button, style)
	bcx, bcy := corner(button)
	if got := pixelAt(t, bc, bcx, bcy); got == style.ContainerHighest {
		t.Error("button kept a card corner; a button clamps to a stadium")
	}
}

func TestButtonPaintsChildrenOverItsStateLayer(t *testing.T) {
	t.Parallel()
	label := &ui.Node{Kind: ui.KindText, Text: "Lock"}
	n := &ui.Node{Kind: ui.KindButton, Height: 40, Width: 140, Padding: 12, Gap: 8,
		Action: "session:lock", State: ui.StateHovered,
		Children: []*ui.Node{label},
	}
	c := paintChromeNode(t, n, testStyle)

	washed := overlay(testStyle.ContainerHighest, testStyle.Foreground, hoverLayerAlpha)
	wx, wy := fillPointOf(n)
	if got := pixelAt(t, c, wx, wy); got != washed {
		t.Errorf("hovered fill = %+v, want the state layer %+v", got, washed)
	}
	// Children land on top of the layer at full strength; a label must not be
	// dimmed by its own control's hover.
	if litPixels(c, testStyle.Foreground) == 0 {
		t.Error("child text was painted under the state layer, or not at all")
	}
}

func TestPressedButtonMorphsTowardHalfRadius(t *testing.T) {
	t.Parallel()
	paint := func(progress float64) Color {
		n := &ui.Node{Kind: ui.KindButton, Radius: 20, PressProgress: progress,
			Bounds: ui.Rect{W: 40, H: 40}}
		c := newTestCanvas(t, 40, 40)
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return pixelAt(t, c, 5, 5)
	}
	if paint(0).A != 0 {
		t.Fatal("the resting shape leaves the (5,5) corner unpainted")
	}
	if paint(1).A == 0 {
		t.Fatal("the pressed radius did not pull the fill into the corner")
	}
}

func TestRipplePaintsFromThePressOrigin(t *testing.T) {
	t.Parallel()
	paint := func(ripple ui.RipplePaint) Color {
		n := &ui.Node{Kind: ui.KindCapsule, Bounds: ui.Rect{W: 40, H: 20}, Ripple: ripple}
		c := newTestCanvas(t, 40, 20)
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return pixelAt(t, c, 8, 10)
	}
	rest := paint(ui.RipplePaint{})
	if paint(ui.RipplePaint{Phase: 0.1, X: 5, Y: 10}) == rest {
		t.Fatal("no ripple wash near the press origin")
	}
	if paint(ui.RipplePaint{Phase: 1, X: 5, Y: 10}) != rest {
		t.Fatal("a finished ripple still paints")
	}
}

// The ripple is the pressed state layer spreading from the press point, not a
// solid disc: on an accent button its foreground is the label colour, and a
// solid disc of it hid the fill and the label until the fade (sysc-2119).
func TestRippleWashKeepsTheFillLegible(t *testing.T) {
	t.Parallel()
	paint := func(ripple ui.RipplePaint) Color {
		n := &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillAccent, Bounds: ui.Rect{W: 40, H: 20}, Ripple: ripple}
		c := newTestCanvas(t, 40, 20)
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return pixelAt(t, c, 20, 10)
	}
	rest := paint(ui.RipplePaint{})
	grown := paint(ui.RipplePaint{Phase: 0.5, X: 20, Y: 10})
	if grown == rest {
		t.Fatal("no ripple wash at the press origin")
	}
	fill, fg := testStyle.accent(), testStyle.onAccent()
	channels := [][4]uint8{{rest.R, grown.R, fill.R, fg.R}, {rest.G, grown.G, fill.G, fg.G}, {rest.B, grown.B, fill.B, fg.B}}
	for i, ch := range channels {
		limit := pressedLayerAlpha*math.Abs(float64(ch[3])-float64(ch[2])) + 2
		if shift := math.Abs(float64(ch[1]) - float64(ch[0])); shift > limit {
			t.Fatalf("ripple moved channel %d by %.0f, want at most the pressed layer's %.0f: rest %+v, grown %+v", i, shift, limit, rest, grown)
		}
	}
}

func TestRippleOriginIsMaskLocalAtFractionalScale(t *testing.T) {
	t.Parallel()
	style := testStyle
	style.Scale120 = 150
	paint := func(ripple ui.RipplePaint) *Canvas {
		n := &ui.Node{Kind: ui.KindCapsule, Bounds: ui.Rect{X: 10, Y: 5, W: 40, H: 20}, Ripple: ripple}
		c := newTestCanvas(t, 80, 48)
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	rest := paint(ui.RipplePaint{})
	ripple := paint(ui.RipplePaint{Phase: 0.01, X: 15, Y: 15})
	x, y := style.Scale120.Physical(15), style.Scale120.Physical(15)
	if got, base := pixelAt(t, ripple, x, y), pixelAt(t, rest, x, y); got == base {
		t.Fatalf("ripple missed the absolute press point at physical %d,%d: %+v", x, y, got)
	}
}

func TestTabAndMenuRowCarryTheStateLayer(t *testing.T) {
	t.Parallel()
	tab := &ui.Node{Kind: ui.KindTab, Action: "tab", State: ui.StateHovered,
		HoverProgress: 1, Bounds: ui.Rect{W: 30, H: 20}}
	c := newTestCanvas(t, 30, 20)
	if err := paintNode(c, tab, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if pixelAt(t, c, 15, 10).A == 0 {
		t.Fatal("a hovered tab painted no state layer")
	}
	paintRow := func(state ui.Interaction) Color {
		row := &ui.Node{Kind: ui.KindText, State: state, HoverProgress: 1,
			Bounds: ui.Rect{X: 2, Y: 2, W: 26, H: 14}}
		menu := &ui.Node{Kind: ui.KindMenu, Bounds: ui.Rect{W: 30, H: 40}, Children: []*ui.Node{row}}
		c := newTestCanvas(t, 30, 40)
		text := NewTextRenderer(mustTestFace(t))
		if err := paintNode(c, menu, text, testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		if err := paintMenuPopup(c, menu, text, testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return pixelAt(t, c, 3, 3)
	}
	if paintRow(ui.StateHovered) == paintRow(0) {
		t.Fatal("a hovered menu row painted no state layer")
	}
}

func TestStrokeRoundedLeavesTheInteriorAlone(t *testing.T) {
	t.Parallel()
	// The focus ring is independent of any fill or state layer: it outlines a
	// node without repainting what is inside it.
	c := newTestCanvas(t, 60, 40)
	box := ui.Rect{X: 5, Y: 5, W: 50, H: 30}
	fillRoundedRect(c, box, 12, testStyle.Capsule)
	c.StrokeRounded(box, 12, 2, testStyle.Accent)

	if got := pixelAt(t, c, box.X+box.W/2, box.Y+box.H/2); got != testStyle.Capsule {
		t.Errorf("interior = %+v, want the untouched fill %+v", got, testStyle.Capsule)
	}
	if got := pixelAt(t, c, box.X, box.Y+box.H/2); got != testStyle.Accent {
		t.Errorf("ring = %+v, want the accent %+v", got, testStyle.Accent)
	}
	// Two pixels wide, so the third pixel in is fill again.
	if got := pixelAt(t, c, box.X+2, box.Y+box.H/2); got != testStyle.Capsule {
		t.Errorf("ring is thicker than 2 px: %+v at inset 2", got)
	}
}

// TestPaintSegmentedPaintsItsSegments guards the gap that shipped the segmented
// row with layout but no paint: KindSegmented fell through paintNode's switch to
// the default arm, so opening the power panel returned "unsupported kind 17" and
// took the shell down with it. The container owns allocation, not chrome, so
// each segment paints its own fill: SecondaryContainer when selected, quiet container
// otherwise.
func TestPaintSegmentedPaintsItsSegments(t *testing.T) {
	t.Parallel()

	selected := &ui.Node{
		Kind: ui.KindButton, Height: 40, Padding: 4,
		State:    ui.StateSelected,
		Children: []*ui.Node{{Kind: ui.KindText, Text: "Auto"}},
	}
	idle := &ui.Node{
		Kind: ui.KindButton, Height: 40, Padding: 4,
		Children: []*ui.Node{{Kind: ui.KindText, Text: "Eco"}},
	}
	row := &ui.Node{
		Kind: ui.KindSegmented, Key: "power-profiles", Gap: 2, Height: 40,
		Children: []*ui.Node{selected, idle},
	}

	c := paintChromeNode(t, row, testStyle)

	x, y := fillPointOf(selected)
	if got, want := pixelAt(t, c, x, y), testStyle.Roles[ui.PaintSecondaryContainer]; got != want {
		t.Errorf("selected segment fill = %+v, want SecondaryContainer %+v", got, want)
	}
	x, y = fillPointOf(idle)
	if got := pixelAt(t, c, x, y); got != testStyle.containerHighest() {
		t.Errorf("idle segment fill = %+v, want the highest container %+v", got, testStyle.containerHighest())
	}
}

func TestPaintRowUsesAFlatFillAndInteractionLayer(t *testing.T) {
	t.Parallel()
	paint := func(fill ui.Fill, state ui.Interaction) *Canvas {
		c := newTestCanvas(t, 24, 12)
		n := &ui.Node{Kind: ui.KindRow, Fill: fill, State: state, Bounds: ui.Rect{W: 24, H: 12}}
		if err := paintNode(c, n, nil, testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}

	selected := paint(ui.FillSoft, 0)
	want := capsuleFill(testStyle, ui.FillSoft)
	for _, point := range [][2]int{{0, 0}, {23, 0}, {0, 11}, {23, 11}} {
		if got := pixelAt(t, selected, point[0], point[1]); got != want {
			t.Fatalf("selected corner %+v = %#v, want flat fill %#v", point, got, want)
		}
	}
	if got := pixelAt(t, paint(ui.FillNone, ui.StateHovered), 0, 0); got.A == 0 {
		t.Fatal("hovered row painted no interaction layer")
	}
	if got := pixelAt(t, paint(ui.FillNone, 0), 0, 0); got.A != 0 {
		t.Fatalf("resting row painted %#v, want transparent", got)
	}
}

func d3WordmarkGradient() ui.GradientPaint {
	return ui.GradientPaint{
		Stops: [4]ui.GradientStop{
			{At: 0, Role: ui.PaintOnSurfaceVariant},
			{At: 0.5, Role: ui.PaintPrimary},
			{At: 1, Role: ui.PaintOnSurfaceVariant},
		},
		Count:    3,
		AngleDeg: 0,
		Motion:   ui.GradientPingPong,
		From:     -0.45,
		To:       0.45,
	}
}

func paintWordmarkAt(t *testing.T, g ui.GradientPaint, offset float64) *Canvas {
	t.Helper()
	const w, h = 80, 11
	c := newTestCanvas(t, w, h)
	n := &ui.Node{
		Kind:           ui.KindWordmark,
		Bounds:         ui.Rect{W: w, H: h},
		Gradient:       g,
		GradientOffset: offset,
	}
	if err := paintNode(c, n, nil, testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPaintWordmarkGradient(t *testing.T) {
	t.Parallel()
	a := paintWordmarkAt(t, d3WordmarkGradient(), 0)
	b := paintWordmarkAt(t, d3WordmarkGradient(), 0.45)
	if bytes.Equal(a.Pix, b.Pix) {
		t.Fatal("offset 0 and 0.45 painted the same raster")
	}
}

func TestRadialGaugePaintsProgressAndDistinctCentreIcons(t *testing.T) {
	t.Parallel()
	paint := func(icon string, value float64) *Canvas {
		c := newTestCanvas(t, 22, 22)
		n := &ui.Node{Kind: ui.KindRadialGauge, Icon: icon, Value: value, Bounds: ui.Rect{W: 22, H: 22}}
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	low, high := paint("sysmon-cpu", 0.25), paint("sysmon-cpu", 0.75)
	if activeRadialPixels(high, testStyle.Track) <= activeRadialPixels(low, testStyle.Track) {
		t.Fatal("75% gauge did not paint more progress than 25%")
	}
	if litPixels(high, testStyle.Foreground) == 0 {
		t.Fatal("gauge painted no centre icon")
	}
	memory := paint("sysmon-memory", 0.75)
	if bytes.Equal(high.Pix, memory.Pix) {
		t.Fatal("CPU and memory gauges painted the same centre icon")
	}
}

func activeRadialPixels(c *Canvas, track Color) int {
	n := 0
	cx, cy := float64(c.Width)/2, float64(c.Height)/2
	for y := 0; y < c.Height; y++ {
		for x := 0; x < c.Width; x++ {
			if math.Hypot(float64(x)+.5-cx, float64(y)+.5-cy) < 7 {
				continue
			}
			i := y*c.Stride + x*4
			col := Color{B: c.Pix[i], G: c.Pix[i+1], R: c.Pix[i+2], A: c.Pix[i+3]}
			if col.A == 0xff && col != track {
				n++
			}
		}
	}
	return n
}

func TestRadialGaugeAntialiasesRingEdges(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 22, 22)
	n := &ui.Node{Kind: ui.KindRadialGauge, Icon: "sysmon-cpu", Value: .75, Bounds: ui.Rect{W: 22, H: 22}}
	if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 22; y++ {
		for x := 0; x < 22; x++ {
			distance := math.Hypot(float64(x)+.5-11, float64(y)+.5-11)
			alpha := pixelAt(t, c, x, y).A
			if distance >= 7 && alpha > 0 && alpha < 0xff {
				return
			}
		}
	}
	t.Fatal("radial ring has no partially covered edge pixel")
}

func TestRadialGaugeArcColorsFollowThemeAndTemperature(t *testing.T) {
	t.Parallel()
	metric := &ui.Node{Icon: "sysmon-cpu", Value: .75}
	if got := radialArcColor(testStyle, metric, 0, testStyle.Track); got != testStyle.Accent {
		t.Fatalf("metric arc start = %#v, want accent %#v", got, testStyle.Accent)
	}
	if got := radialArcColor(testStyle, metric, 1, testStyle.Track); got != testStyle.Secondary {
		t.Fatalf("metric arc end = %#v, want secondary %#v", got, testStyle.Secondary)
	}

	temperature := func(celsius float64) Color {
		return radialArcColor(testStyle, &ui.Node{Value: celsius / 100, ValueText: "temperature"}, 1, testStyle.Track)
	}
	low, amber, warm, hot := temperature(59), temperature(75), temperature(80), temperature(85)
	if low != testStyle.Accent {
		t.Fatalf("59C end = %#v, want accent %#v", low, testStyle.Accent)
	}
	if amber == testStyle.Accent || amber == testStyle.Error {
		t.Fatalf("75C end = %#v, want a distinct warning amber", amber)
	}
	wantError := theme.EnsureContrast(
		theme.Color{R: testStyle.Error.R, G: testStyle.Error.G, B: testStyle.Error.B, A: testStyle.Error.A},
		theme.Color{R: testStyle.Track.R, G: testStyle.Track.G, B: testStyle.Track.B, A: testStyle.Track.A}, 3,
	)
	wantErrorColor := Color{R: wantError.R, G: wantError.G, B: wantError.B, A: wantError.A}
	if want := LerpColor(amber, wantErrorColor, .5); warm != want {
		t.Fatalf("80C end = %#v, want halfway %#v", warm, want)
	}
	if hot != (Color{R: wantError.R, G: wantError.G, B: wantError.B, A: wantError.A}) {
		t.Fatalf("85C end = %#v, want contrasted error %#v", hot, wantError)
	}
}

func TestRadialGaugeWarningAmberContrastsWithTrack(t *testing.T) {
	t.Parallel()
	for _, track := range []Color{{R: 0x20, G: 0x24, B: 0x28, A: 0xff}, {R: 0xee, G: 0xee, B: 0xee, A: 0xff}} {
		style := testStyle
		style.Track = track
		amber := radialWarningAmber(style, track)
		ratio := theme.ContrastRatio(
			theme.Color{R: amber.R, G: amber.G, B: amber.B, A: amber.A},
			theme.Color{R: track.R, G: track.G, B: track.B, A: track.A},
		)
		if ratio < 3 {
			t.Fatalf("amber %#v contrast against track %#v = %.2f, want at least 3", amber, track, ratio)
		}
	}
}

func TestRadialGaugeThermalErrorContrastsWithThePaintedTrack(t *testing.T) {
	t.Parallel()
	track := Color{R: 0x30, G: 0x34, B: 0x38, A: 0xff}
	hot := radialArcColor(testStyle, &ui.Node{Value: .9, ValueText: "temperature"}, 1, track)
	ratio := theme.ContrastRatio(
		theme.Color{R: hot.R, G: hot.G, B: hot.B, A: hot.A},
		theme.Color{R: track.R, G: track.G, B: track.B, A: track.A},
	)
	if ratio < 3 {
		t.Fatalf("thermal error %#v contrast against track %#v = %.2f, want at least 3", hot, track, ratio)
	}
}

func TestRadialGaugeCentreInkStaysCentredAtFractionalScale(t *testing.T) {
	t.Parallel()
	style := testStyle
	style.Scale120 = 150
	for _, tc := range []struct{ icon, value string }{
		{icon: "sysmon-cpu"}, {icon: "sysmon-memory"}, {icon: "sysmon-gpu"}, {value: "65°"},
	} {
		c := newTestCanvas(t, 28, 28)
		n := &ui.Node{Kind: ui.KindRadialGauge, Icon: tc.icon, ValueText: tc.value, Value: .65, Bounds: ui.Rect{W: 22, H: 22}}
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
			t.Fatal(err)
		}
		minX, minY, maxX, maxY := 28, 28, -1, -1
		for y := 5; y < 23; y++ {
			for x := 5; x < 23; x++ {
				if math.Hypot(float64(x)+.5-14, float64(y)+.5-14) > 9 {
					continue
				}
				if pixelAt(t, c, x, y).R < 0x80 {
					continue
				}
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
		if maxX < 0 {
			t.Fatalf("%q/%q painted no centre ink", tc.icon, tc.value)
		}
		if absInt((minX+maxX)-27) > 3 || absInt((minY+maxY)-27) > 3 {
			t.Fatalf("%q/%q centre ink %d..%d,%d..%d is off-centre", tc.icon, tc.value, minX, maxX, minY, maxY)
		}
	}
}

func TestRadialGaugePaintsCentredTemperatureRoundedCapAndUnavailableState(t *testing.T) {
	t.Parallel()
	paint := func(value float64, absent bool) *Canvas {
		c := newTestCanvas(t, 60, 60)
		n := &ui.Node{Kind: ui.KindRadialGauge, ValueText: "°", Value: value, Absent: absent, Bounds: ui.Rect{W: 60, H: 60}}
		if err := paintNode(c, n, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	zero, unavailable := paint(0, false), paint(0, true)
	if bytes.Equal(zero.Pix, unavailable.Pix) {
		t.Fatal("unavailable gauge is indistinguishable from a real zero")
	}
	quarter := paint(.25, false)
	// A rounded end cap extends just past the clockwise end of the quarter arc.
	if got := pixelAt(t, quarter, 58, 30); got != testStyle.Accent {
		t.Fatalf("quarter-arc cap pixel = %#v, want accent %#v", got, testStyle.Accent)
	}
	if inked(t, quarter, ui.Rect{X: 15, Y: 15, W: 30, H: 30}, Color{}) == 0 {
		t.Fatal("temperature gauge painted no centre value")
	}
}

func TestPaintWordmarkGradientInvalidCountFallsBackToSolid(t *testing.T) {
	t.Parallel()
	solid := paintWordmarkAt(t, ui.GradientPaint{}, 0)
	invalid := ui.GradientPaint{
		Stops: [4]ui.GradientStop{{At: 0, Role: ui.PaintOnSurfaceVariant}},
		Count: 1,
	}
	got := paintWordmarkAt(t, invalid, 0)
	if !bytes.Equal(solid.Pix, got.Pix) {
		t.Fatal("Count==1 must paint the solid accent path")
	}
	if litPixels(got, testStyle.Accent) == 0 {
		t.Fatal("solid fallback painted no accent")
	}
	if litPixels(got, testStyle.Track) != 0 {
		t.Fatal("Count==1 used the stop colour instead of accent")
	}
}

func TestPaintWordmarkGradientInvalidRecipeFallsBackToSolid(t *testing.T) {
	t.Parallel()
	solid := paintWordmarkAt(t, ui.GradientPaint{}, 0)
	for _, tc := range []struct {
		name   string
		paint  ui.GradientPaint
		offset float64
	}{
		{
			name: "unsorted stops",
			paint: ui.GradientPaint{Count: 2, Stops: [4]ui.GradientStop{
				{At: 1, Role: ui.PaintPrimary},
				{At: 0, Role: ui.PaintOnSurfaceVariant},
			}},
		},
		{name: "non-finite offset", paint: d3WordmarkGradient(), offset: math.NaN()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n := &ui.Node{Gradient: tc.paint, GradientOffset: tc.offset}
			if got := resolveGradient(n, testStyle); got != nil {
				t.Fatalf("resolveGradient returned %d stops for an invalid recipe", len(got))
			}
			if got := paintWordmarkAt(t, tc.paint, tc.offset); !bytes.Equal(solid.Pix, got.Pix) {
				t.Fatal("invalid recipe did not paint the solid accent path")
			}
		})
	}
}

func TestPaintWordmarkGradientSeparator(t *testing.T) {
	t.Parallel()
	paint := func(offset float64) *Canvas {
		t.Helper()
		c := newTestCanvas(t, 16, 1)
		n := &ui.Node{
			Kind:           ui.KindSeparator,
			Bounds:         ui.Rect{W: 16, H: 1},
			Gradient:       d3WordmarkGradient(),
			GradientOffset: offset,
		}
		if err := paintNode(c, n, nil, testStyle, testStyle.Size); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if bytes.Equal(paint(0).Pix, paint(0.45).Pix) {
		t.Fatal("separator offset 0 and 0.45 painted the same raster")
	}
}

func TestIconTonePicksTheAccent(t *testing.T) {
	style := testStyle
	style.Foreground = Color{R: 255, G: 255, B: 255, A: 255}
	style.Accent = Color{R: 255, G: 0, B: 0, A: 255}

	paint := func(tone ui.Tone) Color {
		c := newTestCanvas(t, 32, 32)
		n := &ui.Node{Kind: ui.KindIcon, Icon: "settings", IconSize: 20, Tone: tone,
			Bounds: ui.Rect{W: 32, H: 32}}
		if err := paintIcon(c, n, NewTextRenderer(mustTestFace(t)), style); err != nil {
			t.Fatalf("paint: %v", err)
		}
		return brightestPixel(t, c)
	}

	if got := paint(ui.ToneAccent); got.R == got.G {
		t.Fatalf("accent icon painted neutral: %v", got)
	}
	if got := paint(ui.ToneNormal); got.R != got.G || got.G != got.B {
		t.Fatalf("normal icon is no longer the foreground: %v", got)
	}
}

func TestFilletPaintsBarColourOutsideTheBody(t *testing.T) {
	style := testStyle
	style.AttachEdge = "top"
	style.JointLeft, style.JointRight = 8, 8
	style.FilletFill = Color{R: 0, G: 0, B: 255, A: 255}
	style.Body = ui.Rect{X: 8, Y: 0, W: 100, H: 60}

	c := newTestCanvas(t, 116, 60)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatalf("paint: %v", err)
	}

	if got := pixelAt(t, c, 0, 0); got.B == 0 || got.R != 0 || got.G != 0 {
		t.Fatalf("top-left corner = %v, want blue fillet coverage", got)
	}
	if got := pixelAt(t, c, 0, 8); got.A != 0 {
		t.Fatalf("row 8 outside the body = %v, want transparent", got)
	}
	partial := false
	for y := 0; y < style.JointLeft; y++ {
		for x := 0; x < style.Body.X; x++ {
			a := pixelAt(t, c, x, y).A
			partial = partial || (a > 0 && a < 255)
		}
	}
	if !partial {
		t.Fatal("final silhouette erased every partial-alpha fillet pixel")
	}
}

func TestZeroFilletLeavesTheSurfaceUnchanged(t *testing.T) {
	style := testStyle
	style.AttachEdge = "top"
	style.Body = ui.Rect{X: 8, Y: 0, W: 100, H: 60}

	c := newTestCanvas(t, 116, 60)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatalf("paint: %v", err)
	}
	if got := pixelAt(t, c, 0, 0); got.A != 0 {
		t.Fatalf("corner = %v, want transparent with no fillet", got)
	}
}

func brightestPixel(t *testing.T, c *Canvas) Color {
	t.Helper()
	var best Color
	var score int
	for y := 0; y < c.Height; y++ {
		for x := 0; x < c.Width; x++ {
			p := pixelAt(t, c, x, y)
			s := int(p.R) + int(p.G) + int(p.B)
			if s > score {
				score = s
				best = p
			}
		}
	}
	return best
}

func TestTextColorResolvesTheSubtleToken(t *testing.T) {
	style := Style{
		Foreground: Color{R: 1},
		Subtle:     Color{R: 2},
		Error:      Color{R: 3},
	}
	if got := textColor(style, ui.ToneSubtle); got != style.Subtle {
		t.Fatalf("subtle text colour = %v, want the muted token", got)
	}
	if got := textColor(style, ui.ToneNormal); got != style.Foreground {
		t.Fatalf("normal text colour = %v, want the foreground", got)
	}
}

// sysc-330. paintMenu drew every child with paintText, because until the
// picker arrived every child was a row of label text. A filter well is a
// child of a different kind, and drawing it as text would have left the
// search glyph, the well and the caret unpainted while layout still reserved
// the space for them — the same defect shape as a chip that measured as a
// button and painted as an empty pill.
func TestPaintMenuDrawsANestedFieldAsAField(t *testing.T) {
	c := newTestCanvas(t, 120, 60)
	fillRect(c, ui.Rect{W: 120, H: 60}, Color{R: 0, G: 0, B: 0, A: 0xff})

	menu := &ui.Node{
		Kind: ui.KindMenu, Text: "Inter Variable", Role: "combobox",
		Bounds: ui.Rect{X: 0, Y: 0, W: 120, H: 60},
		Children: []*ui.Node{
			// The well, carrying no selection of its own.
			{Kind: ui.KindTextField, Name: "Search", Bounds: ui.Rect{X: 0, Y: 20, W: 120, H: 20}},
			{Kind: ui.KindText, Text: "Inter Variable", Bounds: ui.Rect{X: 0, Y: 40, W: 120, H: 20}},
		},
	}
	if err := paintNode(c, menu, nil, testStyle, testStyle.Size); err != nil {
		t.Fatalf("paint menu trigger: %v", err)
	}
	if err := paintMenuPopup(c, menu, nil, testStyle, testStyle.Size); err != nil {
		t.Fatalf("paint menu popup: %v", err)
	}

	// paintTextField strokes a boundary around the well: the quiet outline
	// while idle, the strong one while edited. Nothing on the plain-text path
	// draws either token anywhere.
	found := false
	for x := range 120 {
		for y := 20; y < 40; y++ {
			if px := pixelAt(t, c, x, y); px == testStyle.Outline || px == testStyle.OutlineVariant {
				found = true
			}
		}
	}
	if !found {
		t.Error("the filter well drew no outline, so it was painted as text rather than as a field")
	}
}

func TestPaintMenuUsesStadiumShapeAndSelectedFill(t *testing.T) {
	n := &ui.Node{
		Kind: ui.KindMenu, Text: "Caffeine 15m", Width: 160, Height: 44,
		Shape: ui.ShapeStadium, State: ui.StateSelected, Fill: ui.FillAccent,
	}
	c := paintChromeNode(t, n, testStyle)
	x, y := fillPointOf(n)
	if got, want := pixelAt(t, c, x, y), testStyle.Roles[ui.PaintSecondaryContainer]; got != want {
		t.Fatalf("selected menu fill = %+v, want SecondaryContainer %+v", got, want)
	}
	if got := pixelAt(t, c, n.Bounds.X, n.Bounds.Y); got != testStyle.Background {
		t.Fatalf("stadium menu corner = %+v, want untouched background %+v", got, testStyle.Background)
	}
}

func TestPaintMenuKeepsMeasuredLabelAtFractionalScale(t *testing.T) {
	t.Parallel()

	style := testStyle
	style.Scale120 = 150 // Niri 1.25
	text := NewTextRenderer(mustTestFace(t))
	const padding = 18

	// A menu sized to its measured text should leave at least that many buffer
	// pixels inside the two padded edges. Find a fixed-font run that exercises
	// the rounding case instead of tying the test to one label's advance.
	var menu *ui.Node
	var measuredWidth int
	for count := 1; count <= 128; count++ {
		label := string(bytes.Repeat([]byte("a"), count))
		attrs := ui.TextAttrs{}
		width, height, err := text.Measure(label, SpecFor(style, attrs), false)
		if err != nil {
			t.Fatalf("measure %q: %v", label, err)
		}
		logicalWidth := style.Scale120.Logical(width)
		logicalHeight := style.Scale120.Logical(height)
		candidate := &ui.Node{
			Kind: ui.KindMenu, Text: label, Padding: padding,
			Bounds: ui.Rect{W: logicalWidth + 2*padding, H: logicalHeight + 2*padding},
		}
		field := style.Scale120.PhysicalRect(candidate.Bounds)
		pad := style.Scale120.Physical(padding)
		if field.W-2*pad < width {
			menu, measuredWidth = candidate, width
			break
		}
	}
	if menu == nil {
		t.Fatal("no test label exposed the rounded-padding loss")
	}

	field := style.Scale120.PhysicalRect(menu.Bounds)
	pad := style.Scale120.Physical(menu.Padding)
	actual := newTestCanvas(t, field.W+40, field.H+40)
	if err := paintMenu(actual, menu, text, style, style.Size); err != nil {
		t.Fatalf("paint menu: %v", err)
	}

	// Paint the same chrome with no label, then the full measured run at the
	// logical edge inset. This is the expected image when the menu honors the
	// measured width across fractional edge rounding.
	expected := newTestCanvas(t, field.W+40, field.H+40)
	blank := *menu
	blank.Text = ""
	if err := paintMenu(expected, &blank, nil, style, style.Size); err != nil {
		t.Fatalf("paint menu chrome: %v", err)
	}
	textBox := ui.Rect{
		X: style.Scale120.Physical(menu.Bounds.X + menu.Padding),
		Y: field.Y + pad,
		W: measuredWidth,
		H: max(field.H-2*pad, 0),
	}
	textBox = centreLine(textBox, text, style, menu)
	_, foreground := chromeFill(style, menu, style.containerHighest())
	if err := paintTextColor(expected, menu.Text, textBox, text, style,
		textSpec(style, menu), menu.Tabular, foreground, menu.Underline); err != nil {
		t.Fatalf("paint expected label: %v", err)
	}
	if !bytes.Equal(actual.Pix, expected.Pix) {
		t.Fatal("painted menu label differs from the full measured text")
	}
}

func TestPaintMenuPopupOverlaysFollowingContent(t *testing.T) {
	t.Parallel()
	const width, height = 140, 80
	c := newTestCanvas(t, width, height)
	style := testStyle
	style.Body = ui.Rect{W: width, H: height}
	text := NewTextRenderer(mustTestFace(t))
	menu := &ui.Node{
		Kind: ui.KindMenu, Text: "Theme", Padding: 4,
		Bounds: ui.Rect{X: 8, Y: 8, W: 120, H: 24},
		Children: []*ui.Node{{Kind: ui.KindText, Text: "Option",
			Bounds: ui.Rect{X: 8, Y: 32, W: 120, H: 24}}},
	}
	cover := &ui.Node{Kind: ui.KindMeter, Value: 1,
		Bounds: ui.Rect{X: 8, Y: 32, W: 120, H: 24}}
	root := &ui.Node{Kind: ui.KindColumn, Bounds: style.Body, Children: []*ui.Node{menu, cover}}
	if err := Paint(c, root, text, style); err != nil {
		t.Fatalf("paint open menu: %v", err)
	}
	if got, want := pixelAt(t, c, 100, 40), style.containerHighest(); got != want {
		t.Fatalf("popup over following content = %+v, want menu surface %+v", got, want)
	}
}

// A menu given a column to fill has the fill, the radius and the left-aligned
// text of a text field, so without a mark only a press tells them apart. The
// mark appears where there is room and is withheld where the box hugs its
// label, which is what keeps every dropdown that hugs looking as it does.
func TestMenuChevronAppearsOnlyWhereThereIsRoom(t *testing.T) {
	t.Parallel()
	const label, icon = 100, 24
	room := icon + 2*menuChevronInset

	wide := &ui.Node{Kind: ui.KindMenu, Bounds: ui.Rect{X: 5, Y: 7, W: label + room, H: 32}}
	box, ok := menuChevronBox(wide, label, icon)
	if !ok {
		t.Fatal("a menu with exactly the room for the mark withheld it")
	}
	if box.W != icon || box.H != icon {
		t.Errorf("mark is %dx%d, want %d square", box.W, box.H, icon)
	}
	if want := 5 + label + room - icon - menuChevronInset; box.X != want {
		t.Errorf("mark x = %d, want %d: it sits at the trailing edge", box.X, want)
	}
	if want := 7 + (32-icon)/2; box.Y != want {
		t.Errorf("mark y = %d, want %d: it sits on the midline", box.Y, want)
	}

	snug := &ui.Node{Kind: ui.KindMenu, Bounds: ui.Rect{W: label + room - 1, H: 32}}
	if _, ok := menuChevronBox(snug, label, icon); ok {
		t.Error("a menu one pixel short of the room drew the mark over its own label")
	}

	// An open menu measures its head from the first row, not from the whole
	// box, or the mark would sink into the list below it.
	open := &ui.Node{
		Kind: ui.KindMenu, Bounds: ui.Rect{W: label + room, H: 400},
		Children: []*ui.Node{{Kind: ui.KindText, Bounds: ui.Rect{Y: 32, W: 100, H: 20}}},
	}
	box, ok = menuChevronBox(open, label, icon)
	if !ok {
		t.Fatal("an open menu withheld the mark")
	}
	if want := (32 - icon) / 2; box.Y != want {
		t.Errorf("mark y = %d, want %d: it must stay on the head, not the list", box.Y, want)
	}

	// A menu shorter than the glyph shrinks it rather than overflowing.
	short := &ui.Node{Kind: ui.KindMenu, Bounds: ui.Rect{W: label + room, H: 16}}
	if box, ok := menuChevronBox(short, label, icon); !ok || box.H != 16 {
		t.Errorf("short menu mark = %+v ok=%v, want it clamped to the box height", box, ok)
	}
}

func TestPaintMenuHonorsRoundedFieldPadding(t *testing.T) {
	t.Parallel()
	const x, y, padding = 8, 8, 12
	c := newTestCanvas(t, 160, 96)
	r := NewTextRenderer(mustTestFace(t))
	n := &ui.Node{
		Kind: ui.KindMenu, Text: "All windows", Padding: padding,
		Bounds: ui.Rect{X: x, Y: y, W: 144, H: 72},
		Children: []*ui.Node{{Kind: ui.KindText, Text: "All windows",
			Bounds: ui.Rect{X: x, Y: y + 44, W: 144, H: 28}}},
	}
	if err := paintNode(c, n, r, testStyle, testStyle.Size); err != nil {
		t.Fatalf("paint menu trigger: %v", err)
	}
	if err := paintMenuPopup(c, n, r, testStyle, testStyle.Size); err != nil {
		t.Fatalf("paint menu popup: %v", err)
	}
	surface := testStyle.containerHighest()
	for _, region := range []ui.Rect{
		{X: x + 7, Y: y + 7, W: padding - 7, H: 30},
		{X: x + 7, Y: y + 51, W: padding - 7, H: 18},
	} {
		for px := region.X; px < region.X+region.W; px++ {
			for py := region.Y; py < region.Y+region.H; py++ {
				if got := pixelAt(t, c, px, py); got != surface {
					t.Fatalf("menu text entered rounded inset at (%d,%d): got %+v, surface %+v", px, py, got, surface)
				}
			}
		}
	}
	found := false
	for px := x + padding; px < x+64; px++ {
		for py := y + 7; py < y+33; py++ {
			if pixelAt(t, c, px, py) != surface {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("menu label was not painted inside its padded text area")
	}
	optionFound := false
	for px := x + padding; px < x+64; px++ {
		for py := y + 51; py < y+69; py++ {
			if pixelAt(t, c, px, py) != surface {
				optionFound = true
			}
		}
	}
	if !optionFound {
		t.Fatal("menu option was not painted inside its padded text area")
	}
}

func TestMenuChevronHonorsRoundedFieldPadding(t *testing.T) {
	t.Parallel()
	const x, padding, label, icon = 5, 10, 44, 18
	width := label + icon + 2*menuChevronInset + 2*padding
	n := &ui.Node{Kind: ui.KindMenu, Padding: padding, Bounds: ui.Rect{X: x, W: width, H: 32}}
	box, ok := menuChevronBox(n, label, icon)
	if !ok {
		t.Fatal("menu with room for a padded label and chevron withheld the chevron")
	}
	if want := x + width - icon - menuChevronInset - padding; box.X != want {
		t.Errorf("chevron x = %d, want %d after the right text inset", box.X, want)
	}
}

func TestMenuUsesSemanticContainerSurface(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 120, 64)
	menu := &ui.Node{
		Kind: ui.KindMenu, Text: "All windows", Padding: 8,
		Bounds: ui.Rect{X: 8, Y: 8, W: 104, H: 40},
	}
	if err := paintNode(c, menu, nil, testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got, want := pixelAt(t, c, 60, 28), testStyle.containerHighest(); got != want {
		t.Fatalf("menu surface = %+v, want semantic container surface %+v", got, want)
	}
}

func TestPaintNodeStrokeRimsCapsulesAndButtons(t *testing.T) {
	t.Parallel()

	for _, kind := range []ui.Kind{ui.KindCapsule, ui.KindButton} {
		c := newTestCanvas(t, 100, 80)
		style := capsuleStyle()
		style.Body = ui.Rect{X: 8, Y: 8, W: 84, H: 64}
		n := &ui.Node{Kind: kind, Stroke: 2, StrokeFill: ui.FillOutline, Bounds: style.Body}
		if kind == ui.KindButton {
			n.Text = "Go"
		}
		root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{n}}
		if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
			t.Fatal(err)
		}
		want := style.outline()
		// The ring mask antialiases both edges, so the outermost pixel is a
		// near-full blend of the stroke over the fill, not the pure token.
		got := pixelAt(t, c, 8, 40)
		if diff := max(abs(int(got.R)-int(want.R)), abs(int(got.G)-int(want.G)), abs(int(got.B)-int(want.B))); diff > 4 {
			t.Fatalf("%v rim = %+v, want near the stroke fill %+v", kind, got, want)
		}
		if got := pixelAt(t, c, 50, 40); got == want {
			t.Fatalf("%v interior picked up the stroke colour", kind)
		}
	}
}

func TestToneColorSelectsThresholdRoles(t *testing.T) {
	for _, tc := range []struct {
		tone ui.Tone
		want Color
	}{
		{ui.ToneNormal, testStyle.Accent},
		{ui.ToneActivity, testStyle.Tertiary},
		{ui.ToneWarning, testStyle.Warning},
		{ui.ToneError, testStyle.Error},
	} {
		if got := toneColor(testStyle, tc.tone, testStyle.Accent); got != tc.want {
			t.Errorf("toneColor(%d) = %v, want %v", tc.tone, got, tc.want)
		}
	}
	if got := textColor(testStyle, ui.ToneActivity); got != testStyle.Tertiary {
		t.Errorf("activity text = %v, want Tertiary", got)
	}
	if got := textColor(testStyle, ui.ToneWarning); got != testStyle.Warning {
		t.Errorf("warning text = %v, want Warning", got)
	}
}

func TestSchedulePaintDrawsTheCurrentTimeMarker(t *testing.T) {
	zone := time.UTC
	start := time.Date(2026, 9, 14, 0, 0, 0, 0, zone)
	node := &ui.Node{
		Kind: ui.KindScheduleGrid, Bounds: ui.Rect{W: 500, H: 400},
		Schedule:         &ui.ScheduleLayout{Start: start, Now: start.Add(12 * time.Hour), Zone: zone, Days: 1},
		ScheduleGeometry: ui.ScheduleGeometry{AxisWidth: 48, HeaderHeight: 30, TimelineY: 50, TimelineH: 300, ColumnWidth: 452, Days: 1},
	}
	c := newTestCanvas(t, 500, 400)
	if err := paintNode(c, node, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 60, 200); got != testStyle.Accent {
		t.Fatalf("current-time marker pixel = %+v, want accent %+v", got, testStyle.Accent)
	}
}

func TestSourceCalendarColorOnlyTintsEventRim(t *testing.T) {
	c := newTestCanvas(t, 100, 64)
	style := capsuleStyle()
	style.Body = ui.Rect{X: 0, Y: 0, W: 100, H: 64}
	marker := Color{R: 0xe8, G: 0x32, B: 0x10, A: 0xff}
	n := &ui.Node{Kind: ui.KindButton, Text: "Event", Stroke: 2, StrokeFill: ui.FillAccent, StrokeColor: "#e83210", Bounds: ui.Rect{X: 10, Y: 10, W: 80, H: 44}}
	if err := paintChrome(c, n, NewTextRenderer(mustTestFace(t)), style, style.Size, style.Background, 12); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 10, 32); got != marker {
		t.Fatalf("event rim = %+v, want source marker %+v", got, marker)
	}
	if got := pixelAt(t, c, 50, 32); got == marker {
		t.Fatalf("event surface uses source color: %+v", got)
	}
}

// The centre pill's hairline is the quiet boundary, not the focus outline.
func TestPaintStrokeInOutlineVariantUsesTheQuietBoundary(t *testing.T) {
	t.Parallel()
	c := newTestCanvas(t, 100, 80)
	style := capsuleStyle()
	style.OutlineVariant = Color{R: 0x20, G: 0xa0, B: 0x40, A: 0xff}
	style.Body = ui.Rect{X: 8, Y: 8, W: 84, H: 64}
	n := &ui.Node{Kind: ui.KindCapsule, Stroke: 2, StrokeFill: ui.FillOutlineVariant, Bounds: style.Body}
	root := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{n}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	want := style.OutlineVariant
	got := pixelAt(t, c, 8, 40)
	if diff := max(abs(int(got.R)-int(want.R)), abs(int(got.G)-int(want.G)), abs(int(got.B)-int(want.B))); diff > 4 {
		t.Fatalf("rim = %+v, want near outline_variant %+v", got, want)
	}
	// As a fill it paints nothing of its own; the capsule keeps its surface.
	if got := pixelAt(t, c, 50, 40); got == want {
		t.Fatal("interior picked up the stroke colour")
	}
}

// TestAttachedBarPaintsEndFillets: a bar attached along its edge is square at
// every corner and curves into the screen's sides with concave wedges past its
// far edge, mirrored at the right end and for the lower edge.
func TestAttachedBarPaintsEndFillets(t *testing.T) {
	for _, tc := range []struct {
		edge string
		body ui.Rect
		// row maps a distance out from the far edge to a canvas row.
		row func(int) int
		// near is a row inside the body on the attached edge.
		near int
	}{
		{"top", ui.Rect{W: 200, H: 40}, func(i int) int { return 40 + i }, 0},
		{"bottom", ui.Rect{Y: 12, W: 200, H: 40}, func(i int) int { return 11 - i }, 51},
	} {
		style := testStyle
		style.Radius = 12
		style.AttachEdge = tc.edge
		style.EdgeFillet, style.EdgeLeft, style.EdgeRight = 12, true, true
		style.Body = tc.body
		c := newTestCanvas(t, 200, 52)
		if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
			t.Fatalf("%s: paint: %v", tc.edge, err)
		}
		root := style.rootFill()
		for _, x := range []int{0, 199} {
			mirror := func(dx int) int {
				if x == 0 {
					return dx
				}
				return 199 - dx
			}
			if got := pixelAt(t, c, x, tc.near); got != root {
				t.Errorf("%s x=%d: attached corner = %v, want square root %v", tc.edge, x, got, root)
			}
			if got := pixelAt(t, c, x, tc.row(-1)); got != root {
				t.Errorf("%s x=%d: far corner = %v, want square root %v", tc.edge, x, got, root)
			}
			if got := pixelAt(t, c, mirror(0), tc.row(0)); got != root {
				t.Errorf("%s x=%d: wedge root = %v, want %v", tc.edge, x, got, root)
			}
			if got := pixelAt(t, c, mirror(1), tc.row(1)); got.A < 0xf0 {
				t.Errorf("%s x=%d: wedge near its root = %v, want near full coverage", tc.edge, x, got)
			}
			if got := pixelAt(t, c, mirror(11), tc.row(11)); got.A != 0 {
				t.Errorf("%s x=%d: wedge tip = %v, want transparent", tc.edge, x, got)
			}
		}
		if got := pixelAt(t, c, 100, tc.row(0)); got.A != 0 {
			t.Errorf("%s: mid overhang = %v, want transparent", tc.edge, got)
		}
	}
}

// A translucent attached bar is one even ground: the band along its attached
// edge must not be blended twice.
func TestTranslucentAttachedBarHasNoDenserBand(t *testing.T) {
	style := testStyle
	style.Radius = 12
	style.Background.A = 0xa6
	style.AttachEdge = "top"
	style.EdgeFillet, style.EdgeLeft, style.EdgeRight = 12, true, true
	style.Body = ui.Rect{W: 200, H: 40}
	c := newTestCanvas(t, 200, 52)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	centre := pixelAt(t, c, 100, 20)
	if centre.A == 0xff || centre.A == 0 {
		t.Fatalf("centre alpha %#x, want translucent", centre.A)
	}
	for _, p := range [][2]int{{0, 0}, {100, 2}, {199, 0}, {0, 39}} {
		if got := pixelAt(t, c, p[0], p[1]); got != centre {
			t.Errorf("(%d,%d) = %v, want the centre's %v", p[0], p[1], got, centre)
		}
	}
}

// TestJointsPaintAtTheirOwnWidths: each side's joint is its own radius, and a
// flush side paints no joint but curves into the screen past its far corner.
func TestJointsPaintAtTheirOwnWidths(t *testing.T) {
	style := testStyle
	style.Radius = 12
	style.AttachEdge = "top"
	style.FilletFill = Color{B: 255, A: 255}
	style.JointLeft, style.JointRight = 12, 5
	style.Body = ui.Rect{X: 12, W: 100, H: 60}
	c := newTestCanvas(t, 117, 60)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	// Row 0 beside the body: the wedge reaches its full width on each side.
	if got := pixelAt(t, c, 0, 0); got.A == 0 {
		t.Errorf("left joint does not reach 12 px: %v", got)
	}
	if got := pixelAt(t, c, 116, 0); got.A == 0 {
		t.Errorf("right joint does not reach 5 px: %v", got)
	}
	if got := pixelAt(t, c, 0, 11); got.A != 0 {
		t.Errorf("left joint tip = %v, want transparent", got)
	}
	if got := pixelAt(t, c, 116, 4); got.A != 0 {
		t.Errorf("right joint tip = %v, want transparent", got)
	}

	flush := testStyle
	flush.Radius = 12
	flush.AttachEdge = "top"
	flush.FilletFill = Color{B: 255, A: 255}
	flush.JointLeft = 12
	flush.EdgeFillet, flush.EdgeRight = 12, true
	flush.Body = ui.Rect{X: 12, W: 100, H: 60}
	c = newTestCanvas(t, 112, 72)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), flush); err != nil {
		t.Fatal(err)
	}
	root := flush.rootFill()
	if got := pixelAt(t, c, 111, 59); got != root {
		t.Errorf("flush far corner = %v, want square root %v", got, root)
	}
	if got := pixelAt(t, c, 12, 59); got == root {
		t.Error("the far corner away from the screen edge lost its rounding")
	}
	if got := pixelAt(t, c, 111, 60); got != root {
		t.Errorf("screen-edge wedge root = %v, want %v", got, root)
	}
	if got := pixelAt(t, c, 100, 71); got.A != 0 {
		t.Errorf("screen-edge wedge tip = %v, want transparent", got)
	}
}

// A translucent attached panel keeps its rounded far corners yet fills its
// squared attached edge in the same pass: no denser band along it.
func TestTranslucentAttachedPanelHasNoDenserBand(t *testing.T) {
	style := testStyle
	style.Radius = 12
	style.Background.A = 0xa6
	style.AttachEdge = "top"
	style.Body = ui.Rect{W: 100, H: 60}
	c := newTestCanvas(t, 100, 60)
	if err := Paint(c, &ui.Node{Kind: ui.KindColumn}, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	centre := pixelAt(t, c, 50, 30)
	for _, p := range [][2]int{{0, 0}, {50, 3}, {99, 0}} {
		if got := pixelAt(t, c, p[0], p[1]); got != centre {
			t.Errorf("(%d,%d) = %v, want the centre's %v", p[0], p[1], got, centre)
		}
	}
	if got := pixelAt(t, c, 0, 59); got.A != 0 {
		t.Errorf("far corner = %v, want rounded away", got)
	}
}

// A lane card is a drop zone with a fill; without chrome it would be an
// invisible region and the heading inside it would float on the page.
func TestDropZoneWithAFillPaintsItsCard(t *testing.T) {
	t.Parallel()
	zone := func(fill ui.Fill) []byte {
		return paintStackToStyle(t, testStyle, &ui.Node{Kind: ui.KindDropZone, Fill: fill, Bounds: ui.Rect{W: 20, H: 20}})
	}
	if bytes.Equal(zone(ui.FillContainerHigh), zone(ui.FillNone)) {
		t.Fatal("a filled drop zone painted nothing")
	}
}

func TestDropZonePaintsTrackOnlyWhenActive(t *testing.T) {
	t.Parallel()

	for _, active := range []bool{false, true} {
		t.Run(map[bool]string{false: "idle", true: "active"}[active], func(t *testing.T) {
			c := newTestCanvas(t, 36, 20)
			zone := &ui.Node{
				Kind: ui.KindDropZone, Height: 3, DropActive: active,
				Bounds: ui.Rect{X: 4, Y: 8, W: 24, H: 3},
			}
			if err := paintNode(c, zone, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
				t.Fatal(err)
			}
			want := Color{}
			if active {
				want = testStyle.Track
			}
			for y := 8; y < 11; y++ {
				if got := pixelAt(t, c, 12, y); got != want {
					t.Errorf("pixel at drop gap y=%d = %+v, want %+v", y, got, want)
				}
			}
			for _, y := range []int{7, 11} {
				if got := pixelAt(t, c, 12, y); got != (Color{}) {
					t.Errorf("pixel outside drop gap y=%d = %+v, want transparent", y, got)
				}
			}
		})
	}
}

func TestActiveFilledDropZoneKeepsCardAndChildren(t *testing.T) {
	t.Parallel()

	c := newTestCanvas(t, 24, 24)
	zone := &ui.Node{
		Kind: ui.KindDropZone, Fill: ui.FillContainerHigh, DropActive: true,
		Bounds: ui.Rect{W: 24, H: 24},
		Children: []*ui.Node{{
			Kind: ui.KindCapsule, Fill: ui.FillError, Bounds: ui.Rect{X: 8, Y: 8, W: 8, H: 8},
		}},
	}
	if err := paintNode(c, zone, NewTextRenderer(mustTestFace(t)), testStyle, testStyle.Size); err != nil {
		t.Fatal(err)
	}
	if got := pixelAt(t, c, 12, 5); got != testStyle.Capsule {
		t.Errorf("card pixel = %+v, want card fill %+v", got, testStyle.Capsule)
	}
	if got := pixelAt(t, c, 12, 12); got != testStyle.Error {
		t.Errorf("child pixel = %+v, want child fill %+v", got, testStyle.Error)
	}
	got := pixelAt(t, c, 12, 0)
	nearAccent := func(channel, accent uint8) bool {
		return math.Abs(float64(int(channel)-int(accent))) <= 4
	}
	if !nearAccent(got.R, testStyle.Accent.R) || !nearAccent(got.G, testStyle.Accent.G) ||
		!nearAccent(got.B, testStyle.Accent.B) || !nearAccent(got.A, testStyle.Accent.A) {
		t.Errorf("active edge = %+v, want accent %+v within antialiasing tolerance", got, testStyle.Accent)
	}
}

func TestNotePapersAreDistinctAndFixed(t *testing.T) {
	fills := []ui.Fill{ui.FillNoteSun, ui.FillNoteMint, ui.FillNoteSky, ui.FillNoteRose, ui.FillNoteLilac}
	seen := map[Color]bool{}
	toTheme := func(c Color) theme.Color { return theme.Color{R: c.R, G: c.G, B: c.B, A: c.A} }
	for _, f := range fills {
		paper, ink, ok := PaperPair(f)
		if !ok {
			t.Fatalf("fill %d has no paper", f)
		}
		if seen[paper] {
			t.Errorf("fill %d repeats paper %v", f, paper)
		}
		seen[paper] = true
		if r := theme.ContrastRatio(toTheme(ink), toTheme(paper)); r < 7 {
			t.Errorf("fill %d ink contrast %.2f:1, want >= 7:1", f, r)
		}
	}
	if _, _, ok := PaperPair(ui.FillAccent); ok {
		t.Error("accent is not a paper")
	}
}

func TestWithPaperRepaintsTheRootAndItsControls(t *testing.T) {
	base := Style{Background: Color{R: 20, G: 20, B: 24, A: 255}, Foreground: Color{R: 230, G: 230, B: 230, A: 255}, SurfaceOpacity: 166}
	got := base.WithPaper(ui.FillNoteSun)
	paper, ink, _ := PaperPair(ui.FillNoteSun)
	if got.RootFill() != paper || got.Foreground != ink {
		t.Fatalf("root %v fg %v, want %v %v", got.RootFill(), got.Foreground, paper, ink)
	}
	if got.Capsule == paper || got.Capsule.A != 255 {
		t.Errorf("field well %v must be a darker opaque paper", got.Capsule)
	}
	if !reflect.DeepEqual(base.WithPaper(ui.FillAccent), base) {
		t.Error("a non-paper fill must leave the style unchanged")
	}
}

func TestMultilineFieldIsARoundedRectNotAStadium(t *testing.T) {
	r := NewTextRenderer(mustTestFace(t))
	pix := make([]byte, 200*200*4)
	c, _ := NewCanvas(pix, 200, 200, 200*4)
	n := &ui.Node{Kind: ui.KindTextField, Multiline: true, Bounds: ui.Rect{W: 200, H: 200}}
	style := testStyle
	style.Capsule = Color{R: 200, G: 0, B: 0, A: 255}
	if err := paintTextField(c, n, r, style, 14); err != nil {
		t.Fatal(err)
	}
	// A 200x200 stadium is a circle, so (20,20) lies outside it; a 12px
	// rounded rect covers it.
	if a := pix[(20*200+20)*4+3]; a == 0 {
		t.Fatal("multiline field painted as a stadium")
	}
}

func TestNoteFillsPaintTheirPaper(t *testing.T) {
	for _, f := range []ui.Fill{ui.FillNoteSun, ui.FillNoteMint, ui.FillNoteSky, ui.FillNoteRose, ui.FillNoteLilac} {
		bg, fg := fillPair(testStyle, f, testStyle.Capsule)
		paper, ink, _ := PaperPair(f)
		if bg != paper || fg != ink {
			t.Errorf("fill %d paints %v/%v, want paper %v/%v", f, bg, fg, paper, ink)
		}
	}
}

func TestPaperKeepsSubtleAndErrorTextReadable(t *testing.T) {
	toTheme := func(c Color) theme.Color { return theme.Color{R: c.R, G: c.G, B: c.B, A: c.A} }
	pale := Style{Subtle: Color{R: 0xC4, G: 0xC6, B: 0xD0, A: 0xFF}, Error: Color{R: 0xFF, G: 0xB4, B: 0xAB, A: 0xFF}}
	for _, f := range []ui.Fill{ui.FillNoteSun, ui.FillNoteMint, ui.FillNoteSky, ui.FillNoteRose, ui.FillNoteLilac} {
		s := pale.WithPaper(f)
		paper, _, _ := PaperPair(f)
		for name, c := range map[string]Color{"subtle": s.Subtle, "error": s.Error} {
			if r := theme.ContrastRatio(toTheme(c), toTheme(paper)); r < theme.TextRatio(false) {
				t.Errorf("fill %d %s text %.2f:1 on paper, want >= %.1f:1", f, name, r, theme.TextRatio(false))
			}
		}
	}
}

func TestFieldRadiusKeepsMultilineCornersOffTheStadium(t *testing.T) {
	scale := ui.ScaleUnit
	search := &ui.Node{Kind: ui.KindTextField}
	if got := FieldRadius(search, ui.Rect{W: 192, H: 44}, scale); got != 22 {
		t.Errorf("single-line radius = %d, want the 22px stadium", got)
	}
	// The Notes body: a 432x420 stadium is a 210px circle drawn over the text.
	body := &ui.Node{Kind: ui.KindTextField, Multiline: true}
	if got := FieldRadius(body, ui.Rect{W: 432, H: 420}, scale); got != multilineFieldRadius {
		t.Errorf("multiline radius = %d, want %d", got, multilineFieldRadius)
	}
}

func TestSideSurfaceShapeMatchesBlurCoverage(t *testing.T) {
	text := NewTextRenderer(mustTestFace(t))
	for _, edge := range []string{"left", "right"} {
		for _, scale := range []ui.Scale120{120, 150} {
			for _, fillets := range []bool{false, true} {
				body := ui.Rect{X: 20, Y: 20, W: 40, H: 100}
				style := Style{
					Size: 12, Scale120: scale, Body: body, AttachEdge: edge,
					Background: Color{R: 20, G: 30, B: 40, A: 255},
					FilletFill: Color{R: 20, G: 30, B: 40, A: 255},
				}
				if fillets {
					style.JointLeft, style.JointRight = 8, 5
					style.EdgeFillet, style.EdgeLeft, style.EdgeRight = 10, true, true
				} else {
					style.Radius = 12
				}
				w, h := scale.Physical(80), scale.Physical(140)
				canvas := newTestCanvas(t, w, h)
				if err := Paint(canvas, &ui.Node{Kind: ui.KindRow}, text, style); err != nil {
					t.Fatal(err)
				}
				physical := scale.PhysicalRect(body)
				blur := ui.BlurStrips(ui.SurfaceShape{
					Body: physical, Radius: scale.Physical(style.Radius), AttachEdge: edge,
					JointLeft: scale.Physical(style.JointLeft), JointRight: scale.Physical(style.JointRight),
					EdgeFillet: scale.Physical(style.EdgeFillet), EdgeLeft: style.EdgeLeft, EdgeRight: style.EdgeRight,
				})
				alpha := func(x, y int) byte { return canvas.Pix[y*canvas.Stride+x*4+3] }
				for _, strip := range blur {
					for y := strip.Y; y < strip.Y+strip.H; y++ {
						for x := strip.X; x < strip.X+strip.W; x++ {
							if alpha(x, y) == 0 {
								t.Fatalf("%s scale %d fillets=%v: blurred pixel (%d,%d) is transparent", edge, scale, fillets, x, y)
							}
						}
					}
				}
				far := physical.X + physical.W + 1
				if edge == "right" {
					far = physical.X - 2
				}
				if got := alpha(far, physical.Y+physical.H/2); got != 0 {
					t.Errorf("%s scale %d fillets=%v: mid-overhang alpha %d", edge, scale, fillets, got)
				}
			}
		}
	}
}

func TestScrimFadeDarkensOneEdgeAndLeavesTheOtherClear(t *testing.T) {
	t.Parallel()
	style := testStyle
	style.Scrim = Color{A: 0xff}
	style.ContainerHighest = Color{R: 200, G: 200, B: 200, A: 0xff}
	lum := func(pix []byte, x int) int {
		i := 10*20*4 + x*4 // middle row of the 20x20 canvas
		return int(pix[i]) + int(pix[i+1]) + int(pix[i+2])
	}
	for _, tc := range []struct {
		name        string
		fill        ui.Fill
		dark, clear int
	}{
		{"leading", ui.FillScrimFadeLeading, 2, 17},
		{"trailing", ui.FillScrimFadeTrailing, 17, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bright := &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillContainerHighest, Shape: ui.ShapeSmall, Bounds: ui.Rect{W: 20, H: 20}}
			fade := &ui.Node{Kind: ui.KindCapsule, Fill: tc.fill, Shape: ui.ShapeSmall, Bounds: ui.Rect{W: 20, H: 20}}
			with := paintStackToStyle(t, style, bright, fade)
			without := paintStackToStyle(t, style, bright)
			if lum(with, tc.dark) >= lum(without, tc.dark) {
				t.Errorf("dark edge x=%d not darkened: %d vs %d", tc.dark, lum(with, tc.dark), lum(without, tc.dark))
			}
			if lum(with, tc.clear) != lum(without, tc.clear) {
				t.Errorf("clear edge x=%d changed: %d vs %d", tc.clear, lum(with, tc.clear), lum(without, tc.clear))
			}
		})
	}
}

// A bare button leaves the surface under it as its chrome: at rest it paints
// no base, so a bar pill shows through, while hover still answers the pointer.
func TestBareButtonPaintsNoRestingBase(t *testing.T) {
	t.Parallel()
	for _, mode := range compositionModes() {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			style := mode.style
			xOf := func(n *ui.Node) int { x, _ := fillPointOf(n); return x }
			yOf := func(n *ui.Node) int { _, y := fillPointOf(n); return y }
			based := &ui.Node{Kind: ui.KindButton, Text: "Open", Height: 40, Width: 120, Padding: 12}
			c := paintChromeNode(t, based, style)
			if got := pixelAt(t, c, xOf(based), yOf(based)); got != style.containerHighest() {
				t.Errorf("unbared fill = %+v, want the resting base %+v", got, style.containerHighest())
			}

			bare := &ui.Node{Kind: ui.KindButton, Text: "Open", Height: 40, Width: 120, Padding: 12, Bare: true}
			c = paintChromeNode(t, bare, style)
			if got := pixelAt(t, c, xOf(bare), yOf(bare)); got != style.Background {
				t.Errorf("bare fill = %+v, want the surface %+v", got, style.Background)
			}

			hovered := &ui.Node{Kind: ui.KindButton, Text: "Open", Height: 40, Width: 120, Padding: 12, Bare: true, State: ui.StateHovered}
			c = paintChromeNode(t, hovered, style)
			if got := pixelAt(t, c, xOf(hovered), yOf(hovered)); got == style.Background {
				t.Error("hovered bare button painted no state layer")
			}
		})
	}
}

func TestPointerSlotsKeepFixedChromeDimensions(t *testing.T) {
	for _, size := range []int{19, 24} {
		for _, side := range []bool{false, true} {
			n := &ui.Node{Kind: ui.KindCapsule, Width: size, Height: size,
				Shape: ui.ShapeStadium, Fill: ui.FillAccent}
			if side {
				n.MinHeight = size + 10
			} else {
				n.MinWidth = size + 10
			}
			c := paintChromeNode(t, n, testStyle)
			cx, cy := centreOf(n)
			start, end := n.Bounds.X, n.Bounds.X+n.Bounds.W
			if side {
				start, end = n.Bounds.Y, n.Bounds.Y+n.Bounds.H
			}
			painted := 0
			for p := start; p < end; p++ {
				x, y := p, cy
				if side {
					x, y = cx, p
				}
				if pixelAt(t, c, x, y) != testStyle.Background {
					painted++
				}
			}
			if painted != size {
				t.Errorf("size %d side %v: slot painted %d px, want fixed chrome size", size, side, painted)
			}
		}
	}
}

// A Material menu sheet sits on SurfaceContainer, and its padding above the
// first row paints as sheet.
func TestPaintMenuSheetUsesSurfaceContainer(t *testing.T) {
	t.Parallel()
	const width, height = 140, 100
	c := newTestCanvas(t, width, height)
	style := testStyle
	style.Body = ui.Rect{W: width, H: height}
	sheet := Color{R: 41, G: 44, B: 52, A: 255}
	style.Roles[ui.PaintSurfaceContainer] = sheet
	menu := &ui.Node{
		Kind: ui.KindMenu, Text: "Theme", Padding: 4, ItemHeight: 48,
		Bounds: ui.Rect{X: 8, Y: 8, W: 120, H: 24},
		Children: []*ui.Node{{Kind: ui.KindText, Text: "Option",
			Bounds: ui.Rect{X: 8, Y: 32 + ui.MenuSheetPadding, W: 120, H: 48}}},
	}
	root := &ui.Node{Kind: ui.KindColumn, Bounds: style.Body, Children: []*ui.Node{menu}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{34, 90} {
		if got := pixelAt(t, c, 120, y); got != sheet {
			t.Fatalf("sheet at y=%d = %+v, want SurfaceContainer %+v", y, got, sheet)
		}
	}
}

// An open list floats over the panel: the scroll viewport holding its trigger
// does not cut it off, as it does not stop the list taking presses.
func TestPaintMenuPopupEscapesItsScrollViewport(t *testing.T) {
	t.Parallel()
	const width, height = 140, 120
	c := newTestCanvas(t, width, height)
	style := testStyle
	style.Body = ui.Rect{W: width, H: height}
	menu := &ui.Node{
		Kind: ui.KindMenu, Text: "Theme", Padding: 4, ItemHeight: 48,
		Bounds: ui.Rect{X: 8, Y: 8, W: 120, H: 24},
		Children: []*ui.Node{{Kind: ui.KindText, Text: "Option",
			Bounds: ui.Rect{X: 8, Y: 32 + ui.MenuSheetPadding, W: 120, H: 48}}},
	}
	scroll := &ui.Node{Kind: ui.KindScroll, Bounds: ui.Rect{X: 0, Y: 0, W: width, H: 40}, Children: []*ui.Node{menu}}
	root := &ui.Node{Kind: ui.KindColumn, Bounds: style.Body, Children: []*ui.Node{scroll}}
	if err := Paint(c, root, NewTextRenderer(mustTestFace(t)), style); err != nil {
		t.Fatal(err)
	}
	if got, want := pixelAt(t, c, 120, 80), style.MenuSheet(); got != want {
		t.Fatalf("popup below its viewport = %+v, want the sheet %+v", got, want)
	}
}

// TestIconOnlyButtonRestsWithoutContainer pins the Material standard icon
// button: an icon-only button that declares no fill paints no container and
// an on-surface-variant glyph, while every button that asks for chrome --
// a declared fill, a label, an error tone, selection -- keeps it.
func TestIconOnlyButtonRestsWithoutContainer(t *testing.T) {
	t.Parallel()

	style := testStyle
	style.Subtle = Color{R: 0x9a, G: 0xa4, B: 0xb2, A: 0xff}
	bounds := ui.Rect{X: 10, Y: 8, W: 40, H: 40}
	glyph := ui.Rect{X: 22, Y: 20, W: 16, H: 16}
	iconOnly := func() ui.Node {
		return ui.Node{Kind: ui.KindButton, Name: "Settings", Shape: ui.ShapeCircle, Children: []*ui.Node{
			{Kind: ui.KindIcon, Icon: "settings", IconSize: 16, Bounds: glyph},
		}}
	}
	cases := []struct {
		name      string
		node      func() ui.Node
		base      Color
		glyph     Color
		skipGlyph bool
	}{
		{name: "unfilled", node: iconOnly, base: Color{}, glyph: style.Subtle},
		{name: "declared fill", node: func() ui.Node { n := iconOnly(); n.Fill = ui.FillContainerHighest; return n },
			base: style.ContainerHighest, glyph: style.Foreground},
		{name: "bare", node: func() ui.Node { n := iconOnly(); n.Bare = true; return n }, base: Color{}, glyph: style.Foreground},
		{name: "error tone", node: func() ui.Node { n := iconOnly(); n.Tone = ui.ToneError; return n },
			base: style.ContainerHighest, skipGlyph: true},
		{name: "selected", node: func() ui.Node { n := iconOnly(); n.State = ui.StateSelected; return n },
			base: resolvePaintRole(style, ui.PaintSecondaryContainer), skipGlyph: true},
		{name: "disabled", node: func() ui.Node { n := iconOnly(); n.State = ui.StateDisabled; return n }, base: Color{}, skipGlyph: true},
		{name: "text", node: func() ui.Node { return ui.Node{Kind: ui.KindButton, Text: "OK"} },
			base: style.ContainerHighest, skipGlyph: true},
		{name: "icon and text", node: func() ui.Node {
			n := iconOnly()
			n.Children = append(n.Children, &ui.Node{Kind: ui.KindText, Text: "Settings", Bounds: ui.Rect{X: 40, Y: 20, W: 8, H: 16}})
			return n
		}, base: style.ContainerHighest, skipGlyph: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCanvas(t, 60, 56)
			n := tc.node()
			n.Bounds = bounds
			if err := paintNode(c, &n, NewTextRenderer(mustTestFace(t)), style, style.Size); err != nil {
				t.Fatal(err)
			}
			// Inside the circle, left of the glyph and any label.
			if got := pixelAt(t, c, bounds.X+6, bounds.Y+bounds.H/2); got != tc.base {
				t.Errorf("resting base = %+v, want %+v", got, tc.base)
			}
			if tc.skipGlyph {
				return
			}
			// The fully covered glyph pixel is the one farthest from the base;
			// edge pixels are blends of the two.
			var ink Color
			far := -1
			for y := glyph.Y; y < glyph.Y+glyph.H; y++ {
				for x := glyph.X; x < glyph.X+glyph.W; x++ {
					p := pixelAt(t, c, x, y)
					if d := colourDistance(p, tc.base); p.A == 0xff && d > far {
						ink, far = p, d
					}
				}
			}
			if ink != tc.glyph {
				t.Errorf("glyph = %+v, want %+v", ink, tc.glyph)
			}
		})
	}
}

// A field's inset can leave less height than a line of text. The text is
// centred in the well then, not cut to what the inset leaves.
func TestPaintTextFieldKeepsDescendersInATightWell(t *testing.T) {
	t.Parallel()
	const w, h = 120, 40
	inkedRows := func(padding int) int {
		c := newTestCanvas(t, w, h)
		style := capsuleStyle()
		style.Body = ui.Rect{W: w, H: h}
		if err := Paint(c, &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{{
			Kind: ui.KindTextField, Text: "yyyyyyyyyyyy", Padding: padding, Bounds: ui.Rect{W: w, H: h},
		}}}, NewTextRenderer(mustTestFace(t)), style); err != nil {
			t.Fatal(err)
		}
		rows := 0
		for y := 4; y < h-4; y++ {
			if inked(t, c, ui.Rect{X: 20, Y: y, W: w - 40, H: 1}, style.Capsule) > 0 {
				rows++
			}
		}
		return rows
	}
	if roomy, tight := inkedRows(4), inkedRows(15); tight != roomy {
		t.Errorf("text is %d rows tall in a tight well, %d in a roomy one", tight, roomy)
	}
}
