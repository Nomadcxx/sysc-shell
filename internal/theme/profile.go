package theme

import (
	"fmt"
	"strings"
	"time"
)

// This file owns the finite composition tables: density metrics, type roles,
// motion durations, and the three bundled presets. It imports no
// configuration or shell package, so the tables can be read by the loader,
// the settings registry, and the resolver without any of them depending on
// each other.

// Density selects one row of the metric table. It is not a multiplier: a
// scale factor applied to arbitrary component geometry produces half-pixel
// controls and text that clips, so the rows are enumerated instead.
type Density string

const (
	DensityMini        Density = "mini"
	DensityCompact     Density = "compact"
	DensityDefault     Density = "default"
	DensityComfortable Density = "comfortable"
	DensitySpacious    Density = "spacious"
	// DensityStandard is the legacy standard row used by the standard preset and
	// retained for configurations written before the density re-base. It keeps
	// the current default control metrics but restores the bar's 48/6/4 geometry.
	// Densities does not offer it; the smaller DensityDefault row remains the
	// selectable compact option.
	DensityStandard Density = "standard"
)

// MotionStyle selects the easing family. Expressive changes the curve for
// spatial recipes; it does not add springs or overshoot.
type MotionStyle string

const (
	MotionStandard   MotionStyle = "standard"
	MotionExpressive MotionStyle = "expressive"
)

// Elevation selects how much of the shadow renderer a floating surface uses.
type Elevation string

const (
	ElevationNone     Elevation = "none"
	ElevationSubtle   Elevation = "subtle"
	ElevationStandard Elevation = "standard"
)

// Preset names a bundled composition. A preset only supplies defaults; every
// axis stays independently overridable.
type Preset string

const (
	PresetStandard   Preset = "standard"
	PresetCompact    Preset = "compact"
	PresetExpressive Preset = "expressive"
)

// Bounds for the numeric axes, from design D3.
const (
	FontScaleMin  = 75
	FontScaleMax  = 200
	FontWeightMin = 100
	FontWeightMax = 900
	RadiusMin     = 0
	RadiusMax     = 32
	// RadiusFloor is the smallest radius the shell paints. A config may still
	// say less, so no file stops loading; the theme lifts it here. Below it a
	// zero reached the painter, which reads zero as fully round.
	RadiusFloor = 4
	SpeedMin    = 25
	SpeedMax    = 400
	// OpacityMin is the floor for surfaces without a backdrop. The bar and
	// overlay stay on this floor because they do not own a blur capture.
	OpacityMin = 80
	OpacityMax = 100
	// OpacityMinBlurred is the floor for a surface painting over a blurred
	// backdrop. The 80 above exists only because wallpaper detail reads through
	// a label, and a blurred ground removes that detail, so the limit becomes
	// taste rather than legibility. Panels only: the bar is docked and its text
	// sits directly over the wallpaper, which is a different problem.
	OpacityMinBlurred = 60
	// OpacityMinFrost is the floor for the frosted bar and its pills. The
	// compositor blurs what is behind them, which removes the wallpaper detail
	// the 80 floor guards against, so the limit is taste rather than legibility.
	OpacityMinFrost = 40
	// FilletRadius is the radius of the concave wedges that join a panel to the
	// bar and an attached bar to the screen's sides.
	FilletRadius = 12
	// BlurRadius bounds the backdrop blur, in logical pixels at full
	// resolution. Kernel cost does not grow with radius -- the window slides --
	// so the ceiling is a matter of taste rather than budget.
	BlurRadiusMin = 0
	BlurRadiusMax = 64

	// GlassIntensity bounds the material's strength, in percent. The axis is
	// dormant while Glass is off; it exists so turning a material on does not
	// also force a choice of strength.
	GlassIntensityMin = 0
	GlassIntensityMax = 100

	// GlassIntensityDefault is the strength a preset names, so the axis has a
	// value to fall back to and the reset rule has something to resolve.
	GlassIntensityDefault = 60
)

// Metrics is one row of the density table from design D8.
//
// BarPadding and BarSpacing are part of the row rather than derived from the
// shared spacing scale: the standard row has to reproduce the shipped bar
// exactly, and its 6 px padding is not a step on that scale.
type Metrics struct {
	BarHeight int
	// CapsuleHeight is the pill inside the bar, a ratio of the band rather than
	// an independent constant, which is what keeps it proportional as density
	// moves. Derived as toOdd(round(BarHeight * r)) with r of 0.90, 0.85, 0.82,
	// 0.75 and 0.65 down the rows. Odd for the same reason the bar is: a shape
	// centred in an odd box lands on a pixel row instead of straddling two.
	CapsuleHeight int
	BarPadding    int
	BarSpacing    int
	// BarItemMin reserves a pointer slot along the bar, independently of glyph size.
	BarItemMin int
	// BaseWidget is the one master control dimension. Every control below is a
	// ratio of it rather than an absolute, because a table of absolutes cannot
	// stay in proportion when the base moves. It is 33 on the default row --
	// the reference's own figure -- and scales with the band on the others.
	BaseWidget int
	// The derived controls. Parity is forced per shape, not globally: an icon
	// button and a checkbox centre a glyph, so they are odd; a toggle and a
	// slider carry a two-sided inset, so they are even.
	IconButton  int // base x 1.0, odd
	Checkbox    int // base x 0.7, odd
	ToggleBase  int // base x 0.8, even
	SliderKnob  int // base x 0.7, even
	InputHeight int // base x 1.1, even
	TabHeight   int // base x 1.0, even
	// CompactControl and StandardControl are the names call sites still use.
	// They now carry the derived TabHeight and InputHeight rather than their
	// own absolutes, and go away once nothing reads them.
	CompactControl  int
	StandardControl int
	PanelPadding    int
	CardPadding     int
	// CardGap is the space between sibling cards on a surface. It is the same
	// rung as a card's own interior inset, which is what makes a column of
	// cards read as evenly spaced rather than as cards separated by a seam
	// wider than their own padding.
	CardGap int
	// CapsulePadding is the inset inside a bar pill; ButtonPadding is the
	// inset inside a control. Both were fixed constants in the shell's flat
	// alias layer, which left a compact bar drawing standard-sized padding
	// inside its capsules -- density moved the pill but not what sat in it.
	CapsulePadding int
	ButtonPadding  int
	IconSmall      int
	IconNormal     int
	IconLarge      int
	// IconHero is the weather panel's headline glyph, sized from the
	// reference's hero proportion (about 2.2x a large control).
	IconHero int
	// IconProfile is the power-profile glyph in the session panel. It sits
	// between the small and normal icons; the shell derived it as IconSmall+2,
	// a fixed offset that was only ever checked at standard density.
	IconProfile int
	// BarText is the type role the bar's labels use. Zero is body. A band
	// whose capsule cannot hold a body line names a smaller rung: the mini
	// row's 19 px capsule held a 20 px body line, so its labels spilled past
	// the bar.
	BarText TextRole
	// MenuItem is one menu row: Material's 48 at default, moving 4 px a
	// density step, the steps Material's own density scale takes.
	MenuItem int
	// TextScale is the font scale these sizes were grown for, in percent. Zero
	// and anything up to 100 mean the density row as it stands.
	TextScale int
}

// ForText grows the controls that hold a line of text with a font scale over
// 100, so larger text has a control to sit in. Spacing, icons and the bar keep
// the density's sizes, and a smaller scale leaves every control its size.
func (m Metrics) ForText(scale int) Metrics {
	m.TextScale = min(scale, FontScaleMax)
	m.InputHeight, m.TabHeight = m.Text(m.InputHeight), m.Text(m.TabHeight)
	m.CompactControl, m.StandardControl = m.Text(m.CompactControl), m.Text(m.StandardControl)
	m.MenuItem = m.Text(m.MenuItem)
	return m
}

// Text grows a fixed dimension that holds text by the font scale. Whatever is
// measured around text at the normal size goes through it.
func (m Metrics) Text(n int) int {
	if m.TextScale <= 100 {
		return n
	}
	return (n*m.TextScale + 50) / 100
}

// metrics is the density table, re-based onto the reference's five rows.
//
// Bar heights follow the reference's toOdd() results, except mini grows from
// 21 to 24 for its pointer targets. The
// capsule column is toOdd(round(bar * r)) with r of 0.90, 0.85, 0.82, 0.75 and
// 0.65, which puts the default row's pill at 25 -- the height measured off the
// reference capture.
//
// BarPadding shrinks with the band. A 31 px bar holding a 25 px pill has only
// 6 px to spend on both insets, so the old 6 px padding would leave the pill
// taller than the space it sits in.
//
// PanelPadding, CardPadding and CardGap are ladder rungs and do not vary by
// density: the reference draws them per surface, marginL inside a panel and
// marginM both inside a card and between cards, rather than scaling them per
// row.
var metrics = map[Density]Metrics{
	DensityMini: {
		BarHeight: 24, CapsuleHeight: 19, BarPadding: 1, BarSpacing: 1, BarItemMin: 24,
		BaseWidget: 22,
		IconButton: 23, Checkbox: 15, ToggleBase: 18, SliderKnob: 14,
		InputHeight: 24, TabHeight: 22,
		CompactControl: 22, StandardControl: 24,
		PanelPadding: 13, CardPadding: 9, CardGap: 9,
		CapsulePadding: 2, ButtonPadding: 4,
		IconSmall: 14, IconNormal: 16, IconLarge: 20,
		IconHero:    56,
		IconProfile: 16,
		BarText:     RoleCaption,
		MenuItem:    40,
	},
	DensityCompact: {
		BarHeight: 25, CapsuleHeight: 21, BarPadding: 2, BarSpacing: 2, BarItemMin: 26,
		BaseWidget: 27,
		IconButton: 27, Checkbox: 19, ToggleBase: 22, SliderKnob: 18,
		InputHeight: 30, TabHeight: 26,
		CompactControl: 26, StandardControl: 30,
		PanelPadding: 13, CardPadding: 9, CardGap: 9,
		CapsulePadding: 4, ButtonPadding: 6,
		IconSmall: 16, IconNormal: 18, IconLarge: 24,
		IconHero:    64,
		IconProfile: 18,
		MenuItem:    44,
	},
	DensityDefault: {
		BarHeight: 31, CapsuleHeight: 25, BarPadding: 2, BarSpacing: 4, BarItemMin: 30,
		BaseWidget: 33,
		IconButton: 33, Checkbox: 23, ToggleBase: 26, SliderKnob: 22,
		InputHeight: 36, TabHeight: 32,
		CompactControl: 32, StandardControl: 36,
		PanelPadding: 13, CardPadding: 9, CardGap: 9,
		CapsulePadding: 6, ButtonPadding: 9,
		IconSmall: 16, IconNormal: 20, IconLarge: 24,
		IconHero:    80,
		IconProfile: 18,
		MenuItem:    48,
	},
	DensityComfortable: {
		BarHeight: 37, CapsuleHeight: 29, BarPadding: 4, BarSpacing: 6, BarItemMin: 32,
		BaseWidget: 39,
		IconButton: 39, Checkbox: 27, ToggleBase: 30, SliderKnob: 26,
		InputHeight: 42, TabHeight: 38,
		CompactControl: 38, StandardControl: 42,
		PanelPadding: 13, CardPadding: 9, CardGap: 9,
		CapsulePadding: 9, ButtonPadding: 13,
		IconSmall: 18, IconNormal: 22, IconLarge: 28,
		IconHero:    92,
		IconProfile: 20,
		MenuItem:    52,
	},
	DensitySpacious: {
		BarHeight: 47, CapsuleHeight: 31, BarPadding: 6, BarSpacing: 9, BarItemMin: 34,
		BaseWidget: 50,
		IconButton: 51, Checkbox: 35, ToggleBase: 40, SliderKnob: 34,
		InputHeight: 54, TabHeight: 50,
		CompactControl: 50, StandardControl: 54,
		PanelPadding: 13, CardPadding: 9, CardGap: 9,
		CapsulePadding: 13, ButtonPadding: 18,
		IconSmall: 20, IconNormal: 24, IconLarge: 32,
		IconHero:    104,
		IconProfile: 22,
		MenuItem:    56,
	},
}

// ToOdd and ToEven pin a dimension to a parity. An odd box has a true centre
// row, so a centred glyph lands on a pixel; an even box gives a symmetric
// two-sided inset. The reference chooses per shape rather than globally, and a
// control that picks the wrong one needs subpixel compensation to look centred.
func ToOdd(n int) int  { return n/2*2 + 1 }
func ToEven(n int) int { return n / 2 * 2 }

// AutoBarDensity picks the bar's row for an output from its logical short
// side. Logical pixels already carry the compositor scale the user chose for
// readability, so the rule needs no DPI: a larger screen, usually viewed from
// further away, gets a larger bar. An unknown size keeps the standard row.
func AutoBarDensity(logicalWidth, logicalHeight int) Density {
	short := min(logicalWidth, logicalHeight)
	switch {
	case short <= 0:
		return DensityStandard
	case short < 720:
		return DensityCompact
	case short < 1200:
		return DensityComfortable
	default:
		return DensitySpacious
	}
}

// BarGlyphSize is the bar's icon size for a pill of the given height: three
// quarters of it, on an even box like the glyph grid. Deriving it from the
// pill keeps glyphs in proportion as the row changes, as DankMaterialShell
// derives its bar icons from bar thickness.
func BarGlyphSize(capsuleHeight int) int {
	return 2 * ((capsuleHeight*3 + 4) / 8)
}

// MetricsFor returns the row for a density.
//
// The superseded name projects the old bar geometry onto the current default
// row. Only the bar geometry is a compatibility contract; deriving the rest
// avoids keeping a second obsolete control system in sync.
func MetricsFor(d Density) (Metrics, bool) {
	if d == DensityStandard {
		m := metrics[DensityDefault]
		// The band: with the default 4 px gap on each side the bar is the
		// shipped 48.
		m.BarHeight = 40
		m.BarPadding = 6
		m.BarSpacing = 4
		return m, true
	}
	m, ok := metrics[d]
	return m, ok
}

// SpacingScale is the shared gap ladder. Semantic gaps pick a step; nothing
// multiplies a component dimension by an arbitrary factor.
//
// The rungs are the reference's margin ladder, marginXXXS through marginXL, in
// logical pixels at scale 1. They are deliberately not a rescaling of the
// previous {2, 4, 8, 12, 16, 24}: this ladder is denser in the middle, and that
// is what produces the reference's tighter grouping inside a card. Rounding the
// reference's geometry onto the old ladder would have put every padding one or
// two pixels out, compounding across nested containers.
var SpacingScale = []int{1, 2, 4, 6, 9, 13, 18}

// The rungs, named. A surface asks for one by name rather than by index or by
// the number itself: SpacingScale[4] says nothing about why a gap is that wide,
// and a bare 9 at the call site is exactly what the conformance gate exists to
// reject. The names are the reference's own, so a margin measured off it maps
// across without arithmetic and without a rounding decision at each site.
//
// TestNamedRungsMatchTheSpacingScale pins these to the ladder, so the two
// cannot drift apart.
const (
	MarginXXXS = 1
	MarginXXS  = 2
	MarginXS   = 4
	MarginS    = 6
	MarginM    = 9
	MarginL    = 13
	MarginXL   = 18
)

// TextRole is the semantic type role a node asks for. Components name a role;
// they do not carry a point size.
type TextRole int

const (
	RoleBody TextRole = iota // the zero value, so an unset node measures as body text
	RoleCaption
	RoleLabel
	RoleTitle
	RoleHeadline
	RoleMono
	// RoleDisplay is the hero rung the ladder used to top out below: the
	// reference uses it for the calendar date header and similar treatments.
	// It is appended rather than inserted, so every role above keeps its iota.
	RoleDisplay
	// RoleFigure is body-sized text one step heavier: the lead reading in a
	// composition, such as the time beside a quieter date in the bar's centre
	// pill. It is appended to preserve every earlier role value.
	RoleFigure
	// RoleSection is a 24 logical-pixel bold heading (18 pt) for subsection cards.
	RoleSection
	// RolePage is the 30 logical-pixel bold page heading (22.5 pt), larger than
	// subsection headings.
	RolePage
	// RoleLabelSmall is Material 3's LabelSmall, the badge count: 11 logical
	// pixels at weight 500. Its 16 px line height is the large badge's height,
	// which the badge painter owns.
	RoleLabelSmall
	// RoleHero is the one figure a surface is about, such as the temperature in
	// the weather panel: 88 logical pixels, set tight.
	RoleHero
	// RoleDisplayLarge is Material 3's display rung, for a figure that leads a
	// card rather than a whole surface.
	RoleDisplayLarge

	// TextRoleCount sizes the role tables. It must stay last.
	TextRoleCount
)

// TypeSpec is one row of the type table from design D7, before font scaling.
type TypeSpec struct {
	Size   int
	Weight int
	Mono   bool
	// Tracking is letter spacing in thousandths of the size. Large figures
	// need it negative: spacing drawn for body text reads as gaps up there.
	Tracking int
}

// typeRoles is the measured reference ladder. Its point sizes convert to
// logical pixels at four thirds, established by measuring the reference capture
// rather than assumed: 9 pt caption, 11 pt body and label, 13 pt title, 16 pt
// headline, 18 pt display, 10 pt mono.
//
// The visible consequence is that titles are now larger and no heavier: the
// reference reads lighter and larger than the ladder this replaces, and that
// single axis accounts for much of the tonal difference.
var typeRoles = map[TextRole]TypeSpec{
	RoleCaption:    {Size: 12, Weight: 400},
	RoleLabel:      {Size: 15, Weight: 500},
	RoleBody:       {Size: 15, Weight: 400},
	RoleTitle:      {Size: 17, Weight: 600},
	RoleHeadline:   {Size: 21, Weight: 600},
	RoleDisplay:    {Size: 24, Weight: 600},
	RoleMono:       {Size: 13, Weight: 400, Mono: true},
	RoleFigure:     {Size: 15, Weight: 600},
	RoleSection:    {Size: 24, Weight: 700},
	RolePage:       {Size: 30, Weight: 700},
	RoleLabelSmall: {Size: 11, Weight: 500},

	RoleHero:         {Size: 88, Weight: 600, Tracking: -45},
	RoleDisplayLarge: {Size: 42, Weight: 600, Tracking: -24},
}

// TypeFor returns the unscaled row for a role. An unknown role measures as
// body text rather than as nothing, because a frame still has to paint.
func TypeFor(role TextRole) TypeSpec {
	if spec, ok := typeRoles[role]; ok {
		return spec
	}
	return typeRoles[RoleBody]
}

func (r TextRole) String() string {
	switch r {
	case RoleCaption:
		return "caption"
	case RoleLabel:
		return "label"
	case RoleTitle:
		return "title"
	case RoleHeadline:
		return "headline"
	case RoleMono:
		return "mono"
	case RoleDisplay:
		return "display"
	case RoleFigure:
		return "figure"
	case RoleSection:
		return "section"
	case RolePage:
		return "page"
	case RoleLabelSmall:
		return "label-small"
	case RoleHero:
		return "hero"
	case RoleDisplayLarge:
		return "display-large"
	default:
		return "body"
	}
}

// MotionTokens are the duration tokens from design D10 at 100 percent speed.
type MotionTokens struct {
	Instant   time.Duration
	Shorter   time.Duration
	Short     time.Duration
	Medium    time.Duration
	Long      time.Duration
	ExtraLong time.Duration
	// FrameCap is the shortest interval between repaints of an animating
	// surface. The ticker still runs at the frame cadence; this bounds how
	// often the surface is actually blitted, which is the expensive half. It
	// must stay below the shortest duration token, or a short transition
	// becomes visibly steppy.
	FrameCap time.Duration
}

// BaseMotion is the unscaled duration table, re-based onto the reference's
// durations. It runs calmer than the table it replaces, most visibly at the
// long end: 750 ms against 400.
//
// FrameCap is not one of the reference's durations and does not move with them.
// It bounds how often a surface is blitted rather than how long a transition
// takes, and it has to stay below the shortest token or a short transition
// becomes visibly steppy.
var BaseMotion = MotionTokens{
	Instant:   0,
	Shorter:   75 * time.Millisecond,
	Short:     150 * time.Millisecond,
	Medium:    300 * time.Millisecond,
	Long:      450 * time.Millisecond,
	ExtraLong: 750 * time.Millisecond,
	// 33ms was one frame either side of a 60Hz vblank, so an animating surface
	// painted every second one: 30 frames a second whatever the transition. It
	// was set on the assumption that blitting is the expensive half, and
	// measurement retired that assumption -- a full bar repaint is 0.56ms
	// against a 16.67ms frame, so the cap was spending half the frame rate to
	// save a twentieth of a frame. It now sits below the shell's sampling tick
	// so it never drops a sample to jitter, while still bounding blits if a
	// future surface ever asks for frames faster than the tick.
	FrameCap: 4 * time.Millisecond,
}

// AtSpeed divides every duration by the speed factor, so 400 percent is four
// times quicker and 25 percent is four times slower. The division happens once
// here rather than at each animation site, which is what keeps a recipe from
// scaling twice.
func (m MotionTokens) AtSpeed(percent int) MotionTokens {
	if percent < SpeedMin {
		percent = SpeedMin
	}
	if percent > SpeedMax {
		percent = SpeedMax
	}
	scale := func(d time.Duration) time.Duration {
		return d * 100 / time.Duration(percent)
	}
	return MotionTokens{
		Instant:   0,
		Shorter:   scale(m.Shorter),
		Short:     scale(m.Short),
		Medium:    scale(m.Medium),
		Long:      scale(m.Long),
		ExtraLong: scale(m.ExtraLong),
		// FrameCap is deliberately NOT scaled. It bounds how often a surface is
		// blitted, which is a cost of the machine rather than a property of the
		// animation, and scaling defeats it at the slow end: at 25 percent it
		// would become 32 ms, back to painting every second vblank on a 60Hz
		// panel, so the slowest speed would be the steppiest. Held at one value
		// it lets every speed run at the display's rate.
		FrameCap: m.FrameCap,
	}
}

// Curve names an easing function. The set is closed: a theme picks from it and
// cannot supply an arbitrary curve.
type Curve string

const (
	CurveOutCubic Curve = "out-cubic"
	CurveOutQuart Curve = "out-quart"
)

// SpatialCurve is the easing a movement or size change uses. State and colour
// recipes stay on out-cubic in either style.
func (s MotionStyle) SpatialCurve() Curve {
	if s == MotionExpressive {
		return CurveOutQuart
	}
	return CurveOutCubic
}

// GlassMaterial is the material painted over the captured backdrop. The zero
// value is GlassOff, so a configuration that names no material keeps today's
// paint.
type GlassMaterial string

const (
	// GlassOff paints the backdrop and the root fill, as before.
	GlassOff GlassMaterial = "off"
	// GlassSmoke lowers what is seen through the backdrop in proportion to its
	// luma, capped by the intensity axis.
	GlassSmoke GlassMaterial = "smoke"
	// GlassMilk lifts the backdrop toward white by the same capped proportion.
	GlassMilk GlassMaterial = "milk"
	// GlassFrost blurs the backdrop without consulting its content.
	GlassFrost GlassMaterial = "frost"
	// GlassAuto frosts only where the content behind the surface is busy.
	GlassAuto GlassMaterial = "auto"
	// GlassFull is the value spelled "glass": automatic frost plus refraction.
	// Refraction is wired by the material's second stage; the tone path is what
	// this value already selects.
	GlassFull GlassMaterial = "glass"
)

// GlassMaterials lists the material set in a stable order, for the settings
// registry and for error messages.
func GlassMaterials() []GlassMaterial {
	return []GlassMaterial{GlassOff, GlassSmoke, GlassMilk, GlassFrost, GlassAuto, GlassFull}
}

// GlassMaterialNames lists the material set as strings, so the settings
// registry and the loader read one source rather than a second copy.
func GlassMaterialNames() []string {
	materials := GlassMaterials()
	out := make([]string, len(materials))
	for i, m := range materials {
		out[i] = string(m)
	}
	return out
}

// Composition is the resolved set of independent theme axes. It excludes
// palette source, seed, scheme, and mode, which theme-gen continues to own.
type Composition struct {
	Density        Density
	FontFamily     string
	MonoFontFamily string
	FontScale      int
	FontWeight     int
	Radius         int
	// InputRadius is the parallel ladder for interactive elements, scaled
	// independently of Radius. It is bounded like its sibling, and each preset
	// seeds it with that preset's Radius, so inputs keep their current shape
	// until someone sets the axis.
	InputRadius    int
	Motion         MotionStyle
	MotionSpeed    int
	BarOpacity     int
	PanelOpacity   int
	OverlayOpacity int
	// BlurBehind paints floating panels over a blurred capture of whatever sat
	// behind them when they opened, which is what allows PanelOpacity to fall
	// below OpacityMin. BlurRadius is that blur's radius.
	BlurBehind bool
	BlurRadius int
	// Glass is the material painted over the captured backdrop, and
	// GlassIntensity is its strength in percent. Off is today's paint.
	Glass          GlassMaterial
	GlassIntensity int
	Elevation      Elevation
	// FrameCap is the user's ceiling on animation repaints. It is a closed
	// vocabulary rather than a number so the setting can only name rates the
	// sampler can approach; Durations turns it into the motion table's cap.
	FrameCap RepaintCap
}

// RepaintCap names a ceiling on animation-driven repaints. Display keeps the
// table's own guard and leaves pacing to the compositor's frame callbacks.
type RepaintCap string

const (
	RepaintDisplay RepaintCap = "display"
	Repaint60      RepaintCap = "60"
	Repaint90      RepaintCap = "90"
	Repaint120     RepaintCap = "120"
)

// RepaintCaps lists the closed set in a stable order, for the settings
// registry and for error messages.
func RepaintCaps() []RepaintCap {
	return []RepaintCap{RepaintDisplay, Repaint60, Repaint90, Repaint120}
}

// presets are the three bundled compositions from design D2.
//
// Compact reaches its shorter motion through the speed factor rather than a
// second duration table, so one table stays the source of every duration.
// Expressive makes the floating surfaces lightly translucent and leaves the
// bar opaque: the bar is docked, not floating, and text on it sits directly
// over the wallpaper. Every preset enables the panel backdrop by default.
var presets = map[Preset]Composition{
	PresetStandard: {
		Density:     DensityStandard,
		Radius:      12,
		InputRadius: 12,
		Motion:      MotionStandard, MotionSpeed: 100,
		BarOpacity: 100, PanelOpacity: 100, OverlayOpacity: 100,
		BlurBehind: true,
		BlurRadius: 24,
		Glass:      GlassOff, GlassIntensity: GlassIntensityDefault,
		Elevation: ElevationSubtle,
		FrameCap:  RepaintDisplay,
	},
	PresetCompact: {
		Density:     DensityCompact,
		Radius:      8,
		InputRadius: 8,
		Motion:      MotionStandard, MotionSpeed: 125,
		BarOpacity: 100, PanelOpacity: 100, OverlayOpacity: 100,
		BlurBehind: true,
		BlurRadius: 24,
		Glass:      GlassOff, GlassIntensity: GlassIntensityDefault,
		Elevation: ElevationSubtle,
		FrameCap:  RepaintDisplay,
	},
	PresetExpressive: {
		Density:     DensityDefault,
		Radius:      16,
		InputRadius: 16,
		Motion:      MotionExpressive, MotionSpeed: 100,
		BarOpacity: 100, PanelOpacity: 95, OverlayOpacity: 95,
		BlurBehind: true,
		BlurRadius: 24,
		Glass:      GlassOff, GlassIntensity: GlassIntensityDefault,
		Elevation: ElevationStandard,
		FrameCap:  RepaintDisplay,
	},
}

// Default font families, from design D7. Both resolve through the system
// scanner, which already chains a generic fallback, so an absent family
// degrades to the generic rather than failing a frame.
const (
	DefaultFontFamily = "Inter Variable"
	DefaultMonoFamily = "Fira Code"
)

// PresetComposition returns the bundled composition for a preset.
func PresetComposition(p Preset) (Composition, bool) {
	c, ok := presets[p]
	if !ok {
		return Composition{}, false
	}
	c.FontFamily = DefaultFontFamily
	c.MonoFontFamily = DefaultMonoFamily
	c.FontScale = 100
	c.FontWeight = 400
	return c, true
}

// Presets lists the bundled preset names in a stable order.
func Presets() []Preset {
	return []Preset{PresetStandard, PresetCompact, PresetExpressive}
}

// Densities, MotionStyles, and Elevations list each closed set in a stable
// order, for the settings registry and for error messages.
// Densities lists the rows a user may choose. The superseded name still
// resolves through MetricsFor, but it is deliberately not offered here.
func Densities() []Density {
	return []Density{DensityMini, DensityCompact, DensityDefault, DensityComfortable, DensitySpacious}
}

func MotionStyles() []MotionStyle {
	return []MotionStyle{MotionStandard, MotionExpressive}
}

func Elevations() []Elevation {
	return []Elevation{ElevationNone, ElevationSubtle, ElevationStandard}
}

// Rebase moves the axes that still sit on the old preset's defaults onto the
// new preset's, and leaves every deviation alone.
//
// This is what makes a preset a starting point rather than a reset: a user who
// chose comfortable density keeps it when switching to expressive, while the
// radius and motion they never touched follow the new preset.
func Rebase(current, from, to Composition) Composition {
	out := current
	rebaseString := func(cur, old, next string, dest *string) {
		if cur == old {
			*dest = next
		}
	}
	rebaseInt := func(cur, old, next int, dest *int) {
		if cur == old {
			*dest = next
		}
	}
	if current.Density == from.Density {
		out.Density = to.Density
	}
	if current.Motion == from.Motion {
		out.Motion = to.Motion
	}
	if current.Elevation == from.Elevation {
		out.Elevation = to.Elevation
	}
	if current.FrameCap == from.FrameCap {
		out.FrameCap = to.FrameCap
	}
	rebaseString(current.FontFamily, from.FontFamily, to.FontFamily, &out.FontFamily)
	rebaseString(current.MonoFontFamily, from.MonoFontFamily, to.MonoFontFamily, &out.MonoFontFamily)
	rebaseInt(current.FontScale, from.FontScale, to.FontScale, &out.FontScale)
	rebaseInt(current.FontWeight, from.FontWeight, to.FontWeight, &out.FontWeight)
	rebaseInt(current.Radius, from.Radius, to.Radius, &out.Radius)
	rebaseInt(current.InputRadius, from.InputRadius, to.InputRadius, &out.InputRadius)
	rebaseInt(current.MotionSpeed, from.MotionSpeed, to.MotionSpeed, &out.MotionSpeed)
	rebaseInt(current.BarOpacity, from.BarOpacity, to.BarOpacity, &out.BarOpacity)
	rebaseInt(current.PanelOpacity, from.PanelOpacity, to.PanelOpacity, &out.PanelOpacity)
	rebaseInt(current.OverlayOpacity, from.OverlayOpacity, to.OverlayOpacity, &out.OverlayOpacity)
	if current.BlurBehind == from.BlurBehind {
		out.BlurBehind = to.BlurBehind
	}
	rebaseInt(current.BlurRadius, from.BlurRadius, to.BlurRadius, &out.BlurRadius)
	if current.Glass == from.Glass {
		out.Glass = to.Glass
	}
	rebaseInt(current.GlassIntensity, from.GlassIntensity, to.GlassIntensity, &out.GlassIntensity)
	return out
}

// Metrics returns the density row this composition selects.
func (c Composition) Metrics() Metrics {
	if m, ok := MetricsFor(c.Density); ok {
		return m
	}
	return metrics[DensityDefault]
}

// TextSize is the physical size for a role once font scaling applies.
// Rounding happens once, here, so measurement and paint cannot disagree.
func (c Composition) TextSize(role TextRole) int {
	scale := c.FontScale
	if scale < FontScaleMin {
		scale = FontScaleMin
	}
	if scale > FontScaleMax {
		scale = FontScaleMax
	}
	size := (TypeFor(role).Size*scale + 50) / 100
	if size < 1 {
		size = 1
	}
	return size
}

// TextWeight is the weight for a role. The configured weight shifts the whole
// ramp by the distance the theme moves the body weight, so a heavier setting
// keeps titles heavier than body text instead of flattening the ramp.
func (c Composition) TextWeight(role TextRole) int {
	delta := c.FontWeight - TypeFor(RoleBody).Weight
	w := TypeFor(role).Weight + delta
	if w < FontWeightMin {
		w = FontWeightMin
	}
	if w > FontWeightMax {
		w = FontWeightMax
	}
	return w
}

// Family is the font family a role resolves to.
func (c Composition) Family(role TextRole) string {
	if TypeFor(role).Mono {
		return c.MonoFontFamily
	}
	return c.FontFamily
}

// Motion durations for this composition, already divided by its speed. The
// repaint ceiling replaces only FrameCap, which AtSpeed leaves unscaled.
func (c Composition) Durations() MotionTokens {
	m := BaseMotion.AtSpeed(c.MotionSpeed)
	switch c.FrameCap {
	case Repaint60:
		m.FrameCap = time.Second / 60
	case Repaint90:
		m.FrameCap = time.Second / 90
	case Repaint120:
		m.FrameCap = time.Second / 120
	}
	return m
}

// Valid reports whether every axis is in range. The loader adds the JSON path;
// this reports the axis and the bound it missed.
func (c Composition) Valid() error {
	if _, ok := MetricsFor(c.Density); !ok {
		return fmt.Errorf("density %q is not one of mini, compact, default, comfortable, spacious", c.Density)
	}
	if c.Motion != MotionStandard && c.Motion != MotionExpressive {
		return fmt.Errorf("motion %q is not one of standard, expressive", c.Motion)
	}
	switch c.Elevation {
	case ElevationNone, ElevationSubtle, ElevationStandard:
	default:
		return fmt.Errorf("elevation %q is not one of none, subtle, standard", c.Elevation)
	}
	switch c.FrameCap {
	case RepaintDisplay, Repaint60, Repaint90, Repaint120:
	default:
		return fmt.Errorf("frame-cap %q is not one of display, 60, 90, 120", c.FrameCap)
	}
	switch c.Glass {
	case GlassOff, GlassSmoke, GlassMilk, GlassFrost, GlassAuto, GlassFull:
	default:
		return fmt.Errorf("glass %q is not one of %s",
			c.Glass, strings.Join(GlassMaterialNames(), ", "))
	}
	for _, b := range []struct {
		name     string
		got      int
		min, max int
	}{
		{"font-scale", c.FontScale, FontScaleMin, FontScaleMax},
		{"font-weight", c.FontWeight, FontWeightMin, FontWeightMax},
		{"radius", c.Radius, RadiusMin, RadiusMax},
		{"input-radius", c.InputRadius, RadiusMin, RadiusMax},
		{"motion-speed", c.MotionSpeed, SpeedMin, SpeedMax},
		{"bar-opacity", c.BarOpacity, OpacityMin, OpacityMax},
		// Panels take the lower blurred floor here so the axis can be set at
		// all; opacityAlpha then clamps back to OpacityMin unless a backdrop is
		// actually present. Bounding it at 80 would make the blurred floor
		// unreachable, since the value would be rejected before anything asked
		// whether blur was on.
		{"panel-opacity", c.PanelOpacity, OpacityMinBlurred, OpacityMax},
		{"overlay-opacity", c.OverlayOpacity, OpacityMin, OpacityMax},
		{"blur-radius", c.BlurRadius, BlurRadiusMin, BlurRadiusMax},
		{"glass-intensity", c.GlassIntensity, GlassIntensityMin, GlassIntensityMax},
	} {
		if b.got < b.min || b.got > b.max {
			return fmt.Errorf("%s %d is outside %d..%d", b.name, b.got, b.min, b.max)
		}
	}
	if c.FontFamily == "" {
		return fmt.Errorf("font-family is empty")
	}
	if c.MonoFontFamily == "" {
		return fmt.Errorf("mono-font-family is empty")
	}
	return nil
}
