package shell

import (
	"strings"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/displays"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/internal/walls"
)

// A page's notes say why a control is unavailable and what to do next, so none
// may be cut off at the edge.
func TestSettingsNotesAreNeverCutOff(t *testing.T) {
	reg, h, _ := openRebuildPanel(t, PanelSettings)
	reason := "/home/someone/.local/bin/sysc-walls-client: this build (v1.0.1, revision 66cf11b58c2c) is not supported; install sysc-walls v1.1.1 or a later 1.x release"
	note := "The shell cannot tell which configuration file the compositor loaded. To use this page, put that file's path in config.json as \"sysc-config-path\", under \"displays\"."

	snapshot := walls.Snapshot{ClientIdentityError: reason, DaemonIdentityError: reason}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.section = "Screensaver"
	reg.wallsSnapshot = snapshot
	reg.displaysDiscovery = &displays.Discovery{ReadOnly: true, Note: note}
	for name, page := range map[string]struct {
		root  *ui.Node
		wants string
		times int
	}{
		"screensaver": {screensaverSettingsBody(reg, h), reason, 2},
		"displays":    {settingsBody(h, 0, append(displaysLead(h, reg, displays.Snapshot{}), displaysAdoptCard(h, reg))...), note, 1},
	} {
		measure := h.measureText()
		var walk func(*ui.Node)
		walk = func(n *ui.Node) {
			if n.Kind == ui.KindText {
				if w, _ := measure(n.Text, ui.TextAttrsOf(n)); w > settingsBodyWidth(h) {
					t.Errorf("%s: %q is %d wide, past the page's %d", name, n.Text, w, settingsBodyWidth(h))
				}
			}
			for _, c := range n.Children {
				walk(c)
			}
		}
		walk(page.root)
		said := strings.Join(strings.Fields(flatText(page.root)), " ")
		if got := strings.Count(said, page.wants); got != page.times {
			t.Errorf("%s: the reason is said in full %d times, want %d: %q", name, got, page.times, said)
		}
	}
}
