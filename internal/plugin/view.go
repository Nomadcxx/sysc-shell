package plugin

import (
	"fmt"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// Convert turns a wire tree into a fresh shell-owned tree.
//
// This is the only path from plugin JSON into anything the shell will lay out
// or paint, so it validates first and copies everything it reads. The wire
// tree belongs to the goroutine that decoded it and may be reused or mutated
// after this returns; a converted tree that aliased any of it could change
// under a frame the shell had already published.
//
// Nothing crosses that the shell cannot own. There is no field for arranged
// bounds, no callback, no focus index, no scroll offset, and no virtual-list
// item function: a plugin describes what it means, and the host decides what
// that looks like.
func Convert(root *v1.Node, view v1.ViewKind) (*ui.Node, error) {
	if err := v1.Validate(root, view); err != nil {
		return nil, fmt.Errorf("plugin: %w", err)
	}
	// A bar strip is arranged as a row and a panel or tooltip as a column. A
	// root of the other kind has no layout to run, so refusing it here gives
	// the plugin author the reason instead of a layout error further on.
	want := ui.KindColumn
	if view == v1.ViewBar {
		want = ui.KindRow
	}
	converted, err := convertNode(root, "root", view)
	if err != nil {
		return nil, err
	}
	if converted.Kind != want && !((view == v1.ViewPanel || view == v1.ViewFloating) && converted.Kind == ui.KindScroll) {
		return nil, fmt.Errorf("plugin: a %s view needs a %s root, not %s", view, rootName(want), root.Kind)
	}
	return converted, nil
}

func hasPanelChrome(view v1.ViewKind) bool {
	return view == v1.ViewPanel || view == v1.ViewFloating
}

// ViewTree is one view's current immutable wire tree and revision.
//
// Patches apply only against a matching base. Any rejected patch leaves this
// tree unchanged and asks for a snapshot once, until that snapshot arrives.
type ViewTree struct {
	View     v1.ViewKind
	Revision uint64
	Root     *v1.Node
	awaiting bool
}

// ApplySnapshot replaces the tree and clears a pending resync.
func (t *ViewTree) ApplySnapshot(rev uint64, root *v1.Node) error {
	if err := v1.Validate(root, t.View); err != nil {
		return err
	}
	t.Root = cloneNode(root)
	t.Revision = rev
	t.awaiting = false
	return nil
}

// ApplyPatch tries keyed replacements. resync is true only the first time a
// patch is dropped until the next snapshot.
func (t *ViewTree) ApplyPatch(p *v1.ViewPatch) (resync bool, err error) {
	err = t.apply(p)
	if err == nil {
		return false, nil
	}
	if t.awaiting {
		return false, err
	}
	t.awaiting = true
	return true, err
}

func (t *ViewTree) apply(p *v1.ViewPatch) error {
	if p == nil || t.Root == nil {
		return fmt.Errorf("plugin: no tree to patch")
	}
	if p.Base != t.Revision {
		if p.Base < t.Revision {
			return fmt.Errorf("plugin: stale patch base %d, have %d", p.Base, t.Revision)
		}
		return fmt.Errorf("plugin: patch base %d does not match revision %d", p.Base, t.Revision)
	}
	if p.Revision <= p.Base {
		return fmt.Errorf("plugin: patch revision %d does not advance base %d", p.Revision, p.Base)
	}
	seen := make(map[string]bool, len(p.Replacements))
	for _, r := range p.Replacements {
		if r.Key == "" {
			return fmt.Errorf("plugin: replacement has no key")
		}
		if seen[r.Key] {
			return fmt.Errorf("plugin: duplicate replacement target %q", r.Key)
		}
		seen[r.Key] = true
		if r.Node == nil {
			return fmt.Errorf("plugin: replacement %q has no node", r.Key)
		}
		if dup := firstDupKey(r.Node); dup != "" {
			return fmt.Errorf("plugin: replacement %q reuses key %q", r.Key, dup)
		}
		if !hasKey(t.Root, r.Key) {
			return fmt.Errorf("plugin: no node keyed %q", r.Key)
		}
	}
	next := cloneNode(t.Root)
	for _, r := range p.Replacements {
		var ok bool
		next, ok = replaceKey(next, r.Key, cloneNode(r.Node))
		if !ok {
			return fmt.Errorf("plugin: no node keyed %q", r.Key)
		}
	}
	if err := v1.Validate(next, t.View); err != nil {
		return err
	}
	t.Root = next
	t.Revision = p.Revision
	return nil
}

func cloneNode(n *v1.Node) *v1.Node {
	if n == nil {
		return nil
	}
	out := *n
	if n.Events != nil {
		out.Events = append([]v1.EventKind(nil), n.Events...)
	}
	if n.Accept != nil {
		out.Accept = append([]string(nil), n.Accept...)
	}
	if n.Spans != nil {
		out.Spans = append([]v1.TextSpan(nil), n.Spans...)
	}
	if len(n.Children) > 0 {
		out.Children = make([]*v1.Node, len(n.Children))
		for i, c := range n.Children {
			out.Children[i] = cloneNode(c)
		}
	}
	return &out
}

func hasKey(n *v1.Node, key string) bool {
	if n == nil {
		return false
	}
	if n.Key == key {
		return true
	}
	for _, c := range n.Children {
		if hasKey(c, key) {
			return true
		}
	}
	return false
}

func replaceKey(n *v1.Node, key string, repl *v1.Node) (*v1.Node, bool) {
	if n == nil {
		return nil, false
	}
	if n.Key == key {
		return repl, true
	}
	for i, c := range n.Children {
		next, ok := replaceKey(c, key, repl)
		if ok {
			n.Children[i] = next
			return n, true
		}
	}
	return n, false
}

func firstDupKey(n *v1.Node) string {
	seen := map[string]bool{}
	var dup string
	var walk func(*v1.Node)
	walk = func(n *v1.Node) {
		if n == nil || dup != "" {
			return
		}
		if n.Key != "" {
			if seen[n.Key] {
				dup = n.Key
				return
			}
			seen[n.Key] = true
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(n)
	return dup
}

func rootName(k ui.Kind) string {
	if k == ui.KindRow {
		return "row"
	}
	return "column"
}

// wireFillKinds is the set the validator lets carry a fill: containers and a
// button. It restates v1's unexported rule so the converter rejects the same
// trees instead of trusting the validator to have caught them first.
var wireFillKinds = map[v1.NodeKind]bool{
	v1.KindRow:       true,
	v1.KindColumn:    true,
	v1.KindList:      true,
	v1.KindDropZone:  true,
	v1.KindSegmented: true,
	v1.KindButton:    true,
}

// buttonGlyphGap separates a button's glyph from its label. Without it the
// two paint flush, and a label such as "Read chapter" reads as touching its
// icon.
const buttonGlyphGap = 4

// iconNode turns a plugin's icon name into a node the painter can draw.
// The material subset and the project font are both this shell's catalogue,
// and which of the two holds a given glyph is not something a plugin should
// have to know.
//
// The result is an icon node with no size, so the host sizes it the way it
// sizes every other glyph on that surface, and a badge can anchor to its
// edges. It resolves in the project font first, so a name both carry keeps
// painting the glyph it always has -- the weather widget's WMO symbols are
// shared that way -- and a sprite's later poses resolve the same way. A name
// in neither fails here rather than painting a missing-glyph box the user
// would have to interpret.
func iconNode(name, path string) (*ui.Node, error) {
	if _, ok := render.IconByName(name); !ok && !render.ValidMaterialIcon(name) {
		return nil, fmt.Errorf("plugin: %s: no icon named %q; this shell has %v and %v",
			path, name, render.IconNames(), render.MaterialIconNames())
	}
	return &ui.Node{Kind: ui.KindIcon, Icon: name, IconProjectFirst: true}, nil
}

var wireFills = map[string]ui.Fill{
	"surface":         ui.FillNone,
	"accent":          ui.FillAccent,
	"container":       ui.FillContainer,
	"error":           ui.FillError,
	"soft":            ui.FillSoft,
	"card":            ui.FillContainerHigh,
	"outline":         ui.FillOutline,
	"chip":            ui.FillContainerHighest,
	"error-container": ui.FillErrorContainer,
	"note-sun":        ui.FillNoteSun,
	"note-mint":       ui.FillNoteMint,
	"note-sky":        ui.FillNoteSky,
	"note-rose":       ui.FillNoteRose,
	"note-lilac":      ui.FillNoteLilac,
}

var wireSizes = map[string]theme.TextRole{
	"body":     theme.RoleBody,
	"caption":  theme.RoleCaption,
	"label":    theme.RoleLabel,
	"title":    theme.RoleTitle,
	"headline": theme.RoleHeadline,
	"display":  theme.RoleDisplay,
	"mono":     theme.RoleMono,
}

var wireShapes = map[string]ui.Shape{
	"circle":  ui.ShapeCircle,
	"stadium": ui.ShapeStadium,
	"small":   ui.ShapeSmall,
	"medium":  ui.ShapeMedium,
	"large":   ui.ShapeLarge,
	"card":    ui.ShapeCard,
	"panel":   ui.ShapePanel,
}

func convertNode(n *v1.Node, path string, view v1.ViewKind) (*ui.Node, error) {
	out := &ui.Node{
		// The path travels with the node so a rejection downstream can name
		// it: layout runs long after the converter stopped holding it.
		Path:        path,
		Padding:     n.Padding,
		Gap:         n.Gap,
		Width:       n.Width,
		Height:      n.Height,
		MaxWidth:    n.MaxWidth,
		Tabular:     n.Tabular,
		Bold:        n.Bold,
		CenterX:     n.CenterX,
		PinEnd:      n.PinEnd,
		Name:        n.Name,
		Role:        n.Role,
		Tooltip:     n.Tooltip,
		Absent:      n.Absent,
		Placeholder: n.Placeholder,
	}
	out.Tone = uiTone(n.Tone)

	if n.Fill != "" {
		fill, ok := wireFills[n.Fill]
		if !ok {
			return nil, fmt.Errorf("plugin: %s: unknown fill %q", path, n.Fill)
		}
		if !wireFillKinds[n.Kind] {
			return nil, fmt.Errorf("plugin: %s: %s cannot carry a fill", path, n.Kind)
		}
		out.Fill = fill
	}
	if n.Radius != 0 {
		out.Radius = n.Radius
	}
	if n.Size != "" {
		role, ok := wireSizes[n.Size]
		if !ok {
			return nil, fmt.Errorf("plugin: %s: unknown size %q", path, n.Size)
		}
		if n.Kind != v1.KindText {
			return nil, fmt.Errorf("plugin: %s: %s cannot carry a size", path, n.Kind)
		}
		out.TextRole = role
	}
	if n.Shape != "" {
		shape, ok := wireShapes[n.Shape]
		if !ok {
			return nil, fmt.Errorf("plugin: %s: unknown shape %q", path, n.Shape)
		}
		out.Shape = shape
	}
	if hasPanelChrome(view) && n.Kind == v1.KindRow && n.Padding >= 6 {
		// ponytail: v1 uses padding as the row-card marker; padded toolbars inherit a card until a second consumer needs a dedicated kind.
		if out.Fill == ui.FillNone {
			out.Fill = ui.FillContainerHigh
		}
		if out.Shape == ui.ShapeInherit {
			out.Shape = ui.ShapeCard
		}
	}
	if n.Stroke != 0 || n.StrokeFill != "" {
		strokeFill := ui.FillOutline
		if n.StrokeFill != "" {
			fill, ok := wireFills[n.StrokeFill]
			if !ok {
				return nil, fmt.Errorf("plugin: %s: unknown stroke fill %q", path, n.StrokeFill)
			}
			strokeFill = fill
		}
		out.Stroke, out.StrokeFill = n.Stroke, strokeFill
	}

	switch n.Kind {
	case v1.KindRow:
		out.Kind = ui.KindRow
	case v1.KindColumn:
		out.Kind = ui.KindColumn
	case v1.KindText:
		out.Kind = ui.KindText
		out.Text = n.Text
		if len(n.Spans) > 0 {
			out.Text, out.Runs = joinSpans(n.Spans)
		}
	case v1.KindIcon:
		icon, err := iconNode(n.Icon, path)
		if err != nil {
			return nil, err
		}
		out.Kind, out.Icon, out.IconProjectFirst = icon.Kind, icon.Icon, icon.IconProjectFirst
		out.IconSize = n.IconSize
		if len(n.Frames) > 0 {
			// Every pose must be drawable before the animator can land on
			// it; an unknown one fails here, naming the path, rather than
			// as an invisible pose mid-cycle.
			for i, name := range n.Frames {
				if _, err := iconNode(name, fmt.Sprintf("%s.frames[%d]", path, i)); err != nil {
					return nil, err
				}
			}
			out.Key = n.Key
			out.Frames = append([]string(nil), n.Frames...)
			out.Cycle = time.Duration(n.CycleMS) * time.Millisecond
		}
	case v1.KindProgress:
		out.Kind = ui.KindMeter
		out.Value = n.Value
		out.Key, out.Animate = n.Key, n.Animate
	case v1.KindSlider:
		out.Kind = ui.KindSlider
		out.Value, out.Min, out.Max, out.Step = n.Value, n.Min, n.Max, n.Step
		out.Action = n.ID
		out.Focusable = true
		if n.Disabled {
			out.State |= ui.StateDisabled
			out.AriaDisabled = true
			out.Action = ""
		}
	case v1.KindSpinner:
		out.Kind = ui.KindSpinner
		out.Key = n.Key
	case v1.KindGauge:
		out.Kind = ui.KindRadialGauge
		out.Value = n.Value
		out.ValueText = n.ValueText
		out.Icon = n.Icon
		out.Key, out.Animate = n.Key, n.Animate
		if n.Form == v1.GaugeHalf {
			out.Form = ui.GaugeHalf
		}
		for _, band := range n.Bands {
			out.Bands = append(out.Bands, ui.GaugeBand{
				Until:    band.Until,
				Severity: gaugeSeverity(band.Severity),
				Label:    band.Label,
			})
		}
	case v1.KindGraph:
		out.Kind = ui.KindGraph
		out.Values = n.Values
	case v1.KindSeparator:
		out.Kind = ui.KindSeparator
	case v1.KindImage:
		out.Kind = ui.KindImage
		out.ImagePath = n.Path
		out.ImageSize = n.ImageSize
		out.ImageW = n.ImageW
		out.ImageH = n.ImageH
		out.Background = n.Background
		out.ImageTint = n.Tint
	case v1.KindButton:
		out.Kind = ui.KindButton
		out.Text = n.Text
		out.StrokeColor = n.MarkerColor
		if n.Fill == "" {
			// An icon-only button is Material's standard icon button and
			// rests flat, as the shell's own do; only a labelled button
			// takes the accent chip by default.
			iconOnly := n.Text == "" && (n.Icon != "" ||
				len(n.Children) == 1 && n.Children[0] != nil && n.Children[0].Kind == v1.KindIcon)
			if n.Tone == v1.ToneError && (hasPanelChrome(view) || view == v1.ViewBar && n.Text != "") {
				out.Fill = ui.FillError
			} else if hasPanelChrome(view) && n.Tone != v1.ToneSubtle && !iconOnly {
				out.Fill = ui.FillAccent
			}
		}
		// The bar pill is a bar button's chrome; an unnamed fill must not
		// paint the control's own lighter level inside it.
		out.Bare = view == v1.ViewBar && out.Fill == ui.FillNone
		if n.Icon != "" {
			icon, err := iconNode(n.Icon, path)
			if err != nil {
				return nil, err
			}
			switch {
			case n.Text == "":
				// A bare button has no fill for a tone to colour, so the
				// tone colours its glyph. A filled button keeps the fill's
				// own foreground, which the tone would fight.
				if out.Fill == ui.FillNone {
					icon.Tone = out.Tone
				}
				out.Children = []*ui.Node{icon}
			default:
				// An icon beside a label is the noctalia bar-widget shape:
				// one control, glyph and text together. The button carries
				// them as children so both paint inside its hit target.
				out.Children = []*ui.Node{icon,
					{Kind: ui.KindText, Text: n.Text, Tabular: n.Tabular}}
				out.Text = ""
				if out.Gap == 0 {
					out.Gap = buttonGlyphGap
				}
			}
		}
		// The node id becomes the action, which is how a hit finds its way
		// back to the node the plugin addressed.
		out.Action = n.ID
		out.Focusable = true
		if n.Selected {
			out.State |= ui.StateSelected
		}
		if n.Disabled {
			// Painted disabled as well as blocked, so the control does not
			// invite the activation it refuses.
			out.State |= ui.StateDisabled
			out.AriaDisabled = true
			out.Action = "" // no action route: activation is blocked
		}
		if n.Tone == v1.ToneError && n.Text != "" {
			if out.Padding == 0 {
				out.Padding = 4
			}
		}
	case v1.KindSegmented:
		out.Kind = ui.KindSegmented
	case v1.KindScheduleGrid:
		out.Kind = ui.KindScheduleGrid
		zone, err := time.LoadLocation(n.Schedule.Zone)
		if err != nil {
			return nil, fmt.Errorf("plugin: %s: invalid schedule time zone: %w", path, err)
		}
		out.Schedule = &ui.ScheduleLayout{Start: n.Schedule.Start, Now: n.Schedule.Now, Zone: zone, Days: n.Schedule.Days}
		for _, event := range n.Schedule.Events {
			marker := scheduleMarkerFill(event.Marker)
			base := &ui.Node{Kind: ui.KindButton, Text: event.Title, Action: event.ID, Name: event.Name, Role: "button", Focusable: true, Stroke: 2, StrokeFill: marker, Height: 22}
			if len(event.Marker) == 7 && event.Marker[0] == '#' {
				base.StrokeColor = event.Marker
			}
			if event.ID == n.Schedule.Selected {
				base.State |= ui.StateSelected
			}
			if event.AllDay {
				first, _ := time.ParseInLocation("2006-01-02", event.StartDate, zone)
				last, _ := time.ParseInLocation("2006-01-02", event.EndDate, zone)
				gridStart := n.Schedule.Start.In(zone)
				gridEnd := gridStart.AddDate(0, 0, n.Schedule.Days)
				if first.Before(gridEnd) && last.After(gridStart) {
					item := *base
					item.ScheduleItem = &ui.ScheduleItem{AllDay: true, StartDate: event.StartDate, EndDate: event.EndDate}
					out.Children = append(out.Children, &item)
				}
				continue
			}
			for day := 0; day < n.Schedule.Days; day++ {
				dayStart := n.Schedule.Start.In(zone).AddDate(0, 0, day)
				dayEnd := dayStart.AddDate(0, 0, 1)
				start, end := event.Start.In(zone), event.End.In(zone)
				if start.Before(dayStart) {
					start = dayStart
				}
				if end.After(dayEnd) {
					end = dayEnd
				}
				if !start.Before(end) {
					continue
				}
				item := *base
				item.ScheduleItem = &ui.ScheduleItem{Start: start, End: end, DayIndex: day}
				out.Children = append(out.Children, &item)
			}
		}
	case v1.KindTextInput:
		out.Kind = ui.KindTextField
		out.Text = n.Text
		out.Action = n.ID
		out.Key = n.Key
		out.Focusable = true
		if n.Disabled {
			out.AriaDisabled = true
			out.Action = "" // no action route: activation is blocked
		}
		out.Multiline = n.Multiline
		out.SubmitOnEnter = n.SubmitOnEnter
		out.Masked = n.Masked
		out.Reseed = n.Reseed
	case v1.KindList:
		out.Kind = ui.KindScroll
		out.Key = n.Key
		if n.Height > 0 {
			out.Height = n.Height
		}
		// A scroll fills the row when no width is set; a master/detail
		// panel needs two sized panes side by side, so an explicit width
		// must survive the wire.
		if n.Width > 0 {
			out.Width = n.Width
		}
	case v1.KindDragSource:
		out.Kind = ui.KindDragSource
		out.Text = n.Text
		out.Action = n.ID
		out.Focusable = true
		if n.Disabled {
			out.AriaDisabled = true
			out.Action = "" // no action route: activation is blocked
		}
		out.DragType = n.DragType
		out.Payload = n.Payload
	case v1.KindDropZone:
		out.Kind = ui.KindDropZone
		out.Action = n.ID
		out.Accept = append([]string(nil), n.Accept...)
	default:
		return nil, fmt.Errorf("plugin: %s: no shell element for %q", path, n.Kind)
	}

	if len(n.Children) > 0 {
		out.Children = make([]*ui.Node, len(n.Children))
		for i, c := range n.Children {
			child, err := convertNode(c, fmt.Sprintf("%s.children[%d]", path, i), view)
			if err != nil {
				return nil, err
			}
			// A segment rests unfilled like the shell's own unless the plugin
			// named a fill: the labelled-button accent default would make the
			// unselected segments louder than the tonal selected one.
			if n.Kind == v1.KindSegmented && c.Fill == "" && child.Fill == ui.FillAccent {
				child.Fill = ui.FillNone
			}
			out.Children[i] = card(child)
		}
	}
	return out, nil
}

// gaugeSeverity maps the wire's severity names onto the internal axis. An
// unknown name has already been rejected by validation, so the default only
// covers a malformed tree that reached conversion some other way.
func gaugeSeverity(s v1.Severity) ui.Severity {
	switch s {
	case v1.SeverityModerate:
		return ui.SeverityModerate
	case v1.SeverityHigh:
		return ui.SeverityHigh
	}
	return ui.SeverityGood
}

func scheduleMarkerFill(marker string) ui.Fill {
	switch marker {
	case "secondary":
		return ui.FillContainer
	case "tertiary":
		return ui.FillSoft
	case "outline":
		return ui.FillOutline
	default:
		return ui.FillAccent
	}
}

// card gives a filled container the chrome that paints it. It is applied to
// children rather than to a root, whose kind the view contract fixes and
// whose surface already carries the panel's own chrome.
//
// The painter draws a fill for a capsule and for a button, not for a bare
// row or column, so a plugin that asked for a card got its padding and its
// radius and no colour at all -- the fill was accepted by validation and
// then silently dropped. Wrapping the container in the capsule the bar
// already uses for its own cards keeps the promise the vocabulary makes,
// and leaves the container itself to lay the children out.
func card(out *ui.Node) *ui.Node {
	switch out.Kind {
	case ui.KindRow, ui.KindColumn:
	default:
		return out
	}
	if out.Fill == ui.FillNone && out.Stroke == 0 {
		return out
	}
	wrapper := &ui.Node{Kind: ui.KindCapsule, Fill: out.Fill, Radius: out.Radius,
		Stroke: out.Stroke, StrokeFill: out.StrokeFill, Children: []*ui.Node{out}}
	out.Fill, out.Radius = ui.FillNone, 0
	out.Stroke, out.StrokeFill = 0, ui.FillNone
	return wrapper
}

// uiTone maps a wire tone onto the shell's. Validation has already refused
// any tone outside the set.
func uiTone(t v1.Tone) ui.Tone {
	switch t {
	case v1.ToneError:
		return ui.ToneError
	case v1.ToneSubtle:
		return ui.ToneSubtle
	case v1.ToneAccent:
		return ui.ToneAccent
	case v1.ToneWarning:
		return ui.ToneWarning
	}
	return ui.ToneNormal
}

// joinSpans gives a span node the text it measures as, the spans joined, and
// the byte range each span colours within it.
func joinSpans(spans []v1.TextSpan) (string, []ui.TextRun) {
	var b strings.Builder
	runs := make([]ui.TextRun, 0, len(spans))
	for _, s := range spans {
		start := b.Len()
		b.WriteString(s.Text)
		runs = append(runs, ui.TextRun{Start: start, End: b.Len(), Tone: uiTone(s.Tone)})
	}
	return b.String(), runs
}
