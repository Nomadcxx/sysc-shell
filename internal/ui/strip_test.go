package ui

import "testing"

func stripOf(items, offset int) *Node {
	n := &Node{Kind: KindScroll, Horizontal: true, Width: 100, Height: 20, Gap: 5, ScrollOffset: offset}
	for range items {
		n.Children = append(n.Children, &Node{Kind: KindCapsule, Width: 30, Height: 20})
	}
	return n
}

func TestAStripLaysItsItemsSideBySide(t *testing.T) {
	t.Parallel()
	n := stripOf(5, 20)
	root := &Node{Kind: KindColumn, Children: []*Node{n}}
	if err := LayoutColumn(root, Rect{X: 10, Y: 10, W: 100, H: 60}, fakeMeasure); err != nil {
		t.Fatal(err)
	}
	for i, c := range n.Children {
		if want := (Rect{X: 10 + i*35 - 20, Y: 10, W: 30, H: 20}); c.Bounds != want {
			t.Errorf("item %d = %+v, want %+v", i, c.Bounds, want)
		}
	}
	if got := ScrollMax(n); got != 5*30+4*5-100 {
		t.Errorf("ScrollMax = %d, want 70", got)
	}
}

func TestAStripClampsItsOffset(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ items, offset, want int }{{5, 999, 70}, {5, -4, 0}, {2, 40, 0}, {0, 10, 0}} {
		n := stripOf(tc.items, tc.offset)
		if err := LayoutColumn(&Node{Kind: KindColumn, Children: []*Node{n}}, Rect{W: 100, H: 60}, fakeMeasure); err != nil {
			t.Fatal(err)
		}
		if n.ScrollOffset != tc.want {
			t.Errorf("%d items at %d: offset %d, want %d", tc.items, tc.offset, n.ScrollOffset, tc.want)
		}
	}
}

// An item scrolled out of view is not there to be pressed.
func TestAStripHidesWhatIsOutsideItFromThePointer(t *testing.T) {
	t.Parallel()
	n := stripOf(5, 0)
	for _, c := range n.Children {
		c.Kind, c.Action = KindButton, "item"
	}
	root := &Node{Kind: KindColumn, Children: []*Node{{Kind: KindRow, Children: []*Node{{Kind: KindColumn, Width: 100, Children: []*Node{n}}}}}}
	if err := LayoutColumn(root, Rect{W: 200, H: 60}, fakeMeasure); err != nil {
		t.Fatal(err)
	}
	if got, _ := Hit(root, 120, 10); got == "item" {
		t.Fatal("an item beyond the strip's edge was hit")
	}
	if got, _ := Hit(root, 10, 10); got != "item" {
		t.Fatalf("hit %q, want the first item", got)
	}
}
