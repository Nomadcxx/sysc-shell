package shell

import "github.com/Nomadcxx/sysc-shell/internal/ui"

// A strip is a sideways KindScroll. It takes the wheel on either axis, a drag
// anywhere on it, and Left and Right while it has keyboard focus.

// stripDrag is a strip being dragged: the pointer's start and the offset then.
type stripDrag struct {
	node      *ui.Node
	x, offset int
}

func isStrip(n *ui.Node) bool {
	return n != nil && n.Kind == ui.KindScroll && n.Horizontal
}

// stripAt is the strip under the pointer, if any.
func stripAt(n *ui.Node, x, y int) *ui.Node {
	if n == nil || !n.Bounds.Contains(x, y) {
		return nil
	}
	if isStrip(n) {
		return n
	}
	for _, c := range n.Children {
		if got := stripAt(c, x, y); got != nil {
			return got
		}
	}
	return nil
}

// stripCanMove reports room left in delta's direction. A wheel turned past a
// strip's end goes on to scroll the panel around it.
func stripCanMove(n *ui.Node, delta int) bool {
	if delta < 0 {
		return n.ScrollOffset > 0
	}
	return n.ScrollOffset < ui.ScrollMax(n)
}

func (h *PanelHost) dragStrip() bool {
	d := h.stripDrag
	return h.scrollByOn(d.node, d.offset+d.x-h.hoverX-d.node.ScrollOffset)
}

// stepStrip moves the focused strip by one item. At its end it reports false,
// so the key moves focus on as it would from any other control.
func (h *PanelHost) stepStrip(dir int) bool {
	n := h.focused()
	if !isStrip(n) || !stripCanMove(n, dir) {
		return false
	}
	return h.scrollByOn(n, dir*stripStep(n))
}

// stripStep is one item and its gap.
func stripStep(n *ui.Node) int {
	if len(n.Children) == 0 || n.Children[0] == nil {
		return 0
	}
	return n.Children[0].Bounds.W + n.Gap
}
