package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func pluginsEnabledOnDisk(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Plugins struct {
			Enabled []string `json:"enabled"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Plugins.Enabled
}

func openSettingsWithTestPlugin(t *testing.T) (*Registry, *PanelHost, string) {
	t.Helper()
	reg := bindTestPlugin(t, "ok")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, reg.cfg); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	reg.configPath = path
	reg.mu.Unlock()
	keepInvalidationsDrained(t, reg)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	return reg, reg.panelHosts[PanelSettings], path
}

// Settings writes its whole draft, and a plugin switch writes the plugins
// block. Before the reload lands each must already carry the other's change.
func TestPluginSwitchAndSettingsToggleKeepEachOther(t *testing.T) {
	reg, h, path := openSettingsWithTestPlugin(t)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.section = "Plugins"
	reg.rebuildPanel(h)

	reduced := h.draft.Accessibility.ReducedMotion
	reg.handlePluginManager(h, &ui.Node{Action: "plugin-enable:org.sysc.timer"})
	value := "true"
	if reduced {
		value = "false"
	}
	h.commitSetting(reg, h.set.ByPath("accessibility.reduced-motion"), value)
	if got := pluginsEnabledOnDisk(t, path); slices.Contains(got, "org.sysc.timer") {
		t.Fatalf("an unrelated toggle turned the plugin back on: %v", got)
	}

	reg.handlePluginManager(h, &ui.Node{Action: "plugin-enable:org.sysc.timer"})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Accessibility struct {
			ReducedMotion bool `json:"reduced-motion"`
		} `json:"accessibility"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Accessibility.ReducedMotion == reduced {
		t.Fatal("the plugin switch reverted the setting changed just before it")
	}
}

func TestFailedPluginWriteLeavesTheSwitchWhereItWas(t *testing.T) {
	reg, h, _ := openSettingsWithTestPlugin(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.configPath = filepath.Join(blocker, "config.json")
	reg.handlePluginManager(h, &ui.Node{Action: "plugin-enable:org.sysc.timer"})
	if h.pluginManagerError == "" {
		t.Fatal("the failed write was not reported")
	}
	if !slices.Contains(reg.cfg.Plugins.Enabled, "org.sysc.timer") {
		t.Fatal("the switch moved although nothing was saved")
	}
}
