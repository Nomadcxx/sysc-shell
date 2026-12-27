package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// The dashboard has its own close button and inset; the pop-up needs both.
func TestNetworkPageDropsThePopupChromeInTheDashboard(t *testing.T) {
	for _, tc := range []struct {
		id    PanelID
		close bool
	}{{PanelControlCenter, false}, {PanelNetwork, true}} {
		root := networkTree(nil, &PanelHost{id: tc.id, theme: DefaultTheme()})
		if got := findAction(root, "network-close") != nil; got != tc.close {
			t.Errorf("panel %v close button = %t, want %t", tc.id, got, tc.close)
		}
		if got := root.Padding > 0; got != tc.close {
			t.Errorf("panel %v inset = %d", tc.id, root.Padding)
		}
	}
}

// The role over the name over the slider was taller than the card, so the
// slider's handle hung out of it, and a long name must not push it out either.
func TestMixerSliderStaysInItsCard(t *testing.T) {
	for _, density := range []theme.Density{theme.DensityCompact, theme.DensityStandard} {
		m, ok := theme.MetricsFor(density)
		if !ok {
			t.Fatal(density)
		}
		th := DefaultTheme()
		th.Metrics = m
		h := &PanelHost{id: PanelAudio, theme: th}
		name := "AD106M High Definition Audio Controller Digital Stereo (HDMI) with a longer name still"
		card := audioVolumeCard(services.AudioNode{ID: 7, Description: name, Level: 40}, "Output", nil, h, nil)
		ui.SizeControls(card, m)
		width := panelTargetSize(PanelAudio).W - 2*m.PanelPadding
		if err := ui.LayoutColumn(&ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{card}}, ui.Rect{W: width, H: 600}, h.measureText()); err != nil {
			t.Fatal(err)
		}
		walkNodes(card, func(n *ui.Node) {
			if n.Bounds.Y+n.Bounds.H > card.Bounds.Y+card.Bounds.H || n.Bounds.X+n.Bounds.W > card.Bounds.X+card.Bounds.W {
				t.Errorf("%s: %v %q at %+v leaves its card %+v", density, n.Kind, n.Name+n.Text, n.Bounds, card.Bounds)
			}
		})
	}
}
