package ui

import "slices"

// SamePaint reports whether two nodes paint alike, children aside. The bar asks
// it of every node on every animation frame, where a reflective walk cost more
// than the painting. TestSamePaintComparesEveryField fails when a Node field is
// missing here. Callbacks cannot be compared, so a node that has one always
// counts as changed.
func SamePaint(a, b *Node) bool {
	return a.Kind == b.Kind &&
		a.Text == b.Text &&
		slices.Equal(a.Runs, b.Runs) &&
		a.Placeholder == b.Placeholder &&
		a.ValueText == b.ValueText &&
		a.Form == b.Form &&
		slices.Equal(a.Bands, b.Bands) &&
		a.Icon == b.Icon &&
		a.Key == b.Key &&
		a.Value == b.Value &&
		a.Animate == b.Animate &&
		a.Min == b.Min &&
		a.Max == b.Max &&
		a.Step == b.Step &&
		a.Preedit == b.Preedit &&
		a.Cursor == b.Cursor &&
		a.ScrollX == b.ScrollX &&
		a.ScrollY == b.ScrollY &&
		a.SelStart == b.SelStart &&
		a.SelEnd == b.SelEnd &&
		a.Editing == b.Editing &&
		a.Width == b.Width &&
		a.Height == b.Height &&
		a.MinWidth == b.MinWidth &&
		a.MinHeight == b.MinHeight &&
		a.ControlW == b.ControlW &&
		a.ControlH == b.ControlH &&
		a.IconSize == b.IconSize &&
		a.HostIconSize == b.HostIconSize &&
		a.IconProjectFirst == b.IconProjectFirst &&
		slices.Equal(a.Frames, b.Frames) &&
		a.Cycle == b.Cycle &&
		a.Radius == b.Radius &&
		a.Shape == b.Shape &&
		a.TightCorners == b.TightCorners &&
		a.ScrollOffset == b.ScrollOffset &&
		a.Horizontal == b.Horizontal &&
		a.ContentW == b.ContentW &&
		a.HideScrollbar == b.HideScrollbar &&
		a.ScrollbarGap == b.ScrollbarGap &&
		a.ScrollbarEnds == b.ScrollbarEnds &&
		a.ItemCount == b.ItemCount &&
		a.ItemHeight == b.ItemHeight &&
		a.ItemExtent == nil && b.ItemExtent == nil &&
		a.ContentH == b.ContentH &&
		a.Item == nil && b.Item == nil &&
		slices.Equal(a.Values, b.Values) &&
		slices.Equal(a.SecondValues, b.SecondValues) &&
		a.Window == b.Window &&
		a.MaxWidth == b.MaxWidth &&
		a.Marquee == b.Marquee &&
		a.TextOffset == b.TextOffset &&
		a.HoverProgress == b.HoverProgress &&
		a.PressProgress == b.PressProgress &&
		a.Ripple == b.Ripple &&
		a.MinWidthText == b.MinWidthText &&
		a.Absent == b.Absent &&
		a.Tabular == b.Tabular &&
		a.TextRole == b.TextRole &&
		a.Bold == b.Bold &&
		a.Italic == b.Italic &&
		a.Underline == b.Underline &&
		a.Image == b.Image &&
		a.Effect == b.Effect &&
		a.EffectPhase == b.EffectPhase &&
		a.ImageSize == b.ImageSize &&
		a.Background == b.Background &&
		a.ImageTint == b.ImageTint &&
		a.Opacity == b.Opacity &&
		a.ImageW == b.ImageW &&
		a.ImageH == b.ImageH &&
		a.ImagePath == b.ImagePath &&
		a.Path == b.Path &&
		a.Mark == b.Mark &&
		a.Tone == b.Tone &&
		a.CenterX == b.CenterX &&
		a.CenterY == b.CenterY &&
		a.PinEnd == b.PinEnd &&
		a.Fill == b.Fill &&
		a.Bare == b.Bare &&
		a.FillRole == b.FillRole &&
		a.InkRole == b.InkRole &&
		a.HoverFill == b.HoverFill &&
		a.HoverInk == b.HoverInk &&
		a.Stroke == b.Stroke &&
		a.StrokeFill == b.StrokeFill &&
		a.StrokeColor == b.StrokeColor &&
		a.Gradient == b.Gradient &&
		a.GradientOffset == b.GradientOffset &&
		a.State == b.State &&
		a.Padding == b.Padding &&
		a.PaddingX == b.PaddingX &&
		a.Gap == b.Gap &&
		a.Action == b.Action &&
		a.Tooltip == b.Tooltip &&
		a.Bounds == b.Bounds &&
		a.FadeAxis == b.FadeAxis &&
		a.FadeLeading == b.FadeLeading &&
		a.FadeTint == b.FadeTint &&
		a.ClipBounds == b.ClipBounds &&
		a.Schedule == b.Schedule &&
		a.ScheduleItem == b.ScheduleItem &&
		a.ScheduleGeometry == b.ScheduleGeometry &&
		a.Focusable == b.Focusable &&
		a.FocusInward == b.FocusInward &&
		a.AriaDisabled == b.AriaDisabled &&
		a.Name == b.Name &&
		a.Role == b.Role &&
		a.DragType == b.DragType &&
		a.Payload == b.Payload &&
		slices.Equal(a.Accept, b.Accept) &&
		a.DropActive == b.DropActive &&
		a.Multiline == b.Multiline &&
		a.SubmitOnEnter == b.SubmitOnEnter &&
		a.Masked == b.Masked &&
		a.Reseed == b.Reseed
}
