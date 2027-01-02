package render

import (
	"fmt"
	"image"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"golang.org/x/image/vector"
)

// buttonText returns the label colour over a Primary fill, falling back to
// Foreground for a style assembled before the token existed.
func (s Style) buttonText() Color {
	if s.OnPrimary.A == 0 {
		return s.Foreground
	}
	return s.OnPrimary
}

// onAccent is the foreground paired with an accent fill. OnAccent and
// OnPrimary carry the same token in every assembled style; the accessor keeps
// a style that sets only one of them legible rather than transparent.
func (s Style) onAccent() Color {
	if s.OnAccent.A == 0 {
		return s.buttonText()
	}
	return s.OnAccent
}

// onError falls back to the button text colour for a style assembled before
// the token existed.
func (s Style) onError() Color {
	if s.OnError.A == 0 {
		return s.buttonText()
	}
	return s.OnError
}

// containerHighest falls back to the capsule level when a style predates the
// token; a control then reads as flat rather than invisible.
func (s Style) containerHighest() Color {
	if s.ContainerHighest.A == 0 {
		return s.Capsule
	}
	return s.ContainerHighest
}

// MenuSheet is a Material menu's container, SurfaceContainer. A style that
// predates the role keeps the old ContainerHighest list. Every menu surface
// paints its sheet with it.
func (s Style) MenuSheet() Color {
	if c := s.Roles[ui.PaintSurfaceContainer]; c.A > 0 {
		return c
	}
	return s.containerHighest()
}

// rootFill is the surface's own background at the opacity the theme chose.
// Only the root takes it: a nested card composites over the painted root, so a
// translucent panel must not drag its cards toward the wallpaper with it.
//
// A zero SurfaceOpacity means the field was never set, not that the surface is
// invisible, so it paints opaque. A surface with no ground says so with
// NoGround.
func (s Style) rootFill() Color {
	if s.NoGround {
		return Color{}
	}
	if s.RootScrim {
		dim, _ := fillPair(s, ui.FillScrim, Color{})
		return dim
	}
	a := s.SurfaceOpacity
	if a == 0 || a == 0xff {
		return s.Background
	}
	c := s.Background
	c.A = uint8(uint32(c.A) * uint32(a) / 255)
	return c
}

// RootFill is the painted background of this surface, including SurfaceOpacity.
func (s Style) RootFill() Color { return s.rootFill() }

// Shadow strengths for the three elevation levels. They scale the palette's
// Shadow token rather than naming a colour, so a light theme's shadow is its
// own and not a black smear.
const (
	subtleShadowAlpha   = 0x59
	standardShadowAlpha = 0x8c
	legacyShadowAlpha   = 0x73
)

// shadowInk resolves the elevation level onto the Shadow role. The second
// result is false when the level draws nothing, which is what separates "no
// elevation" from "a shadow at zero strength".
func (s Style) shadowInk() (Color, bool) {
	base := s.Shadow
	if base.A == 0 {
		base = Color{A: 0xff}
	}
	var a uint32
	switch s.Elevation {
	case theme.ElevationNone:
		return Color{}, false
	case theme.ElevationSubtle:
		a = subtleShadowAlpha
	case theme.ElevationStandard:
		a = standardShadowAlpha
	default:
		// An unset level keeps the strength the menu shadow already used.
		a = legacyShadowAlpha
	}
	base.A = uint8(uint32(base.A) * a / 255)
	return base, true
}

// shadowSpreadFor maps the theme level onto the mask's own spread. Standard is
// the wider panel spread; subtle is the tighter menu one.
func (s Style) shadowSpreadFor() Elevation {
	if s.Elevation == theme.ElevationStandard {
		return ElevPanel
	}
	return ElevMenu
}

// outline falls back to the foreground, which always separates from its own
// paired fill.
func (s Style) outline() Color {
	if s.Outline.A == 0 {
		return s.Foreground
	}
	return s.Outline
}

// outlineVariant is the quiet boundary a divider draws. It falls back to the
// meaningful outline rather than to the foreground directly, so a style that
// carries only one of the two tokens still draws a rule that separates.
func (s Style) outlineVariant() Color {
	if s.OutlineVariant.A == 0 {
		return s.outline()
	}
	return s.OutlineVariant
}

// errorContainer falls back to the solid error pair. A destructive control
// then still reads as destructive instead of painting a hole.
func (s Style) errorContainer() (fill, fg Color) {
	if s.ErrorContainer.A == 0 || s.OnErrorContainer.A == 0 {
		return s.Error, s.onError()
	}
	return s.ErrorContainer, s.OnErrorContainer
}

// scrim is the wash a modal shield lays over live content. Shadow is the
// nearest token when a style predates the scrim; both are the palette's
// neutral dimming colour.
func (s Style) scrim() Color {
	if s.Scrim.A == 0 {
		return s.Shadow
	}
	return s.Scrim
}

// accent returns the colour the meter fill and button share.
func (s Style) accent() Color {
	if s.Toggled {
		return s.AccentOn
	}
	return s.Accent
}

// Paint draws the arranged row into the canvas. Node bounds are logical; every
// write is converted to buffer pixels and clipped to the canvas.
func Paint(c *Canvas, root *ui.Node, text *TextRenderer, style Style) error {
	return paint(c, root, text, style, nil)
}

// PaintRegion redraws one physical-pixel rectangle and leaves every pixel
// outside it untouched. The caller must restore the old frame inside damage
// before calling: translucent fills composite over the current destination.
func PaintRegion(c *Canvas, root *ui.Node, text *TextRenderer, style Style, damage ui.Rect) error {
	return paint(c, root, text, style, &damage)
}

func paint(c *Canvas, root *ui.Node, text *TextRenderer, style Style, damage *ui.Rect) error {
	switch {
	case c == nil:
		return fmt.Errorf("render: nil canvas")
	case root == nil:
		return fmt.Errorf("render: nil root")
	case text == nil:
		return fmt.Errorf("render: nil text renderer")
	case !style.Scale120.Valid():
		return fmt.Errorf("render: scale120 %d is not positive", style.Scale120)
	case style.Size <= 0:
		return fmt.Errorf("render: text size %d is not positive", style.Size)
	case style.Body.W <= 0 || style.Body.H <= 0:
		return fmt.Errorf("render: body %dx%d has a non-positive dimension", style.Body.W, style.Body.H)
	}

	// A private copy holds this paint's ring list without touching the caller's canvas.
	surface := *c
	c = &surface
	var rings []focusRing
	c.rings = &rings
	if damage == nil {
		clear(c.Pix)
	} else {
		region := intersectClip(c.restrict, *damage)
		if region.W <= 0 || region.H <= 0 {
			return nil
		}
		// Scope root-level paint and direct-pixel helpers to the damage; the
		// private copy keeps the caller's existing clip unchanged.
		c.restrict = region
		x0, y0, x1, y1 := c.clip(region)
		for y := y0; y < y1; y++ {
			at := (y-c.Oy)*c.Stride + (x0-c.Ox)*4
			clear(c.Pix[at : at+(x1-x0)*4])
		}
	}
	box := style.Scale120.PhysicalRect(style.Body)
	rootRadius := style.Radius
	if style.SurfaceRadius > 0 {
		rootRadius = style.SurfaceRadius
	}
	radius := style.Scale120.Physical(rootRadius)
	square := style.squareCorners()
	// The silhouette is drawn from the antialiased mask, and the rim is a real
	// stroke over it. Filling the rim colour and laying a smaller fill on top
	// left the border as the difference of two quantised silhouettes, which is
	// why it thinned and broke up around the corners.
	// The backdrop goes through the same mask the fill uses, so it stops
	// exactly where the body does and the corners stay transparent. The
	// translucent root fill then paints over it.
	if style.Backdrop != nil {
		blendMaskImage(c, CornerMask(radius, box.W, box.H, square), box.X, box.Y, style.Backdrop)
	}
	blendFill(c, box, radius, square, style.rootFill())
	if style.Rim.A > 0 {
		width := style.Scale120.Physical(1)
		if style.RimWidth > 0 {
			width = style.Scale120.Physical(style.RimWidth)
		}
		c.StrokeRounded(box, radius, max(width, 1), style.Rim)
	}
	jointL, jointR := style.Scale120.Physical(style.JointLeft), style.Scale120.Physical(style.JointRight)
	fillAttachFillets(c, box, jointL, jointR, style.AttachEdge, style.FilletFill)

	size := style.Scale120.Physical(style.Size)
	if root.Kind == ui.KindScroll || root.Kind == ui.KindVirtualList {
		if err := paintNode(c, root, text, style, size); err != nil {
			return err
		}
	} else {
		for i, child := range root.Children {
			if child == nil {
				return fmt.Errorf("render: nil child %d", i)
			}
			if err := paintNode(c, child, text, style, size); err != nil {
				return fmt.Errorf("render: child %d: %w", i, err)
			}
		}
	}
	// Rings go over every item but under open menu lists, which float above all.
	for _, ring := range rings {
		ring.stroke(c)
	}
	if err := paintMenuOverlays(c, root, text, style, size); err != nil {
		return err
	}
	clearOutsideRoundedRect(c, box, radius, square, jointL, jointR, style.AttachEdge)
	// The end wedges lie outside the body, where the clear above has just
	// emptied every row, so they go down last.
	if style.EdgeLeft || style.EdgeRight {
		fillEdgeFillets(c, box, style.Scale120.Physical(style.EdgeFillet), style.AttachEdge,
			style.EdgeLeft, style.EdgeRight, style.rootFill())
	}
	return nil
}

// squareCorners is the body's square corners: the two on the attached edge,
// and each far corner that turns into an edge fillet.
func (s Style) squareCorners() Corners {
	if s.AttachEdge == "left" || s.AttachEdge == "right" {
		near, far := SquareTL|SquareBL, SquareTR|SquareBR
		if s.AttachEdge == "right" {
			near, far = far, near
		}
		square := near
		if s.EdgeFillet > 0 && s.EdgeLeft {
			square |= far & (SquareTL | SquareTR)
		}
		if s.EdgeFillet > 0 && s.EdgeRight {
			square |= far & (SquareBL | SquareBR)
		}
		return square
	}
	near, far := SquareTL|SquareTR, SquareBL|SquareBR
	switch s.AttachEdge {
	case "top":
	case "bottom":
		near, far = far, near
	default:
		return 0
	}
	square := near
	if s.EdgeFillet > 0 && s.EdgeLeft {
		square |= far & (SquareTL | SquareBL)
	}
	if s.EdgeFillet > 0 && s.EdgeRight {
		square |= far & (SquareTR | SquareBR)
	}
	return square
}

func paintNode(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	if n == nil {
		return fmt.Errorf("nil node")
	}
	// Partial paints still walk the arranged tree to preserve paint order, but
	// content outside the damage cannot contribute pixels: every blend clips
	// to the damage. Skip shaping, raster work, and value scans for those
	// nodes -- whole subtrees now, not just leaves. A subtree that can paint
	// outside its own box is walked regardless: a menu's option list floats
	// over later rows, and a scroll with a gap scrollbar paints its bar in
	// the parent's padding (GH #454).
	if c.restrict.W > 0 && c.restrict.H > 0 && !ui.MayDrawOutsideBox(n) {
		x0, y0, x1, y1 := c.clip(style.Scale120.PhysicalRect(n.Bounds))
		if x0 >= x1 || y0 >= y1 {
			return nil
		}
	}
	if n.ClipBounds {
		previous := c.restrict
		clip := intersectClip(previous, style.Scale120.PhysicalRect(n.Bounds))
		if clip.W <= 0 || clip.H <= 0 {
			return nil
		}
		c.restrict = clip
		defer func() { c.restrict = previous }()
	}
	if n.Opacity > 0 && n.Opacity < 100 {
		scope := *c
		scope.contentClip = nil
		x0, y0, x1, y1 := scope.clip(focusPaintBounds(n, style))
		if x0 >= x1 || y0 >= y1 {
			return nil
		}
		return paintNodeOpacity(c, n, text, style, size, x0, y0, x1, y1)
	}
	if err := paintNodeContent(c, n, text, style, size); err != nil {
		return err
	}
	paintFocus(c, n, style)
	return nil
}

// paintNodeOpacity renders one subtree into a transparent frame and applies
// its alpha once. Group compositing keeps overlapping foreground children from
// multiplying opacity against one another.
//
// The frame covers only the node's clipped box, not the whole surface: a
// surface-sized buffer cost 6.3 MiB and 1.5 ms a frame for one node on the
// control-centre media page at 2x, and it was paid even by a partial paint
// whose damage missed the node. Painting the subtree into a box-sized buffer
// with an origin produces the same pixels because the composite below only ever
// reads that box, so anything the subtree painted elsewhere was discarded
// anyway. Ordinary content keeps that clip; a focus ring extends the frame
// while retaining the content clip, so only its outward stroke can escape.
func paintNodeOpacity(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size, x0, y0, x1, y1 int) error {
	w, h := x1-x0, y1-y0
	offscreen, err := text.takeScratch(w, h)
	if err != nil {
		return err
	}
	// The offscreen keeps the surface's coordinates, so every painter inside it
	// works exactly as it would have on the surface: only the byte offset moved.
	offscreen.Ox, offscreen.Oy = x0, y0
	offscreen.restrict = c.restrict
	contentBox := style.Scale120.PhysicalRect(n.Bounds)
	if c.contentClip != nil {
		if c.contentClip.W <= 0 || c.contentClip.H <= 0 {
			contentBox = ui.Rect{}
		} else {
			contentBox = intersectClip(*c.contentClip, contentBox)
		}
	}
	offscreen.contentClip = &contentBox
	if err := paintNodeContent(offscreen, n, text, style, size); err != nil {
		text.putScratch(offscreen)
		return err
	}
	paintFocus(offscreen, n, style)
	opacity := uint32(n.Opacity)
	stride := offscreen.Stride
	for y := y0; y < y1; y++ {
		srcRow := (y - y0) * stride
		dstBase := (y - c.Oy) * c.Stride
		for x := x0; x < x1; x++ {
			srcAt := srcRow + (x-x0)*4
			alpha := (uint32(offscreen.Pix[srcAt+3])*opacity + 50) / 100
			if alpha == 0 {
				continue
			}
			var src [4]byte
			for i := range src {
				src[i] = byte((uint32(offscreen.Pix[srcAt+i])*opacity + 50) / 100)
			}
			dstAt := dstBase + (x-c.Ox)*4
			if dstAt+4 <= len(c.Pix) {
				blendPixel(c.Pix[dstAt:dstAt+4], src, alpha)
			}
		}
	}
	text.putScratch(offscreen)
	return nil
}

func paintNodeContent(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	switch n.Kind {
	case ui.KindText:
		if len(n.Runs) > 0 && !n.Marquee {
			return paintTextRuns(c, n, text, style)
		}
		if n.Marquee {
			return paintTextMarquee(c, n.Text, style.Scale120.PhysicalRect(n.Bounds), text,
				style, textSpec(style, n), n.Tabular, textColor(style, n.Tone), n.Underline, n.TextOffset)
		}
		return paintText(c, n.Text, style.Scale120.PhysicalRect(n.Bounds), text, style, textSpec(style, n), n.Tabular, n.Tone, n.Underline)

	case ui.KindMeter:
		if n.Absent {
			return nil
		}
		paintMeter(c, n, style)
		return nil

	case ui.KindCapsule:
		// A bar pill and a panel card are the same chrome on the same
		// background: same fill resolution, same state layers, differing only
		// in radius. A capsule with no explicit Radius stays a stadium, so an
		// empty dot is a circle; a card sets the theme's card radius.
		return paintChrome(c, n, text, style, size, style.Capsule, capsuleInherit(style, n))

	case ui.KindGraph:
		return paintGraph(c, n, style.Scale120.PhysicalRect(n.Bounds), style)

	case ui.KindRadialGauge:
		// A gauge with neither bands nor the half form keeps the legacy
		// painter, byte for byte. Only a node that asked for a scale takes
		// the banded path.
		if n.Form != ui.GaugeFull || len(n.Bands) > 0 {
			return paintBandedGauge(c, n, text, style)
		}
		return paintRadialGauge(c, n, text, style)

	case ui.KindSpinner:
		return paintSpinner(c, n, style)

	case ui.KindWordmark:
		return paintWordmark(c, n, style)

	case ui.KindImage:
		// A node whose raster has not resolved paints nothing but keeps the
		// box it measured, so the card does not reflow when it arrives.
		box := style.Scale120.PhysicalRect(n.Bounds)
		if n.Background {
			radius := 0
			if n.Shape != ui.ShapeInherit || n.Radius > 0 {
				radius = chromeRadius(style, nodeRadius(style, n, 0), box)
			}
			blendBackgroundImage(c, RoundedMask(radius, box.W, box.H), box.X, box.Y, n.Image)
			return nil
		}
		if n.ImageTint {
			if mask := imageAlpha(n.Image, box.W, box.H); mask != nil {
				blendMask(c, mask, box.X, box.Y, textColor(style, n.Tone))
			}
			return nil
		}
		if n.Shape != ui.ShapeInherit || n.Radius > 0 {
			radius := chromeRadius(style, nodeRadius(style, n, 0), box)
			paintImageMasked(c, box, n.Image, RoundedMask(radius, box.W, box.H), textColor(style, n.Tone))
		} else {
			paintImageMasked(c, box, n.Image, nil, textColor(style, n.Tone))
		}
		return nil

	case ui.KindEffect:
		return paintEffect(c, n, style)

	case ui.KindButton:
		if menuButton(n) {
			return paintMenu(c, n, text, style, size)
		}
		return paintButton(c, n, text, style, size)

	case ui.KindDragSource:
		return paintDragHandle(c, n, text, style, size)

	case ui.KindScheduleGrid:
		prev := c.restrict
		c.restrict = intersectClip(c.restrict, style.Scale120.PhysicalRect(n.Bounds))
		if c.restrict.W <= 0 || c.restrict.H <= 0 {
			c.restrict = prev
			return nil
		}
		defer func() { c.restrict = prev }()
		if err := paintScheduleGrid(c, n, text, style); err != nil {
			return err
		}
		for i, child := range n.Children {
			if child == nil {
				return fmt.Errorf("nil schedule event %d", i)
			}
			if err := paintNode(c, child, text, style, size); err != nil {
				return err
			}
		}
		return nil

	case ui.KindIcon:
		return paintIcon(c, n, text, style)

	case ui.KindToggle:
		paintToggle(c, n, style)
		return nil

	case ui.KindSlider:
		paintSlider(c, n, style)
		return nil

	case ui.KindMenu:
		return paintMenu(c, n, text, style, size)

	case ui.KindTextField:
		return paintTextField(c, n, text, style, size)

	case ui.KindScroll, ui.KindVirtualList:
		prev := c.restrict
		c.restrict = intersectClip(c.restrict, style.Scale120.PhysicalRect(n.Bounds))
		if c.restrict.W <= 0 || c.restrict.H <= 0 {
			c.restrict = prev
			return nil
		}
		defer func() { c.restrict = prev }()
		for i, child := range n.Children {
			if child == nil {
				return fmt.Errorf("nil child %d", i)
			}
			if err := paintNode(c, child, text, style, size); err != nil {
				return err
			}
		}
		// The bar paints under the parent's clip, not this view's: a node with
		// a ScrollbarGap places it in the padding beyond its own bounds.
		if n.Horizontal {
			paintScrollEdges(c, n, style)
		}
		c.restrict = prev
		paintScrollThumb(c, n, style)
		return nil

	// A process-table row may carry a flat selection or interaction wash. Its
	// square edge is deliberate: the table surface owns the rounded outline.
	case ui.KindRow:
		if n.Fill == ui.FillContainerHigh && n.Shape == ui.ShapeCard {
			return paintChrome(c, n, text, style, size, style.Capsule, capsuleInherit(style, n))
		}
		fill, fg, layered := rowFill(style, n)
		box := style.Scale120.PhysicalRect(n.Bounds)
		if n.Shape != ui.ShapeInherit {
			radius := chromeRadius(style, nodeRadius(style, n, 0), box)
			blendFill(c, box, radius, 0, fill)
			if layered {
				blendFill(c, box, radius, 0, stateLayer(fg, n.State))
			}
		} else {
			fillRect(c, box, fill)
			if layered {
				fillRect(c, box, stateLayer(fg, n.State))
			}
		}
		inner := style
		inner.Foreground = fg
		if fill.A > 0 {
			inner.ground = fill
		}
		for i, child := range n.Children {
			if child == nil {
				return fmt.Errorf("nil child %d", i)
			}
			if err := paintNode(c, child, text, inner, size); err != nil {
				return err
			}
		}
		return nil

	// Segmented rows own allocation, not chrome: each segment paints itself.
	case ui.KindColumn, ui.KindDropZone, ui.KindSegmented, ui.KindStack:
		if n.Kind == ui.KindDropZone && n.DropActive && n.Fill == ui.FillNone {
			fillRect(c, style.Scale120.PhysicalRect(n.Bounds), style.Track)
		}
		// A drop zone that names a fill is a card whose contents are droppable.
		if n.Kind == ui.KindDropZone && n.Fill != ui.FillNone {
			if err := paintChrome(c, n, text, style, size, style.Capsule, capsuleInherit(style, n)); err != nil {
				return err
			}
			if n.DropActive {
				box := style.Scale120.PhysicalRect(n.Bounds)
				radius := chromeRadius(style, nodeRadius(style, n, capsuleInherit(style, n)), box)
				c.StrokeRounded(box, radius, max(1, style.Scale120.Physical(1)), style.Accent)
			}
			return nil
		}
		for i, child := range n.Children {
			if child == nil {
				return fmt.Errorf("nil child %d", i)
			}
			if err := paintNode(c, child, text, style, size); err != nil {
				return err
			}
		}
		return nil

	case ui.KindSeparator:
		box := style.Scale120.PhysicalRect(n.Bounds)
		box.H = max(box.H, 1)
		if stops := resolveGradient(n, style); stops != nil {
			fillRectGradient(c, box, stops, n.Gradient.AngleDeg, n.GradientOffset, n.Gradient.Motion == ui.GradientLoop)
			return nil
		}
		// A divider is the quiet boundary role. Track is OnSurfaceVariant, a
		// text colour, which reads too loud for a rule between rows.
		fillRect(c, box, style.outlineVariant())
		return nil

	case ui.KindEdgeFade:
		fill := style.rootFill()
		if n.FadeTint > 0 {
			fill = style.accent()
			fill.A = uint8(math.Round(float64(fill.A) * min(n.FadeTint, 1)))
		}
		fillEdgeFade(c, style.Scale120.PhysicalRect(n.Bounds), fill, n.FadeAxis, n.FadeLeading)
		return nil

	case ui.KindTab:
		box := style.Scale120.PhysicalRect(n.Bounds)
		radius := chromeRadius(style, nodeRadius(style, n, 0), box)
		paintInteraction(c, n, box, radius, style.Foreground, style)
		return paintText(c, n.Text, box, text, style, textSpec(style, n), n.Tabular, n.Tone, n.Underline)

	default:
		return fmt.Errorf("unsupported kind %d", n.Kind)
	}
}

func paintScheduleGrid(c *Canvas, n *ui.Node, text *TextRenderer, style Style) error {
	if n.Schedule == nil {
		return fmt.Errorf("schedule grid has no range")
	}
	geometry := n.ScheduleGeometry
	box := style.Scale120.PhysicalRect(n.Bounds)
	axis := style.Scale120.Physical(geometry.AxisWidth)
	colW := style.Scale120.Physical(geometry.ColumnWidth)
	header := style.Scale120.Physical(geometry.HeaderHeight)
	timelineY := style.Scale120.Physical(geometry.TimelineY)
	timelineH := style.Scale120.Physical(geometry.TimelineH)
	line := style.outlineVariant()
	dayStart := n.Schedule.Start.In(n.Schedule.Zone)
	labelNode := &ui.Node{TextRole: theme.RoleCaption}
	labelSpec := textSpec(style, labelNode)
	for day := 0; day < geometry.Days; day++ {
		x := box.X + axis + day*colW
		label := dayStart.AddDate(0, 0, day).Format("Mon 2 Jan")
		if err := paintText(c, label, ui.Rect{X: x + 6, Y: box.Y + 4, W: max(colW-12, 0), H: header - 8}, text, style, labelSpec, false, ui.ToneSubtle, false); err != nil {
			return err
		}
		fillRect(c, ui.Rect{X: x, Y: box.Y + header, W: 1, H: box.H - header}, line)
		for hour := 0; hour <= 24; hour += 3 {
			y := box.Y + timelineY + hour*timelineH/24
			if hour > 0 {
				fillRect(c, ui.Rect{X: x, Y: y, W: colW, H: 1}, line)
			}
			if day == 0 && hour < 24 {
				label := fmt.Sprintf("%02d", hour)
				if err := paintText(c, label, ui.Rect{X: box.X + 4, Y: y - style.Scale120.Physical(7), W: max(axis-style.Scale120.Physical(8), 0), H: style.Scale120.Physical(16)}, text, style, labelSpec, true, ui.ToneSubtle, false); err != nil {
					return err
				}
			}
		}
	}
	fillRect(c, ui.Rect{X: box.X + axis, Y: box.Y + header, W: colW * geometry.Days, H: 1}, line)
	day := n.Schedule.DayIndex(n.Schedule.Now)
	if day >= 0 {
		dayStart, dayEnd := n.Schedule.DayBounds(day)
		now := n.Schedule.Now.In(n.Schedule.Zone)
		if now.Before(dayStart) || !now.Before(dayEnd) {
			day = -1
		}
	}
	if day >= 0 {
		dayStart, dayEnd := n.Schedule.DayBounds(day)
		now := n.Schedule.Now.In(n.Schedule.Zone)
		y := geometry.TimelineY + int(float64(geometry.TimelineH)*float64(now.Sub(dayStart))/float64(dayEnd.Sub(dayStart)))
		x := box.X + axis + day*colW
		fillRect(c, ui.Rect{X: x, Y: box.Y + style.Scale120.Physical(y), W: colW, H: max(style.Scale120.Physical(2), 1)}, style.accent())
	}
	return nil
}

// scrollEdgeFade is the logical width of the fade over a sideways scroll's
// hidden end.
const scrollEdgeFade = 12

// paintScrollEdges fades a sideways scroll into the surface at each end that
// has more beyond it, which is the only sign that it scrolls.
func paintScrollEdges(c *Canvas, n *ui.Node, style Style) {
	box := n.Bounds
	w := min(scrollEdgeFade, box.W/4)
	if n.ScrollOffset > 0 {
		edge := ui.Rect{X: box.X, Y: box.Y, W: w, H: box.H}
		fillEdgeFade(c, style.Scale120.PhysicalRect(edge), style.rootFill(), ui.Horizontal, true)
	}
	if n.ScrollOffset < ui.ScrollMax(n) {
		edge := ui.Rect{X: box.X + box.W - w, Y: box.Y, W: w, H: box.H}
		fillEdgeFade(c, style.Scale120.PhysicalRect(edge), style.rootFill(), ui.Horizontal, false)
	}
}

func paintScrollThumb(c *Canvas, n *ui.Node, style Style) {
	bar := ui.ScrollBar(n)
	if bar.W == 0 || bar.H <= 0 {
		return
	}
	inner := n.Bounds.H - 2*n.Padding
	track := style.Scale120.PhysicalRect(bar)
	trackW := track.W
	c.FillRounded(track, trackW/2, style.Track)
	thumbH := track.H * inner / n.ContentH
	minThumb := style.Scale120.Physical(16)
	if thumbH < minThumb {
		thumbH = minThumb
	}
	if thumbH > track.H {
		thumbH = track.H
	}
	maxOff := n.ContentH - inner
	thumbY := track.Y
	if maxOff > 0 {
		thumbY += (track.H - thumbH) * n.ScrollOffset / maxOff
	}
	c.FillRounded(ui.Rect{X: track.X, Y: thumbY, W: trackW, H: thumbH}, trackW/2, style.Foreground)
}

// dimmedControl fades the inks a toggle, slider or menu paints itself, by the
// same factor a disabled button's foreground takes. They drew no disabled look
// at all, so a dimmed settings row read as live.
func dimmedControl(n *ui.Node, style Style) Style {
	if !n.State.Has(ui.StateDisabled) {
		return style
	}
	fade := func(c Color) Color {
		c.A = uint8(math.Round(float64(c.A) * disabledForeground))
		return c
	}
	accentForeground := fade(style.onAccent())
	style.Track, style.Accent, style.AccentOn, style.Foreground = fade(style.Track), fade(style.Accent), fade(style.AccentOn), fade(style.Foreground)
	style.OnAccent = accentForeground
	return style
}

func toggleBounds(n *ui.Node, style Style) ui.Rect {
	box := style.Scale120.PhysicalRect(n.Bounds)
	if box.W <= 0 || box.H <= 0 {
		return ui.Rect{}
	}
	width, height := ui.ToggleDimensions(style.Metrics)
	height = min(box.H, style.Scale120.Physical(height))
	width = min(box.W, style.Scale120.Physical(width), int(math.Round(float64(height)*ui.ToggleWidth/ui.ToggleHeight)))
	height = min(height, int(math.Round(float64(width)*ui.ToggleHeight/ui.ToggleWidth)))
	box = ui.Rect{X: box.X + (box.W-width)/2, Y: box.Y + (box.H-height)/2, W: width, H: height}
	return box
}

func paintToggle(c *Canvas, n *ui.Node, style Style) {
	if n.Role == "checkbox" {
		paintCheckbox(c, n, dimmedControl(n, style))
		return
	}
	box := toggleBounds(n, style)
	if box.W <= 0 || box.H <= 0 {
		return
	}
	track, knob, outline := style.containerHighest(), style.outline(), style.outline()
	diameter := 16
	on := n.Value != 0
	if on {
		track, knob = style.accent(), style.onAccent()
		diameter = ui.ToggleKnob
	}
	if n.State.Has(ui.StateHovered) || n.State.Has(ui.StatePressed) || n.State.Has(ui.StateFocused) {
		if on {
			knob = resolvePaintRole(style, ui.PaintPrimaryContainer)
		} else {
			knob = style.Track
		}
	}
	if n.State.Has(ui.StatePressed) {
		diameter = 28
	}
	if n.State.Has(ui.StateDisabled) {
		if on {
			track, knob = withAlpha(style.Foreground, 0.12), style.Background
		} else {
			track, knob, outline = withAlpha(style.containerHighest(), 0.12), withAlpha(style.Foreground, 0.38), withAlpha(style.Foreground, 0.12)
		}
		if on {
			diameter = ui.ToggleKnob
		} else {
			diameter = 16
		}
	}
	c.FillRounded(box, box.H/2, track)
	if !on {
		c.StrokeRounded(box, box.H/2, max(1, int(math.Round(float64(box.H)*2/ui.ToggleHeight))), outline)
	}
	knobH := max(1, min(box.H, int(math.Round(float64(box.H)*float64(diameter)/ui.ToggleHeight))))
	cx := box.X + box.H/2
	if on {
		cx = box.X + box.W - box.H/2
	}
	c.FillRounded(ui.Rect{X: cx - knobH/2, Y: box.Y + (box.H-knobH)/2, W: knobH, H: knobH}, knobH/2, knob)
}

func paintCheckbox(c *Canvas, n *ui.Node, style Style) {
	box := style.Scale120.PhysicalRect(n.Bounds)
	radius := style.Scale120.Physical(3)
	c.FillRounded(box, radius, style.Track)
	if n.Value == 0 {
		return
	}
	inset := style.Scale120.Physical(4)
	if inset*2 >= box.W || inset*2 >= box.H {
		inset = 1
	}
	inner := ui.Rect{X: box.X + inset, Y: box.Y + inset, W: box.W - 2*inset, H: box.H - 2*inset}
	c.FillRounded(inner, radius, style.accent())
}

func paintSlider(c *Canvas, n *ui.Node, style Style) {
	box := style.Scale120.PhysicalRect(n.Bounds)
	if box.W <= 0 || box.H <= 0 {
		return
	}
	trackH, handleW, handleH, gap := ui.SliderDimensions(style.Metrics, (n.State.Has(ui.StatePressed) || n.State.Has(ui.StateFocused)) && !n.State.Has(ui.StateDisabled))
	trackH = min(box.H, max(1, style.Scale120.Physical(trackH)))
	handleW = min(box.W, max(1, style.Scale120.Physical(handleW)))
	handleH = min(box.H, max(1, style.Scale120.Physical(handleH)))
	gap = style.Scale120.Physical(gap)
	active, inactive, handle := style.accent(), resolvePaintRole(style, ui.PaintSecondaryContainer), style.accent()
	if n.State.Has(ui.StateDisabled) {
		active, inactive, handle = withAlpha(style.Foreground, 0.38), withAlpha(style.Foreground, 0.12), withAlpha(style.Foreground, 0.38)
	}
	frac := 0.0
	if span := n.Max - n.Min; span > 0 {
		frac = min(max((n.Value-n.Min)/span, 0), 1)
	}
	kx := min(max(box.X+int(math.Round(float64(box.W)*frac))-handleW/2, box.X), box.X+box.W-handleW)
	y := box.Y + (box.H-trackH)/2
	if width := kx - gap - box.X; width > 0 {
		c.FillRounded(ui.Rect{X: box.X, Y: y, W: width, H: trackH}, trackH/2, active)
	}
	if x := kx + handleW + gap; x < box.X+box.W {
		c.FillRounded(ui.Rect{X: x, Y: y, W: box.X + box.W - x, H: trackH}, trackH/2, inactive)
		// The continuous endpoint uses active ink on the inactive track. Step
		// controls snapping, not visual ticks. The round end centres the stop.
		_, stop, _, _ := ui.SliderDimensions(style.Metrics, false)
		stop = min(trackH, max(1, style.Scale120.Physical(stop)))
		cx := box.X + box.W - trackH/2
		stopBox := ui.Rect{X: cx - stop/2, Y: box.Y + (box.H-stop)/2, W: stop, H: stop}
		if stopBox.X >= x && stopBox.X+stopBox.W <= box.X+box.W {
			c.FillRounded(stopBox, stop/2, active)
		}
	}
	handleBox := ui.Rect{X: kx, Y: box.Y + (box.H-handleH)/2, W: handleW, H: handleH}
	c.FillRounded(handleBox, handleW/2, handle)
	paintInteraction(c, n, handleBox, handleW/2, style.onAccent(), style)
}

func paintMeter(c *Canvas, n *ui.Node, style Style) {
	box := style.Scale120.PhysicalRect(n.Bounds)
	if box.W <= 0 || box.H <= 0 {
		return
	}
	thickness := ui.MeterHeight
	if n.Height > 0 {
		thickness = n.Height
	}
	height := min(box.H, max(1, style.Scale120.Physical(thickness)))
	box.Y += (box.H - height) / 2
	box.H = height

	active := toneColor(style, n.Tone, style.accent())
	filled := min(max(int(math.Round(float64(box.W)*n.Value)), 0), box.W)
	gap := style.Scale120.Physical(ui.MeterHeight)
	if filled > 0 {
		c.FillRounded(ui.Rect{X: box.X, Y: box.Y, W: filled, H: box.H}, box.H/2, active)
	}
	start := filled
	if filled > 0 {
		start += gap
	}
	if start < box.W {
		track := ui.Rect{X: box.X + start, Y: box.Y, W: box.W - start, H: box.H}
		c.FillRounded(track, box.H/2, resolvePaintRole(style, ui.PaintSecondaryContainer))
		stop := min(gap, track.W, track.H)
		c.FillRounded(ui.Rect{X: box.X + box.W - stop, Y: box.Y + (box.H-stop)/2, W: stop, H: stop}, stop/2, active)
	}
}

func paintMenu(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	style = dimmedControl(n, style)
	box := style.Scale120.PhysicalRect(n.Bounds)
	field := box
	popup := style.Scale120.PhysicalRect(ui.MenuPopupBounds(n))
	if popup.H > 0 && popup.Y > box.Y {
		field.H = popup.Y - box.Y
	}
	radius := chromeRadius(style, nodeRadius(style, n, 6), field)
	surface, foreground := chromeFill(style, n, style.containerHighest())
	c.FillRounded(field, radius, surface)
	if boundary := style.outlineVariant(); boundary.A > 0 {
		c.StrokeRounded(field, radius, max(style.Scale120.Physical(1), 1), boundary)
	}
	// Scale the logical inset edges rather than subtracting two rounded pad
	// lengths from the edge-scaled field: the latter can leave a fitted label
	// one buffer pixel narrower than the width its measurement reserved.
	textLeft := style.Scale120.Physical(n.Bounds.X + n.Padding)
	textRight := style.Scale120.Physical(n.Bounds.X + n.Bounds.W - n.Padding)
	// The midline is the whole control's: the padding is there for the ends, and
	// taken off the height too it left no room to centre the label in.
	textBox := ui.Rect{X: textLeft, Y: field.Y, W: max(textRight-textLeft, 0), H: field.H}
	textBox = centreLine(textBox, text, style, n)
	_ = paintTextColor(c, n.Text, textBox, text, style, textSpec(style, n), n.Tabular, foreground, n.Underline)
	paintMenuChevron(c, n, text, style)
	return nil
}

// paintMenuOverlays draws open option lists after normal content, preserving
// the panel's paint order while letting a dropdown float over later rows.
func paintMenuOverlays(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	if n == nil || n.Kind == ui.KindEffect {
		return nil
	}
	// An open list floats over the whole panel, as it takes presses there: a
	// scroll viewport does not clip it. The panel keeps the list on its
	// surface (PanelHost.fitOpenMenu).
	for i, child := range n.Children {
		if child == nil {
			return fmt.Errorf("render: nil menu overlay child %d", i)
		}
		if err := paintMenuOverlays(c, child, text, style, size); err != nil {
			return err
		}
	}
	if n.Kind == ui.KindMenu {
		return paintMenuPopup(c, n, text, style, size)
	}
	return nil
}

func paintMenuPopup(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	if n == nil || len(n.Children) == 0 {
		return nil
	}
	style = dimmedControl(n, style)
	list := style.Scale120.PhysicalRect(ui.MenuPopupBounds(n))
	if list.W <= 0 || list.H <= 0 {
		return nil
	}
	radius := style.Scale120.Physical(6)
	// A Material menu sheet sits on SurfaceContainer and lifts off the panel
	// with its shadow.
	surface := style.MenuSheet()
	if ink, ok := style.shadowInk(); ok {
		c.DrawShadow(list, style.Scale120.Physical(6), style.shadowSpreadFor(), ink)
	}
	c.FillRounded(list, radius, surface)
	for _, child := range n.Children {
		if child == nil {
			continue
		}
		// An option is a run of label text, and drawing it here rather than
		// through paintNode keeps the list one pass. A picker's filter well
		// is not an option: it owns chrome of its own, so it goes back through
		// the node painter that knows how to draw it.
		if child.Kind != ui.KindText {
			if err := paintNode(c, child, text, style, size); err != nil {
				return err
			}
			continue
		}
		cb := style.Scale120.PhysicalRect(child.Bounds)
		foreground := textColor(style, child.Tone)
		if child.Value != 0 {
			fill, ink := chromeFill(style, &ui.Node{State: ui.StateSelected}, surface)
			c.FillRounded(cb, style.Scale120.Physical(ui.MenuRowRadius), fill)
			foreground = ink
		}
		if child.State != 0 {
			paintInteraction(c, child, cb, style.Scale120.Physical(ui.MenuRowRadius), foreground, style)
		}
		pad := style.Scale120.Physical(ui.MenuRowInset)
		option := centreLine(ui.Rect{X: cb.X + pad, Y: cb.Y, W: max(cb.W-2*pad, 0), H: cb.H}, text, style, child)
		_ = paintTextColor(c, child.Text, option, text, style, textSpec(style, child), child.Tabular, foreground, child.Underline)
	}
	return nil
}

// menuChevronInset is the room the affordance takes at a menu's trailing edge.
const menuChevronInset = 6

// MenuChevronRoom is the width a menu needs beside its label and padding for
// the chevron to show.
func MenuChevronRoom() int {
	return ui.IconSize(&ui.Node{Kind: ui.KindIcon}) + 2*menuChevronInset
}

// menuButton is a dropdown whose list is laid out elsewhere: a closed menu to
// the eye, a button to the hand.
func menuButton(n *ui.Node) bool { return n.Kind == ui.KindButton && n.Role == "combobox" }

// menuChevronBox places the affordance that marks a menu as something that
// opens, and reports whether there is room for it at all. A menu whose box
// hugs its label already reads as a chip; one given a column to fill does
// not, because it then has the fill, the radius and the left-aligned text of
// a text field, and only a press tells them apart. Where the label leaves no
// room the glyph is withheld rather than drawn over the text.
func menuChevronBox(n *ui.Node, labelW int, iconSize int) (ui.Rect, bool) {
	if n == nil || n.Bounds.W <= 0 || iconSize <= 0 {
		return ui.Rect{}, false
	}
	height := n.Bounds.H
	if len(n.Children) > 0 && n.Children[0] != nil && n.Children[0].Bounds.Y > n.Bounds.Y {
		height = n.Children[0].Bounds.Y - n.Bounds.Y
	}
	size := min(iconSize, height)
	padding := min(max(n.Padding, 0), max(n.Bounds.W/2, 0))
	if size <= 0 || n.Bounds.W-labelW < size+2*menuChevronInset+2*padding {
		return ui.Rect{}, false
	}
	return ui.Rect{
		X: n.Bounds.X + n.Bounds.W - size - menuChevronInset - padding,
		Y: n.Bounds.Y + (height-size)/2,
		W: size, H: size,
	}, true
}

// paintMenuChevron draws that affordance. The label is measured in physical
// units and the box is logical, so the comparison happens in the box's space.
func paintMenuChevron(c *Canvas, n *ui.Node, text *TextRenderer, style Style) {
	if text == nil {
		return
	}
	labelW, _, err := text.Measure(n.Text, textSpec(style, n), n.Tabular)
	if err != nil {
		return
	}
	glyph := &ui.Node{Kind: ui.KindIcon, Icon: "expand_more"}
	labelLogical := style.Scale120.Logical(labelW)
	box, ok := menuChevronBox(n, labelLogical, ui.IconSize(glyph))
	if !ok {
		return
	}
	glyph.IconSize = box.W
	glyph.Bounds = box
	_ = paintIcon(c, glyph, text, style)
}

// FieldTextRect is the logical box a text field's text occupies: inside its
// padding, after a Search field's leading glyph and before its clear glyph.
// Painting and pointer hit testing both read it, so a click lands on the
// glyph the user sees.
func FieldTextRect(n *ui.Node) ui.Rect {
	if n == nil {
		return ui.Rect{}
	}
	mark := 0
	if n.Name == "Search" && !n.Multiline {
		// The leading inset clears the stadium cap. At 26 the glyph was
		// centred 13 from the edge, inside the curve of a 56-tall pill, so it
		// read as crowding the corner rather than sitting in the field.
		mark = searchGlyphInset + searchGlyphSize + searchGlyphGap - n.Padding
	}
	trail := 0
	if clear := SearchClearBox(n); clear.W > 0 {
		trail = clearGlyphInset + clearGlyphSize + clearGlyphGap - n.Padding
	}
	return ui.Rect{
		X: n.Bounds.X + n.Padding + mark,
		Y: n.Bounds.Y + n.Padding,
		W: max(n.Bounds.W-2*n.Padding-mark-trail, 0),
		H: n.Bounds.H - 2*n.Padding,
	}
}

// multilineFieldRadius is a multiline well's corner, in logical pixels.
const multilineFieldRadius = 12

// FieldRadius is the physical corner radius of a text field's well at box,
// its physical bounds. A search well is a pill, not a 6px-radius box. A
// multiline field is a page, and a stadium that tall is an oval the text
// spills out of. The focus ring follows the same silhouette, so it is
// exported rather than re-derived by the host.
func FieldRadius(n *ui.Node, box ui.Rect, scale ui.Scale120) int {
	radius := min(box.W, box.H) / 2
	if n.Multiline {
		radius = min(radius, scale.Physical(multilineFieldRadius))
	}
	return radius
}

func paintTextField(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	style = dimmedControl(n, style)
	box := style.Scale120.PhysicalRect(n.Bounds)
	radius := FieldRadius(n, box, style.Scale120)
	well := style.Capsule
	if well.A == 0 {
		well = style.Track
	}
	c.FillRounded(box, radius, well)
	// A field is a control, so its boundary is the outline token. It used to
	// stroke Rim, which is the floating panel's own edge: the well and the
	// panel it sits on drew the same colour, and neither read as deliberate.
	boundary := style.outlineVariant()
	if n.Editing {
		boundary = style.outline()
	}
	if boundary.A > 0 {
		c.StrokeRounded(box, radius, max(style.Scale120.Physical(1), 1), boundary)
	}
	searchMark := n.Name == "Search" && !n.Multiline
	if searchMark {
		paintSearchGlyph(c, box, style)
	}
	// The trailing clear mirrors the leading one, and only appears once there
	// is something to clear: an empty well would otherwise carry an affordance
	// that does nothing.
	if clear := SearchClearBox(n); clear.W > 0 {
		paintClearGlyph(c, style.Scale120.PhysicalRect(clear), style)
	}
	phys := style.Scale120.PhysicalRect(FieldTextRect(n))
	// One line of text sits on the midline of the well, not against its top
	// edge. paintText draws from the top of the box it is given, which is
	// invisible while a field is only as tall as its text and obvious once it
	// is a 56px pill. The midline is the whole well's: the inset is there for
	// the ends, and taken off the height too it cut descenders.
	if !n.Multiline {
		phys.Y, phys.H = box.Y, box.H
		phys = centreLine(phys, text, style, n)
	}
	// The field narrows the clip to its text box within whatever clip is
	// already in force: replacing it let a field scrolled half out of a
	// scroll view paint its value past the view's edge.
	prev := c.restrict
	visible := intersectClip(prev, phys)
	if visible.W <= 0 || visible.H <= 0 {
		return nil // scrolled wholly out: an empty clip would read as none
	}
	c.restrict = visible
	defer func() { c.restrict = prev }()
	if n.Multiline {
		return paintMultilineField(c, n, text, style, size, phys)
	}
	// A Search field's glass is the affordance; painting Name as a
	// placeholder put bright body text in the well.
	if n.Text == "" && n.Preedit == "" && n.Placeholder == "" && n.Name != "" && !searchMark {
		_ = paintText(c, n.Name, phys, text, style, textSpec(style, n).Italicised(), n.Tabular, n.Tone, false)
	}
	// A masked field draws one bullet per rune. The value, the committed
	// prefix and the preedit all go through the same substitution, or the
	// caret is placed by one string while another is drawn.
	shown := ui.DisplayText(n)
	shownPreedit := ui.DisplayPreedit(n)
	committed := ui.DisplayPrefix(n, n.Cursor)
	tone, placeholder := n.Tone, false
	if n.Text == "" && n.Preedit == "" && n.Placeholder != "" {
		shown, tone = n.Placeholder, ui.ToneSubtle
		placeholder = true
	}
	// An editing field is a window onto its line: the text slides left by
	// ScrollX and is clipped by the box rather than ellipsized, so the caret
	// the user is typing at stays on screen.
	origin := phys
	if n.Editing {
		origin.X -= style.Scale120.Physical(n.ScrollX)
		origin.W += style.Scale120.Physical(n.ScrollX) + phys.W
	}
	if n.Editing && n.SelStart < n.SelEnd && text != nil {
		spec := textSpec(style, n)
		startW, _, _ := text.Measure(ui.DisplayPrefix(n, n.SelStart), spec, n.Tabular)
		endW, _, _ := text.Measure(ui.DisplayPrefix(n, n.SelEnd), spec, n.Tabular)
		fillRect(c, ui.Rect{X: origin.X + startW, Y: phys.Y, W: endW - startW, H: phys.H}, selectionFill(style))
	}
	line := origin
	if placeholder {
		// Guidance has no caret to follow, so it ellipsizes like a label.
		line = phys
	}
	if err := paintText(c, shown, line, text, style, textSpec(style, n), n.Tabular, tone, n.Underline); err != nil {
		return err
	}
	prefixW := 0
	if text != nil && committed != "" {
		if w, _, err := text.Measure(committed, textSpec(style, n), n.Tabular); err == nil {
			prefixW = w
		}
	}
	if shownPreedit != "" {
		pre := origin
		pre.X += prefixW
		pre.W -= prefixW
		if err := paintText(c, shownPreedit, pre, text, style, textSpec(style, n), n.Tabular, n.Tone, n.Underline); err != nil {
			return err
		}
		if pw, _, err := text.Measure(shownPreedit, textSpec(style, n), n.Tabular); err == nil {
			underline := ui.Rect{X: pre.X, Y: pre.Y + pre.H - 1, W: pw, H: 1}
			fillRect(c, underline, style.Foreground)
			prefixW += pw
		}
	}
	caret := ui.Rect{X: origin.X + prefixW, Y: origin.Y, W: 1, H: origin.H}
	if n.Editing {
		fillRect(c, caret, style.accent())
	}
	return nil
}

// selectionFill is the accent at 40%: the text stays readable over it.
func selectionFill(style Style) Color {
	sel := style.accent()
	sel.A = uint8(uint32(sel.A) * 40 / 100)
	return sel
}

// FieldOffsetAt is the byte offset of the grapheme boundary nearest logical
// x in a single-line field, through the same text box and scroll the painter
// uses.
func FieldOffsetAt(n *ui.Node, x int, measure ui.MeasureText) int {
	box := FieldTextRect(n)
	rel := x - box.X
	if n.Editing {
		rel += n.ScrollX
	}
	attrs := ui.TextAttrsOf(n)
	if n.Masked {
		// Bullets have monotone advances, unlike contextual unmasked text.
		// Search grapheme edges so a click never splits an accent or emoji,
		// without shaping all N growing prefixes (quadratic work per click).
		edges := []int{0}
		for pos := 0; pos < len(n.Text); {
			pos = ui.NextGraphemeBoundary(n.Text, pos)
			edges = append(edges, pos)
		}
		lo, hi := 0, len(edges)
		best, bestD := 0, abs(rel)
		for lo < hi {
			mid := lo + (hi-lo)/2
			w, _ := measure(ui.DisplayPrefix(n, edges[mid]), attrs)
			d := abs(w - rel)
			if d < bestD || d == bestD && edges[mid] < best {
				best, bestD = edges[mid], d
			}
			if w < rel {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if best == 0 {
			return 0
		}
		// Rounding can give several edges the winning width. Preserve the
		// exhaustive path's earliest-edge rule, including equidistant clicks.
		width, _ := measure(ui.DisplayPrefix(n, best), attrs)
		first := sort.Search(len(edges), func(i int) bool {
			w, _ := measure(ui.DisplayPrefix(n, edges[i]), attrs)
			return w >= width
		})
		return edges[first]
	}
	// ponytail: unmasked contextual prefixes keep the exhaustive O(n²) path;
	// use shaped cluster positions if long document-field hit testing is needed.
	best, bestD := 0, abs(rel)
	for pos := 0; pos < len(n.Text); {
		pos = ui.NextGraphemeBoundary(n.Text, pos)
		w, _ := measure(ui.DisplayPrefix(n, pos), attrs)
		if d := abs(w - rel); d < bestD {
			best, bestD = pos, d
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func paintMultilineField(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int, phys ui.Rect) error {
	lineH := size
	if text != nil {
		if _, h, err := text.Measure(" ", textSpec(style, n), n.Tabular); err == nil && h > 0 {
			lineH = h
		}
	}
	lines := strings.Split(n.Text, "\n")
	// An editing field skips the lines scrolled off its top; the clip set by
	// the caller hides whatever runs past its bottom.
	scrollY := 0
	if n.Editing {
		scrollY = max(n.ScrollY, 0)
	}
	off := 0
	caretLine, caretCol := 0, 0
	cursor := n.Cursor
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(n.Text) {
		cursor = len(n.Text)
	}
	for i, line := range lines {
		tone := n.Tone
		if n.Text == "" && n.Preedit == "" && n.Placeholder != "" {
			line, tone = n.Placeholder, ui.ToneSubtle
		}
		end := off + len(line)
		if cursor >= off && cursor <= end {
			caretLine, caretCol = i, cursor-off
		}
		if i < scrollY {
			off = end + 1
			continue
		}
		box := phys
		box.Y += (i - scrollY) * lineH
		box.H = lineH
		// The selected span of this line, behind its text. A selection that
		// runs past the line's end also covers the break, one space wide.
		if n.Editing && n.SelStart < n.SelEnd && text != nil && n.SelStart <= end && n.SelEnd >= off {
			spec := textSpec(style, n)
			from, to := max(n.SelStart, off)-off, min(n.SelEnd, end)-off
			startW, _, _ := text.Measure(line[:from], spec, n.Tabular)
			endW, _, _ := text.Measure(line[:to], spec, n.Tabular)
			if n.SelEnd > end {
				spaceW, _, _ := text.Measure(" ", spec, n.Tabular)
				endW += spaceW
			}
			fillRect(c, ui.Rect{X: box.X + startW, Y: box.Y, W: endW - startW, H: box.H}, selectionFill(style))
		}
		if err := paintText(c, line, box, text, style, textSpec(style, n), n.Tabular, tone, n.Underline); err != nil {
			return err
		}
		off = end + 1
	}
	prefixW := 0
	if text != nil && caretCol > 0 && caretLine < len(lines) {
		prefix := lines[caretLine]
		if caretCol < len(prefix) {
			prefix = prefix[:caretCol]
		}
		if w, _, err := text.Measure(prefix, textSpec(style, n), n.Tabular); err == nil {
			prefixW = w
		}
	}
	caret := ui.Rect{X: phys.X + prefixW, Y: phys.Y + (caretLine-scrollY)*lineH, W: 1, H: lineH}
	if n.Editing {
		fillRect(c, caret, style.accent())
	}
	return nil
}

// paintGraph draws a sparkline: a baseline, an area under the primary series,
// an optional thin second series, the primary line, and a dot on the newest
// sample. Values arrive normalised to zero through one; the painter applies no
// scale of its own. Coverage comes from the vector rasterizer, so the line is
// anti-aliased at every render scale.
func paintGraph(c *Canvas, n *ui.Node, box ui.Rect, style Style) error {
	if n.Absent || box.W <= 0 || box.H <= 0 || len(n.Values) == 0 {
		return nil
	}
	scale := float32(style.Scale120) / float32(ui.ScaleUnit)
	if scale <= 0 {
		scale = 1
	}
	stroke := max(1.5*scale, 1)
	dot := 1.5 * scale
	inset := max(stroke/2, dot)
	window := max(n.Window, len(n.Values), len(n.SecondValues))
	line := toneColor(style, n.Tone, style.accent())

	fillRect(c, ui.Rect{X: box.X, Y: box.Y + box.H - 1, W: box.W, H: 1}, style.Track)
	rasterizer := vector.NewRasterizer(box.W, box.H)
	mask := image.NewAlpha(image.Rect(0, 0, box.W, box.H))

	primary := smoothLine(sparklinePoints(n.Values, window, box.W, box.H, inset))
	if len(primary) >= 2 {
		rasterizeArea(rasterizer, mask, primary, float32(box.H))
		blendMask(c, mask, box.X, box.Y, withAlpha(line, 0.18))
	}
	if len(n.SecondValues) > 0 {
		second := smoothLine(sparklinePoints(n.SecondValues, window, box.W, box.H, inset))
		rasterizeStroke(rasterizer, mask, second, max(scale, 1))
		blendMask(c, mask, box.X, box.Y, style.Secondary)
	}
	rasterizeStroke(rasterizer, mask, primary, stroke)
	blendMask(c, mask, box.X, box.Y, line)
	newest := primary[len(primary)-1]
	rasterizeCircle(rasterizer, mask, newest, dot, 12)
	blendMask(c, mask, box.X, box.Y, line)
	return nil
}

// withAlpha scales a colour's alpha by f.
func withAlpha(col Color, f float64) Color {
	col.A = uint8(float64(col.A)*f + 0.5)
	return col
}

// paintText shapes at the physical size and blends the mask at the box origin.
//
// Truncation happens here rather than in layout because it needs cluster
// measurement, which the text renderer owns. The box is already physical, so
// the available width is compared in the same units the shaper reports.
func paintText(c *Canvas, s string, box ui.Rect, text *TextRenderer, style Style, spec TextSpec, tabular bool, tone ui.Tone, underline bool) error {
	return paintTextColor(c, s, box, text, style, spec, tabular,
		textColor(style, tone), underline)
}

// textSpec resolves the one spec a node's text is measured and painted with:
// its semantic role, the weight and slant the node asks for on top of that
// role, and the physical size for the surface's render scale.
//
// Measurement and paint both come through here, so a label cannot be measured
// at one weight and drawn at another.
func textSpec(style Style, n *ui.Node) TextSpec {
	return SpecFor(style, ui.TextAttrsOf(n))
}

// SpecFor resolves the spec for one measurement or paint request. Layout
// measures through it and paint resolves through it, which is what keeps a
// medium-weight label from being measured as regular body text and then drawn
// wider than the space reserved for it.
func SpecFor(style Style, attrs ui.TextAttrs) TextSpec {
	spec := style.Type.Spec(attrs.Role)
	if spec.Size <= 0 {
		// A style assembled without a role table -- a surface painting before
		// its theme resolved -- still measures at the one size it carries.
		spec = TextSpec{Family: style.Type.Family, Size: style.Size, Weight: 400}
	}
	if attrs.Bold {
		spec = spec.Bolder()
	}
	if attrs.Italic {
		spec = spec.Italicised()
	}
	return spec.AtSize(style.Scale120.Physical(spec.Size))
}

func paintTextColor(c *Canvas, s string, box ui.Rect, text *TextRenderer, style Style, spec TextSpec, tabular bool, fg Color, underline bool) error {
	fitted, mask, err := fitText(s, box, text, spec, tabular)
	if err != nil || fitted == "" {
		return err
	}
	// Weight and slant are resolved faces now, not a re-blend at an offset
	// and a sheared mask. The scanner returns the closest cut it has, so a
	// family with no bold degrades to its regular rather than to a smear.
	blendMask(c, mask.Alpha, box.X, box.Y, fg)
	finishText(c, mask, box, spec, fg, underline)
	return nil
}

// fitText truncates s to box and rasterises what is left. An empty result
// means nothing fits, not even an ellipsis.
func fitText(s string, box ui.Rect, text *TextRenderer, spec TextSpec, tabular bool) (string, Mask, error) {
	if s == "" || box.W <= 0 {
		return "", Mask{}, nil
	}
	fitted, _, err := text.Truncate(s, spec, box.W, tabular)
	if err != nil || fitted == "" {
		return "", Mask{}, err
	}
	// Raster with the same flag measurement used, or the drawn run and the
	// space reserved for it would disagree.
	mask, err := text.Raster(fitted, spec, tabular)
	if err != nil {
		return "", Mask{}, err
	}
	return fitted, mask, nil
}

// finishText paints what a text mask carries beyond coverage: colour glyphs
// and the underline.
func finishText(c *Canvas, mask Mask, box ui.Rect, spec TextSpec, fg Color, underline bool) {
	if mask.Color != nil {
		paintImage(c, ui.Rect{X: box.X, Y: box.Y, W: mask.Color.Width, H: mask.Color.Height}, mask.Color)
	}
	if underline {
		th := max(spec.Size/16, 1)
		rule := ui.Rect{X: box.X, Y: box.Y + box.H - th, W: min(mask.Advance, box.W), H: th}
		fillRect(c, rule, fg)
	}
}

// paintTextRuns paints a text node whose runs carry their own tones. The text
// is truncated and rasterised whole, as paintText does, so every glyph lands
// where the plain text's would; the runs only split that one mask into
// column bands. A run truncation cut off gives way to the run before it,
// which also colours the ellipsis.
func paintTextRuns(c *Canvas, n *ui.Node, text *TextRenderer, style Style) error {
	box := style.Scale120.PhysicalRect(n.Bounds)
	spec := textSpec(style, n)
	fitted, mask, err := fitText(n.Text, box, text, spec, n.Tabular)
	if err != nil || fitted == "" {
		return err
	}
	kept := len(fitted)
	if fitted != n.Text {
		kept -= len(ellipsis)
	}
	width := mask.Alpha.Bounds().Dx()
	height := mask.Alpha.Bounds().Dy()
	x := 0
	for i, run := range n.Runs {
		end := width
		if i+1 < len(n.Runs) && n.Runs[i+1].Start < kept {
			w, _, err := text.Measure(fitted[:run.End], spec, n.Tabular)
			if err != nil {
				return err
			}
			end = min(w, width)
		}
		blendMaskBand(c, mask.Alpha, ui.Rect{X: x, W: end - x, H: height}, box.X, box.Y, textColor(style, run.Tone))
		if end == width {
			break
		}
		x = end
	}
	finishText(c, mask, box, spec, textColor(style, n.Tone), n.Underline)
	return nil
}

// maxMarqueeRunes bounds the run handed to shaping and rasterisation. The
// cell clips whatever overflows, so more glyphs than this can never be seen,
// and an unbounded run from a property or file name must not size a mask.
const maxMarqueeRunes = 512

// clipMarqueeText truncates before measurement, on a rune boundary.
func clipMarqueeText(s string) string {
	if utf8.RuneCountInString(s) <= maxMarqueeRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxMarqueeRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func marqueeMetrics(text *TextRenderer, s string, spec TextSpec, tabular bool) (advance, gap, cycle int, err error) {
	advance, _, err = text.Measure(s, spec, tabular)
	if err != nil {
		return 0, 0, 0, err
	}
	gap, _, err = text.Measure(strings.Repeat(" ", 8), spec, tabular)
	if err != nil {
		return 0, 0, 0, err
	}
	return advance, gap, advance + gap, nil
}

// paintTextMarquee draws an overflowing text run in a clipped cell. The
// second copy makes the transition seamless at the cycle boundary; a run that
// fits uses the ordinary truncation path so the resolver can safely leave this
// flag set as intent on the retained node.
func paintTextMarquee(c *Canvas, s string, box ui.Rect, text *TextRenderer, style Style, spec TextSpec, tabular bool, fg Color, underline bool, offset int) error {
	if s == "" || box.W <= 0 || box.H <= 0 {
		return nil
	}
	s = clipMarqueeText(s)
	advance, _, cycle, err := marqueeMetrics(text, s, spec, tabular)
	if err != nil {
		return err
	}
	if advance <= box.W || cycle <= 0 {
		return paintTextColor(c, s, box, text, style, spec, tabular, fg, underline)
	}

	mask, err := text.Raster(s, spec, tabular)
	if err != nil {
		return err
	}
	offset %= cycle
	if offset < 0 {
		offset += cycle
	}
	old := c.restrict
	clip := intersectClip(old, box)
	if clip.W <= 0 || clip.H <= 0 {
		return nil
	}
	c.restrict = clip
	defer func() { c.restrict = old }()

	for x := box.X - offset; x < box.X+box.W; x += cycle {
		blendMask(c, mask.Alpha, x, box.Y, fg)
		if mask.Color != nil {
			paintImage(c, ui.Rect{X: x, Y: box.Y, W: mask.Color.Width, H: mask.Color.Height}, mask.Color)
		}
		if underline {
			th := max(spec.Size/16, 1)
			fillRect(c, ui.Rect{X: x, Y: box.Y + box.H - th, W: mask.Advance, H: th}, fg)
		}
	}
	return nil
}

// State-layer opacities from the catalogue's colour recipe. The layer is the
// resolved fill's own paired foreground, so one recipe covers every fill in
// light and dark palettes without inventing hover RGB.
const (
	hoverLayerAlpha    = 0.08
	focusLayerAlpha    = 0.10
	draggedLayerAlpha  = 0.16
	pressedLayerAlpha  = 0.12
	disabledForeground = 0.38
	// scrimAlpha dims the content behind a modal surface enough to push it
	// back without hiding it, which is what separates a shield from a plate.
	scrimAlpha = 0.32
)

// chromeFill resolves what a filled node paints and the foreground its contents
// must use to stay legible. Fill and foreground travel together: every fill
// carries the only label colour that reads on it.
//
// base is the kind's resting fill, which differs by kind rather than by token:
// a capsule or card rests on the high container, a control resting on one of
// those needs the level above it.
// rowFill resolves a table row's wash. A hovered row that names hover roles
// takes them as a solid fill and foreground instead of the translucent state
// layer; any other row keeps its declared fill and the layer.
func rowFill(style Style, n *ui.Node) (fill, fg Color, layered bool) {
	if n.State.Has(ui.StateHovered) && n.HoverFill != ui.PaintUnset {
		ink := style.Foreground
		if n.HoverInk != ui.PaintUnset {
			ink = resolvePaintRole(style, n.HoverInk)
		}
		return resolvePaintRole(style, n.HoverFill), ink, false
	}
	if n.Fill == ui.FillRole {
		return resolvePaintRole(style, n.FillRole), resolvePaintRole(style, n.InkRole), true
	}
	fill, fg = fillPair(style, n.Fill, Color{})
	return fill, fg, true
}

func chromeFill(style Style, n *ui.Node, base Color) (fill, fg Color) {
	// Selection outranks the declared fill and keeps its tonal foreground pair.
	if n.State.Has(ui.StateSelected) {
		if style.Selected.A > 0 {
			return style.Selected, style.OnSelected
		}
		return resolvePaintRole(style, ui.PaintSecondaryContainer), resolvePaintRole(style, ui.PaintOnSecondaryContainer)
	}
	if n.Fill == ui.FillRole {
		return resolvePaintRole(style, n.FillRole), resolvePaintRole(style, n.InkRole)
	}
	// A destructive outline is error-toned rather than a solid red block. The
	// tone lives on the node, so it is resolved here and not in the table.
	if n.Fill == ui.FillOutline && n.Tone == ui.ToneError {
		return Color{}, style.Error
	}
	return fillPair(style, n.Fill, base)
}

// fillPair is the fill-to-foreground table: one entry per role in design D6,
// resolved without a node so that a caller holding only a fill gets the same
// answer a painted node would. chromeFill layers the node's selection and
// tone over it; capsuleFill and capsuleForeground read the two halves.
//
// Keeping the table in one function is what stops the halves drifting. An
// earlier split resolved the accent's foreground two different ways, which
// agreed only because the two fields happened to hold the same token.
//
// base is the kind's resting fill, which differs by kind rather than by
// token: a capsule or card rests on the high container, a control resting on
// one of those needs the level above it.
func fillPair(style Style, fill ui.Fill, base Color) (Color, Color) {
	switch fill {
	case ui.FillAccent:
		return style.accent(), style.onAccent()
	case ui.FillContainer:
		return style.Container, style.OnContainer
	case ui.FillContainerHigh:
		return style.Capsule, style.Foreground
	case ui.FillContainerHighest:
		return style.containerHighest(), style.Foreground
	case ui.FillSoft:
		// A muted accent wash. Contents keep the surface foreground, so a
		// selected launcher row does not read as a primary-on-white chip.
		return wash(style.Accent, style.Capsule), style.Foreground
	case ui.FillError:
		return style.Error, style.onError()
	case ui.FillErrorContainer:
		return style.errorContainer()
	case ui.FillNoteSun, ui.FillNoteMint, ui.FillNoteSky, ui.FillNoteRose, ui.FillNoteLilac:
		paper, ink, _ := PaperPair(fill)
		return paper, ink
	case ui.FillScrim, ui.FillScrimFadeLeading, ui.FillScrimFadeTrailing:
		// The wash is the scrim token at the shield's alpha, so the content
		// behind it survives the composite. Contents keep the surface
		// foreground; a shield carries none today.
		dim := style.scrim()
		dim.A = uint8(math.Round(float64(dim.A) * scrimAlpha))
		return dim, style.Foreground
	case ui.FillOutline, ui.FillOutlineVariant:
		// Outlined chrome keeps whatever its parent painted; only the
		// boundary and the label mark it.
		return Color{}, style.Foreground
	}
	return base, style.Foreground
}

// chromeRadius clamps a logical radius to half the node's short side, so a
// stadium is the most any chrome can round to and a square icon button is a
// circle. A logical radius of zero asks for that stadium outright.
func chromeRadius(style Style, logical int, box ui.Rect) int {
	half := min(box.W, box.H) / 2
	if logical <= 0 {
		return half
	}
	return min(style.Scale120.Physical(logical), half)
}

// tightRadius is the physical radius of a node's TightCorners.
func tightRadius(style Style, n *ui.Node, radius int) int {
	if n.TightCorners == 0 {
		return radius
	}
	return min(style.Scale120.Physical(style.Shapes.ExtraSmall), radius)
}

// capsuleInherit is the radius a capsule inherits before its own shape
// applies: the card radius for a card, else the surface's.
func capsuleInherit(style Style, n *ui.Node) int {
	if n.Fill == ui.FillContainerHigh && style.CardRadius > 0 {
		return style.CardRadius
	}
	return style.Radius
}

// CapsuleRadius is the logical corner radius a capsule paints with; zero means
// half its shorter side. A blur region that must follow the painted capsule
// reads it rather than re-deriving the rule.
func CapsuleRadius(style Style, n *ui.Node) int {
	return nodeRadius(style, n, capsuleInherit(style, n))
}

// nodeRadius resolves the logical corner radius one node paints with, in
// precedence order: an explicit pixel override, then the shape role it names,
// then the radius its surface passes down.
//
// A shape role wins over the base radius rather than scaling with it, which is
// what keeps a stadium a stadium at radius zero and at radius 32.
func nodeRadius(style Style, n *ui.Node, inherit int) int {
	if n == nil {
		return inherit
	}
	if n.Radius > 0 {
		return n.Radius
	}
	if r := style.Shapes.For(n.Shape, inherit); r != inherit {
		if r == ShapeHalf {
			return 0 // chromeRadius reads zero as "half the box"
		}
		return r
	}
	return inherit
}

// stateLayer returns the overlay a node's resolved interaction state composites
// over its fill, or a zero colour when it is at rest.
func stateLayer(fg Color, state ui.Interaction) Color {
	var alpha float64
	switch {
	case state.Has(ui.StateDisabled):
		return Color{}
	case state.Has(ui.StateDragged):
		alpha = draggedLayerAlpha
	case state.Has(ui.StatePressed):
		alpha = pressedLayerAlpha
	case state.Has(ui.StateFocused):
		alpha = focusLayerAlpha
	case state.Has(ui.StateHovered):
		alpha = hoverLayerAlpha
	default:
		return Color{}
	}
	return Color{R: fg.R, G: fg.G, B: fg.B, A: uint8(math.Round(float64(fg.A) * alpha))}
}

// interactionLayer resolves one state wash from the render copy's progress.
// A state without an animator paints at full strength; animated hosts clear
// the state bit when progress is zero.
func interactionLayer(fg Color, n *ui.Node) Color {
	if n.State.Has(ui.StateDisabled) {
		return Color{}
	}
	alpha := 0.0
	if n.State.Has(ui.StateFocused) {
		alpha = focusLayerAlpha
	}
	if n.State.Has(ui.StateDragged) {
		alpha = draggedLayerAlpha
	}
	if n.State.Has(ui.StateHovered) {
		p := min(max(n.HoverProgress, 0), 1)
		if p == 0 {
			p = 1
		}
		alpha = max(alpha, hoverLayerAlpha*p)
	}
	if n.State.Has(ui.StatePressed) {
		p := min(max(n.PressProgress, 0), 1)
		if p == 0 {
			p = 1
		}
		alpha = max(alpha, pressedLayerAlpha*p)
	}
	return withAlpha(fg, alpha)
}

// paintInteraction overlays the animated state wash and any press ripple on
// the node's physical box. Ripple origin is converted as an output point, then
// made local to the mask so offset controls and fractional scales align.
//
// The ripple is the pressed state layer spreading from the press point, so it
// paints at the pressed layer's strength. RippleDisc's alpha is the disc's own
// fade, not an opacity: at full strength an accent button's disc was its label
// colour, hiding the fill and the label until it faded (sysc-2119).
func paintInteraction(c *Canvas, n *ui.Node, box ui.Rect, radius int, fg Color, style Style) {
	inner := tightRadius(style, n, radius)
	if layer := interactionLayer(fg, n); layer.A > 0 {
		blendFillCorners(c, box, radius, inner, n.TightCorners, layer)
	}
	if n.Ripple.Phase <= 0 || n.Ripple.Phase >= 1 {
		return
	}
	logicalR, alpha := ui.RippleDisc(n.Ripple.Phase, n.Bounds, n.Ripple.X, n.Ripple.Y)
	if alpha <= 0 || logicalR <= 0 {
		return
	}
	cx := style.Scale120.Physical(n.Ripple.X) - box.X
	cy := style.Scale120.Physical(n.Ripple.Y) - box.Y
	disc := logicalR * float64(style.Scale120) / 120
	x0, y0, x1, y1 := c.clip(box)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	blendMask(c, rippleMask(box.W, box.H, radius, inner, n.TightCorners, cx, cy, disc, image.Rect(x0-box.X, y0-box.Y, x1-box.X, y1-box.Y)), x0, y0, withAlpha(fg, pressedLayerAlpha*alpha))
}

// paintChrome draws one filled, optionally outlined, optionally state-layered
// rounded node and then its contents. Buttons, capsules, and cards share it so
// a control cannot acquire chrome that differs from the pill beside it.
// radius is the logical corner radius to use when the node does not carry one;
// zero asks for a stadium.
func sourceMarkerColor(value string) (Color, bool) {
	if len(value) != 7 || value[0] != '#' {
		return Color{}, false
	}
	parsed, err := strconv.ParseUint(value[1:], 16, 24)
	if err != nil {
		return Color{}, false
	}
	return Color{R: uint8(parsed >> 16), G: uint8(parsed >> 8), B: uint8(parsed), A: 255}, true
}

// visibleRoundedMask builds a chrome fill's mask for only the part of the box
// the frame can see, and reports where to place it. A mask for a whole tall
// surface runs to tens of megabytes, which the geometry cache refuses, so the
// frame rebuilt it every time (GH #454). A nil mask paints nothing.
func visibleRoundedMask(c *Canvas, radius int, box ui.Rect) (*image.Alpha, int, int) {
	x0, y0, x1, y1 := c.clip(box)
	if x0 >= x1 || y0 >= y1 {
		return nil, 0, 0
	}
	in := image.Rect(x0-box.X, y0-box.Y, x1-box.X, y1-box.Y)
	return RoundedMaskIn(radius, box.W, box.H, in), x0, y0
}

// ChromeBounds keeps an explicitly sized shape centred in a larger pointer
// slot. Layout and hit testing keep Bounds; painting and blur use this box.
func ChromeBounds(n *ui.Node) ui.Rect {
	box := n.Bounds
	if n.Width > 0 && n.MinWidth > n.Width {
		w := min(box.W, n.Width)
		box.X, box.W = box.X+(box.W-w)/2, w
	}
	if n.Height > 0 && n.MinHeight > n.Height {
		h := min(box.H, n.Height)
		box.Y, box.H = box.Y+(box.H-h)/2, h
	}
	return box
}

func paintChrome(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int, base Color, radiusLogical int) error {
	box := style.Scale120.PhysicalRect(ChromeBounds(n))
	radius := chromeRadius(style, nodeRadius(style, n, radiusLogical), box)
	radius = ui.MorphRadius(radius, n.PressProgress)
	fill, fg := chromeFill(style, n, base)
	if angle, ok := scrimFadeAngle(n.Fill); ok && fill.A > 0 && !n.State.Has(ui.StateSelected) {
		clear := fill
		clear.A = 0
		mask, mx, my := visibleRoundedMask(c, radius, box)
		blendMaskGradientIn(c, mask, mx, my, box,
			[]gradientStop{{at: 0, c: fill}, {at: scrimFadeEnd, c: clear}}, angle, 0, false)
	} else if stops := resolveGradient(n, style); fill.A > 0 && stops != nil {
		mask, mx, my := visibleRoundedMask(c, radius, box)
		blendMaskGradientIn(c, mask, mx, my, box, quietChromeGradient(stops, fill),
			n.Gradient.AngleDeg, n.GradientOffset, false)
	} else {
		blendFillCorners(c, box, radius, tightRadius(style, n, radius), n.TightCorners, fill)
	}
	// An explicit stroke marks a card that has to stand out from its
	// neighbours -- a critical notification -- independently of the fill and of
	// any interaction state.
	if n.Stroke > 0 {
		strokeCol := capsuleFill(style, n.StrokeFill)
		if n.StrokeFill == ui.FillNone {
			strokeCol = style.Accent
		}
		if n.StrokeFill == ui.FillOutline {
			// The outline token fills nothing and marks only the boundary,
			// so as a stroke colour it is the rim the outlined cards draw.
			strokeCol = style.outline()
		}
		if sourceColor, ok := sourceMarkerColor(n.StrokeColor); ok {
			strokeCol = sourceColor
		}
		if n.StrokeFill == ui.FillOutlineVariant {
			strokeCol = style.outlineVariant()
		}
		c.StrokeRounded(box, radius, max(1, style.Scale120.Physical(n.Stroke)), strokeCol)
	}
	if n.Fill == ui.FillOutline {
		boundary := style.outline()
		if n.Tone == ui.ToneError {
			boundary = style.Error
		}
		c.StrokeRounded(box, radius, max(1, style.Scale120.Physical(1)), boundary)
	}
	// The layer sits over the resolved fill and under the contents, so a label
	// never dims along with its own hover wash.
	paintInteraction(c, n, box, radius, fg, style)
	if n.State.Has(ui.StateDisabled) {
		fg = Color{R: fg.R, G: fg.G, B: fg.B, A: uint8(math.Round(float64(fg.A) * disabledForeground))}
	}

	inner := style
	inner.Foreground = fg
	if fill.A > 0 {
		inner.ground = fill
	}
	if n.State.Has(ui.StateSelected) && style.Selected.A > 0 {
		// Toned text is matched to the resting grounds, not to this fill.
		inner.Subtle, inner.AccentText, inner.ErrorText = fg, fg, fg
	}
	if len(n.Children) > 0 {
		for i, child := range n.Children {
			if child == nil {
				return fmt.Errorf("chrome child %d is nil", i)
			}
			if err := paintNode(c, child, text, inner, size); err != nil {
				return err
			}
		}
		return nil
	}
	if n.Text == "" {
		return nil
	}
	label := ui.Rect{
		X: n.Bounds.X + n.Padding,
		Y: n.Bounds.Y + n.Padding,
		W: n.Bounds.W - 2*n.Padding,
		H: n.Bounds.H - 2*n.Padding,
	}
	labelBox := style.Scale120.PhysicalRect(label)
	spec := textSpec(inner, n)
	return paintCentredTextColor(c, n.Text, labelBox, text, spec, n.Tabular, fg, n.Underline)
}

// scrimFadeEnd is where a fading scrim reaches clear, as a fraction of the
// card's width.
const scrimFadeEnd = 0.7

// scrimFadeAngle names the gradient axis for a fading scrim: zero degrees
// starts at the leading edge, 180 at the trailing one.
func scrimFadeAngle(fill ui.Fill) (float64, bool) {
	switch fill {
	case ui.FillScrimFadeLeading:
		return 0, true
	case ui.FillScrimFadeTrailing:
		return 180, true
	}
	return 0, false
}

// quietChromeGradient keeps declared semantic stops close to the resolved
// solid fill. Buttons gain depth without turning the theme's accent roles into
// a second, louder palette.
func quietChromeGradient(stops []gradientStop, fill Color) []gradientStop {
	const firstTint, lastTint = 0.10, 0.06
	last := len(stops) - 1
	for i := range stops {
		strength := firstTint
		if last > 0 {
			strength += (lastTint - firstTint) * float64(i) / float64(last)
		}
		stops[i].c = LerpColor(fill, stops[i].c, strength)
	}
	return stops
}

// paintIcon draws one named glyph, centred in the node's box. The glyph takes
// the colour its Tone names, resolved the same way text is: ToneNormal is the
// foreground it inherited from the chrome around it, and an icon still takes
// no fill of its own. A name the Material subset does not carry falls back to
// the project catalogue, which is where the weather glyphs live.
func paintIcon(c *Canvas, n *ui.Node, text *TextRenderer, style Style) error {
	if n.Icon == "" {
		return nil
	}
	size := style.Scale120.Physical(ui.IconSize(n))
	if size <= 0 {
		return fmt.Errorf("render: icon %q has no size", n.Icon)
	}
	if done, err := paintArt(c, n, style, size); done || err != nil {
		return err
	}
	mask, project, err := rasterIcon(text, n, size)
	if err != nil {
		return err
	}
	box := style.Scale120.PhysicalRect(n.Bounds)
	b := mask.Alpha.Bounds()
	x := box.X + (box.W-b.Dx())/2
	y := box.Y + (box.H-b.Dy())/2
	if project {
		// The project font draws flush left in an advance wider than its
		// ink, so the advance is not what to centre.
		if lo, hi, ok := projectInkSpan(text, n, size); ok {
			x = box.X + (box.W-(hi-lo))/2 - lo
		}
	}
	blendMask(c, mask.Alpha, x, y, textColor(style, n.Tone))
	if n.Fill == ui.FillError {
		badge := min(style.Scale120.Physical(6), min(box.W, box.H))
		fillRoundedRect(c, ui.Rect{X: box.X + box.W - badge, Y: box.Y, W: badge, H: badge}, badge/2, style.Error)
	}
	return nil
}

// rasterIcon resolves an icon node's name to a mask at size. Shell chrome
// asks the Material subset first; a plugin icon asks the project catalogue
// first, the order its name was converted in, so the two catalogues' shared
// names paint the same glyph whether or not the plugin sized the icon.
// It also reports whether the glyph came from the project font.
func rasterIcon(text *TextRenderer, n *ui.Node, size int) (Mask, bool, error) {
	if n.IconProjectFirst {
		if _, ok := IconByName(n.Icon); ok {
			mask, err := text.RasterProjectIconIn(n.Icon, size)
			return mask, true, err
		}
	}
	mask, err := text.RasterMaterialIcon(n.Icon, size)
	if err != nil && !ValidMaterialIcon(n.Icon) {
		mask, err = text.RasterProjectIconIn(n.Icon, size)
		return mask, true, err
	}
	return mask, false, err
}

// projectInkSpan is the horizontal extent, within its mask, of the ink a
// project icon paints. A sprite reports the union over its poses, so every
// pose takes one offset and the figure does not shift sideways as it moves.
func projectInkSpan(text *TextRenderer, n *ui.Node, size int) (lo, hi int, ok bool) {
	poses := n.Frames
	if len(poses) == 0 {
		poses = []string{n.Icon}
	}
	lo, hi = math.MaxInt, -1
	for _, pose := range poses {
		if _, project := IconByName(pose); !project {
			continue
		}
		mask, err := text.RasterProjectIconIn(pose, size)
		if err != nil {
			continue
		}
		b := mask.Alpha.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			row := mask.Alpha.Pix[(y-b.Min.Y)*mask.Alpha.Stride:]
			for x := 0; x < b.Dx(); x++ {
				if row[x] > 0 {
					lo, hi = min(lo, x), max(hi, x+1)
				}
			}
		}
	}
	return lo, hi, hi > lo
}

// paintWordmark blends the embedded SYSC mark into its measured box, tinted
// with the accent. It mirrors paintIcon: rasterise a mask at the physical
// size that was measured, then blend it with one colour. The mark is scaled
// to the box rather than centred in it, because the shell derives the box
// from WordmarkAspect and the two agree by construction.
func paintWordmark(c *Canvas, n *ui.Node, style Style) error {
	box := style.Scale120.PhysicalRect(n.Bounds)
	if box.W <= 0 || box.H <= 0 {
		return nil
	}
	mask, err := markMask(n.Mark, box.W, box.H)
	if err != nil {
		return fmt.Errorf("render: wordmark: %w", err)
	}
	if mask == nil {
		return nil
	}
	if stops := resolveGradient(n, style); stops != nil {
		blendMaskGradient(c, mask, box.X, box.Y, stops, n.Gradient.AngleDeg, n.GradientOffset, n.Gradient.Motion == ui.GradientLoop)
		return nil
	}
	blendMask(c, mask, box.X, box.Y, style.accent())
	return nil
}

func resolvePaintRole(style Style, role ui.PaintRole) Color {
	switch role {
	case ui.PaintPrimary:
		return style.Accent
	case ui.PaintSecondary:
		return style.Secondary
	case ui.PaintTertiary:
		return style.Tertiary
	case ui.PaintOnSurfaceVariant:
		return style.Track
	case ui.PaintOnSurface:
		return style.Foreground
	case ui.PaintSurface:
		return style.Background
	default:
		if role > ui.PaintUnset && role < ui.PaintRoleCount && style.Roles[role].A > 0 {
			return style.Roles[role]
		}
		return style.Accent
	}
}

func resolveGradient(n *ui.Node, style Style) []gradientStop {
	count := n.Gradient.Count
	if count < 2 || count > 4 || math.IsNaN(n.GradientOffset) || math.IsInf(n.GradientOffset, 0) {
		return nil
	}
	stops := make([]gradientStop, count)
	for i := 0; i < count; i++ {
		s := n.Gradient.Stops[i]
		if math.IsNaN(s.At) || math.IsInf(s.At, 0) || i > 0 && s.At < n.Gradient.Stops[i-1].At {
			return nil
		}
		stops[i] = gradientStop{at: s.At, c: resolvePaintRole(style, s.Role)}
	}
	return stops
}

// A button is a stadium unless it carries an explicit card radius.
//
// An unfilled icon-only button is Material's standard icon button: no
// container at rest and an on-surface-variant glyph, with the state layers
// as its only chrome. A caller that wants the chip declares a fill. Bare
// keeps its own glyph colour, and an error tone keeps the chip that
// carries it.
func paintButton(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	standardIcon := isIconOnly(n) && !n.Bare && n.Tone != ui.ToneError
	if (n.Tone == ui.ToneSubtle || standardIcon) && n.Fill == ui.FillNone {
		ghostStyle := style
		ghostStyle.Foreground = style.Subtle
		return paintChrome(c, n, text, ghostStyle, size, Color{}, 0)
	}
	if n.Bare && n.Fill == ui.FillNone {
		return paintChrome(c, n, text, style, size, Color{}, 0)
	}
	return paintChrome(c, n, text, style, size, style.containerHighest(), 0)
}

// isIconOnly reports a button whose whole content is one glyph: no label of
// its own and a sole icon child. Its accessible name lives on Name.
func isIconOnly(n *ui.Node) bool {
	return n.Text == "" && len(n.Children) == 1 && n.Children[0] != nil && n.Children[0].Kind == ui.KindIcon
}

func paintDragHandle(c *Canvas, n *ui.Node, text *TextRenderer, style Style, size int) error {
	ghost := *n
	ghost.Fill = ui.FillNone
	return paintChrome(c, &ghost, text, style, size, Color{}, 0)
}

// capsuleFill resolves the colour a named fill paints, for a caller that has a
// fill but no node -- an explicit stroke, or a surface composing chrome ahead
// of layout. It rests on the capsule level, which is what a bar pill and a
// panel card share.
func capsuleFill(style Style, fill ui.Fill) Color {
	c, _ := fillPair(style, fill, style.Capsule)
	return c
}

// capsuleForeground is the other half: the only label colour that reads on
// what capsuleFill paints. The two read one table, so a caller that resolves
// them separately still gets a matched pair.
func capsuleForeground(style Style, fill ui.Fill) Color {
	_, fg := fillPair(style, fill, style.Capsule)
	return fg
}

// wash tints surface with accent at ~31% so a selected row stays dark with
// ordinary text instead of a primary chip.
func wash(accent, surface Color) Color {
	const a uint32 = 40
	ia := uint32(255 - a)
	mix := func(over, under uint8) uint8 {
		return uint8((uint32(over)*a + uint32(under)*ia) / 255)
	}
	return Color{R: mix(accent.R, surface.R), G: mix(accent.G, surface.G), B: mix(accent.B, surface.B), A: 0xff}
}

// paintSearchMark draws a magnifying glass in the leading well. There is no
// SVG rasterizer on this path; the glyph is two rounded fills.
const (
	// searchGlyphSize is the logical box the magnifier occupies, and Inset is
	// the gap from the field's left edge to that box. Gap separates it from
	// the text that follows.
	searchGlyphSize  = 20
	searchGlyphInset = 18
	searchGlyphGap   = 10
)

// paintSearchGlyph draws the magnifier centred on the field's midline, inset
// far enough from the left edge to clear the stadium cap.
func paintSearchGlyph(c *Canvas, field ui.Rect, style Style) {
	size := style.Scale120.Physical(searchGlyphSize)
	if size <= 0 || field.H <= 0 {
		return
	}
	stroke := max(style.Scale120.Physical(2), 1)
	x := field.X + style.Scale120.Physical(searchGlyphInset)
	y := field.Y + (field.H-size)/2
	blendMask(c, SearchGlyphMask(size, stroke), x, y, style.Foreground)
}

// clearGlyphSize, Inset and Gap mirror the magnifier's on the trailing side,
// so the well reads as symmetric even though the two glyphs differ.
const (
	clearGlyphSize  = 20
	clearGlyphInset = 18
	clearGlyphGap   = 10
)

// SearchClearBox is the logical square a search field's trailing clear glyph
// occupies, or the zero rect when the field shows none -- it is not a search
// well, it is empty, or it is too narrow to hold the glyph without eating the
// text.
//
// It is exported because the hit target has to be the pixels that were drawn.
// The field is a leaf: nothing in the tree marks where the glyph landed, so a
// host resolving a click on it derives the box from here rather than
// reconstructing the arithmetic and drifting from it.
func SearchClearBox(n *ui.Node) ui.Rect {
	if n == nil || n.Kind != ui.KindTextField || n.Name != "Search" || n.Multiline {
		return ui.Rect{}
	}
	if n.Text == "" {
		return ui.Rect{}
	}
	// Both glyphs plus a readable run of text between them, or the well is
	// better off carrying neither the clear nor a two-character text box.
	span := searchGlyphInset + searchGlyphSize + searchGlyphGap +
		clearGlyphGap + clearGlyphSize + clearGlyphInset
	if n.Bounds.W < span+clearGlyphSize || n.Bounds.H < clearGlyphSize {
		return ui.Rect{}
	}
	return ui.Rect{
		X: n.Bounds.X + n.Bounds.W - clearGlyphInset - clearGlyphSize,
		Y: n.Bounds.Y + (n.Bounds.H-clearGlyphSize)/2,
		W: clearGlyphSize,
		H: clearGlyphSize,
	}
}

// paintClearGlyph draws the cross in the box SearchClearBox reserved.
func paintClearGlyph(c *Canvas, box ui.Rect, style Style) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	stroke := max(style.Scale120.Physical(2), 1)
	blendMask(c, ClearGlyphMask(box.W, stroke), box.X, box.Y, style.Foreground)
}

// centreLine puts a single line of text on the vertical midline of the box it
// was given, and returns a box that tall so the caret matches the text rather
// than spanning the whole well.
func centreLine(box ui.Rect, text *TextRenderer, style Style, n *ui.Node) ui.Rect {
	if text == nil || box.H <= 0 {
		return box
	}
	// Measured from a reference run, not the field's own text: an empty field
	// still has a caret, and a run of digits would otherwise sit differently
	// from one with descenders.
	_, h, err := text.Measure("Ag", textSpec(style, n), false)
	if err != nil || h <= 0 || h >= box.H {
		return box
	}
	box.Y += (box.H - h) / 2
	box.H = h
	return box
}

// labelLineBox moves box so that a label centred on its ink rests on the same
// baseline as any other label in a box of that height. Centred on its own ink,
// a word with a descender ("Clear unpinned") sat higher than its neighbour.
// Marks and scripts without capitals keep the box: their ink is what centres.
func labelLineBox(mask Mask, box ui.Rect, text *TextRenderer, spec TextSpec, value string) ui.Rect {
	if !strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsDigit(r) || unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Greek)
	}) {
		return box
	}
	capital, err := text.Raster("H", spec, false)
	if err != nil {
		return box
	}
	top, last, ok := inkRows(capital)
	if !ok {
		return box
	}
	inkTop, inkLast, ok := inkRows(mask)
	if !ok {
		return box
	}
	// Where the capital's ink would start, less where it sits above the
	// baseline, is the baseline; the label's own ink hangs from that.
	baseline := box.Y + (box.H-(last-top+1))/2 - top + capital.Baseline
	box.Y = baseline - mask.Baseline + inkTop
	box.H = inkLast - inkTop + 1
	return box
}

// inkRows is the first and last row of a mask that carry any ink.
func inkRows(mask Mask) (first, last int, ok bool) {
	if mask.Alpha == nil {
		return 0, 0, false
	}
	first, last = -1, -1
	width := mask.Alpha.Rect.Dx()
	for y := 0; y < mask.Alpha.Rect.Dy(); y++ {
		row := mask.Alpha.Pix[y*mask.Alpha.Stride:][:width]
		if !slices.ContainsFunc(row, func(a uint8) bool { return a != 0 }) {
			continue
		}
		if first < 0 {
			first = y
		}
		last = y
	}
	return first, last, first >= 0
}

func paintCentredTextColor(c *Canvas, value string, box ui.Rect, text *TextRenderer, spec TextSpec, tabular bool, fg Color, underline bool) error {
	if value == "" || box.W <= 0 || box.H <= 0 {
		return nil
	}
	fitted, _, err := text.Truncate(value, spec, box.W, tabular)
	if err != nil || fitted == "" {
		return err
	}
	mask, err := text.Raster(fitted, spec, tabular)
	if err != nil {
		return err
	}
	ink, ok := paintCentredMask(c, mask, labelLineBox(mask, box, text, spec, fitted), fg)
	if !ok {
		return nil
	}
	if underline {
		th := max(spec.Size/16, 1)
		fillRect(c, ui.Rect{X: ink.X, Y: box.Y + box.H - th, W: ink.W, H: th}, fg)
	}
	return nil
}

func paintCentredMask(c *Canvas, mask Mask, box ui.Rect, fg Color) (ui.Rect, bool) {
	if mask.Alpha == nil {
		return ui.Rect{}, false
	}
	minX, minY, maxX, maxY := mask.Alpha.Rect.Dx(), mask.Alpha.Rect.Dy(), -1, -1
	for y := 0; y < mask.Alpha.Rect.Dy(); y++ {
		for x := 0; x < mask.Alpha.Rect.Dx(); x++ {
			if mask.Alpha.AlphaAt(x, y).A == 0 {
				continue
			}
			minX, minY = min(minX, x), min(minY, y)
			maxX, maxY = max(maxX, x), max(maxY, y)
		}
	}
	if maxX < 0 {
		return ui.Rect{}, false
	}
	ink := ui.Rect{X: box.X + (box.W-(maxX-minX+1))/2, Y: box.Y + (box.H-(maxY-minY+1))/2,
		W: maxX - minX + 1, H: maxY - minY + 1}
	x, y := ink.X-minX, ink.Y-minY
	blendMask(c, mask.Alpha, x, y, fg)
	if mask.Color != nil {
		paintImage(c, ui.Rect{X: x, Y: y, W: mask.Color.Width, H: mask.Color.Height}, mask.Color)
	}
	return ink, true
}

// toneColor resolves a threshold tone for a graph line or meter fill. A
// normal tone keeps the caller's colour.
func toneColor(style Style, tone ui.Tone, normal Color) Color {
	switch tone {
	case ui.ToneWarning:
		return style.Warning
	case ui.ToneError:
		return style.Error
	case ui.ToneActivity:
		return style.Tertiary
	}
	return normal
}

func textColor(style Style, tone ui.Tone) Color {
	switch tone {
	case ui.ToneWarning:
		return style.Warning
	case ui.ToneActivity:
		return style.Tertiary
	case ui.ToneError:
		if style.ErrorText.A > 0 {
			return style.ErrorText
		}
		return style.Error
	case ui.ToneAccent:
		if style.AccentText.A > 0 && !style.Toggled {
			return style.AccentText
		}
		return style.accent()
	case ui.ToneSubtle:
		return style.Subtle
	}
	return style.Foreground
}

// fillEdgeFade ramps the bar's own surface over what it covers, transparent at
// the leading edge and solid at the trailing edge, so an overflowing section reads as
// continuing past the cut instead of stopping there. It composites over the
// widget beneath rather than replacing it: the fade adds no width and moves
// nothing, which is why this treatment cannot cause the overflow it reports.
func fillEdgeFade(c *Canvas, r ui.Rect, surface Color, axis ui.Axis, leading bool) {
	if r.W <= 0 || r.H <= 0 || surface.A == 0 {
		return
	}
	x0, y0, x1, y1 := c.clip(r)
	// The ramp spans the gaps between pixels, so the last one lands on the
	// surface exactly rather than a step short of it.
	span := r.W - 1
	if axis == ui.Vertical {
		span = r.H - 1
	}
	for y := y0; y < y1; y++ {
		row := c.row(y)
		for x := x0; x < x1; x++ {
			fade := x - r.X
			if axis == ui.Vertical {
				fade = y - r.Y
			}
			if leading {
				fade = span - fade
			}
			col := surface
			if span > 0 {
				col.A = uint8(uint32(surface.A) * uint32(fade) / uint32(span))
			}
			if col.A == 0 {
				continue
			}
			at := (x - c.Ox) * 4
			blendPixel(row[at:at+4], col.premultiply(), uint32(col.A))
		}
	}
}

// intersectClip narrows the clip in force to box. A zero clip means none is in
// force, so box alone applies.
func intersectClip(clip, box ui.Rect) ui.Rect {
	if clip.W <= 0 || clip.H <= 0 {
		return box
	}
	x0, y0 := max(clip.X, box.X), max(clip.Y, box.Y)
	x1, y1 := min(clip.X+clip.W, box.X+box.W), min(clip.Y+clip.H, box.Y+box.H)
	return ui.Rect{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
}
