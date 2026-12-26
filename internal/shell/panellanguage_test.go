package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// A language chosen in Settings reaches every panel, not only the ones that
// edit settings.
func TestPanelsFollowTheConfiguredLanguage(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	for id, want := range map[PanelID]string{PanelWeather: "天気", PanelControlCenter: "天気"} {
		reg := newPanelRegistry(t)
		reg.cfg.Session.Language = "ja"
		if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
			t.Fatal(err)
		}
		drainAux(t, reg, 2)
		reg.mu.Lock()
		h := reg.panelHosts[id]
		h.section = "weather"
		reg.rebuildPanel(h)
		found := false
		walkNodes(h.root, func(n *ui.Node) { found = found || n.Text == want })
		reg.mu.Unlock()
		if !found {
			t.Errorf("%v shows no %q heading", id, want)
		}
	}
}
