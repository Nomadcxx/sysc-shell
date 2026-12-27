package render

import (
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// Style is the renderer-ready view of a resolved theme for one surface: the
// palette roles a node can ask for, the geometry that surface was measured
// at, and the semantic groups the paint recipes read.
//
// It never imports configuration or shell. A surface hands the renderer a
// Style; the renderer does not resolve one.
type Style struct {
	// Size is the logical font size; shaping happens at the physical size.
	Size int
	// Scale120 is the fractional render scale as a numerator over 120.
	Scale120 ui.Scale120
	// Body is the logical painted bar body inside the transparent layer
	// surface. Radius is its logical corner radius.
	Body   ui.Rect
	Radius int
	// AttachEdge is "top" or "bottom" when a panel sits on a bar. Those
	// corners stay square so the rounded body does not punch a wallpaper
	// seam against the bar.
	AttachEdge string
	// JointLeft and JointRight are the radii, in logical pixels, of the
	// concave wedges joining this surface to the bar at AttachEdge, one beside
	// each side of the body. Zero draws none on that side.
	JointLeft, JointRight int
	// FilletFill paints those wedges. It is the *bar's* fill, not this
	// surface's: the two carry different alphas, and painting the wedge with
	// rootFill leaves a visible seam wherever surface opacity is below 100.
	FilletFill Color
	// AttachEdge is also the edge an attached bar meets the screen along.
	// EdgeFillet is the radius, in logical pixels, of the concave wedges past
	// the far edge that curve the surface into the screen's side, one for each
	// of EdgeLeft and EdgeRight. Left and Right mean leading and trailing along
	// AttachEdge (top and bottom for a side surface). A surface is square at the
	// far corner on each side that carries one.
	EdgeFillet          int
	EdgeLeft, EdgeRight bool

	// SurfaceRadius, when set, rounds the root surface instead of Radius, so
	// a panel's own corner can differ from the radius its children inherit.
	SurfaceRadius int

	Background Color
	Foreground Color
	// Capsule fills the pill that wraps a bar widget. Container fills a
	// workspace pill that is not focused. OnAccent and OnContainer are the
	// foregrounds their contents use.
	Capsule     Color
	Container   Color
	OnAccent    Color
	OnContainer Color
	Track       Color
	Accent      Color
	Secondary   Color
	Tertiary    Color
	// Warning is an amber foreground for conditions needing attention.
	Warning  Color
	AccentOn Color
	// Error paints text that reports a failure. It is a distinct field rather
	// than reusing AccentOn, which the bar already uses for a toggled control.
	Error Color
	// OnPrimary paints text on a Primary-filled button: the fill is the
	// Primary token, so its paired On token is the only legible label colour.
	OnPrimary Color
	// OnError is the paired foreground for an Error fill.
	OnError Color
	// ErrorContainer fills a destructive control that carries a label instead
	// of shouting, and OnErrorContainer is the only foreground that reads on
	// it. Both fall back to the Error pair when a style predates them.
	ErrorContainer   Color
	OnErrorContainer Color
	// ContainerHighest fills an idle control. Capsule above carries the high
	// container, which the bar's pills and the panels' cards share; a control
	// sitting on one of those needs the level above it to separate.
	ContainerHighest Color
	// Outline marks a meaningful control boundary and OutlineVariant is a
	// quieter divider. Both are set for every surface.
	Outline        Color
	OutlineVariant Color

	// Roles is every Material role by paint role, for nodes that name one.
	// The named fields above stay the vocabulary built-in chrome paints from.
	Roles [ui.PaintRoleCount]Color
	// Subtle paints secondary text: labels beside a value, captions, dates
	// outside the viewed month. It is the theme's muted foreground (Material's
	// on_surface_variant), which carries text at full contrast.
	Subtle Color
	// AccentText and ErrorText are the accent and error roles moved just far
	// enough to read as text on the lightest and darkest panel grounds. A fill
	// keeps the palette's own colour. Zero falls back to that colour.
	AccentText, ErrorText Color
	// Selected and OnSelected paint a selected control. The palette's
	// secondary container can sit within a shade of a resting control, so the
	// theme moves it toward the accent until the two are told apart. Zero
	// falls back to the secondary container pair.
	Selected, OnSelected Color
	// Rim strokes the floating panel's own edge. It is deliberately separate
	// from Outline: every surface carries the outline token for its controls,
	// but only a panel draws a rim, so a bar or a toast leaves this zero.
	Rim Color
	// RimWidth is that stroke's width in logical pixels. Zero is the hairline
	// the shell has always drawn; a refracting material widens it, because a
	// slab of glass reads by its edge rather than by a hairline.
	RimWidth int
	// CardRadius is the corner a panel card keeps. Zero falls back to Radius,
	// which is what a bar pill uses.
	CardRadius int

	// Toggled swaps the accent used by the meter fill and the button.
	Toggled bool

	// Metrics is the density row this surface was measured at. Layout and
	// paint read the same row, so a control cannot be measured at one
	// density and painted at another.
	Metrics theme.Metrics
	// Shapes are the resolved corner radii. Stadium and circle geometry stay
	// independent of the base radius, so a zero radius still leaves a pill a
	// pill.
	Shapes Shapes
	// Type resolves a semantic text role to a family, physical size, and
	// weight.
	Type TypeSet
	// SurfaceOpacity is the alpha the root fill of this surface paints at,
	// from 0 to 255. Nested fills composite over the painted root rather
	// than inheriting it.
	SurfaceOpacity uint8
	// NoGround leaves the root unfilled: an islands bar, whose capsules carry
	// the bar. SurfaceOpacity cannot say so, because zero there means unset.
	NoGround bool
	// RootScrim paints the root as the modal scrim instead of the surface: a
	// full-screen surface dims the desktop and carries its content on a sheet.
	RootScrim bool
	// Backdrop is a blurred capture of what sat behind this surface when it
	// opened, held at reduced resolution and scaled during the blit. Nil is
	// today's paint: an opaque root over whatever the compositor shows.
	Backdrop *ui.Image
	// Elevation selects how much of the shadow renderer a floating surface
	// uses, and Shadow is the colour it casts.
	Elevation theme.Elevation
	Shadow    Color
	// Scrim dims what sits behind a modal surface.
	Scrim Color
	// Motion carries the duration tokens and the spatial curve in force.
	Motion MotionSet
}

// Shapes are the resolved corner radii for the shape roles in design D8.
type Shapes struct {
	// ExtraSmall is the tightest container corner: Material's 4px step at the
	// default radius, for a plain tooltip's short label.
	ExtraSmall int
	// ExtraLarge is Material's 28px step at the default radius, for dialogs
	// and detached panels.
	ExtraLarge int
	Small      int
	Medium     int
	Large      int
	Card       int
	Panel      int
	// Input is the radius for interactive elements -- buttons, toggles, text
	// fields -- and is resolved from its own axis rather than from the
	// container radius. The reference carries two parallel ladders for this
	// reason: one axis cannot express rounded cards with square-ish inputs,
	// which is a composition it ships and a user can set.
	Input int
}

// ShapeHalf asks the painter for half the box's shorter side. It is the value
// stadium and circle resolve to: their geometry is a proportion, not a radius,
// so no theme setting can square them off.
const ShapeHalf = -1

// For resolves a shape role to a logical radius. inherit is the radius the
// surface passes down, used by a node that names no shape of its own.
func (s Shapes) For(shape ui.Shape, inherit int) int {
	switch shape {
	case ui.ShapeStadium, ui.ShapeCircle:
		return ShapeHalf
	case ui.ShapeSmall:
		return s.Small
	case ui.ShapeMedium:
		return s.Medium
	case ui.ShapeLarge:
		return s.Large
	case ui.ShapeCard:
		return s.Card
	case ui.ShapePanel:
		return s.Panel
	case ui.ShapeExtraLarge:
		return s.ExtraLarge
	default:
		return inherit
	}
}

// TypeSet resolves each semantic text role for one surface.
type TypeSet struct {
	Family     string
	MonoFamily string
	Roles      [textRoleCount]TextSpec
}

// TextSpec is one resolved role: the face to shape with and the size and
// weight to shape it at.
type TextSpec struct {
	Family string
	Size   int
	Weight int
	Italic bool
}

// Face is the resolution request this spec makes of the font map.
func (s TextSpec) Face() FaceRequest {
	return FaceRequest{Family: s.Family, Weight: s.Weight, Italic: s.Italic}
}

// AtSize returns the spec at a physical pixel size. Layout scales the logical
// size once and hands the result to shaping, so measurement and paint cannot
// round differently.
func (s TextSpec) AtSize(size int) TextSpec {
	s.Size = size
	return s
}

// Bolder returns the spec one step heavier, for a run of body text a card
// marks bold. It moves the requested weight rather than thickening strokes,
// so the face the scanner returns is a real bold cut where one exists.
func (s TextSpec) Bolder() TextSpec {
	if s.Weight < 400 {
		s.Weight = 400
	}
	s.Weight += 300
	if s.Weight > theme.FontWeightMax {
		s.Weight = theme.FontWeightMax
	}
	return s
}

// Italicised returns the spec in italic.
func (s TextSpec) Italicised() TextSpec {
	s.Italic = true
	return s
}

// textRoleCount bounds the role table. It tracks the last role in the enum, so
// adding one past it without changing this line leaves the array a slot short
// and indexes out of range at paint -- silently, because the table is a
// fixed-size array and the guard below would still have passed.
const textRoleCount = int(theme.RoleLabelSmall) + 1

// Spec returns the resolved spec for a role, falling back to body text for a
// role outside the table so a frame still paints.
func (t TypeSet) Spec(role theme.TextRole) TextSpec {
	if int(role) < 0 || int(role) >= textRoleCount {
		return t.Roles[theme.RoleBody]
	}
	return t.Roles[role]
}

// MotionSet is the duration table and curve a surface animates with.
type MotionSet struct {
	Durations theme.MotionTokens
	Spatial   theme.Curve
	// Reduced settles every spatial and state transition at once. Panel
	// visibility keeps a capped opacity-only fade, which the host applies.
	Reduced bool
}
