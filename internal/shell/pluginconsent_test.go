package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/plugin"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// bindConsentPlugin places the helper plugin in a user root beside an empty
// managed root, records an approval for it that its bytes do not match, and
// opens the plugin manager on it.
func bindConsentPlugin(t *testing.T) (*Registry, *PanelHost, string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	user, managed := t.TempDir(), t.TempDir()
	dir := filepath.Join(user, "org.sysc.timer")
	if _, err := plugin.WriteHelperPlugin(dir, self, "", testTimerManifest); err != nil {
		t.Fatal(err)
	}
	ledger, err := plugin.LoadConsent(plugin.ConsentPath(managed))
	if err != nil {
		t.Fatal(err)
	}
	ledger.Set(plugin.SourceUser, "org.sysc.timer", plugin.ConsentRecord{ContentSHA256: "0000"})
	if err := ledger.Save(plugin.ConsentPath(managed)); err != nil {
		t.Fatal(err)
	}

	reg, host, _ := openPluginManagerTestPanel(t, config.Default(), store.State{})
	reg.configPath = filepath.Join(t.TempDir(), "config.json")
	reg.mu.Lock()
	reg.cfg.Plugins.Enabled = []string{"org.sysc.timer"}
	reg.mu.Unlock()
	if err := reg.BindPlugins(PluginHostOptions{Roots: []plugin.Root{
		{Path: user, Source: plugin.SourceUser}, {Path: managed, Source: plugin.SourceManaged},
	}, StateDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	return reg, host, dir, managed
}

func waitConsent(t *testing.T, reg *Registry, want plugin.ConsentState) plugin.Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := reg.plugins.status("org.sysc.timer")
		if st.State == plugin.StateRunning && st.Consent.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %+v, want running with consent %q", st, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAChangedPluginRunsWithoutCapabilitiesUntilApproved(t *testing.T) {
	reg, host, dir, managed := bindConsentPlugin(t)
	st := waitConsent(t, reg, plugin.ConsentChanged)
	reg.plugins.mu.Lock()
	rt := reg.plugins.slots["org.sysc.timer"].rt
	reg.plugins.mu.Unlock()
	if rt.Allows(plugin.CapNotifications) {
		t.Fatal("a changed copy kept its capabilities")
	}

	reg.mu.Lock()
	reg.rebuildPanel(host)
	approve := pluginStoreFindAction(host.root, "plugins-approve:org.sysc.timer")
	changed := strings.Contains(flatText(host.root), "Changed since you approved it. It runs without its capabilities until you approve it again.")
	reg.mu.Unlock()
	if approve == nil || !changed {
		t.Fatalf("manager row: approve=%v changed=%v for %+v", approve != nil, changed, st.Consent)
	}

	st2 := store.New(store.Options{
		CacheDir:  t.TempDir(),
		MediaDir:  t.TempDir(),
		Installer: &store.Installer{Root: managed, Arch: runtime.GOARCH},
		Sources:   func() []store.Source { return nil },
		Local:     func() map[string]string { return map[string]string{"org.sysc.timer": dir} },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); st2.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	reg.mu.Lock()
	reg.pluginStore = st2
	reg.handlePluginManager(host, approve)
	reg.mu.Unlock()

	waitConsent(t, reg, plugin.ConsentApproved)
	deadline := time.Now().Add(10 * time.Second)
	for {
		reg.plugins.mu.Lock()
		slot := reg.plugins.slots["org.sysc.timer"]
		reg.plugins.mu.Unlock()
		if slot != nil && slot.rt.Allows(plugin.CapNotifications) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approving the copy did not restore its capabilities")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reg.mu.Lock()
	reg.rebuildPanel(host)
	gone := pluginStoreFindAction(host.root, "plugins-approve:org.sysc.timer") == nil
	reg.mu.Unlock()
	if !gone {
		t.Fatal("the approved row still offers Approve")
	}
}

func TestAnUnrecordedPluginKeepsItsGrantAndIsAskedOnce(t *testing.T) {
	reg, host, _, managed := bindConsentPlugin(t)
	waitConsent(t, reg, plugin.ConsentChanged)
	reg.plugins.stopPlugin("org.sysc.timer")
	if err := os.Remove(plugin.ConsentPath(managed)); err != nil {
		t.Fatal(err)
	}
	if err := reg.plugins.syncEnabled(); err != nil {
		t.Fatal(err)
	}
	waitConsent(t, reg, plugin.ConsentUnrecorded)
	reg.plugins.mu.Lock()
	rt := reg.plugins.slots["org.sysc.timer"].rt
	reg.plugins.mu.Unlock()
	if !rt.Allows(plugin.CapNotifications) {
		t.Fatal("a plugin enabled before approvals were recorded lost its grant")
	}
	reg.mu.Lock()
	reg.rebuildPanel(host)
	ask := pluginStoreFindAction(host.root, "plugins-approve:org.sysc.timer") != nil
	reg.mu.Unlock()
	if !ask {
		t.Fatal("an unrecorded copy is not offered approval")
	}
}

func TestTheManagerStatesTheBoundaryAPluginRunsInside(t *testing.T) {
	const filesOnly = "Its own files are confined, but it can still reach your session (the compositor and session services) and start programs through them. Network access is not restricted."
	const signals = " It can also signal your other programs."
	for _, tc := range []struct {
		b         plugin.Boundary
		signalAny bool
		want      string
	}{
		{plugin.BoundaryConfined, false, "Confined to its own files and the paths and sockets it declared. Network access is not restricted."},
		{plugin.BoundaryConfined, true, "Confined to its own files and the paths and sockets it declared. Network access is not restricted." + signals},
		{plugin.BoundaryFilesOnly, false, filesOnly},
		{plugin.BoundaryFilesOnly, true, filesOnly + signals},
		{plugin.BoundaryFilesUnscoped, false, filesOnly + signals},
		{plugin.BoundaryLimited, false, "Unconfined: it runs as your user with full file and network access."},
		{plugin.BoundaryNoLandlock, false, "This kernel provides no filesystem confinement, so it runs with full file and network access."},
		{plugin.BoundaryNone, false, ""},
		{"", false, ""},
	} {
		if got := pluginBoundaryLine(nil, tc.b, tc.signalAny); got != tc.want {
			t.Errorf("%q signals=%v: %q, want %q", tc.b, tc.signalAny, got, tc.want)
		}
	}
}

// A changed plugin's click asks for its panel and is refused; through the real
// call environment the refusal reaches the toast, named and with the copy's
// digest, once.
func TestAChangedPluginsRefusedClickToasts(t *testing.T) {
	reg, _, _, _ := bindConsentPlugin(t)
	st := waitConsent(t, reg, plugin.ConsentChanged)
	var got []string
	reg.plugins.mu.Lock()
	reg.plugins.opts.WithheldToast = func(id, name string, c plugin.Capability) {
		got = append(got, id+"/"+name+"/"+string(c))
	}
	slot := reg.plugins.slots["org.sysc.timer"]
	reg.plugins.markInputLocked("org.sysc.timer")
	reg.plugins.mu.Unlock()
	env := reg.plugins.callEnv("org.sysc.timer", slot.rt, slot.store)
	open := func() v1.HostReply {
		return plugin.NewDispatcher(env).Handle(context.Background(), &v1.HostCall{
			ID: "1", Call: v1.CallPanelOpen, Params: json.RawMessage(`{"entry":"panel"}`),
		})
	}
	if reply := open(); reply.OK {
		t.Fatalf("a changed copy opened its panel: %+v", reply)
	}
	if reply := open(); reply.OK {
		t.Fatalf("a changed copy opened its panel: %+v", reply)
	}
	if len(got) != 1 || got[0] != "org.sysc.timer/Timer/panels" {
		t.Fatalf("toasts = %v, want one for Timer's panel", got)
	}
	reg.plugins.mu.Lock()
	toasted := reg.plugins.withheldToasted["org.sysc.timer"]
	reg.plugins.mu.Unlock()
	if toasted == "" || toasted != st.Consent.Digest {
		t.Fatalf("toasted digest %q, want the copy's %q", toasted, st.Consent.Digest)
	}
}

// A corrupt ledger used to read as empty, so every copy fell back to the
// unrecorded grant. It now withholds capabilities and asks for a repair the
// store cannot make itself (audit sysc-2358).
func TestACorruptLedgerWithholdsCapabilitiesUntilRepaired(t *testing.T) {
	reg, host, _, managed := bindConsentPlugin(t)
	waitConsent(t, reg, plugin.ConsentChanged)
	reg.plugins.stopPlugin("org.sysc.timer")
	if err := os.WriteFile(plugin.ConsentPath(managed), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reg.plugins.syncEnabled(); err != nil {
		t.Fatal(err)
	}
	waitConsent(t, reg, plugin.ConsentUnreadable)
	reg.plugins.mu.Lock()
	rt := reg.plugins.slots["org.sysc.timer"].rt
	reg.plugins.mu.Unlock()
	if rt.Allows(plugin.CapNotifications) {
		t.Fatal("a copy checked against a corrupt ledger kept its capabilities")
	}
	reg.mu.Lock()
	reg.rebuildPanel(host)
	repair := strings.Contains(flatText(host.root), "Your plugin approvals file could not be read, so this plugin runs without its capabilities. Repair or remove consent.json in the plugins folder.")
	approve := pluginStoreFindAction(host.root, "plugins-approve:org.sysc.timer")
	reg.mu.Unlock()
	if !repair || approve != nil {
		t.Fatalf("manager row: repair=%v approve=%v", repair, approve != nil)
	}
}
