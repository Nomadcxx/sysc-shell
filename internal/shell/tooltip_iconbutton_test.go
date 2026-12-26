package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func TestIconButtonsShowTheirNameAsATooltip(t *testing.T) {
	box := ui.Rect{W: 40, H: 40}
	icon := &ui.Node{Kind: ui.KindIcon, Icon: "close", Bounds: box}
	button := &ui.Node{Kind: ui.KindButton, Name: "Close", Bounds: box, Children: []*ui.Node{icon}}
	if got, _ := tooltipAt(button, 5, 5); got != "Close" {
		t.Errorf("icon button tooltip = %q, want its name", got)
	}
	button.Tooltip = "Close the panel"
	if got, _ := tooltipAt(button, 5, 5); got != "Close the panel" {
		t.Errorf("declared tooltip = %q", got)
	}
	labelled := &ui.Node{Kind: ui.KindButton, Name: "Save", Bounds: box, Children: []*ui.Node{icon, {Kind: ui.KindText, Text: "Save"}}}
	if got, _ := tooltipAt(labelled, 5, 5); got != "" {
		t.Errorf("a labelled button repeats itself in a tooltip: %q", got)
	}
}
