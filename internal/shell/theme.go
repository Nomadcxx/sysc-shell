package shell

import (
	"fmt"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/seam"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// monospaceFamily picks the family the mono role renders with. It is a seam
// because the first call in a process scans the system fonts: a test that
// swapped an unguarded variable would race with a production goroutine
// reading it, and the scan is the one cost a theme resolution cannot afford
// under the registry lock.
var monospaceFamily = seam.New(render.MonospaceFamily)

// Color is the painter's colour type, re-exported so components name one type.
type Color = render.Color

// Palette is the parsed Material role set for one resolved theme. It carries
// the roles the shell paints with; the fixed accents stay in theme.Tokens,
// where the application template catalogue reads them, because no surface has
// a use for a role that holds one tone across light and dark.
type Palette struct {
	Surface                 Color
	SurfaceDim              Color
	SurfaceBright           Color
	SurfaceContainerLowest  Color
	SurfaceContainerLow     Color
	SurfaceContainer        Color
	SurfaceContainerHigh    Color
	SurfaceContainerHighest Color
	SurfaceVariant          Color
	OnSurface               Color
	OnSurfaceVariant        Color

	Primary              Color
	OnPrimary            Color
	PrimaryContainer     Color
	OnPrimaryContainer   Color
	Secondary            Color
	OnSecondary          Color
	SecondaryContainer   Color
	OnSecondaryContainer Color
	Tertiary             Color
	OnTertiary           Color
	TertiaryContainer    Color
	OnTertiaryContainer  Color

	Error            Color
	OnError          Color
	ErrorContainer   Color
	OnErrorContainer Color

	Outline          Color
	OutlineVariant   Color
	InverseSurface   Color
	InverseOnSurface Color
	InversePrimary   Color
	Shadow           Color
	Scrim            Color
	SurfaceTint      Color
}

// Surfaces carries the alpha each root surface paints at. Nested fills
// composite over their painted parent rather than inheriting these, which is
// what keeps a card distinct on a translucent panel.
type Surfaces struct {
	Bar     uint8
	Panel   uint8
	Overlay uint8
}

// Theme is the one resolved contract every surface paints from. Components
// request semantic roles; no component carries an independent pixel constant
// or an RGB value.
type Theme struct {
	// Palette is the accessible, validated role set.
	Palette Palette
	// Metrics is the density row in force, with any bar override applied.
	Metrics theme.Metrics
	// Shapes are the resolved corner radii.
	Shapes render.Shapes
	// Type resolves a semantic text role to a family, size, and weight.
	Type render.TypeSet
	// Surfaces is the per-surface root opacity.
	Surfaces Surfaces
	// Elevation selects how much of the shadow renderer a floating surface
	// uses.
	Elevation theme.Elevation
	// Motion is the duration table and curve in force.
	Motion render.MotionSet
	// Outlined forces the structural boundary on. High contrast sets it, and
	// so does a palette whose surface levels cannot separate on their own.
	Outlined bool

	// BarGap is the outer gap between the screen edge and the painted body.
	// It lives inside the surface, so the screen edge stays clickable, and it
	// is a docking choice rather than a density row.
	BarGap int
	// Fillet is the radius of the concave wedges joining a panel to the bar.
	// It lives beside BarGap because it is the same kind of decision: how the
	// shell's surfaces meet, not a density row.
	Fillet int

	// BarStyle is the effective bar style. High contrast forces solid, and a
	// bar that names no style paints solid, as every bar did before styles.
	BarStyle string
	// BarEdge and BarShape are the bar policy's edge and the shape it lays out
	// in (layoutShape), which decide where its surface meets the screen.
	BarEdge, BarShape string
	// Blur reports that the compositor blurs behind this bar: its style is
	// translucent and the compositor offers ext-background-effect.
	Blur bool
	// Glass is the material a surface with a capture paints over it, and
	// GlassIntensity is its strength in percent. GlassOff is today's paint.
	Glass          theme.GlassMaterial
	GlassIntensity int
	// materialIntensity is the axis bounded by the text floor for this theme's
	// surface opacity and text role. It is resolved once, here, because the
	// bound does not change per frame.
	materialIntensity int
	// PillAlpha is the alpha of the bar's capsules. Surfaces.Bar is the
	// ground's.
	PillAlpha uint8
	// WallpaperLuminance is the assigned still's average relative luminance.
	// Zero also means no readable still was available, preserving the old lift.
	WallpaperLuminance float64
	// barSolid, frostOpacity and pillOpacity are what WithCompositor derives
	// the ground and pills from, kept so a capability change can re-derive
	// them without resolving the whole theme again.
	barSolid                  uint8
	frostOpacity, pillOpacity int
	// effectBehind reports that a terminal effect plays on this bar's
	// output. Its thin glyphs on black vanish under the configured frost, so
	// a blurred ground and pills drop to the frost floor while it plays.
	effectBehind bool

	// The fields below are the flat names the existing surfaces still read.
	// They are derived from the groups above, and they go away as each tree
	// moves onto roles.
	BarHeight  int
	BarPadding int
	Spacing    int
	Radius     int
	TextSize   int
	// BarTextSize is the size the bar paints its labels at: the density
	// row's bar role while the bar's font size still follows the derived
	// body size, and the explicit size otherwise. Panels keep body text
	// whatever the band, so only the bar's painter style reads it.
	BarTextSize int

	IconSize   int
	CardRadius int

	Surface                 Color
	SurfaceContainer        Color
	SurfaceContainerHigh    Color
	SurfaceContainerHighest Color
	OnSurface               Color
	OnSurfaceVariant        Color
	Primary                 Color
	OnPrimary               Color
	PrimaryContainer        Color
	OnPrimaryContainer      Color
	Outline                 Color
	OutlineVariant          Color
	Error                   Color
	OnError                 Color

	Background Color
	Foreground Color
	Accent     Color
	Muted      Color
	// Capsule fills the pill around a bar widget. Container fills a workspace
	// pill that is not focused, and is a distinct container colour rather than
	// the capsule surface. OnAccent and OnContainer keep a pill's numeral
	// legible on its own fill.
	Capsule     Color
	Container   Color
	OnAccent    Color
	OnContainer Color
}

// ResolveTheme is the only path from configuration and a palette to a painted
// surface.
//
// It parses the palette, applies the composition, lets the resolved bar policy
// override the geometry it owns, enforces accessibility last, and validates
// the result before returning it. A caller that gets an error keeps whatever
// theme it already had: a surface painted half in one theme is worse than one
// painted entirely in the previous.
func ResolveTheme(cfg config.Config, bar config.Bar, tok theme.Tokens) (Theme, error) {
	comp := cfg.Theme.Composition
	hc := cfg.Accessibility.HighContrast

	// Accessibility applies to the palette before anything reads it, so every
	// surface and every template sees the same repaired roles.
	if err := tok.Complete(); err != nil {
		return Theme{}, err
	}
	pal, err := parsePalette(tok.Repair(hc))
	if err != nil {
		return Theme{}, err
	}

	m := comp.Metrics().ForText(comp.FontScale)
	// The bar policy is already resolved -- derived, then base, then output --
	// so its geometry wins over the density row it came from.
	m.BarHeight = bar.Height
	m.BarPadding = bar.Padding
	m.BarSpacing = bar.Spacing
	if row, ok := theme.MetricsFor(bar.Row); ok && bar.Row != "" {
		// A bar sized to its output takes its pill, padding, item slot and
		// label role from the row its height came from, so what sits in the
		// bar fills it in the same proportion as on any other row.
		m.CapsuleHeight, m.CapsulePadding = row.CapsuleHeight, row.CapsulePadding
		m.BarItemMin, m.BarText = row.BarItemMin, row.BarText
	}

	radius := max(bar.Radius, theme.RadiusFloor)
	t := Theme{
		Palette:     pal,
		Metrics:     m,
		Shapes:      resolveShapes(radius, max(comp.InputRadius, theme.RadiusFloor)),
		Type:        resolveType(comp, bar),
		BarTextSize: barTextSize(comp, m, bar),
		Surfaces:    resolveSurfaces(comp, hc),
		Elevation:   comp.Elevation,
		Motion: render.MotionSet{
			Durations: comp.Durations(),
			Spatial:   comp.Motion.SpatialCurve(),
			Reduced:   cfg.Accessibility.ReducedMotion,
		},
		// High contrast draws the structural boundary rather than relying on
		// a tonal step the palette may not have room for.
		Outlined: hc,
		BarGap:   bar.Gap,
		Fillet:   theme.FilletRadius,

		BarStyle:       effectiveBarStyle(bar.Style, hc),
		BarEdge:        bar.Edge,
		BarShape:       layoutShape(bar),
		Glass:          comp.Glass,
		GlassIntensity: comp.GlassIntensity,
		frostOpacity:   bar.FrostOpacity,
		pillOpacity:    bar.PillOpacity,
	}
	// High contrast forces opaque grounds, so a material that tints what is
	// seen through would defeat the mode it was set to honour.
	if hc {
		t.Glass = theme.GlassOff
	}
	// The material's strength is bounded by the text floor, and both the
	// surface's opacity and its text role are settled by now, so the bound is
	// resolved once here rather than per frame.
	t.materialIntensity = clampMaterialIntensity(t, render.Material{
		Tone:      materialToneFor(t.Glass),
		Intensity: uint8(clampInt(t.GlassIntensity, theme.GlassIntensityMin, theme.GlassIntensityMax)),
	}, t.PanelStyle().RootFill())
	t.barSolid = t.Surfaces.Bar
	// Resolution stays a pure function of configuration: it assumes no
	// compositor blur, and the registry applies the capability afterwards.
	t = t.WithCompositor(false)
	applyFlat(&t)
	if err := t.Valid(); err != nil {
		return Theme{}, err
	}
	return t, nil
}

// resolveShapes derives the shape roles from the base radius. Stadium and
// circle geometry is not here: those stay geometric invariants the painter
// applies, so a zero radius still leaves a pill a pill.
func resolveShapes(radius, inputRadius int) render.Shapes {
	if radius < 0 {
		radius = 0
	}
	if inputRadius < 0 {
		inputRadius = 0
	}
	large := radius * 3 / 2
	if large > theme.RadiusMax {
		large = theme.RadiusMax
	}
	return render.Shapes{
		ExtraSmall: radius / 3,
		// Material's 28 at the default 12, scaled by the radius and capped.
		ExtraLarge: min((28*radius+6)/12, theme.RadiusMax),
		Small:      radius / 2,
		Medium:     radius,
		Large:      large,
		Card:       radius,
		Panel:      radius,
		// Interactive elements take the second ladder, so a composition can
		// round its cards without rounding its buttons to match.
		Input: inputRadius,
	}
}

// resolveType fills the role table once, so measurement and paint cannot pick
// different sizes for the same role. The bar's family and size stay local
// overrides, and they win over the composition for the body role the bar
// actually paints with.
func resolveType(comp theme.Composition, bar config.Bar) render.TypeSet {
	family := comp.FontFamily
	if bar.FontFamily != "" {
		family = bar.FontFamily
	}
	// The mono role must land on a face whose advances really are equal.
	mono := monospaceFamily.Get()(comp.MonoFontFamily, theme.DefaultMonoFamily)
	set := render.TypeSet{Family: family, MonoFamily: mono}
	for role := range set.Roles {
		r := theme.TextRole(role)
		spec := render.TextSpec{
			Family: family,
			Size:   comp.TextSize(r),
			Weight: comp.TextWeight(r),

			Tracking: theme.TypeFor(r).Tracking,
		}
		if theme.TypeFor(r).Mono {
			spec.Family = mono
		}
		set.Roles[role] = spec
	}
	// The bar carries an explicit size for its own body text.
	applyBarFontSize(&set, bar.FontSize)
	return set
}

// barTextSize resolves Theme.BarTextSize. A bar font size equal to the derived
// body size still follows the composition, the rule RebaseDerivedBar uses, so
// the density row's smaller bar role may replace it.
func barTextSize(comp theme.Composition, m theme.Metrics, bar config.Bar) int {
	if m.BarText != theme.RoleBody && bar.FontSize == comp.TextSize(theme.RoleBody) {
		return comp.TextSize(m.BarText)
	}
	return bar.FontSize
}

// applyBarLabelSize puts the bar's label size on every role a bar label paints
// with: body, figure, and the label role plugin buttons use.
func applyBarLabelSize(set *render.TypeSet, size int) {
	if size <= 0 {
		return
	}
	for _, role := range []theme.TextRole{theme.RoleBody, theme.RoleFigure, theme.RoleLabel} {
		spec := set.Roles[role]
		spec.Size = size
		set.Roles[role] = spec
	}
}

// applyBarFontSize sets the bar's explicit text size on body text and on the
// figure role, which is body text at another weight. Zero leaves the ladder.
func applyBarFontSize(set *render.TypeSet, size int) {
	if size <= 0 {
		return
	}
	for _, role := range []theme.TextRole{theme.RoleBody, theme.RoleFigure} {
		spec := set.Roles[role]
		spec.Size = size
		set.Roles[role] = spec
	}
}

// resolveSurfaces converts the percentage axes to alpha. High contrast forces
// every root opaque: translucency behind text is the first thing to go when
// legibility is the point.
func resolveSurfaces(comp theme.Composition, highContrast bool) Surfaces {
	if highContrast {
		return Surfaces{Bar: 0xff, Panel: 0xff, Overlay: 0xff}
	}
	return Surfaces{
		Bar:     opacityAlpha(comp.BarOpacity, false),
		Panel:   opacityAlpha(comp.PanelOpacity, comp.BlurBehind),
		Overlay: opacityAlpha(comp.OverlayOpacity, false),
	}
}

// effectiveBarStyle is the style the bar paints in. High contrast forces
// solid, as it forces every root opaque; an unknown or unnamed style is solid.
func effectiveBarStyle(style string, highContrast bool) string {
	if highContrast || (style != "frosted" && style != "islands") {
		return "solid"
	}
	return style
}

// WithCompositor resolves the bar's ground and pill alpha against whether the
// compositor can blur behind the bar (design D1-D3). Without blur, frosted
// paints as solid and islands keeps its unpainted ground with pills on the
// solid floor. It re-derives from the configured values, so it can be applied
// again whenever the capability changes.
func (t Theme) WithCompositor(blur bool) Theme {
	t.Blur = blur && t.BarStyle != "solid"
	t.Surfaces.Bar, t.PillAlpha = t.barSolid, 0xff
	frost, pills := t.frostOpacity, t.pillOpacity
	if t.effectBehind {
		frost, pills = theme.OpacityMinFrost, theme.OpacityMinFrost
	}
	switch {
	case t.BarStyle == "islands":
		t.Surfaces.Bar = 0
		t.PillAlpha = opacityAlpha(t.pillOpacity, false)
		if t.Blur {
			t.PillAlpha = alphaAbove(pills, theme.OpacityMinFrost)
		}
	case t.Blur:
		t.Surfaces.Bar = alphaAbove(frost, theme.OpacityMinFrost)
		t.PillAlpha = alphaAbove(pills, theme.OpacityMinFrost)
	}
	return t
}

// WithEffectBehind records whether a terminal effect plays behind the bar and
// re-derives its ground and pills, as WithCompositor does for blur.
func (t Theme) WithEffectBehind(on, blur bool) Theme {
	t.effectBehind = on
	return t.WithCompositor(blur)
}

// opacityAlpha converts a percentage to alpha, clamped to whichever floor
// applies. The blurred floor is the lower of the two because the reason for the
// higher one -- wallpaper detail reading through a label -- stops holding once
// the ground behind the text has been blurred. Only panels pass true: the bar
// is docked, and the overlay keeps its higher floor because toasts share that
// alpha and paint no backdrop of their own.
func opacityAlpha(percent int, blurred bool) uint8 {
	if blurred {
		return alphaAbove(percent, theme.OpacityMinBlurred)
	}
	return alphaAbove(percent, theme.OpacityMin)
}

// alphaAbove converts a percentage to alpha, clamped to floor and 100.
func alphaAbove(percent, floor int) uint8 {
	if percent < floor {
		percent = floor
	}
	if percent > theme.OpacityMax {
		percent = theme.OpacityMax
	}
	return uint8((percent*255 + 50) / 100)
}

// materialFor resolves the theme's glass axis onto the render-side material a
// surface paints with. A theme without a backdrop resolves to the zero
// material: the material has nothing to paint over without a capture, and the
// surface keeps today's paint rather than showing a ground it cannot fill.
//
// The intensity is the resolved bound, not the raw axis (see
// clampMaterialIntensity): a material the text floor forbids resolves to zero
// and the surface keeps its capture. Refraction comes with the "glass" value
// only, and its terms are full width: stage one offers one glass look.
func materialFor(t Theme, withBackdrop bool) render.Material {
	if !withBackdrop {
		return render.Material{}
	}
	tone := materialToneFor(t.Glass)
	if tone == render.ToneNone || t.materialIntensity <= 0 {
		return render.Material{}
	}
	material := render.Material{
		Tone:      tone,
		Intensity: uint8(clampInt(t.materialIntensity, 0, theme.GlassIntensityMax)),
	}
	// The spelled "glass" value adds refraction to the tone; every other value
	// is a tone on its own. Reduced motion keeps the static tone and drops the
	// bend, the dome and the press ring with it.
	if t.Glass == theme.GlassFull && !t.Motion.Reduced {
		material.Refract = 1
	}
	return material
}

// toneFor maps the axis's closed vocabulary onto the render-side tone.
// GlassFull is the spelled "glass" value: automatic frost plus refraction.
func materialToneFor(g theme.GlassMaterial) render.Tone {
	switch g {
	case theme.GlassSmoke:
		return render.ToneSmoke
	case theme.GlassMilk:
		return render.ToneMilk
	case theme.GlassFrost:
		return render.ToneFrost
	case theme.GlassAuto, theme.GlassFull:
		return render.ToneAuto
	default:
		return render.ToneNone
	}
}

// applyFlat mirrors the grouped values onto the flat names the existing
// surfaces read. It is the one place the legacy shape is produced, so deleting
// those fields is a matter of removing callers and then this function.
func applyFlat(t *Theme) {
	p := t.Palette
	t.BarHeight = t.Metrics.BarHeight
	t.BarPadding = t.Metrics.BarPadding
	t.Spacing = t.Metrics.BarSpacing
	t.Radius = t.Shapes.Medium
	t.CardRadius = t.Shapes.Card
	t.TextSize = t.Type.Spec(theme.RoleBody).Size

	t.IconSize = t.Metrics.IconNormal

	t.Surface = p.Surface
	t.SurfaceContainer = p.SurfaceContainer
	t.SurfaceContainerHigh = p.SurfaceContainerHigh
	t.SurfaceContainerHighest = p.SurfaceContainerHighest
	t.OnSurface = p.OnSurface
	t.OnSurfaceVariant = p.OnSurfaceVariant
	t.Primary = p.Primary
	t.OnPrimary = p.OnPrimary
	t.PrimaryContainer = p.PrimaryContainer
	t.OnPrimaryContainer = p.OnPrimaryContainer
	t.Outline = p.Outline
	t.OutlineVariant = p.OutlineVariant
	t.Error = p.Error
	t.OnError = p.OnError

	t.Background = p.Surface
	t.Foreground = p.OnSurface
	t.Accent = p.Primary
	t.Muted = p.OnSurfaceVariant
	// The bar and the panels are one continuous Surface with no gap between
	// them, so a bar capsule and a panel card are the same fill on the same
	// background. Stratifying them into mid and high put two greys inches
	// apart on that shared surface; each resolves to the high container and
	// Highest stays for the controls that sit on top of them.
	t.Capsule = p.SurfaceContainerHigh
	t.Container = p.PrimaryContainer
	t.OnAccent = p.OnPrimary
	t.OnContainer = p.OnPrimaryContainer
}

// parsePalette converts the validated token strings to painter colours.
func parsePalette(tok theme.Tokens) (Palette, error) {
	var p Palette
	for _, f := range []struct {
		value string
		dest  *Color
	}{
		{tok.Surface, &p.Surface},
		{tok.SurfaceDim, &p.SurfaceDim},
		{tok.SurfaceBright, &p.SurfaceBright},
		{tok.SurfaceContainerLowest, &p.SurfaceContainerLowest},
		{tok.SurfaceContainerLow, &p.SurfaceContainerLow},
		{tok.SurfaceContainer, &p.SurfaceContainer},
		{tok.SurfaceContainerHigh, &p.SurfaceContainerHigh},
		{tok.SurfaceContainerHighest, &p.SurfaceContainerHighest},
		{tok.SurfaceVariant, &p.SurfaceVariant},
		{tok.OnSurface, &p.OnSurface},
		{tok.OnSurfaceVariant, &p.OnSurfaceVariant},
		{tok.Primary, &p.Primary},
		{tok.OnPrimary, &p.OnPrimary},
		{tok.PrimaryContainer, &p.PrimaryContainer},
		{tok.OnPrimaryContainer, &p.OnPrimaryContainer},
		{tok.Secondary, &p.Secondary},
		{tok.OnSecondary, &p.OnSecondary},
		{tok.SecondaryContainer, &p.SecondaryContainer},
		{tok.OnSecondaryContainer, &p.OnSecondaryContainer},
		{tok.Tertiary, &p.Tertiary},
		{tok.OnTertiary, &p.OnTertiary},
		{tok.TertiaryContainer, &p.TertiaryContainer},
		{tok.OnTertiaryContainer, &p.OnTertiaryContainer},
		{tok.Error, &p.Error},
		{tok.OnError, &p.OnError},
		{tok.ErrorContainer, &p.ErrorContainer},
		{tok.OnErrorContainer, &p.OnErrorContainer},
		{tok.Outline, &p.Outline},
		{tok.OutlineVariant, &p.OutlineVariant},
		{tok.InverseSurface, &p.InverseSurface},
		{tok.InverseOnSurface, &p.InverseOnSurface},
		{tok.InversePrimary, &p.InversePrimary},
		{tok.Shadow, &p.Shadow},
		{tok.Scrim, &p.Scrim},
		{tok.SurfaceTint, &p.SurfaceTint},
	} {
		c, err := theme.ParseColor(f.value)
		if err != nil {
			return Palette{}, err
		}
		*f.dest = Color{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	return p, nil
}

// DefaultTheme is the resolved theme for the default configuration and the
// compiled fallback palette. It is what a surface looks like before any
// palette has been generated.
func DefaultTheme() Theme {
	t, err := ResolveTheme(config.Default(), config.Default().Bar, theme.Fallback)
	if err != nil {
		panic("shell: the default theme does not resolve: " + err.Error())
	}
	return t
}

// ThemeFromTokens maps generated Material 3 tokens onto the default
// composition at one radius.
func ThemeFromTokens(tok theme.Tokens, radius int) Theme {
	cfg := config.Default()
	cfg.Theme.Radius = radius
	bar := cfg.Bar
	bar.Radius = radius
	t, err := ResolveTheme(cfg, bar, tok)
	if err != nil {
		return DefaultTheme()
	}
	return t
}

// ThemeFrom resolves a validated configuration against the compiled fallback
// palette. It is what a bare Bar in a test paints with; every surface the
// shell actually paints resolves through the registry, which a test in this
// package enforces.
func ThemeFrom(cfg config.Config, bar config.Bar) Theme {
	t, err := ResolveTheme(cfg, bar, theme.Fallback)
	if err != nil {
		return DefaultTheme()
	}
	return t
}

func withBarGeometry(t Theme, bar config.Bar) Theme {
	t.Metrics.BarHeight = bar.Height
	t.Metrics.BarPadding = bar.Padding
	t.Metrics.BarSpacing = bar.Spacing
	t.BarGap = bar.Gap
	applyBarFontSize(&t.Type, bar.FontSize)
	applyFlat(&t)
	return t
}

// LerpColors blends this theme's colours toward another. Geometry is not
// interpolated: heights, padding, and radii come from the incoming theme at
// once, because a control that changes size mid-fade would relayout every
// frame. Only the palette travels.
func (t Theme) LerpColors(to Theme, progress float64) Theme {
	out := to
	blend := func(from, dest Color) Color { return render.LerpColor(from, dest, progress) }
	a, b := t.Palette, to.Palette
	p := &out.Palette
	for _, f := range []struct {
		from, dest Color
		out        *Color
	}{
		{a.Surface, b.Surface, &p.Surface},
		{a.SurfaceDim, b.SurfaceDim, &p.SurfaceDim},
		{a.SurfaceBright, b.SurfaceBright, &p.SurfaceBright},
		{a.SurfaceContainerLowest, b.SurfaceContainerLowest, &p.SurfaceContainerLowest},
		{a.SurfaceContainerLow, b.SurfaceContainerLow, &p.SurfaceContainerLow},
		{a.SurfaceContainer, b.SurfaceContainer, &p.SurfaceContainer},
		{a.SurfaceContainerHigh, b.SurfaceContainerHigh, &p.SurfaceContainerHigh},
		{a.SurfaceContainerHighest, b.SurfaceContainerHighest, &p.SurfaceContainerHighest},
		{a.SurfaceVariant, b.SurfaceVariant, &p.SurfaceVariant},
		{a.OnSurface, b.OnSurface, &p.OnSurface},
		{a.OnSurfaceVariant, b.OnSurfaceVariant, &p.OnSurfaceVariant},
		{a.Primary, b.Primary, &p.Primary},
		{a.OnPrimary, b.OnPrimary, &p.OnPrimary},
		{a.PrimaryContainer, b.PrimaryContainer, &p.PrimaryContainer},
		{a.OnPrimaryContainer, b.OnPrimaryContainer, &p.OnPrimaryContainer},
		{a.Secondary, b.Secondary, &p.Secondary},
		{a.OnSecondary, b.OnSecondary, &p.OnSecondary},
		{a.SecondaryContainer, b.SecondaryContainer, &p.SecondaryContainer},
		{a.OnSecondaryContainer, b.OnSecondaryContainer, &p.OnSecondaryContainer},
		{a.Tertiary, b.Tertiary, &p.Tertiary},
		{a.OnTertiary, b.OnTertiary, &p.OnTertiary},
		{a.TertiaryContainer, b.TertiaryContainer, &p.TertiaryContainer},
		{a.OnTertiaryContainer, b.OnTertiaryContainer, &p.OnTertiaryContainer},
		{a.Error, b.Error, &p.Error},
		{a.OnError, b.OnError, &p.OnError},
		{a.ErrorContainer, b.ErrorContainer, &p.ErrorContainer},
		{a.OnErrorContainer, b.OnErrorContainer, &p.OnErrorContainer},
		{a.Outline, b.Outline, &p.Outline},
		{a.OutlineVariant, b.OutlineVariant, &p.OutlineVariant},
		{a.InverseSurface, b.InverseSurface, &p.InverseSurface},
		{a.InverseOnSurface, b.InverseOnSurface, &p.InverseOnSurface},
		{a.InversePrimary, b.InversePrimary, &p.InversePrimary},
		{a.Shadow, b.Shadow, &p.Shadow},
		{a.Scrim, b.Scrim, &p.Scrim},
		{a.SurfaceTint, b.SurfaceTint, &p.SurfaceTint},
	} {
		*f.out = blend(f.from, f.dest)
	}
	applyFlat(&out)
	return out
}

// Style projects the resolved theme onto the painter's view. Every surface
// builds its style here so a control cannot inherit a different palette from
// the pill beside it; callers supply only geometry that varies per surface --
// scale, body, and attach edge.
func (t Theme) Style() render.Style {
	p := t.Palette
	s := render.Style{
		Size:       t.TextSize,
		Radius:     t.Radius,
		CardRadius: t.CardRadius,

		Background: p.Surface,
		Foreground: p.OnSurface,
		Track:      p.OnSurfaceVariant,
		Accent:     p.Primary,
		Secondary:  p.Secondary,
		Tertiary:   p.Tertiary,
		Warning: Color(theme.EnsureContrast(theme.Color{R: 0xff, G: 0xb3, A: 0xff},
			theme.Color(p.SurfaceContainerHighest), 4.5)),
		// AccentOn is the toggled accent, which the bar spends on a failure
		// state rather than a second brand colour.
		AccentOn:         p.Error,
		Error:            p.Error,
		OnPrimary:        p.OnPrimary,
		OnError:          p.OnError,
		ErrorContainer:   p.ErrorContainer,
		OnErrorContainer: p.OnErrorContainer,
		Capsule:          p.SurfaceContainerHigh,
		ContainerHighest: p.SurfaceContainerHighest,
		Container:        p.PrimaryContainer,
		OnAccent:         p.OnPrimary,
		OnContainer:      p.OnPrimaryContainer,
		Subtle:           t.Muted,
		Outline:          p.Outline,
		OutlineVariant:   p.OutlineVariant,

		Metrics:        t.Metrics,
		Shapes:         t.Shapes,
		Type:           t.Type,
		SurfaceOpacity: t.Surfaces.Bar,
		// Islands resolves its ground to zero, which the painter would read
		// as unset and fill opaque.
		NoGround:  t.BarStyle == "islands" && t.Surfaces.Bar == 0,
		Elevation: t.Elevation,
		Shadow:    p.Shadow,
		Scrim:     p.Scrim,
		Motion:    t.Motion,
	}
	s.Subtle = readableText(p, t.Muted)
	s.AccentText = readableText(p, p.Primary)
	s.ErrorText = readableText(p, p.Error)
	s.Selected, s.OnSelected = selectedPair(p)
	s.Roles = paletteRoles(p)
	return s
}

// readableText is fg moved the shortest distance that reads at 4.5:1 on every
// ground a panel puts text on. The surface and the highest container bracket
// the ramp, so passing on those two passes on the cards between them.
func readableText(p Palette, fg Color) Color {
	out := theme.Color(fg)
	for _, ground := range []Color{p.SurfaceContainerHighest, p.SurfaceContainerHigh, p.Surface} {
		out = theme.EnsureContrast(out, theme.Color(ground), theme.TextContrast)
	}
	return Color(out)
}

// selectedContrast is the least a selected control's fill may differ from a
// resting one's: WCAG's 3:1 for the state of a control.
const selectedContrast = 3

// selectedPair is the selected fill and its label. It starts at the secondary
// container and moves toward the accent only as far as the ratio needs, so a
// palette that already separates the two is unchanged and one that does not
// still reads as a tint rather than a solid accent chip.
func selectedPair(p Palette) (fill, ink Color) {
	rest := theme.Color(p.SurfaceContainerHighest)
	from, to := theme.Color(p.SecondaryContainer), theme.Color(p.Primary)
	got := from
	const steps = 20
	for i := 1; i <= steps && theme.ContrastRatio(got, rest) < selectedContrast; i++ {
		mix := func(a, b uint8) uint8 { return uint8((int(a)*(steps-i) + int(b)*i) / steps) }
		got = theme.Color{R: mix(from.R, to.R), G: mix(from.G, to.G), B: mix(from.B, to.B), A: from.A}
	}
	if got != from && theme.ContrastRatio(to, rest) >= selectedContrast && saturation(got) < saturation(to)/2 {
		// Opposite hues meet in grey, and a grey selection reads as a
		// disabled control. The accent itself is the clear answer there.
		got = to
	}
	got = theme.EnsureContrast(got, rest, selectedContrast)
	label := theme.Color(p.OnSecondaryContainer)
	if on := theme.Color(p.OnPrimary); theme.ContrastRatio(on, got) > theme.ContrastRatio(label, got) {
		label = on
	}
	return Color(got), Color(theme.EnsureContrast(label, got, theme.TextContrast))
}

// saturation is how far a colour is from grey, by its channel spread.
func saturation(c theme.Color) int {
	return int(max(c.R, c.G, c.B)) - int(min(c.R, c.G, c.B))
}

// paletteRoles lays the palette out by paint role for nodes that name a role.
func paletteRoles(p Palette) [ui.PaintRoleCount]render.Color {
	var r [ui.PaintRoleCount]render.Color
	for role, c := range map[ui.PaintRole]Color{
		ui.PaintPrimary: p.Primary, ui.PaintOnPrimary: p.OnPrimary,
		ui.PaintPrimaryContainer: p.PrimaryContainer, ui.PaintOnPrimaryContainer: p.OnPrimaryContainer,
		ui.PaintSecondary: p.Secondary, ui.PaintOnSecondary: p.OnSecondary,
		ui.PaintSecondaryContainer: p.SecondaryContainer, ui.PaintOnSecondaryContainer: p.OnSecondaryContainer,
		ui.PaintTertiary: p.Tertiary, ui.PaintOnTertiary: p.OnTertiary,
		ui.PaintTertiaryContainer: p.TertiaryContainer, ui.PaintOnTertiaryContainer: p.OnTertiaryContainer,
		ui.PaintError: p.Error, ui.PaintOnError: p.OnError,
		ui.PaintErrorContainer: p.ErrorContainer, ui.PaintOnErrorContainer: p.OnErrorContainer,
		ui.PaintSurface: p.Surface, ui.PaintOnSurface: p.OnSurface,
		ui.PaintSurfaceVariant: p.SurfaceVariant, ui.PaintOnSurfaceVariant: p.OnSurfaceVariant,
		ui.PaintSurfaceContainerLow: p.SurfaceContainerLow, ui.PaintSurfaceContainer: p.SurfaceContainer,
		ui.PaintSurfaceContainerHigh: p.SurfaceContainerHigh, ui.PaintSurfaceContainerHighest: p.SurfaceContainerHighest,
		ui.PaintOutline: p.Outline, ui.PaintOutlineVariant: p.OutlineVariant,
	} {
		r[role] = c
	}
	return r
}

// StyleFor is the resolved style for one root surface. Style() is the bar's,
// which is why the plain form keeps the bar alpha; a panel, a toast, a tray
// surface and the OSD float over the wallpaper and take their own.
//
// Only the root fill changes. Every nested fill composites over the painted
// root, so a card inside a 90 percent panel is still an opaque card.
func (t Theme) StyleFor(a uint8) render.Style {
	s := t.Style()
	s.SurfaceOpacity = a
	return s
}

// PanelStyle and OverlayStyle name the two non-bar roots so a host does not
// have to remember which alpha it owns.
func (t Theme) PanelStyle() render.Style {
	s := t.StyleFor(t.Surfaces.Panel)
	s.FilletFill = t.Style().RootFill()
	return s
}

// AttachedPanelStyle keeps the semantic panel roles but resolves its root at
// the bar opacity. Without a captured backdrop the two surfaces are one joined
// ground; using the detached panel alpha would composite a different colour.
func (t Theme) AttachedPanelStyle() render.Style {
	// Islands paints no bar ground to join, so the panel keeps its own.
	if t.Surfaces.Bar == 0 {
		return t.PanelStyle()
	}
	s := t.StyleFor(t.Surfaces.Bar)
	s.FilletFill = t.Style().RootFill()
	return s
}
func (t Theme) OverlayStyle() render.Style { return t.StyleFor(t.Surfaces.Overlay) }

// BackgroundOpaque reports whether the surface token is fully opaque.
func (t Theme) BackgroundOpaque() bool {
	return t.Background.A == 0xff && t.Surfaces.Bar == 0xff
}

// layoutShape is the shape the bar lays out in, which config.Bar.Attached
// decides from the configured style: islands is floating whatever it names,
// and stays so under high contrast, because the platform sizes the surface
// from the same configured policy.
func layoutShape(b config.Bar) string {
	if b.Attached() {
		return "attached"
	}
	return "floating"
}

// barGeometry is the theme's bar tokens as the policy they were taken from.
// BarHeight and BarGap are assigned straight from config.Bar, and the bar
// policy deliberately wins over the density row it came from, so this loses
// nothing and lets the one derivation answer for the shell too.
func (t Theme) barGeometry() config.Bar {
	return config.Bar{Height: t.BarHeight, Gap: t.BarGap, Edge: t.BarEdge, Shape: t.BarShape}
}

// Geometry derives the Wayland dimensions from the tokens. The gap lives
// inside the surface, so the surface carries one gap and not two. surface is
// the bar's extent, where panels meet it; an attached bar's overhang lies past
// it and does not count.
//
// The derivation itself is config.Bar's, which is what keeps this from
// drifting away from the extent the platform sizes the surface to. The
// exclusive zone is no longer part of it: a bar may reserve less than it
// occupies, or nothing at all.
func (t Theme) Geometry() (surface, body, gap int) {
	b := t.barGeometry()
	return b.Extent(), b.Body(), t.BarGap
}

// Valid reports whether the tokens produce a usable bar.
func (t Theme) Valid() error {
	if t.BarGap < 0 {
		return fmt.Errorf("shell: bar gap %d is negative", t.BarGap)
	}
	if body := t.barGeometry().Body(); body <= 0 {
		return fmt.Errorf("shell: bar height %d with gap %d leaves a body of %d",
			t.BarHeight, t.BarGap, body)
	}
	if t.TextSize <= 0 {
		return fmt.Errorf("shell: text size %d is not positive", t.TextSize)
	}
	if t.Radius < 0 {
		return fmt.Errorf("shell: radius %d is negative", t.Radius)
	}
	if t.BarPadding < 0 || t.Spacing < 0 {
		return fmt.Errorf("shell: padding %d and spacing %d must not be negative",
			t.BarPadding, t.Spacing)
	}
	// The chrome dimensions live in the metrics row now, so the check reads
	// the row rather than the flat mirrors it used to keep.
	if t.Metrics.StandardControl <= 0 || t.Metrics.CompactControl <= 0 || t.Metrics.IconNormal <= 0 {
		return fmt.Errorf("shell: chrome heights %d/%d and icon size %d must be positive",
			t.Metrics.StandardControl, t.Metrics.CompactControl, t.Metrics.IconNormal)
	}
	if t.Metrics.ButtonPadding < 0 || t.CardRadius < 0 {
		return fmt.Errorf("shell: button padding %d and card radius %d must not be negative",
			t.Metrics.ButtonPadding, t.CardRadius)
	}
	for _, s := range []struct {
		name  string
		alpha uint8
	}{{"bar", t.Surfaces.Bar}, {"panel", t.Surfaces.Panel}, {"overlay", t.Surfaces.Overlay}} {
		// Islands paints no ground by design; its pills carry the bar.
		if s.alpha == 0 && (s.name != "bar" || t.BarStyle != "islands") {
			return fmt.Errorf("shell: %s surface is fully transparent", s.name)
		}
	}
	return nil
}

// parseColor reads #RRGGBB or #RRGGBBAA, falling back when the string is not
// one of those shapes. The palette itself is parsed strictly by parsePalette;
// this stays for the few sites that carry a colour string of their own.
func parseColor(s string, fallback Color) Color {
	c, err := theme.ParseColor(s)
	if err != nil {
		return fallback
	}
	return Color{R: c.R, G: c.G, B: c.B, A: c.A}
}
