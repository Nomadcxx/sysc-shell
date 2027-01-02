package ui

func ScrollBy(n *Node, delta int) {
	if n == nil {
		return
	}
	n.ScrollOffset += delta
	clampScroll(n)
}

func clampScroll(n *Node) {
	if n.ScrollOffset < 0 {
		n.ScrollOffset = 0
	}
	n.ScrollOffset = min(n.ScrollOffset, ScrollMax(n))
}

// ScrollMax is the largest offset a scroll view can take along its own axis.
func ScrollMax(n *Node) int {
	content, view := n.ContentH, n.Bounds.H
	if n.Horizontal {
		content, view = n.ContentW, n.Bounds.W
	}
	return max(content-(view-2*max(n.Padding, 0)), 0)
}

const (
	scrollBarWidth = 4
	scrollHitWidth = 8
)

// ScrollBar is the logical-pixel strip the scrollbar paints in, on the right
// of an overflowing scroll view. Painting and pointer hit-testing both derive
// from it, so the bar the user sees is the bar the user can drag.
func ScrollBar(n *Node) Rect {
	if n == nil || n.HideScrollbar || n.Horizontal {
		return Rect{}
	}
	inner := n.Bounds.H - 2*n.Padding
	if inner <= 0 || n.ContentH <= inner {
		return Rect{}
	}
	pad := max(n.Padding, 2)
	x := n.Bounds.X + n.Bounds.W - pad - scrollBarWidth
	if n.ScrollbarGap > 0 {
		x = n.Bounds.X + n.Bounds.W + n.ScrollbarGap
	}
	ends := pad
	if n.ScrollbarEnds > 0 {
		ends = n.ScrollbarEnds
	}
	return Rect{X: x, Y: n.Bounds.Y + ends, W: scrollBarWidth, H: n.Bounds.H - 2*ends}
}

// ScrollTrack is the pointer strip for the scrollbar: the painted bar widened
// leftward to a comfortable hit width.
func ScrollTrack(n *Node) Rect {
	bar := ScrollBar(n)
	if bar.W == 0 || bar.H <= 0 {
		return Rect{}
	}
	return Rect{X: bar.X + bar.W - scrollHitWidth, Y: bar.Y, W: scrollHitWidth, H: bar.H}
}

// ScrollSetFromY maps a pointer y on the track to ScrollOffset.
func ScrollSetFromY(n *Node, y int) {
	track := ScrollTrack(n)
	if track.H <= 0 {
		return
	}
	inner := n.Bounds.H - 2*n.Padding
	maxOff := n.ContentH - inner
	if maxOff < 0 {
		maxOff = 0
	}
	thumbH := track.H * inner / n.ContentH
	if thumbH < 16 {
		thumbH = 16
	}
	if thumbH > track.H {
		thumbH = track.H
	}
	span := track.H - thumbH
	if span <= 0 {
		n.ScrollOffset = 0
		clampScroll(n)
		return
	}
	frac := float64(y-track.Y-thumbH/2) / float64(span)
	n.ScrollOffset = int(frac * float64(maxOff))
	clampScroll(n)
}

// itemExtent is one virtual-list item's height.
func itemExtent(n *Node, i int) int {
	if n.ItemExtent != nil {
		if h := n.ItemExtent(i); h > 0 {
			return h
		}
	}
	return max(n.ItemHeight, 1)
}

// ItemSpan is a virtual-list item's top within the list's content and its
// height.
func ItemSpan(n *Node, i int) (top, height int) {
	if n == nil {
		return 0, 0
	}
	if n.ItemExtent == nil {
		return i * n.ItemHeight, n.ItemHeight
	}
	for j := 0; j < i; j++ {
		top += itemExtent(n, j)
	}
	return top, itemExtent(n, i)
}

// virtualContentHeight is the height of every item together.
func virtualContentHeight(n *Node) int {
	if n.ItemExtent == nil {
		return n.ItemCount * n.ItemHeight
	}
	h := 0
	for i := 0; i < n.ItemCount; i++ {
		h += itemExtent(n, i)
	}
	return h
}

// VisibleRange returns [lo, hi) of virtual-list indices in view plus 2 overscan.
func VisibleRange(n *Node) (lo, hi int) {
	if n == nil || n.ItemHeight <= 0 {
		return 0, 0
	}
	if n.ItemExtent != nil {
		return visibleExtentRange(n)
	}
	view := n.Bounds.H
	if view <= 0 {
		view = 0
	}
	first := 0
	if n.ItemHeight > 0 {
		first = n.ScrollOffset / n.ItemHeight
	}
	vis := 0
	if n.ItemHeight > 0 {
		vis = (view + n.ItemHeight - 1) / n.ItemHeight
	}
	lo = first - 2
	if lo < 0 {
		lo = 0
	}
	hi = first + vis + 2
	if hi > n.ItemCount {
		hi = n.ItemCount
	}
	if lo > hi {
		lo = hi
	}
	return lo, hi
}

// visibleExtentRange is VisibleRange for items of their own heights: a walk
// down the list, which is fine for the menus that use it.
func visibleExtentRange(n *Node) (lo, hi int) {
	view := max(n.Bounds.H, 0)
	first, last, top := n.ItemCount, n.ItemCount, 0
	for i := 0; i < n.ItemCount; i++ {
		h := itemExtent(n, i)
		if first == n.ItemCount && top+h > n.ScrollOffset {
			first = i
		}
		if top >= n.ScrollOffset+view {
			last = i
			break
		}
		top += h
	}
	return max(first-2, 0), min(last+2, n.ItemCount)
}
