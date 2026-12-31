package shell

import (
	"fmt"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// pluginListPanel shows a search field above a long list, and returns a
// function that stands in for the plugin sending its next snapshot.
func pluginListPanel(t *testing.T) (*PanelHost, func(wayland.Event) bool, func(query, list string)) {
	t.Helper()
	reg, h, handle := openRebuildPanel(t, PanelPlugin)
	reg.plugins = &pluginHost{r: reg, panel: &hostedView{ID: "v1"}}
	push := func(query, list string) {
		t.Helper()
		rows := &v1.Node{Kind: v1.KindList, Key: list, Height: 120}
		for i := range 30 {
			rows.Children = append(rows.Children, &v1.Node{Kind: v1.KindText, Text: fmt.Sprint("Place ", i)})
		}
		root, err := plugin.Convert(&v1.Node{Kind: v1.KindColumn, Children: []*v1.Node{
			{Kind: v1.KindTextInput, ID: "search", Key: "search", Name: "Search", Role: "textbox", Text: query, Height: 40, Events: []v1.EventKind{v1.EventChange}},
			rows,
		}}, v1.ViewPanel)
		if err != nil {
			t.Fatal(err)
		}
		stampPluginActions(root, "v1")
		rebuildLocked(reg, h, func() { reg.plugins.panel.Root = root })
	}
	push("", "places")
	return h, handle, push
}

func TestPluginSearchKeepsWhatWasTypedAcrossUpdates(t *testing.T) {
	h, handle, push := pluginListPanel(t)
	h.focusByName("Search")
	typed := ""
	for _, letter := range "swe" {
		handle(wayland.Event{Kind: wayland.EventIME, IMECommit: string(letter)})
		typed += string(letter)
		push(typed, "places")
		if got := h.focused().Text; got != typed {
			t.Fatalf("after typing %q and an update the field holds %q", typed, got)
		}
	}
}

func TestPluginListKeepsItsScrollAcrossUpdates(t *testing.T) {
	h, handle, push := pluginListPanel(t)
	list := findScroll(h.root)
	x, y := float64(list.Bounds.X+list.Bounds.W/2), float64(list.Bounds.Y+list.Bounds.H/2)
	handle(wayland.Event{Kind: wayland.EventPointerMotion, X: x, Y: y})
	handle(wayland.Event{Kind: wayland.EventPointerAxis, X: x, Y: y, AxisValue: 60})
	want := findScroll(h.root).ScrollOffset
	if want == 0 {
		t.Fatal("the list did not scroll")
	}
	push("", "places")
	if got := findScroll(h.root).ScrollOffset; got != want {
		t.Fatalf("scroll = %d after an update, want %d", got, want)
	}
	// Another key is another list, which starts at its top.
	push("", "results")
	if got := findScroll(h.root).ScrollOffset; got != 0 {
		t.Fatalf("a different list opened scrolled to %d", got)
	}
}
