package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	launcher "github.com/Nomadcxx/sysc-launch"
	"github.com/Nomadcxx/sysc-shell/internal/buildinfo"
	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	tray "github.com/Nomadcxx/sysc-tray/protocol"
)

// newSettingsRegistry builds the registry the settings tests use: the config
// the test controls, no external program to look up, and a consumer for the
// invalidations a registry without a bridge would never receive. A Registry
// blocks its publisher once the bounded invalidation queue is full (GH #4),
// and the background republishes fill that queue on their own, so a fixture
// that does not drain it blocks the settings commit for good and hangs the
// package instead of failing (sysc-1531).
func newSettingsRegistry(t *testing.T, cfg config.Config) *Registry {
	t.Helper()
	reg := NewRegistry(cfg)
	reg.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(reg.Close)
	keepInvalidationsDrained(t, reg)
	return reg
}

// TestSettingsFixtureDrainsItsInvalidations pins the fixture contract the
// settings tests depend on. The queue the background republishes fill holds a
// handful of entries, so a fixture that does not drain it blocks its publisher
// and the settings commit never returns.
func TestSettingsFixtureDrainsItsInvalidations(t *testing.T) {
	t.Parallel()
	reg := newSettingsRegistry(t, config.Default())

	filled := make(chan struct{})
	go func() {
		defer close(filled)
		// One more than the queue holds: the last send is the one that
		// blocks when nothing drains the queue.
		for i := 0; i <= cap(reg.invalidations); i++ {
			reg.publishSurface(7, "probe")
		}
	}()
	select {
	case <-filled:
	case <-time.After(asyncTestWait):
		t.Fatal("publishing blocked on the invalidation queue: the fixture does not drain it")
	}
}

func TestSettingsSidebarSectionsAndFocus(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	// The rail's naming and glyphs are covered by the rail test; this one is
	// about the field reaching the keyboard first, so a user can type to find
	// a setting without first tabbing past twelve sections.
	focus := ui.Focusables(h.root)
	if len(focus) == 0 || focus[0].Kind != ui.KindTextField || focus[0].Name != "Search" {
		t.Fatalf("first focusable = %+v, want Search field", focus)
	}
}

func TestSettingsApplicationsShowsAccessibleControlsAndStaleFeedback(t *testing.T) {
	cfg := config.Default()
	cfg.Applications.Favourites = []string{"missing-favourite"}
	cfg.Applications.Hidden = []string{"missing-hidden"}
	cfg.Applications.DefaultTerminal = "missing-terminal"
	reg, h := newApplicationSettingsHost(t, cfg, []launcher.Entry{
		{ID: "photo-editor", Name: "Photo Editor", Comment: "Edit pictures"},
		{ID: "foot", Name: "Foot", Categories: []string{"System", "TerminalEmulator"}, TerminalApp: true},
	})
	_ = reg

	favourite := findAction(h.root, "applications:favourite:photo-editor")
	if favourite == nil || favourite.Kind != ui.KindToggle || favourite.Role != "switch" ||
		!favourite.Focusable || favourite.Name != "Mark Photo Editor as a favourite" {
		t.Fatalf("favourite control = %+v, want an accessible switch for Photo Editor", favourite)
	}
	hidden := findAction(h.root, "applications:hidden:photo-editor")
	if hidden == nil || hidden.Kind != ui.KindToggle || hidden.Role != "switch" ||
		!hidden.Focusable || hidden.Name != "Hide Photo Editor from the launcher" {
		t.Fatalf("hidden control = %+v, want an accessible switch for Photo Editor", hidden)
	}
	terminal := findAction(h.root, "applications:terminal:foot")
	if terminal == nil || terminal.Kind != ui.KindButton || terminal.Role != "button" || !terminal.Focusable {
		t.Fatalf("terminal control = %+v, want an accessible button for Foot", terminal)
	}
	stale := findAction(h.root, "applications:remove-stale")
	if stale == nil || stale.Role != "button" || !stale.Focusable {
		t.Fatalf("stale preference action = %+v, want an accessible cleanup button", stale)
	}
	foundFeedback := false
	for _, n := range walk(h.root) {
		if n.Role == "status" && strings.Contains(n.Text, "3 saved application preferences") {
			foundFeedback = true
			if strings.Contains(n.Text, "missing-") {
				t.Fatalf("stale feedback exposed raw IDs: %q", n.Text)
			}
		}
	}
	if !foundFeedback {
		t.Fatal("page did not report stale favourite, hidden, and default IDs")
	}
}

func TestSettingsApplicationSwitchNamesFollowLocale(t *testing.T) {
	for _, tc := range []struct {
		locale, favourite, hidden string
	}{
		{"es", "Marcar Photo Editor como favorita", "Ocultar Photo Editor del lanzador"},
		{"ja", "Photo Editor をお気に入りに追加", "Photo Editor をランチャーで非表示にする"},
		{"ko", "Photo Editor 즐겨찾기에 추가", "런처에서 Photo Editor 숨기기"},
		{"pt", "Adicionar Photo Editor aos favoritos", "Ocultar Photo Editor do iniciador"},
		{"ru", "Добавить «Photo Editor» в избранное", "Скрыть «Photo Editor» из списка приложений"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			h := newSettingsHost()
			h.draft.Session.Language = tc.locale
			row := applicationPreferenceRow(h, launcher.Entry{ID: "photo-editor", Name: "Photo Editor"}, false, false, false)
			favourite := findAction(row, "applications:favourite:photo-editor")
			hidden := findAction(row, "applications:hidden:photo-editor")
			if favourite == nil || favourite.Name != tc.favourite {
				t.Errorf("favourite accessible name = %q, want %q", nameOf(favourite), tc.favourite)
			}
			if hidden == nil || hidden.Name != tc.hidden {
				t.Errorf("hidden accessible name = %q, want %q", nameOf(hidden), tc.hidden)
			}
		})
	}
}

func TestExternalApplicationPreferenceChangeRefreshesLauncherQuery(t *testing.T) {
	t.Parallel()

	reg, _, reqs := openLauncherPanel(t, launcherTestEntries())
	reqs[1].Open.Callbacks.Handle(wayland.Event{Kind: wayland.EventIME, IMECommit: "firefox"})
	waitForLauncherState(t, reg, func(h *PanelHost) bool {
		return h != nil && !h.launcherAwaiting && slices.ContainsFunc(h.launcherResults, func(result launcher.Result) bool {
			return result.Entry.ID == "firefox.desktop"
		})
	})

	reg.mu.Lock()
	next := reg.cfg.Clone()
	reg.mu.Unlock()
	next.Applications.Hidden = []string{"firefox.desktop"}
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	waitForLauncherState(t, reg, func(h *PanelHost) bool {
		return h != nil && h.query == "firefox" && !h.launcherAwaiting &&
			!slices.ContainsFunc(h.launcherResults, func(result launcher.Result) bool {
				return result.Entry.ID == "firefox.desktop"
			})
	})
}

func TestSettingsApplicationsChangesPersistAndReachLauncherService(t *testing.T) {
	cfg := config.Default()
	reg, h := newApplicationSettingsHost(t, cfg, []launcher.Entry{
		{ID: "photo-editor", Name: "Photo Editor"},
		{ID: "foot", Name: "Foot", TerminalApp: true},
	})
	reg.configPath = filepath.Join(t.TempDir(), "config.json")

	activateSettingsAction(t, reg, h, "applications:favourite:photo-editor")
	if !slices.Equal(reg.cfg.Applications.Favourites, []string{"photo-editor"}) {
		t.Fatalf("saved favourites = %v, want photo-editor", reg.cfg.Applications.Favourites)
	}
	activateSettingsAction(t, reg, h, "applications:hidden:photo-editor")
	if len(reg.cfg.Applications.Favourites) != 0 || !slices.Equal(reg.cfg.Applications.Hidden, []string{"photo-editor"}) {
		t.Fatalf("hidden edit left conflicting preferences: %+v", reg.cfg.Applications)
	}
	activateSettingsAction(t, reg, h, "applications:terminal:foot")
	if got := reg.launcherServiceConfig().TerminalDesktopID(); got != "foot" {
		t.Fatalf("launcher terminal ID = %q, want foot after the settings edit", got)
	}
	loaded, err := config.Load(reg.configPath)
	if err != nil {
		t.Fatalf("Load saved config: %v", err)
	}
	if !slices.Equal(loaded.Applications.Hidden, []string{"photo-editor"}) || loaded.Applications.DefaultTerminal != "foot" {
		t.Fatalf("persisted applications = %+v", loaded.Applications)
	}
}

func TestSettingsApplicationsLauncherDisplaySavesMode(t *testing.T) {
	reg, h := newApplicationSettingsHost(t, config.Default(), []launcher.Entry{
		{ID: "photo-editor", Name: "Photo Editor"},
	})
	reg.configPath = filepath.Join(t.TempDir(), "config.json")

	selected := func() []string {
		t.Helper()
		reg.mu.Lock()
		defer reg.mu.Unlock()
		var control *ui.Node
		for _, n := range walk(h.root) {
			if n.Kind == ui.KindSegmented && n.Key == "applications-launcher-display" {
				control = n
			}
		}
		if control == nil {
			t.Fatal("no launcher display control on the Applications page")
		}
		// The same radio group every other settings choice uses.
		if control.Role != "radiogroup" || control.Name != "Launcher display" {
			t.Fatalf("control role %q name %q, want a radiogroup named Launcher display", control.Role, control.Name)
		}
		var names, picked []string
		for _, seg := range control.Children {
			if seg.Role != "radio" || !seg.Focusable {
				t.Fatalf("segment %+v is not a focusable radio", seg)
			}
			names = append(names, seg.Name)
			if seg.State&ui.StateSelected != 0 {
				picked = append(picked, seg.Name)
			}
		}
		if !slices.Equal(names, []string{"List", "Compact", "Grid"}) {
			t.Fatalf("segments = %v, want List, Compact, Grid", names)
		}
		return picked
	}
	if got := selected(); !slices.Equal(got, []string{"List"}) {
		t.Fatalf("default selection = %v, want List", got)
	}

	activateSettingsAction(t, reg, h, "applications:display:grid")
	if reg.cfg.Launcher.Display != config.LauncherDisplayGrid {
		t.Fatalf("live display = %q, want grid", reg.cfg.Launcher.Display)
	}
	if got := selected(); !slices.Equal(got, []string{"Grid"}) {
		t.Fatalf("selection after saving = %v, want Grid", got)
	}
	loaded, err := config.Load(reg.configPath)
	if err != nil {
		t.Fatalf("Load saved config: %v", err)
	}
	if loaded.Launcher.Display != config.LauncherDisplayGrid {
		t.Fatalf("persisted display = %q, want grid", loaded.Launcher.Display)
	}

	reg.mu.Lock()
	handled := h.applicationSettingsAction(reg, &ui.Node{Kind: ui.KindButton, Action: "applications:display:tiles"})
	display := reg.cfg.Launcher.Display
	reg.mu.Unlock()
	if handled || display != config.LauncherDisplayGrid {
		t.Fatalf("unknown display: handled = %v, display = %q; want unhandled and grid kept", handled, display)
	}
}

func TestSettingsApplicationsSearchFiltersInstalledEntries(t *testing.T) {
	reg, h := newApplicationSettingsHost(t, config.Default(), []launcher.Entry{
		{ID: "photo-editor", Name: "Photo Editor"},
		{ID: "foot", Name: "Foot", TerminalApp: true},
	})

	reg.mu.Lock()
	h.query = "foot"
	reg.rebuildPanel(h)
	reg.mu.Unlock()

	if findAction(h.root, "applications:favourite:foot") == nil {
		t.Fatal("search for Foot did not keep the matching installed application")
	}
	if findAction(h.root, "applications:favourite:photo-editor") != nil {
		t.Fatal("search for Foot kept the non-matching Photo Editor")
	}
}

func TestSettingsApplicationsSnapshotRefreshDoesNotBlockRegistry(t *testing.T) {
	reg := newPanelRegistry(t)
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var releaseOnce sync.Once
	entries := []launcher.Entry{{ID: "photo-editor", Name: "Photo Editor"}}
	svc := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry {
		close(scanStarted)
		<-releaseScan
		return entries
	}})
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseScan) }) })
	<-scanStarted

	h := newSettingsHost()
	h.section = "Applications"
	h.stopAnim = make(chan struct{})
	reg.mu.Lock()
	reg.launcherSvc = svc
	reg.panelHosts[PanelSettings] = h
	reg.mu.Unlock()

	rendered := make(chan *ui.Node, 1)
	go func() {
		reg.mu.Lock()
		h.root = settingsTree(reg, h)
		root := h.root
		reg.mu.Unlock()
		rendered <- root
	}()
	select {
	case root := <-rendered:
		if !containsText(root, "Loading installed applications…") {
			t.Fatal("initial applications view did not show loading status")
		}
	case <-time.After(100 * time.Millisecond):
		releaseOnce.Do(func() { close(releaseScan) })
		<-rendered
		t.Fatal("Settings waited for the installed-app scan while holding Registry.mu")
	}

	releaseOnce.Do(func() { close(releaseScan) })
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		reg.mu.Lock()
		ready := findAction(reg.panelHosts[PanelSettings].root, "applications:favourite:photo-editor") != nil
		reg.mu.Unlock()
		if ready {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("Settings did not rebuild from the completed application snapshot")
}

func TestSettingsApplicationsRefreshUpdatesReopenedHost(t *testing.T) {
	reg := newPanelRegistry(t)
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var releaseOnce sync.Once
	entries := []launcher.Entry{{ID: "photo-editor", Name: "Photo Editor"}}
	svc := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry {
		close(scanStarted)
		<-releaseScan
		return entries
	}})
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseScan) }) })

	oldHost := newSettingsHost()
	oldHost.section = "Applications"
	oldHost.output = 7
	oldHost.stopAnim = make(chan struct{})
	reg.mu.Lock()
	reg.launcherSvc = svc
	reg.panelHosts[PanelSettings] = oldHost
	oldHost.root = settingsTree(reg, oldHost)
	reg.mu.Unlock()
	select {
	case <-scanStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("initial application scan did not start")
	}

	reg.mu.Lock()
	reg.closePanelLocked(PanelSettings)
	currentHost := newSettingsHost()
	currentHost.section = "Applications"
	currentHost.output = 7
	currentHost.stopAnim = make(chan struct{})
	reg.panelHosts[PanelSettings] = currentHost
	currentHost.root = settingsTree(reg, currentHost)
	reg.mu.Unlock()

	releaseOnce.Do(func() { close(releaseScan) })
	waitFor(t, func() bool {
		reg.mu.Lock()
		defer reg.mu.Unlock()
		return reg.panelHosts[PanelSettings] == currentHost &&
			findAction(currentHost.root, "applications:favourite:photo-editor") != nil
	})
}

func TestSettingsRefreshesStaleApplicationSnapshot(t *testing.T) {
	reg := newPanelRegistry(t)
	oldEntries := []launcher.Entry{{ID: "old.desktop", Name: "Old"}}
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	var scans atomic.Int32
	svc := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry {
		if scans.Add(1) == 1 {
			return oldEntries
		}
		return []launcher.Entry{
			{ID: "old.desktop", Name: "Old"},
			{ID: "new.desktop", Name: "New"},
		}
	}, Now: func() time.Time { return time.Unix(0, now.Load()) }, StaleAfter: time.Minute})
	if _, err := svc.Applications(); err != nil {
		t.Fatal(err)
	}
	now.Add(int64(2 * time.Minute))

	h := newSettingsHost()
	h.section = "Applications"
	h.stopAnim = make(chan struct{})
	reg.mu.Lock()
	reg.launcherSvc = svc
	reg.launcherApplications.Store(&launcherApplicationSnapshot{
		entries: oldEntries, attemptedAt: time.Now().Add(-2 * launcherApplicationsRefreshAfter), available: true,
	})
	reg.panelHosts[PanelSettings] = h
	h.root = settingsTree(reg, h)
	h.focus = ui.Focusables(h.root)
	reg.mu.Unlock()

	waitFor(t, func() bool {
		reg.mu.Lock()
		defer reg.mu.Unlock()
		return slices.ContainsFunc(h.focus, func(n *ui.Node) bool {
			return n.Action == "applications:favourite:new.desktop"
		})
	})
}

func TestSettingsRetriesApplicationRefreshAfterServiceReplacement(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_DATA_DIRS", filepath.Join(home, "system-data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))

	reg := newPanelRegistry(t)
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseScan) }) }
	defer release()
	stale := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry {
		close(scanStarted)
		<-releaseScan
		return []launcher.Entry{{ID: "stale.desktop", Name: "Stale"}}
	}})

	h := newSettingsHost()
	h.section = "Applications"
	h.output = 7
	h.stopAnim = make(chan struct{})
	reg.mu.Lock()
	reg.launcherSvc = stale
	reg.launcherServiceProviders = cloneLauncherCommandProviders(reg.cfg.Launcher.Providers)
	reg.launcherServiceActions = cloneLauncherActions(reg.cfg.Launcher.Actions)
	reg.panelHosts[PanelSettings] = h
	reg.refreshLauncherApplicationsLocked(h)
	reg.mu.Unlock()

	select {
	case <-scanStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("initial application scan did not start")
	}

	reg.mu.Lock()
	reg.cfg.Launcher.Providers = []config.LauncherCommandProvider{{
		Name: "Test", Prefix: "/test", Command: []string{"true"}, OnSelect: []string{"open"},
	}}
	current := reg.launcherServiceLocked()
	reg.mu.Unlock()
	if current == stale {
		t.Fatal("launcher config change did not replace its service")
	}

	waitFor(t, func() bool {
		snapshot := reg.launcherApplications.Load()
		return snapshot != nil && snapshot.available
	})
	release()
}

func TestSettingsApplicationsPreferenceActionUsesCachedSnapshot(t *testing.T) {
	reg := newPanelRegistry(t)
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var releaseOnce sync.Once
	entries := []launcher.Entry{{ID: "photo-editor", Name: "Photo Editor"}}
	svc := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry {
		close(scanStarted)
		<-releaseScan
		return entries
	}})
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseScan) }) })
	<-scanStarted

	cfg := config.Default()
	h := newSettingsHost()
	h.section = "Applications"
	h.stopAnim = make(chan struct{})
	h.draft = cfg.Clone()
	h.root = applicationPreferenceRow(h, entries[0], false, false, false)
	h.focus = ui.Focusables(h.root)
	h.roving = ui.Roving{Count: len(h.focus)}
	reg.mu.Lock()
	reg.cfg = cfg.Clone()
	reg.configPath = filepath.Join(t.TempDir(), "config.json")
	reg.launcherSvc = svc
	reg.launcherApplications.Store(&launcherApplicationSnapshot{
		entries: slices.Clone(entries), attemptedAt: time.Now(), available: true,
	})
	reg.panelHosts[PanelSettings] = h
	reg.mu.Unlock()

	n := findAction(h.root, "applications:favourite:photo-editor")
	finished := make(chan bool, 1)
	go func() {
		reg.mu.Lock()
		finished <- h.applicationSettingsAction(reg, n)
		reg.mu.Unlock()
	}()
	select {
	case handled := <-finished:
		if !handled {
			t.Fatal("favourite action was not handled")
		}
	case <-time.After(100 * time.Millisecond):
		releaseOnce.Do(func() { close(releaseScan) })
		<-finished
		t.Fatal("Settings action waited for the installed-app scan while holding Registry.mu")
	}
	reg.mu.Lock()
	favourited := slices.Equal(reg.cfg.Applications.Favourites, []string{"photo-editor"})
	reg.mu.Unlock()
	if !favourited {
		t.Fatal("favourite action did not persist the cached application ID")
	}
}

func TestSettingsSearchSwapsSidebarForMatches(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	handle := reqs[1].Open.Callbacks.Handle
	handle(wayland.Event{Kind: wayland.EventIME, IMECommit: "motion"})
	h := reg.panelHosts[PanelSettings]
	// The rail stays put under search: a match is more useful when the user
	// can still see, and return to, the section it came from.
	if tabs := byRole(h.root, "tab"); len(tabs) != len(settings.SectionNames()) {
		t.Fatalf("search left %d rail tabs, want all of them", len(tabs))
	}
	found := false
	for _, n := range walk(h.root) {
		if n.Text == "Reduced motion" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("search for motion did not list Reduced motion")
	}
}

func TestSettingsSearchDimsBarControlsThatDoNotApply(t *testing.T) {
	h := newSettingsHost()
	h.draft.Bar.Enabled = true
	h.draft.Bar.Style = "solid"
	h.set = settings.DefaultFor(h.draft)
	h.query = "frost"

	root := settingsSearchColumn(h, h.set.Search("frost"))
	control := findSettingsControl(root, "bar.frost-opacity")
	if control == nil {
		t.Fatal("search did not render the frost opacity control")
	}
	if control.State&ui.StateDisabled == 0 {
		t.Fatalf("inapplicable frost control state = %v, want disabled", control.State)
	}
	for _, node := range walk(root) {
		if node.Kind == ui.KindText && node.Text == "Applies to the Frosted style." {
			return
		}
	}
	t.Fatal("search result did not explain why frost opacity is unavailable")
}

func TestSettingsSearchPreservesPageScroll(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	if h == nil {
		t.Fatal("Settings panel did not create a host")
	}
	setBodyOffset := func(offset int) {
		t.Helper()
		for _, node := range walk(h.root) {
			if node.Kind == ui.KindScroll && node.Key != settingsRailKey {
				node.ScrollOffset = offset
				return
			}
		}
		t.Fatal("Settings tree has no body scroll")
	}

	setBodyOffset(120)
	h.settingsSearchScroll = 40
	h.search = ui.NewField("frost")
	h.fieldChanged(reg, &ui.Node{Name: "Search"}, h.search)
	if got := settingsScrollOffset(h.root); got != 0 {
		t.Fatalf("new search starts at offset %d, want 0", got)
	}

	setBodyOffset(32)
	h.search = ui.NewField("frost opacity")
	h.fieldChanged(reg, &ui.Node{Name: "Search"}, h.search)
	if got := settingsScrollOffset(h.root); got != 0 {
		t.Fatalf("changed search starts at offset %d, want 0", got)
	}

	setBodyOffset(32)
	h.search = ui.NewField("")
	h.fieldChanged(reg, &ui.Node{Name: "Search"}, h.search)
	if got := settingsScrollOffset(h.root); got != 120 {
		t.Fatalf("page scroll after clearing search = %d, want 120", got)
	}
}

func TestSettingsEntryRendersMatchingControl(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	seen := map[ui.Kind]bool{}
	for _, n := range walk(h.root) {
		seen[n.Kind] = true
	}
	if s := findSettingsBody(h.root); s != nil && s.Item != nil {
		for i := 0; i < s.ItemCount; i++ {
			for _, n := range walk(s.Item(i)) {
				seen[n.Kind] = true
			}
		}
	}
	for _, k := range []ui.Kind{ui.KindToggle, ui.KindSlider, ui.KindMenu, ui.KindTextField} {
		if !seen[k] {
			t.Fatalf("Bar section missing kind %d", k)
		}
	}
}

func TestSettingsExternalReloadRefreshesOpenControl(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistryWithoutBridge(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	h.settingsPage = "Appearance"
	reg.rebuildPanel(h)
	initial := findSettingsControl(h.root, "bar.edge")
	if initial == nil || initial.Text != "Top" {
		reg.mu.Unlock()
		t.Fatalf("initial Edge control = %+v, want Top", initial)
	}
	reg.mu.Unlock()

	for len(reg.invalidations) > 0 {
		<-reg.invalidations
	}
	next := config.Default()
	next.Bar.Edge = "right"
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	wantSurface := wayland.Invalidation{Global: 7, SurfaceID: panelSurfaceID(PanelSettings)}
	published := false
	for len(reg.invalidations) > 0 {
		if got := <-reg.invalidations; got == wantSurface {
			published = true
		}
	}
	if !published {
		t.Fatalf("config adoption did not invalidate Settings surface %q", wantSurface.SurfaceID)
	}

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if edge := findSettingsControl(h.root, "bar.edge"); edge == nil {
		t.Fatal("reloaded Settings tree has no Edge control")
	} else if edge.Text != "Right" {
		t.Fatalf("reloaded Edge control = %q, want Right", edge.Text)
	}
}

func TestSettingsExternalReloadRefreshesOpenPicker(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	h.settingsPage = "Appearance"
	reg.rebuildPanel(h)
	menu := h.menus["bar.edge"]
	if menu == nil {
		reg.mu.Unlock()
		t.Fatal("Settings has no Edge menu")
	}
	menu.Open()
	menu.Next()
	pending := menu.options[menu.cursor]
	h.menu, h.menuPath = menu, "bar.edge"
	reg.mu.Unlock()

	next := config.Default()
	next.Bar.Edge = "right"
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if h.menus["bar.edge"] != menu || h.menu != menu || h.menuPath != "bar.edge" {
		t.Fatal("reload replaced or detached the open Edge menu")
	}
	if !menu.Opened() {
		t.Fatal("reload closed the Edge menu")
	}
	if got := menu.Value(); got != "right" {
		t.Fatalf("open Edge menu committed value = %q, want right", got)
	}
	if got := menu.options[menu.cursor]; got != pending {
		t.Fatalf("pending Edge option = %q, want preserved %q", got, pending)
	}
	if edge := findSettingsControl(h.root, "bar.edge"); edge == nil || edge.Text != "Right" {
		t.Fatalf("open Edge control after reload = %+v, want Right", edge)
	}
}

func TestSettingsExternalReloadClosesPickerWhenItBecomesAField(t *testing.T) {
	t.Parallel()
	previous := config.Default()
	previous.ThemeGen.Source = "stock"
	previous.ThemeGen.Seed = theme.StockNames()[0]
	reg := newSettingsRegistry(t, previous)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Appearance"
	h.settingsPage = "Appearance"
	reg.rebuildPanel(h)
	seed := findSettingsControl(h.root, "appearance.seed")
	menu := h.menus["appearance.seed"]
	if seed == nil || seed.Kind != ui.KindMenu || menu == nil {
		reg.mu.Unlock()
		t.Fatalf("initial Appearance seed = %+v, menu = %+v, want an openable picker", seed, menu)
	}
	menu.Open()
	h.menu, h.menuPath = menu, "appearance.seed"
	h.setFocus(seed)
	reg.mu.Unlock()

	next := previous.Clone()
	next.ThemeGen.Source = "hex"
	next.ThemeGen.Seed = "#123456"
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	defer reg.mu.Unlock()
	seed = findSettingsControl(h.root, "appearance.seed")
	if seed == nil || seed.Kind != ui.KindTextField || seed.Text != "#123456" {
		t.Fatalf("reloaded Appearance seed = %+v, want the hex text field", seed)
	}
	if menu.Opened() || h.menu != nil || h.menuPath != "" {
		t.Fatalf("picker remained active after its control became a field: opened=%v active=%p path=%q", menu.Opened(), h.menu, h.menuPath)
	}
	if focused := h.focused(); focused == nil || focused.Action != "set:appearance.seed" || focused.Kind != ui.KindTextField {
		t.Fatalf("focused control after reload = %+v, want Appearance seed field", focused)
	}
}

func TestSettingsExternalReloadPreservesOpenPathBrowser(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	root := t.TempDir()
	child := filepath.Join(root, "wallpapers")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	const path = "wallpaper.image-directory"
	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Wallpaper"
	h.draft.Wallpaper.ImageDirectory = root
	reg.rebuildPanel(h)
	browse := byAction(h.root, "browse:"+path)
	if browse == nil {
		reg.mu.Unlock()
		t.Fatal("wallpaper browse control is missing")
	}
	h.setFocus(browse)
	h.settingsBrowseGeneration = 1
	h.settingsBrowsePath, h.settingsBrowseDir = path, root
	h.settingsBrowseFocus = browse.StableKey()
	h.settingsBrowsePending = true
	reg.mu.Unlock()

	reg.finishSettingsBrowse(h, path, root, root, 1, os.ReadDir)
	reg.mu.Lock()
	menu := h.menus[path]
	if menu == nil || !menu.Opened() {
		reg.mu.Unlock()
		t.Fatal("directory browser did not open")
	}
	if !slices.Contains(menu.options, child) {
		reg.mu.Unlock()
		t.Fatalf("directory browser options %v omit %q before reload", menu.options, child)
	}
	reg.mu.Unlock()

	next := config.Default()
	next.Bar.Edge = "right"
	next.Wallpaper.ImageDirectory = root
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if h.menu != menu || h.menus[path] != menu || !menu.Opened() {
		t.Fatal("reload replaced or closed the open directory browser")
	}
	if !slices.Contains(menu.options, child) {
		t.Fatalf("reload erased directory browser options %v", menu.options)
	}
}

func TestSettingsRebuildFallsBackWhenFocusedControlDisappears(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	h.query = "edge"
	h.search = ui.NewField("edge")
	reg.rebuildPanel(h)
	edge := findSettingsControl(h.root, "bar.edge")
	if edge == nil {
		reg.mu.Unlock()
		t.Fatal("search did not render the Edge control")
	}
	h.setFocus(edge)
	h.query = "city"
	h.search = ui.NewField("city")
	reg.rebuildPanel(h)
	defer reg.mu.Unlock()

	focused := h.focused()
	if focused == nil || focused != h.focus[0] || focused.Name != "Search" {
		t.Fatalf("focus after Edge disappeared = %+v, want the default Search field", focused)
	}
}

func TestSettingsExternalReloadClosesPathBrowserWhenDirectoryChanges(t *testing.T) {
	t.Parallel()
	oldRoot := t.TempDir()
	oldChild := filepath.Join(oldRoot, "old-library")
	if err := os.Mkdir(oldChild, 0o755); err != nil {
		t.Fatal(err)
	}
	newRoot := t.TempDir()
	newChild := filepath.Join(newRoot, "new-library")
	if err := os.Mkdir(newChild, 0o755); err != nil {
		t.Fatal(err)
	}
	const path = "wallpaper.image-directory"
	previous := config.Default()
	previous.Wallpaper.ImageDirectory = oldRoot
	reg := newSettingsRegistry(t, previous)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Wallpaper"
	reg.rebuildPanel(h)
	browse := byAction(h.root, "browse:"+path)
	if browse == nil {
		reg.mu.Unlock()
		t.Fatal("wallpaper browse control is missing")
	}
	h.setFocus(browse)
	h.settingsBrowseGeneration = 1
	h.settingsBrowsePath, h.settingsBrowseDir = path, oldRoot
	h.settingsBrowseFocus = browse.StableKey()
	h.settingsBrowsePending = true
	reg.mu.Unlock()

	reg.finishSettingsBrowse(h, path, oldRoot, oldRoot, 1, os.ReadDir)
	reg.mu.Lock()
	menu := h.menus[path]
	if menu == nil || !menu.Opened() || !slices.Contains(menu.options, oldChild) {
		reg.mu.Unlock()
		t.Fatalf("old directory browser = %+v, want open options containing %q", menu, oldChild)
	}
	reg.mu.Unlock()

	next := previous.Clone()
	next.Wallpaper.ImageDirectory = newRoot
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if menu.Opened() || h.menu != nil || h.menuPath != "" || h.settingsBrowsePath != "" {
		t.Fatalf("old directory browser remained active after reload: opened=%v menu=%p menuPath=%q browsePath=%q", menu.Opened(), h.menu, h.menuPath, h.settingsBrowsePath)
	}
	if field := h.fields[path]; field == nil || field.Text != newRoot {
		t.Fatalf("reloaded image directory field = %+v, want %q", field, newRoot)
	}
}

func TestSettingsExternalReloadPreservesViewState(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	h.settingsPage = "Appearance"
	h.query = "edge"
	h.search = ui.NewField("edge")
	h.errLabel = "local write error"
	reg.rebuildPanel(h)
	edge := findSettingsControl(h.root, "bar.edge")
	if edge == nil {
		reg.mu.Unlock()
		t.Fatal("search did not render the Edge control")
	}
	h.setFocus(edge)
	for _, n := range walk(h.root) {
		if n.Kind == ui.KindScroll && n.Key == settingsSearchBodyKey {
			n.ScrollOffset = 48
			break
		}
	}
	reg.mu.Unlock()

	next := config.Default()
	next.Bar.Edge = "right"
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	assertView := func() {
		t.Helper()
		if h.section != "Bar" || h.settingsPage != "Appearance" {
			t.Fatalf("page changed to %q/%q", h.section, h.settingsPage)
		}
		if h.query != "edge" || h.search == nil || h.search.Text != "edge" {
			t.Fatalf("search changed to query=%q field=%v", h.query, h.search)
		}
		if h.errLabel != "local write error" {
			t.Fatalf("local write error changed to %q", h.errLabel)
		}
		foundError := false
		for _, n := range walk(h.root) {
			foundError = foundError || n.Text == "local write error"
		}
		if !foundError {
			t.Fatal("local write error disappeared from the Settings tree")
		}
		if got := settingsScrollOffset(h.root); got != 48 {
			t.Fatalf("scroll offset = %d, want 48", got)
		}
		if focused := h.focused(); focused == nil || focused.Action != "set:bar.edge" {
			t.Fatalf("focused control = %+v, want Edge", focused)
		}
		if edge := findSettingsControl(h.root, "bar.edge"); edge == nil || edge.Text != "Right" {
			t.Fatalf("searched Edge control after reload = %+v, want Right", edge)
		}
	}
	reg.mu.Lock()
	assertView()
	reg.mu.Unlock()

	noop, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	noop.Commit()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	assertView()
}

func TestSettingsExternalReloadRefreshesOpenTextField(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Weather"
	reg.rebuildPanel(h)
	initial := findSettingsControl(h.root, "weather.city")
	if initial == nil || initial.Kind != ui.KindTextField {
		reg.mu.Unlock()
		t.Fatalf("initial City control = %+v, want text field", initial)
	}
	reg.mu.Unlock()

	next := config.Default()
	next.Weather.City = "Melbourne"
	prepared, err := reg.PrepareConfig(next, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if city := findSettingsControl(h.root, "weather.city"); city == nil || city.Text != "Melbourne" || city.Cursor != len("Melbourne") {
		t.Fatalf("reloaded City control = %+v, want Melbourne", city)
	}
}

func TestRejectedSettingsReloadKeepsOpenControlAndError(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	h.errLabel = "local write error"
	reg.rebuildPanel(h)
	reg.mu.Unlock()

	broken := config.Default()
	broken.Bar.Edge = "right"
	broken.Bar.Height = 4
	broken.Bar.Gap = 4
	if _, err := reg.PrepareConfig(broken, []wayland.HostIdentity{{Global: 7, Connector: "DP-1"}}); err == nil {
		t.Fatal("invalid config candidate was prepared")
	}

	reg.mu.Lock()
	defer reg.mu.Unlock()
	if got := h.draft.Bar.Edge; got != "top" {
		t.Fatalf("rejected candidate changed draft Edge to %q", got)
	}
	if edge := findSettingsControl(h.root, "bar.edge"); edge == nil || edge.Text != "Top" {
		t.Fatalf("rejected candidate changed Edge control to %+v", edge)
	}
	if h.errLabel != "local write error" {
		t.Fatalf("rejected candidate cleared or changed local error to %q", h.errLabel)
	}
}

func findSettingsControl(root *ui.Node, path string) *ui.Node {
	for _, n := range walk(root) {
		if n.Action == "set:"+path {
			return n
		}
	}
	return nil
}

func TestNightLightModeRendersAsSegmentedControl(t *testing.T) {
	h := newSettingsHost()
	h.section = "Night Light"
	h.set = settings.DefaultFor(h.draft)
	h.root = settingsTree(nil, h)
	for _, n := range walk(h.root) {
		if n.Name == "Mode" && n.Kind == ui.KindSegmented {
			if len(n.Children) != 4 {
				t.Fatalf("Night Light mode has %d choices, want four", len(n.Children))
			}
			return
		}
	}
	t.Fatal("Night Light mode did not render as a segmented selector")
}

func TestSettingsKeyboardOnlyTraversal(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	handle := reqs[1].Open.Callbacks.Handle
	h := reg.panelHosts[PanelSettings]
	if h.focused() == nil || h.focused().Name != "Search" {
		t.Fatal("search field is not first focus")
	}
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyTab})
	if n := h.focused(); n == nil || n.Role != "tab" || n.Name != h.section {
		t.Fatalf("tab from search landed on %q, want the open page's sidebar entry %q", nameOf(h.focused()), h.section)
	}
	sections := settings.SectionNames()
	at := slices.Index(sections, h.section)
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyDown})
	if n := h.focused(); n == nil || n.Name != sections[at+1] {
		t.Fatalf("arrow moved to %q, want %q", nameOf(h.focused()), sections[at+1])
	}
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyUp})
	if n := h.focused(); n == nil || n.Name != sections[at] {
		t.Fatalf("arrow moved to %q, want %q", nameOf(h.focused()), sections[at])
	}
	for i := 0; i < len(h.focus)+2 && (h.focused() == nil || h.focused().Kind != ui.KindToggle); i++ {
		handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyTab})
	}
	n := h.focused()
	if n == nil || n.Kind != ui.KindToggle {
		t.Fatal("tab did not reach a toggle")
	}
	before := h.draft.Bar.Enabled
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keySpace})
	if h.draft.Bar.Enabled == before {
		t.Fatal("space did not flip the focused toggle")
	}
}

func TestSettingsApplyWritesConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	reloads := make(chan struct{}, 1)
	reg := newPanelRegistry(t)
	reg.BindPersist(p, reloads)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	handle := reqs[1].Open.Callbacks.Handle
	h := reg.panelHosts[PanelSettings]
	for i := 0; i < len(h.focus)+2 && (h.focused() == nil || h.focused().Kind != ui.KindToggle); i++ {
		handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyTab})
	}
	if h.focused() == nil || h.focused().Kind != ui.KindToggle {
		t.Fatal("did not reach a toggle")
	}
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keySpace})
	got, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bar.Enabled {
		t.Fatal("write did not persist the toggled value")
	}
	select {
	case <-reloads:
	default:
		t.Fatal("write did not signal reload")
	}
}

func TestSettingsEscapeClearsQueryThenCloses(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	handle := reqs[1].Open.Callbacks.Handle
	handle(wayland.Event{Kind: wayland.EventIME, IMECommit: "motion"})
	h := reg.panelHosts[PanelSettings]
	if h.query == "" {
		t.Fatal("query was not set")
	}
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyEsc})
	if _, ok := reg.panelHosts[PanelSettings]; !ok {
		t.Fatal("first escape closed the panel")
	}
	if h.query != "" {
		t.Fatalf("first escape left query %q", h.query)
	}
	handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyEsc})
	if _, ok := reg.panelHosts[PanelSettings]; ok {
		t.Fatal("second escape did not close the panel")
	}
}

func TestRegistryStatusReportsOpenPanelsAndTemplates(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	st := reg.Status()
	if st["version"] != buildinfo.Line() {
		t.Fatalf("version = %v", st["version"])
	}
	if _, ok := st["audio"].(bool); !ok {
		t.Fatal("audio missing")
	}
	if _, ok := st["brightness"].(bool); !ok {
		t.Fatal("brightness missing")
	}
	if _, ok := st["matugen"].(bool); !ok {
		t.Fatal("matugen missing")
	}
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	st = reg.Status()
	panels, _ := st["panels"].([]string)
	found := false
	for _, p := range panels {
		if p == "settings" {
			found = true
		}
	}
	if !found {
		t.Fatalf("panels = %v, want settings", panels)
	}
	tm, _ := st["templates"].(map[string]bool)
	if !tm["niri"] {
		t.Fatalf("templates = %v, want niri on", tm)
	}
}

func newSettingsHost() *PanelHost {
	h := &PanelHost{
		id:      PanelSettings,
		set:     settings.Default(),
		draft:   config.Default(),
		section: "Bar",
		search:  ui.NewField(""),
		menus:   map[string]*Menu{},
		fields:  map[string]*ui.Field{},
	}
	h.root = settingsTree(nil, h)
	h.focus = ui.Focusables(h.root)
	h.roving = ui.Roving{Count: len(h.focus)}
	return h
}

func newApplicationSettingsHost(t *testing.T, cfg config.Config, entries []launcher.Entry) (*Registry, *PanelHost) {
	t.Helper()
	reg := newPanelRegistry(t)
	svc := launcher.NewService(launcher.ServiceConfig{Scan: func() []launcher.Entry { return entries }})
	h := newSettingsHost()
	h.draft = cfg.Clone()
	h.section = "Applications"
	h.stopAnim = make(chan struct{})
	reg.mu.Lock()
	reg.cfg = cfg.Clone()
	reg.storeLauncherAppPreferences(cfg.Applications)
	reg.launcherSvc = svc
	reg.launcherApplications.Store(&launcherApplicationSnapshot{
		entries: slices.Clone(entries), attemptedAt: time.Now(), available: true,
	})
	reg.panelHosts[PanelSettings] = h
	h.root = settingsTree(reg, h)
	h.focus = ui.Focusables(h.root)
	h.roving = ui.Roving{Count: len(h.focus)}
	reg.mu.Unlock()
	return reg, h
}

func activateSettingsAction(t *testing.T, reg *Registry, h *PanelHost, action string) {
	t.Helper()
	reg.mu.Lock()
	for i, n := range h.focus {
		if n != nil && n.Action == action {
			h.roving.Set(i)
			activated := h.activate(reg)
			reg.mu.Unlock()
			if !activated {
				t.Fatalf("activation returned false for %q", action)
			}
			return
		}
	}
	reg.mu.Unlock()
	t.Fatalf("focus list has no action %q", action)
}

func byRole(n *ui.Node, role string) []*ui.Node {
	var out []*ui.Node
	for _, c := range walk(n) {
		if c.Role == role {
			out = append(out, c)
		}
	}
	return out
}

func walk(n *ui.Node) []*ui.Node {
	if n == nil {
		return nil
	}
	out := []*ui.Node{n}
	for _, c := range n.Children {
		out = append(out, walk(c)...)
	}
	return out
}

// nameOf prefers the accessible name: a rail tab draws a glyph, so its Text
// is empty and only Name says which section it is.
func nameOf(n *ui.Node) string {
	switch {
	case n == nil:
		return ""
	case n.Name != "":
		return n.Name
	default:
		return n.Text
	}
}

// TestSettingsRowsCarryDescriptionsAndGroupHeadings is D3. KindVirtualList is
// strictly uniform stride — column.go boxes every item at ItemHeight and
// advances by it — so a caption under a label and a heading above a run of
// rows cannot exist under it. The pane lays the section out instead, which
// section partitioning keeps cheap.
func TestSettingsRowsCarryDescriptionsAndGroupHeadings(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	if findKind(h.root, ui.KindVirtualList) != nil {
		t.Fatal("settings still renders a virtual list, which cannot carry descriptions")
	}
	var caption, heading *ui.Node
	for _, n := range walk(h.root) {
		if n.Text == "" {
			continue
		}
		if n.TextRole == theme.RoleCaption && n.Tone == ui.ToneSubtle {
			caption = n
		}
		if n.TextRole == theme.RoleSection {
			heading = n
		}
	}
	if caption == nil {
		t.Error("no row rendered a subtle caption description")
	}
	if heading == nil {
		t.Error("no group heading was rendered")
	}
	if findSettingsBody(h.root) == nil {
		t.Error("the section does not scroll")
	}
}

func TestAppearancePagePolish(t *testing.T) {
	t.Parallel()
	h := &PanelHost{
		id: PanelSettings, set: settings.Default(), draft: config.Default(),
		menus: map[string]*Menu{}, fields: map[string]*ui.Field{},
	}
	h.place.Panel = ui.Rect{W: 1105, H: 760}
	h.set = settings.DefaultFor(h.draft)
	h.root = settingsTree(nil, h)

	for _, want := range []string{
		"theme and interface",
		"Choose a palette, then adjust type, surfaces, transparency, and motion.",
		"colours & mode",
		"style & layout",
		"typography & fonts",
		"corners & shape",
		"animation",
		"transparency",
		"blur & elevation",
		"Visual preset",
		"Control density",
		"Monospace font",
	} {
		if !strings.Contains(renderText(h.root), want) {
			t.Errorf("Appearance page is missing %q", want)
		}
	}

	var palette, mode *ui.Node
	pageHeading := false
	for _, n := range walk(h.root) {
		if isSettingsPageHeading(n, "Appearance") {
			pageHeading = true
		}
		if n.Action == "set:appearance.palette" && n.Kind == ui.KindMenu {
			palette = n
		}
		if n.Name == "Colour mode" && n.Kind == ui.KindSegmented {
			mode = n
		}
		if group := map[string]bool{
			"colours & mode": true, "style & layout": true, "typography & fonts": true,
			"corners & shape": true, "animation": true, "transparency": true,
			"blur & elevation": true,
		}[n.Text]; group {
			wantRole := theme.RoleSection
			if n.TextRole != wantRole || n.Bold || theme.TypeFor(n.TextRole).Weight < 700 || n.Tone != ui.ToneAccent {
				t.Errorf("Appearance heading %q has role=%v bold=%v weight=%d tone=%v, want semantic bold/accent",
					n.Text, n.TextRole, n.Bold, theme.TypeFor(n.TextRole).Weight, n.Tone)
			}
		}
	}
	if palette == nil {
		t.Fatal("Appearance palette did not render as a dropdown")
	}
	if !pageHeading {
		t.Fatal("Appearance page heading is not double-size, bold, and accented")
	}
	if palette.Width != 240 {
		t.Errorf("Appearance palette width = %d, want fixed width 240", palette.Width)
	}
	if want := h.metrics().ButtonPadding; palette.Padding != want {
		t.Errorf("Appearance dropdown padding = %d, want %d", palette.Padding, want)
	}
	if mode == nil {
		t.Fatal("Light/Dark mode is not a segmented control")
	}
	if mode.Width != 240 {
		t.Errorf("Light/Dark width = %d, want fixed width 240", mode.Width)
	}
	if want := h.metrics().CompactControl; mode.Height != want {
		t.Errorf("Light/Dark height = %d, want compact height %d", mode.Height, want)
	}
	seed := byAction(h.root, "set:appearance.seed")
	if seed == nil || seed.Kind != ui.KindTextField {
		t.Fatalf("Appearance seed field = %+v, want a text field", seed)
	}
	if want := h.metrics().ButtonPadding; seed.Padding != want {
		t.Errorf("Appearance field padding = %d, want %d", seed.Padding, want)
	}
	for _, n := range walk(h.root) {
		if n.Kind == ui.KindCapsule && n.Shape == ui.ShapeCard && n.Fill != ui.FillContainerHigh {
			t.Errorf("Appearance card fill = %v, want shaded container fill", n.Fill)
		}
	}

	if err := ui.LayoutColumn(h.root, h.place.Panel, settingsMeasure(h)); err != nil {
		t.Fatalf("layout Appearance: %v", err)
	}
	if len(mode.Children) != 2 || mode.Children[0].Bounds.W != mode.Children[1].Bounds.W {
		t.Errorf("Light/Dark segments are not equal width: %+v", mode.Children)
	}

	h.draft.ThemeGen.Source = "palette"
	h.draft.ThemeGen.Seed = theme.PaletteNames()[0]
	h.set = settings.DefaultFor(h.draft)
	h.root = settingsTree(nil, h)
	palette = byAction(h.root, "set:appearance.palette")
	if palette == nil || palette.Kind != ui.KindMenu {
		t.Fatalf("changed Appearance palette = %+v, want a dropdown", palette)
	}
	if palette.Width != 240 {
		t.Errorf("changed Appearance palette width = %d, want the same fixed width 240", palette.Width)
	}
	if byAction(h.root, "reset:appearance.palette") == nil {
		t.Fatal("changed Appearance palette did not retain its reset control")
	}
}

func TestSettingsSectionTitlesUseLowercase(t *testing.T) {
	t.Parallel()
	for _, section := range settings.SectionNames() {
		t.Run(section, func(t *testing.T) {
			h := newSettingsHost()
			h.section = section
			h.root = settingsTree(nil, h)

			var title *ui.Node
			for _, n := range walk(h.root) {
				if n.Kind == ui.KindText && n.Role == "heading" && n.Name == section {
					title = n
					break
				}
			}
			if title == nil {
				t.Fatalf("%s has no semantic section title", section)
			}
			if title.Text != strings.ToLower(section) {
				t.Errorf("%s title text = %q, want lowercase %q", section, title.Text, strings.ToLower(section))
			}
			if !isSettingsPageHeading(title, section) {
				t.Errorf("%s title is not a semantic bold heading: role=%v bold=%t tone=%v accessible-name=%q",
					section, title.TextRole, title.Bold, title.Tone, title.Name)
			}
			// Owner decision 2026-09-30 (appearance polish design): the
			// launcher's SYSC rail frames every section title, "////// title
			// //////", set left over the content rather than centred.
			var rail *ui.Node
			for _, n := range walk(h.root) {
				if n.Kind == ui.KindRow && len(n.Children) == 3 && n.Children[1] == title {
					rail = n
				}
			}
			if rail == nil {
				t.Fatalf("%s title is not framed by the slash rail", section)
			}
			for _, side := range []*ui.Node{rail.Children[0], rail.Children[2]} {
				if side.Text != launcherSlashRun || side.Tone != ui.ToneAccent || side.TextRole != title.TextRole || side.Name != "" {
					t.Errorf("%s rail side = %q tone=%v role=%v name=%q, want unnamed accent %q in the title's role",
						section, side.Text, side.Tone, side.TextRole, side.Name, launcherSlashRun)
				}
			}
			if rail.CenterX {
				t.Errorf("%s rail is centred, want it set left like the content", section)
			}
			if want := h.metrics().CardPadding; rail.Padding != want {
				t.Errorf("%s rail padding = %d, want the card padding %d so it lines up with card text", section, rail.Padding, want)
			}
		})
	}
}

func TestSettingsSectionCardsUseAppearanceHeadingStyle(t *testing.T) {
	t.Parallel()
	for _, section := range settings.SectionNames() {
		t.Run(section, func(t *testing.T) {
			h := newSettingsHost()
			h.set = nil
			page := settingsPageColumn(h, []settings.Entry{{
				Section: section, Group: "Example Group", Path: "example.enabled",
				Label: "Enabled", Kind: settings.KindBool,
			}})
			if len(page.Children) != 1 {
				t.Fatalf("%s page has %d groups, want one", section, len(page.Children))
			}
			heading := page.Children[0].Children[0].Children[0]
			if heading.Text != "example group" || heading.Name != "Example Group" {
				t.Errorf("%s group heading text/name=%q/%q, want lowercase display with canonical accessible name", section, heading.Text, heading.Name)
			}
			if heading.TextRole != theme.RoleSection || heading.Bold || theme.TypeFor(heading.TextRole).Weight < 700 || heading.Tone != ui.ToneAccent || heading.Role != "heading" {
				t.Errorf("%s group heading role=%v bold=%t weight=%d tone=%v semantic-role=%q, want semantic bold/accent",
					section, heading.TextRole, heading.Bold, theme.TypeFor(heading.TextRole).Weight, heading.Tone, heading.Role)
			}
		})
	}
}

// TestSettingsControlsEndAtTheCardEdge is sysc-858's alignment rule: every
// row's control ends at the row's inner right edge, with Reset directly to its
// left. A default toggle used to sit at the control column's left edge and a
// changed one at the card edge, so a control jumped across the card when its
// row gained Reset; a field without Reset stopped one margin short.
func TestSettingsControlsEndAtTheCardEdge(t *testing.T) {
	t.Parallel()
	for _, section := range []string{"Appearance", "Templates", "Wallpaper", "Bar", "Widgets", "Tray", "Panels"} {
		t.Run(section, func(t *testing.T) {
			h := newSettingsHost()
			h.section = section
			h.place.Panel = ui.Rect{W: 1105, H: 760}
			// One changed row per page, so each page lays out rows with
			// and without Reset side by side.
			h.draft.Templates = map[string]bool{"kitty": true}
			h.draft.Wallpaper.FadeDuration = 1.5
			h.draft.Panels.Gap = 4
			h.draft.Panels.OSD = "top-left"
			h.draft.Bar.Enabled = false
			h.draft.Tray.Hidden = []string{"id:blueman"}
			h.draft.Tray.Pinned = []string{"id:nm-applet"}
			h.draft.ThemeGen.Source = "palette"
			h.draft.ThemeGen.Seed = theme.PaletteNames()[0]
			h.draft.Bar.Left = append(h.draft.Bar.Left, config.Item{ID: "window-title", MaxWidth: 300})
			h.set = settings.DefaultFor(h.draft)
			h.root = settingsTree(nil, h)
			if err := ui.LayoutColumn(h.root, h.place.Panel, settingsMeasure(h)); err != nil {
				t.Fatalf("layout %s: %v", section, err)
			}

			rows, resets := 0, 0
			for _, row := range walk(h.root) {
				path := settingsRowPath(row)
				if path == "" {
					continue
				}
				rows++
				trailing := row.Children[1]
				control := trailing.Children[len(trailing.Children)-1]
				edge := row.Bounds.X + row.Bounds.W - row.Padding
				if got := control.Bounds.X + control.Bounds.W; got != edge {
					t.Errorf("%s: control ends at %d, want the row edge %d", path, got, edge)
				}
				if len(trailing.Children) == 2 {
					resets++
					reset := trailing.Children[0]
					if gap := control.Bounds.X - (reset.Bounds.X + reset.Bounds.W); gap != trailing.Gap {
						t.Errorf("%s: Reset sits %d from its control, want %d", path, gap, trailing.Gap)
					}
				}
			}
			if rows == 0 {
				t.Fatalf("%s rendered no setting rows", section)
			}
			if section != "Bar" && resets == 0 {
				t.Errorf("%s rendered no changed row to compare against", section)
			}
		})
	}
}

// TestSettingsDropdownsAndSegmentsMatchAppearance carries the accepted
// Appearance controls to every page: a dropdown keeps the fixed 240 width that
// earns it a chevron, and a segmented control's options share its width
// equally.
func TestSettingsDropdownsAndSegmentsMatchAppearance(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Panels"
	h.place.Panel = ui.Rect{W: 1105, H: 760}
	h.set = settings.DefaultFor(h.draft)
	h.root = settingsTree(nil, h)
	osd := byAction(h.root, "set:panels.osd")
	if osd == nil || osd.Kind != ui.KindMenu {
		t.Fatalf("OSD position = %+v, want a dropdown", osd)
	}
	if osd.Width != settingsDropdownFixedWidth {
		t.Errorf("OSD position width = %d, want %d", osd.Width, settingsDropdownFixedWidth)
	}
	if got := h.menus["panels.osd"].Value(); got != "bottom-center" {
		t.Errorf("OSD position holds %q, want the stored value bottom-center", got)
	}

	h.section = "Wallpaper"
	h.root = settingsTree(nil, h)
	if err := ui.LayoutColumn(h.root, h.place.Panel, settingsMeasure(h)); err != nil {
		t.Fatalf("layout Wallpaper: %v", err)
	}
	for _, name := range []string{"Scaling", "Frame rate limit", "Video when covered"} {
		var seg *ui.Node
		for _, n := range walk(h.root) {
			if n.Kind == ui.KindSegmented && n.Name == name {
				seg = n
			}
		}
		if seg == nil {
			t.Fatalf("Wallpaper %s is not a segmented control", name)
		}
		if seg.Width < settingsDropdownFixedWidth {
			t.Errorf("%s width = %d, want at least %d", name, seg.Width, settingsDropdownFixedWidth)
		}
		for _, s := range seg.Children[1:] {
			if d := s.Bounds.W - seg.Children[0].Bounds.W; d < -1 || d > 1 {
				t.Errorf("%s segments differ in width: %d vs %d", name, s.Bounds.W, seg.Children[0].Bounds.W)
			}
		}
		for _, s := range seg.Children {
			if textW, _ := settingsMeasure(h)(s.Name, ui.TextAttrs{}); textW > s.Bounds.W {
				t.Errorf("%s segment %q is %d wide, narrower than its label %d", name, s.Name, s.Bounds.W, textW)
			}
		}
	}
}

func TestCompactBarEdgeMenuSelectsEveryEdge(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Bar"
	h.place.Panel = settingsPanelSize(800, 500)
	h.root = settingsTree(nil, h)
	if err := ui.LayoutColumn(h.root, h.place.Panel, settingsMeasure(h)); err != nil {
		t.Fatalf("layout compact Bar settings: %v", err)
	}

	e := h.set.ByPath("bar.edge")
	if e == nil {
		t.Fatal("missing bar.edge setting")
	}
	n := byAction(h.root, "set:bar.edge")
	if n == nil || n.Kind != ui.KindMenu {
		t.Fatalf("bar.edge control = %+v, want a compact menu", n)
	}
	m := h.menus[e.Path]
	if m == nil {
		t.Fatal("bar.edge menu was not retained")
	}
	m.Open()
	choices := m.Node().Children
	if len(choices) != len(e.Options) {
		t.Fatalf("menu exposes %d choices, want %d", len(choices), len(e.Options))
	}
	for i, label := range e.OptionLabels {
		if choices[i].Text != label {
			t.Errorf("menu choice %d = %q, want %q", i, choices[i].Text, label)
		}
	}
	m.Cancel()
	for i, edge := range e.Options {
		m.Open()
		if i > 0 {
			m.Next()
		}
		m.Select()
		if got := m.Value(); got != edge {
			t.Fatalf("menu selection %d = %q, want %q", i, got, edge)
		}
		if err := e.Set(&h.draft, m.Value()); err != nil || e.Get(h.draft) != edge {
			t.Fatalf("apply edge %q: getter=%q err=%v", edge, e.Get(h.draft), err)
		}
	}
}

// TestSettingsTextFieldsTakeTheControlHeight: the rail search and the plugin
// source fields used to size to their text, a strip about 22 px tall with the
// first glyph against the rounded edge, while the plugin store's search was a
// full control. Every Settings text field takes the button inset, and with it
// at least a standard control's height.
func TestSettingsTextFieldsTakeTheControlHeight(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanelOn(t, config.Default(), store.State{}, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.pluginManagerTab = "sources"
	reg.rebuildPanel(h)
	m := h.metrics()
	var search *ui.Node
	for _, n := range walk(h.root) {
		if n.Kind == ui.KindTextField && n.Name == "Search" {
			search = n
		}
	}
	for name, n := range map[string]*ui.Node{
		"rail search":    search,
		"source name":    byAction(h.root, "plugins-source-name"),
		"repository URL": byAction(h.root, "plugins-source-url"),
	} {
		if n == nil {
			t.Fatalf("%s field missing", name)
		}
		if n.Padding != m.ButtonPadding {
			t.Errorf("%s padding = %d, want the button inset %d", name, n.Padding, m.ButtonPadding)
		}
		if n.Bounds.H < m.StandardControl {
			t.Errorf("%s is %d tall, want at least the standard control %d", name, n.Bounds.H, m.StandardControl)
		}
	}
	if search.Placeholder == "" {
		t.Error("rail search has no placeholder saying what it searches")
	}
}

// TestBarLayoutTitleUsesTheCardHeading keeps the lane editor's title in the
// same hierarchy as every other Settings card.
func TestBarLayoutTitleUsesTheCardHeading(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	var title *ui.Node
	for _, n := range walk(barLaneStrip(h)) {
		if n.Kind == ui.KindText && n.Name == "Layout" {
			title = n
		}
	}
	if title == nil {
		t.Fatal("Bar Layout has no title named Layout")
	}
	if title.Text != "layout" || title.Role != "heading" || title.TextRole != theme.RoleSection || title.Tone != ui.ToneAccent {
		t.Errorf("Bar Layout title text=%q role=%q text-role=%v tone=%v, want the card heading",
			title.Text, title.Role, title.TextRole, title.Tone)
	}
}

func isSettingsPageHeading(n *ui.Node, section string) bool {
	return n != nil && n.Kind == ui.KindText && n.Text == strings.ToLower(section) && n.Name == section &&
		n.Role == "heading" && n.TextRole == theme.RolePage && !n.Bold &&
		theme.TypeFor(n.TextRole).Weight >= 700 && n.Tone == ui.ToneAccent
}

// TestOnlyAChangedRowOffersItsReset is D5 at the surface: deviation is
// ambient, so a row that still sits on its default carries no reset and a
// changed one does. "What have I actually changed" is the question neither
// reference shell answers at rest.
func TestOnlyAChangedRowOffersItsReset(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	if got := byAction(h.root, "reset:bar.height"); got != nil {
		t.Fatal("an untouched row offered a reset")
	}

	h.draft.Bar.Height = h.draft.Bar.Height + 7
	h.root = settingsTree(nil, h)
	if got := byAction(h.root, "reset:bar.height"); got == nil {
		t.Fatal("a changed row did not reveal its reset")
	}
}

func TestAppearanceResetUsesOutlinedButtonBesideSegments(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Appearance"
	e := h.set.ByPath("appearance.source")
	if e == nil {
		t.Fatal("appearance.source is not registered")
	}
	current := e.Get(h.draft)
	changed := false
	for _, option := range e.Options {
		if option != current {
			if err := e.Set(&h.draft, option); err != nil {
				t.Fatal(err)
			}
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("appearance.source has no alternate option")
	}
	row := settingsEntryRow(h, *e, 600)
	reset := byAction(row, "reset:appearance.source")
	segments := findNode(row, func(n *ui.Node) bool {
		return n.Kind == ui.KindSegmented && n.Key == "seg:appearance.source"
	})
	if reset == nil || segments == nil {
		t.Fatalf("theme source controls: reset=%+v segments=%+v", reset, segments)
	}
	if reset.Fill != ui.FillOutline {
		t.Errorf("Reset fill = %v, want outlined chrome beside the option group", reset.Fill)
	}
}

func TestTemplatesShareTheirDescriptionAndRemainSearchable(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Templates"
	h.root = settingsTree(nil, h)

	const description = "Write this application's colours when the theme changes."
	count := 0
	for _, n := range walk(h.root) {
		if n.Text == description {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("template description appears %d times, want once in the group card", count)
	}
	if got := len(h.set.Search("colours when the theme changes")); got < 2 {
		t.Fatalf("description search returned %d template entries, want several", got)
	}
}

func TestTraySettingsUseLiveNamesAndDisambiguateFallbacks(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Hidden = []string{"id:org.blueman", "id:blueman", "title:blueman"}
	h := newSettingsHost()
	h.set = settings.DefaultFor(cfg)
	h.draft = cfg
	h.section = "Tray"
	r := &Registry{tray: newTrayState()}
	key := tray.ItemKey{}
	r.tray.items[key] = tray.Item{ID: "org.blueman", Title: "Bluetooth"}
	r.tray.order = []tray.ItemKey{key}
	h.root = settingsTree(r, h)

	got := map[string]bool{}
	for _, n := range walk(h.root) {
		if n.Role == "heading" && n.TextRole == theme.RoleSection {
			got[n.Name] = true
		}
	}
	for _, want := range []string{"Bluetooth", "blueman (app ID)", "blueman (title)"} {
		if !got[want] {
			t.Errorf("tray card title %q missing from %v", want, got)
		}
	}
}

func TestMonitorColorControlsUseReadableRolesAndThemeSwatches(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	for _, e := range h.set.Section("Monitor") {
		if e.Group != "Colours" {
			continue
		}
		control := settingsControl(h, e, settingsDropdownFixedWidth)
		menu := findNode(control, func(n *ui.Node) bool { return n.Kind == ui.KindMenu })
		if menu == nil || menu.Text != settingsOptionLabel(e.Get(h.draft)) {
			t.Errorf("%s selected label = %q, want %q", e.Path, textOf(menu), settingsOptionLabel(e.Get(h.draft)))
		}
		role, ok := ui.PaintRoleFor(e.Get(h.draft))
		if !ok {
			t.Fatalf("%s has unknown paint role %q", e.Path, e.Get(h.draft))
		}
		swatch := findNode(control, func(n *ui.Node) bool { return n.Kind == ui.KindCapsule && n.Fill == ui.FillRole })
		if swatch == nil || swatch.FillRole != role || swatch.Role != "img" || swatch.Name == "" {
			t.Errorf("%s swatch = %+v, want labelled fill role %v", e.Path, swatch, role)
		}
	}
}

func TestOpacityAndBarGeometryControlsShowUnitsAndUseSliders(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	units := map[string]string{
		"appearance.bar-opacity":     "%",
		"appearance.panel-opacity":   "%",
		"appearance.overlay-opacity": "%",
		"bar.height":                 "px",
		"bar.gap":                    "px",
		"bar.padding":                "px",
		"bar.spacing":                "px",
	}
	for path, unit := range units {
		e := h.set.ByPath(path)
		if e == nil {
			t.Fatalf("setting %s is not registered", path)
		}
		control := settingsControl(h, *e, 360)
		if findNode(control, func(n *ui.Node) bool { return n.Kind == ui.KindSlider }) == nil {
			t.Errorf("%s uses no slider", path)
		}
		value := findNode(control, func(n *ui.Node) bool { return n.Kind == ui.KindText && strings.HasSuffix(n.Text, unit) })
		if value == nil {
			t.Errorf("%s has no displayed %q unit", path, unit)
		}
	}
}

func TestWeatherRefreshDurationUsesConciseUnitForm(t *testing.T) {
	t.Parallel()
	e := settings.Default().ByPath("weather.interval")
	if e == nil {
		t.Fatal("weather.interval is not registered")
	}
	if got := e.Get(config.Default()); got != "15m" {
		t.Fatalf("weather interval = %q, want the input-style form 15m", got)
	}
}

func TestPluginSettingsUseFullWidthRadioTabsAndHideEmptyUpdates(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	root := pluginsTree(&Registry{}, h)
	tabs := findNode(root, func(n *ui.Node) bool { return n.Kind == ui.KindSegmented && n.Name == "Plugins view" })
	if tabs == nil || tabs.Width != settingsBodyWidth(h) {
		t.Fatalf("plugin tabs width = %d, want %d", widthOf(tabs), settingsBodyWidth(h))
	}
	for _, child := range tabs.Children {
		if child.Role != "radio" {
			t.Errorf("plugin tab %q has role %q, want radio", child.Name, child.Role)
		}
	}
	if n := findNode(root, func(n *ui.Node) bool { return n.Kind == ui.KindText && n.Text == "Updates (0)" }); n != nil {
		t.Fatal("empty Updates card is visible")
	}
}

func TestAppearanceColorLabelsUseBritishSpelling(t *testing.T) {
	t.Parallel()
	set := settings.Default()
	for path, want := range map[string]string{
		"appearance.palette": "Colour palette",
		"appearance.scheme":  "Colour scheme",
	} {
		e := set.ByPath(path)
		if e == nil || e.Label != want {
			got := ""
			if e != nil {
				got = e.Label
			}
			t.Errorf("%s label = %q, want %q", path, got, want)
		}
	}
}

func textOf(n *ui.Node) string {
	if n == nil {
		return ""
	}
	return n.Text
}

func widthOf(n *ui.Node) int {
	if n == nil {
		return 0
	}
	return n.Width
}

// TestResetReturnsTheRowToItsDefault drives the control rather than the
// registry, so the action wiring is covered and not just the resolution.
func TestResetReturnsTheRowToItsDefault(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.mu.Lock()
	defer reg.mu.Unlock()
	want := h.draft.Bar.Height
	h.draft.Bar.Height = want + 7
	reg.rebuildPanel(h)
	reset := byAction(h.root, "reset:bar.height")
	if reset == nil {
		t.Fatal("changed row offered no reset")
	}
	h.setFocus(reset)
	h.activate(reg)
	if got := h.draft.Bar.Height; got != want {
		t.Fatalf("height = %d after reset, want the default %d", got, want)
	}
}

func byAction(n *ui.Node, action string) *ui.Node {
	for _, c := range walk(n) {
		if c.Action == action {
			return c
		}
	}
	return nil
}

// TestSettingsDebouncesFieldWrites is D4. Today every keystroke rewrites the
// whole configuration file. A toggle is one decision and writes at once; a
// field is a stream of them and writes once it settles.
func TestSettingsDebouncesFieldWrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	reloads := make(chan struct{}, 8)
	reg := newPanelRegistry(t)
	reg.BindPersist(p, reloads)
	reg.writeDelay = 5 * time.Millisecond
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	field := &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker"}
	for _, text := range []string{"one", "two", "three"} {
		reg.mu.Lock()
		field.Text = text
		h.applySetting(reg, field)
		reg.mu.Unlock()
	}
	if n := len(reloads); n != 0 {
		t.Fatalf("%d writes before the field settled", n)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(reloads) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(reloads); n != 1 {
		t.Fatalf("three keystrokes produced %d writes, want one", n)
	}
	got, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Locker != "three" {
		t.Fatalf("file holds %q, want the last value typed", got.Session.Locker)
	}
}

// TestSettingsDebouncedWriteDoesNotOverwriteReloadedConfig pins what a stale
// draft depends on: a successful external reload retires the pending debounced
// write, so the draft never reaches the file over the reloaded config.
//
// The test takes the snapshot the debounced write carries, retires it with the
// reload, and then runs that write against the retired snapshot. The decision
// is observed where it is made: waiting for the invalidation the write
// publishes cannot tell that write apart from the panel frame that publishes
// the same surface, and the frame loop runs on its own clock (sysc-1653).
func TestSettingsDebouncedWriteDoesNotOverwriteReloadedConfig(t *testing.T) {
	base := config.Default()
	base.Accessibility.ReducedMotion = true
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	// Arm the draft and take the snapshot the debounced write carries.
	reg.mu.Lock()
	h.errLabel = "previous write failure"
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "stale locker"})
	armed := h.writeTimer != nil
	reg.settingsWriteMu.Lock()
	revision := h.settingsWriteRevision
	changes := append([]settingsWriteChange(nil), h.settingsWriteChanges...)
	reg.settingsWriteMu.Unlock()
	reg.mu.Unlock()
	if !armed {
		t.Fatal("the draft did not arm a write")
	}

	// A successful external reload retires that snapshot.
	external := base.Clone()
	external.Bar.Edge = "right"
	if err := config.Write(path, external); err != nil {
		t.Fatal(err)
	}
	prepared, err := reg.PrepareConfig(external, nil)
	if err != nil {
		t.Fatal(err)
	}
	prepared.Commit()

	reg.mu.Lock()
	timerPending := h.writeTimer != nil
	reg.mu.Unlock()
	reg.settingsWriteMu.Lock()
	pending := len(h.settingsWriteChanges)
	current := h.settingsWriteRevision
	reg.settingsWriteMu.Unlock()
	if timerPending || pending != 0 || current == revision {
		t.Fatalf("the reload did not retire the pending draft: timer=%t changes=%d revision=%d want %d",
			timerPending, pending, current, revision)
	}

	// The write the debounce would have started now runs against the retired
	// snapshot: it must discard it rather than write over the reload.
	applied, err := reg.writeDebouncedSettingsChanges(h, changes, revision)
	if err != nil {
		t.Fatal(err)
	}
	if applied {
		t.Fatal("the retired draft was written over the reloaded config")
	}

	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bar.Edge != "right" || got.Session.Locker != base.Session.Locker {
		t.Fatalf("stale Settings draft replaced external config: edge=%q locker=%q", got.Bar.Edge, got.Session.Locker)
	}
	if len(reloads) != 0 {
		t.Fatal("discarded Settings draft queued a reload")
	}
	reg.mu.Lock()
	errLabel := h.errLabel
	reg.mu.Unlock()
	if errLabel != "previous write failure" {
		t.Fatalf("discarded Settings draft changed the local error to %q", errLabel)
	}
}

func TestSettingsReloadAfterDebouncedWriteKeepsNewerEdit(t *testing.T) {
	base := config.Default()
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "first"})
	generation := h.writeTimerGeneration
	reg.settingsWriteMu.Lock()
	revision := h.settingsWriteRevision
	reg.settingsWriteMu.Unlock()
	reg.mu.Unlock()

	// Invoke the real timer path and wait until its write has released the
	// settings lock. Its reload candidate remains unapplied in this test.
	h.writeTimerExpired(reg, generation, revision)
	select {
	case <-reloads:
	case <-time.After(time.Second):
		t.Fatal("first debounced write did not finish")
	}
	reg.settingsWriteMu.Lock()
	reg.settingsWriteMu.Unlock()

	configGeneration := reg.SettingsWriteGeneration()
	candidate, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := reg.PrepareConfigWithGeneration(candidate, nil, configGeneration)
	if err != nil {
		t.Fatal(err)
	}

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "second"})
	reg.mu.Unlock()
	prepared.Commit()

	reg.mu.Lock()
	draft := h.draft.Session.Locker
	timerPending := h.writeTimer != nil
	if timerPending {
		h.flushDraft(reg)
	}
	reg.mu.Unlock()
	if draft != "second" || !timerPending {
		t.Fatalf("self-reload discarded newer edit: draft=%q timerPending=%t", draft, timerPending)
	}

	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Locker != "second" {
		t.Fatalf("flushing after self-reload wrote locker %q, want second", got.Session.Locker)
	}
}

func TestSettingsExternalReloadAfterWriteRetiresWriterSnapshot(t *testing.T) {
	base := config.Default()
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "written"})
	generation := h.writeTimerGeneration
	reg.settingsWriteMu.Lock()
	revision := h.settingsWriteRevision
	reg.settingsWriteMu.Unlock()
	reg.mu.Unlock()
	h.writeTimerExpired(reg, generation, revision)
	select {
	case <-reloads:
	case <-time.After(time.Second):
		t.Fatal("debounced write did not finish")
	}

	external, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	external.Bar.Edge = "right"
	if err := config.Write(path, external); err != nil {
		t.Fatal(err)
	}
	configGeneration := reg.SettingsWriteGeneration()
	candidate, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := reg.PrepareConfigWithGeneration(candidate, nil, configGeneration)
	if err != nil {
		t.Fatal(err)
	}

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "later edit"})
	reg.mu.Unlock()
	prepared.Commit()

	reg.mu.Lock()
	draft := h.draft.Clone()
	timerPending := h.writeTimer != nil
	reg.mu.Unlock()
	reg.settingsWriteMu.Lock()
	pendingSnapshots := len(reg.settingsWriteReloads)
	reg.settingsWriteMu.Unlock()
	if draft.Session.Locker != "written" || draft.Bar.Edge != "right" || timerPending || pendingSnapshots != 0 {
		t.Fatalf("genuine reload did not replace the draft: locker=%q edge=%q timerPending=%t snapshots=%d",
			draft.Session.Locker, draft.Bar.Edge, timerPending, pendingSnapshots)
	}
}

func TestSettingsStaleReloadCommitKeepsLaterWriteSnapshot(t *testing.T) {
	base := config.Default()
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.configWriteMu.Lock()
	writerLocked := true
	t.Cleanup(func() {
		if writerLocked {
			reg.configWriteMu.Unlock()
		}
	})
	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "first"})
	timer := h.writeTimer
	generation := h.writeTimerGeneration
	reg.settingsWriteMu.Lock()
	revision := h.settingsWriteRevision
	reg.settingsWriteMu.Unlock()
	reg.mu.Unlock()
	if timer == nil {
		t.Fatal("Settings edit did not arm a write timer")
	}

	// Run the real timer body while the file writer is held, so the reload
	// candidate can be prepared before the Settings write publishes its snapshot.
	h.writeTimerExpired(reg, generation, revision)
	timer.Stop()

	external := base.Clone()
	external.Bar.Edge = "right"
	externalGeneration := reg.SettingsWriteGeneration()
	if err := config.Write(path, external); err != nil {
		t.Fatal(err)
	}
	preparedExternal, err := reg.PrepareConfigWithGeneration(external, nil, externalGeneration)
	if err != nil {
		t.Fatal(err)
	}

	reg.configWriteMu.Unlock()
	writerLocked = false
	select {
	case <-reloads:
	case <-time.After(time.Second):
		t.Fatal("debounced write did not finish")
	}
	reg.settingsWriteMu.Lock()
	reg.settingsWriteMu.Unlock()
	if got := reg.SettingsWriteGeneration(); got != externalGeneration+1 {
		t.Fatalf("Settings-write generation = %d, want %d", got, externalGeneration+1)
	}

	// This candidate predates the writer but commits after its snapshot exists.
	preparedExternal.Commit()

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "later edit"})
	reg.mu.Unlock()
	selfGeneration := reg.SettingsWriteGeneration()
	written, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	preparedSelf, err := reg.PrepareConfigWithGeneration(written, nil, selfGeneration)
	if err != nil {
		t.Fatal(err)
	}
	preparedSelf.Commit()

	reg.mu.Lock()
	draft := h.draft.Session.Locker
	timerPending := h.writeTimer != nil
	if timerPending {
		h.flushDraft(reg)
	}
	reg.mu.Unlock()
	if draft != "later edit" || !timerPending {
		t.Fatalf("stale reload discarded later edit: draft=%q timerPending=%t", draft, timerPending)
	}

	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Locker != "later edit" {
		t.Fatalf("flushing after self-reload wrote locker %q, want later edit", got.Session.Locker)
	}
}

func TestSettingsDebouncedWritePreservesExternalConfigLoadedBeforeCommit(t *testing.T) {
	base := config.Default()
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = 5 * time.Millisecond
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	// Keep the delayed worker behind its file-write lock while the external
	// config is loaded. Letting the worker write before Commit reproduces the
	// gap where a whole-draft write used to replace the external edit.
	reg.configWriteMu.Lock()
	writerLocked := true
	t.Cleanup(func() {
		if writerLocked {
			reg.configWriteMu.Unlock()
		}
	})
	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "settings-locker"})
	reg.mu.Unlock()

	snapshotDeadline := time.NewTimer(time.Second)
	defer snapshotDeadline.Stop()
	for {
		reg.mu.Lock()
		snapshotPending := h.writeTimer != nil
		reg.mu.Unlock()
		if !snapshotPending {
			break
		}
		select {
		case <-snapshotDeadline.C:
			t.Fatal("debounced write did not snapshot the draft")
		case <-time.After(time.Millisecond):
		}
	}

	external := base.Clone()
	external.Bar.Edge = "right"
	if err := config.Write(path, external); err != nil {
		t.Fatal(err)
	}
	prepared, err := reg.PrepareConfig(external, nil)
	if err != nil {
		t.Fatal(err)
	}
	reg.configWriteMu.Unlock()
	writerLocked = false
	select {
	case <-reloads:
	case <-time.After(time.Second):
		t.Fatal("debounced write did not finish")
	}
	prepared.Commit()

	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bar.Edge != "right" || got.Session.Locker != "settings-locker" {
		t.Fatalf("debounced write lost an external config edit: edge=%q locker=%q", got.Bar.Edge, got.Session.Locker)
	}
}

func TestSettingsStaleTimerDoesNotHideReplacementFromFlush(t *testing.T) {
	base := config.Default()
	base.Session.Locker = "old-locker"
	reg := newSettingsRegistry(t, base)

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, base); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan struct{}, 8)
	reg.BindPersist(path, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "first"})
	staleGeneration := h.writeTimerGeneration
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "latest"})
	replacement := h.writeTimer
	reg.mu.Unlock()

	// ponytail: invoke the timer body directly so this regression check does
	// not depend on callback scheduling.
	h.writeTimerExpired(reg, staleGeneration, 1)

	reg.mu.Lock()
	if h.writeTimer != replacement {
		reg.mu.Unlock()
		t.Fatal("stale callback cleared the replacement timer")
	}
	h.flushDraft(reg)
	reg.mu.Unlock()

	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Locker != "latest" {
		t.Fatalf("flush wrote locker %q, want latest", got.Session.Locker)
	}
}

// TestSettingsTogglesWriteAtOnce is the other half of D4: a decision the user
// has finished making must not wait on a timer.
func TestSettingsTogglesWriteAtOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	reloads := make(chan struct{}, 8)
	reg := newPanelRegistry(t)
	reg.BindPersist(p, reloads)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]

	reg.mu.Lock()
	h.applySetting(reg, &ui.Node{Kind: ui.KindToggle, Action: "set:accessibility.high-contrast", Value: 1})
	reg.mu.Unlock()
	if n := len(reloads); n != 1 {
		t.Fatalf("a toggle produced %d writes, want one immediately", n)
	}
	got, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Accessibility.HighContrast {
		t.Fatal("the toggled value did not reach the file")
	}
}

// TestClosingSettingsFlushesAPendingWrite: a field that has not settled when
// the panel closes must not lose what was typed into it.
func TestClosingSettingsFlushesAPendingWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	reloads := make(chan struct{}, 8)
	reg := newPanelRegistry(t)
	reg.BindPersist(p, reloads)
	reg.writeDelay = time.Hour
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)

	reg.mu.Lock()
	h := reg.panelHosts[PanelSettings]
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:session.locker", Text: "typed"})
	reg.closePanelLocked(PanelSettings)
	reg.mu.Unlock()

	got, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.Locker != "typed" {
		t.Fatalf("closing lost the pending value, file holds %q", got.Session.Locker)
	}
}

// TestSettingsRailCarriesAnIconPerSection: the rail mirrors the control centre
// so settings reads as the same product, and every section is reachable by
// keyboard with a name a screen reader can announce.
func TestSettingsRailCarriesAnIconPerSection(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	tabs := byRole(h.root, "tab")
	want := settings.SectionNames()
	if len(tabs) != len(want) {
		t.Fatalf("rail has %d tabs, want the %d sections", len(tabs), len(want))
	}
	for i, tab := range tabs {
		if tab.Name != want[i] {
			t.Errorf("tab %d is named %q, want %q", i, tab.Name, want[i])
		}
		if !tab.Focusable {
			t.Errorf("%s is not reachable by keyboard", want[i])
		}
		icon := findKind(tab, ui.KindIcon)
		if icon == nil {
			t.Errorf("%s has no icon", want[i])
			continue
		}
		if !render.ValidMaterialIcon(icon.Icon) {
			t.Errorf("%s draws %q, which the subset cannot shape", want[i], icon.Icon)
		}
	}
	selected := 0
	for _, tab := range tabs {
		if tab.Fill == ui.FillAccent {
			selected++
		}
	}
	if selected != 1 {
		t.Errorf("%d tabs read as selected, want exactly the open one", selected)
	}
	if _, ok := settingsSectionIcons["Displays"]; ok {
		t.Error("Displays is a Bar page, not a settings rail section")
	}
}

// TestSearchGroupsMatchesUnderTheirSection: the shipped pane and Noctalia both
// replace the rail with a flat list, so a match gives no clue which section
// owns it. Grouping under the section heading is what makes search readable at
// two hundred entries.
func TestSearchGroupsMatchesUnderTheirSection(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.query = "motion"
	h.root = settingsTree(nil, h)

	headings := map[string]bool{}
	for _, n := range walk(h.root) {
		if n.TextRole == theme.RoleLabel && n.Text != "" {
			headings[n.Text] = true
		}
	}
	for _, want := range []string{"Appearance", "Accessibility"} {
		if !headings[want] {
			t.Errorf("no %q heading above its matches, headings were %v", want, headings)
		}
	}

	var labels []string
	for _, n := range walk(h.root) {
		if n.Text != "" {
			labels = append(labels, n.Text)
		}
	}
	if !slices.Contains(labels, "Reduced motion") {
		t.Errorf("the accessibility match was not listed, got %v", labels)
	}
}

// TestStepperMovesTheDraftByOneStep: a short range is worth a pixel at a time,
// which a slider a few pixels per step cannot give.
func TestStepperMovesTheDraftByOneStep(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Bar"
	reg.rebuildPanel(h)

	// Bar font size is still a stepper; spacing became a slider when the owner
	// asked for bar geometry to read alike (2026-10-01).
	up := byAction(h.root, "step:up:bar.font-size")
	if up == nil {
		t.Fatal("bar.font-size rendered no stepper")
	}
	before := h.draft.Bar.FontSize
	h.setFocus(up)
	h.activate(reg)
	if got := h.draft.Bar.FontSize; got != before+1 {
		t.Fatalf("font size = %d after one step, want %d", got, before+1)
	}
}

// TestInvalidHexLeavesTheDraftAlone: a colour is a validated field rather than
// a picker, so the validation is the whole safeguard.
func TestInvalidHexLeavesTheDraftAlone(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]

	if err := h.set.ByPath("appearance.source").Set(&h.draft, "hex"); err != nil {
		t.Fatal(err)
	}
	h.set = settings.DefaultFor(h.draft)
	seed := h.set.ByPath("appearance.seed")
	if seed.Kind != settings.KindHex {
		t.Fatalf("seed kind = %v, want a validated colour when the source is hex", seed.Kind)
	}

	want := h.draft.ThemeGen.Seed
	h.applySetting(reg, &ui.Node{Kind: ui.KindTextField, Action: "set:appearance.seed", Text: "not-a-colour"})
	if h.draft.ThemeGen.Seed != want {
		t.Fatalf("an invalid colour reached the draft as %q", h.draft.ThemeGen.Seed)
	}
	if h.errLabel == "" {
		t.Fatal("an invalid colour was rejected silently")
	}
	if !settingsValidHex("#7F67BE") || settingsValidHex("#xyzxyz") {
		t.Fatal("the field's own validation disagrees with the setter")
	}
}

// TestFontPickerListsDeduplicatedFamilies. The list is whatever this machine
// has, so what is asserted is the shape: no repeats and a stable order.
func TestFontPickerListsDeduplicatedFamilies(t *testing.T) {
	t.Parallel()
	families := settingsFontFamilies()
	seen := map[string]bool{}
	for _, f := range families {
		if seen[f] {
			t.Errorf("%q is listed more than once", f)
		}
		seen[f] = true
	}
	// The order is what a reader scans, so it is case-insensitive: a
	// byte-wise sort files "cursive" after every capitalised name, which
	// reads as no order at all.
	if !slices.IsSortedFunc(families, func(a, b string) int {
		if la, lb := strings.ToLower(a), strings.ToLower(b); la != lb {
			return strings.Compare(la, lb)
		}
		return strings.Compare(a, b)
	}) {
		t.Error("families are not sorted, so the picker reorders itself between builds")
	}
	// sysc-332. Footprint.Family is normalized; a name table is not. If every
	// family on a machine with real fonts installed is still lower case with
	// no spaces, the descriptive name is not being read.
	descriptive := 0
	for _, f := range families {
		if f != strings.ToLower(f) || strings.Contains(f, " ") {
			descriptive++
		}
	}
	if len(families) > 8 && descriptive == 0 {
		t.Errorf("all %d families are normalized; the picker is showing dejavusans rather than DejaVu Sans", len(families))
	}
}

// sysc-332 and sysc-330 together. The picker draws a descriptive name and
// writes one the configuration can carry, and every row it offers has to
// survive the loader — the round trip that found three defects in A.
func TestFontPickerRoundTripsEveryRowItOffers(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	r := settings.DefaultFor(cfg)
	for _, path := range []string{"appearance.font-family", "appearance.mono-font-family", "bar.font-family"} {
		e := r.ByPath(path)
		if e == nil {
			t.Fatalf("%s is not registered", path)
		}
		if e.Kind != settings.KindFont {
			t.Errorf("%s is kind %d, want KindFont", path, e.Kind)
		}
		options, values := settingsFontOptions(*e)
		if len(options) != len(values) {
			t.Fatalf("%s: %d options against %d values; a row would write the wrong family", path, len(options), len(values))
		}
		if len(options) == 0 {
			t.Fatalf("%s: no options at all", path)
		}
		// The empty row exists exactly where the entry declares one, and it
		// is the first row when it does.
		if (values[0] == "") != (e.EmptyLabel != "") {
			t.Errorf("%s: first row writes %q against EmptyLabel %q", path, values[0], e.EmptyLabel)
		}
		for _, v := range values {
			c := cfg
			if err := e.Set(&c, v); err != nil {
				t.Fatalf("%s = %q: %v", path, v, err)
			}
			file := filepath.Join(t.TempDir(), "config.json")
			if err := config.Write(file, c); err != nil {
				t.Fatalf("%s = %q: write: %v", path, v, err)
			}
			if _, err := config.Load(file); err != nil {
				t.Fatalf("%s = %q: the picker offered a value the loader refuses: %v", path, v, err)
			}
		}
	}
}

// The standard preset keeps the legacy standard density row, which the picker
// does not offer. It has to show that row as the current one, not highlight
// mini, the first row, as though the user had chosen it (sysc-2249).
func TestTheDensityPickerShowsTheLegacyStandardRow(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	e := *h.set.ByPath("appearance.density")
	raw := e.Get(h.draft)
	if raw != string(theme.DensityStandard) {
		t.Fatalf("default density = %q, want %q", raw, theme.DensityStandard)
	}
	selected := func(h *PanelHost) string {
		control := settingsControl(h, e, settingsDropdownFixedWidth)
		return textOf(findNode(control, func(n *ui.Node) bool { return n.Kind == ui.KindMenu }))
	}
	if got := selected(h); got != "Standard" {
		t.Fatalf("density picker shows %q for density %q", got, raw)
	}
	if err := e.Set(&h.draft, raw); err != nil {
		t.Fatalf("selecting the shown row again: %v", err)
	}

	chosen := newSettingsHost()
	if err := e.Set(&chosen.draft, string(theme.DensityComfortable)); err != nil {
		t.Fatal(err)
	}
	if got := selected(chosen); got != "Comfortable" {
		t.Errorf("density picker shows %q after choosing comfortable", got)
	}
	if options, _ := settingsPickerOptions(settingsShownEntry(e, string(theme.DensityComfortable))); slices.Contains(options, "Standard") {
		t.Errorf("picker offers the legacy row %q while comfortable is chosen: %v", raw, options)
	}
}

// A configuration written before the picker showed descriptive names carries
// the normalized form. The row it names has to stay selected, or opening the
// pane silently claims the user chose whatever sorts first.
func TestTheFontPickerFindsARowForANormalizedValue(t *testing.T) {
	t.Parallel()
	options := []string{"Default", "DejaVu Sans", "Inter Variable"}
	values := []string{"", "DejaVu Sans", "Inter Variable"}
	if got := settingsOptionIndex(options, values, "intervariable"); got != 2 {
		t.Errorf("index for the normalized name = %d, want 2", got)
	}
	if got := settingsOptionIndex(options, values, "Inter Variable"); got != 2 {
		t.Errorf("index for the descriptive name = %d, want 2", got)
	}
	if got := settingsOptionIndex(options, values, ""); got != 0 {
		t.Errorf("index for the empty value = %d, want the Default row", got)
	}
}

// TestPathBrowseListsDirectories: os.ReadDir is the whole mechanism, and no
// portal is involved.
func TestPathBrowseListsDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"stills", "video", ".hidden"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a-file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := settingsBrowseOptions(root)
	for _, want := range []string{filepath.Join(root, "stills"), filepath.Join(root, "video"), filepath.Dir(root)} {
		if !slices.Contains(got, want) {
			t.Errorf("browse did not offer %q, got %v", want, got)
		}
	}
	for _, unwanted := range []string{filepath.Join(root, "a-file"), filepath.Join(root, ".hidden")} {
		if slices.Contains(got, unwanted) {
			t.Errorf("browse offered %q, which is not a directory to move into", unwanted)
		}
	}
}

func TestPathBrowseBoundsPublishedDirectories(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < settingsBrowseDirectoryLimit+1; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("dir-%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := settingsBrowseOptions(root)
	if len(got) > settingsBrowseDirectoryLimit+1 {
		t.Fatalf("browse published %d options, limit including parent is %d", len(got), settingsBrowseDirectoryLimit+1)
	}
	if !slices.Contains(got, filepath.Dir(root)) {
		t.Fatalf("bounded browse omitted parent %q", filepath.Dir(root))
	}
}

func TestSettingsPathBrowseShowsLocalFeedback(t *testing.T) {
	h := newSettingsHost()
	e := h.set.ByPath("wallpaper.image-directory")
	if e == nil {
		t.Fatal("wallpaper image directory setting is missing")
	}
	h.settingsBrowsePath = e.Path
	h.settingsBrowsePending = true
	row := settingsEntryRow(h, *e, 600)
	status := findNode(row, func(n *ui.Node) bool { return n.Kind == ui.KindText && n.Text == "Loading directories…" })
	if status == nil {
		t.Fatal("pending browse did not show local feedback")
	}

	h.settingsBrowsePending = false
	h.settingsBrowseError = "permission denied"
	row = settingsEntryRow(h, *e, 600)
	status = findNode(row, func(n *ui.Node) bool {
		return n.Kind == ui.KindText && strings.Contains(n.Text, "permission denied") && n.Tone == ui.ToneError
	})
	if status == nil {
		t.Fatal("failed browse did not show its local error")
	}
}

func TestSettingsPathBrowseDropsCompletionAfterValueChanges(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]
	first, second := t.TempDir(), t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	reg.settingsReadDir = func(string) ([]os.DirEntry, error) {
		close(started)
		<-release
		return os.ReadDir(first)
	}
	reg.mu.Lock()
	h.section = "Wallpaper"
	h.draft.Wallpaper.ImageDirectory = first
	reg.rebuildPanel(h)
	h.setFocus(byAction(h.root, "browse:wallpaper.image-directory"))
	reg.openSettingsBrowse(h, "wallpaper.image-directory")
	reg.mu.Unlock()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("directory read did not start")
	}
	reg.mu.Lock()
	h.draft.Wallpaper.ImageDirectory = second
	reg.mu.Unlock()
	close(release)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		reg.mu.Lock()
		pending, ready := h.settingsBrowsePending, h.settingsBrowseReady
		menu := h.menus["wallpaper.image-directory"]
		reg.mu.Unlock()
		if !pending {
			if ready || menu != nil {
				t.Fatal("browse completion for the old path was published")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("stale browse completion did not clear its pending state")
}

func TestSettingsPathBrowseDropsCompletionForRetiredHost(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	retired := &PanelHost{id: PanelSettings}
	replacement := reg.panelHosts[PanelSettings]
	root := t.TempDir()
	reg.finishSettingsBrowse(retired, "wallpaper.image-directory", root, root, 1,
		func(string) ([]os.DirEntry, error) { return nil, nil })
	if retired.menus != nil || replacement.menus["wallpaper.image-directory"] != nil {
		t.Fatal("completion for a retired host published a browse menu")
	}
}

func TestSettingsPathBrowseOpensMenuWithFocusOnBrowse(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]
	root := t.TempDir()
	path := "wallpaper.image-directory"
	reg.mu.Lock()
	h.section = "Wallpaper"
	h.draft.Wallpaper.ImageDirectory = root
	reg.rebuildPanel(h)
	browse := byAction(h.root, "browse:"+path)
	if browse == nil {
		reg.mu.Unlock()
		t.Fatal("wallpaper browse control is missing")
	}
	h.setFocus(browse)
	h.settingsBrowseGeneration = 1
	h.settingsBrowsePath, h.settingsBrowseDir = path, root
	h.settingsBrowseFocus = browse.StableKey()
	h.settingsBrowsePending = true
	reg.mu.Unlock()

	reg.finishSettingsBrowse(h, path, root, root, 1, os.ReadDir)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if focused := h.focused(); focused == nil || focused.Action != "browse:"+path {
		t.Fatalf("completion moved keyboard focus from Browse: %+v", focused)
	}
	if h.menu == nil || h.menuPath != path || !h.menu.Opened() {
		t.Fatal("completion did not open the directory menu while Browse kept focus")
	}
}

func TestSettingsPathBrowseDoesNotHoldPanelOwnerDuringRead(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	requests := drainAux(t, reg, 2)
	h := reg.panelHosts[PanelSettings]
	root := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	reg.mu.Lock()
	h.section = "Wallpaper"
	h.draft.Wallpaper.ImageDirectory = root
	reg.settingsReadDir = func(string) ([]os.DirEntry, error) {
		close(started)
		<-release
		return os.ReadDir(root)
	}
	reg.rebuildPanel(h)
	reg.mu.Unlock()
	t.Cleanup(func() { close(release) })

	activated := make(chan struct{})
	go func() {
		reg.mu.Lock()
		for i, n := range h.focus {
			if n.Action == "browse:wallpaper.image-directory" {
				h.roving.Set(i)
				break
			}
		}
		h.activate(reg)
		reg.mu.Unlock()
		close(activated)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("directory read did not start")
	}
	select {
	case <-activated:
	case <-time.After(50 * time.Millisecond):
		t.Fatal("browse activation waited for the held directory read")
	}

	complete := func(name string, run func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		case <-time.After(50 * time.Millisecond):
			t.Fatalf("%s waited for the held directory read", name)
		}
	}
	handle := requests[1].Open.Callbacks.Handle
	complete("unrelated input", func() error {
		handle(wayland.Event{Kind: wayland.EventKeyPress, Key: keyDown})
		return nil
	})
	complete("close", func() error {
		reg.ClosePanel(PanelSettings)
		return nil
	})
}

// TestSettingsBodyLeavesRoomForTheRail: the rows right-pin their controls, so
// the column they sit in has to know how wide it actually is. Without that the
// controls pin to the panel's edge rather than the column's, and every enum
// pill and text field is clipped by the surface — which looks like nothing at
// all on a wide output and is obvious on a small one.
func TestSettingsBodyLeavesRoomForTheRail(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.place.Panel = ui.Rect{W: 900, H: 760}
	h.root = settingsTree(nil, h)

	body := findSettingsBody(h.root)
	if body == nil {
		t.Fatal("no scrolling body")
	}
	if body.Width <= 0 {
		t.Fatal("the body has no width, so right-pinned controls pin to the panel edge")
	}
	if room := 900 - body.Width; room < settingsRailWidth {
		t.Errorf("body is %d wide of 900, leaving %d for a %d-wide rail and its gutter",
			body.Width, room, settingsRailWidth)
	}
}

// TestRowColumnsFitInsideTheBody is sysc-326. Neither column carried a width,
// so the description set the row's width and pushed the right-pinned control
// past the column's edge. A wide output has room to absorb that; a 1536-wide
// one at scale 1.25 clips every enum and field.
func TestRowColumnsFitInsideTheBody(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.place.Panel = ui.Rect{W: 900, H: 760}
	h.section = "Appearance"
	h.root = settingsTree(nil, h)

	body := settingsBodyWidth(h)
	rows := 0
	for _, n := range walk(h.root) {
		if n.Kind != ui.KindRow || len(n.Children) != 2 || !n.PinEnd {
			continue
		}
		label, trailing := n.Children[0], n.Children[1]
		if label.Kind != ui.KindColumn || label.Width <= 0 || trailing.Width <= 0 {
			continue
		}
		rows++
		if used := label.Width + trailing.Width; used > body {
			t.Errorf("a row measures %d wide inside a %d-wide column", used, body)
		}
	}
	if rows == 0 {
		t.Fatal("no sized rows were rendered")
	}
}

// TestFieldsFillTheirColumn: a fixed 200 read as a token field in a wide
// panel, whatever the surface was.
func TestFieldsFillTheirColumn(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.place.Panel = ui.Rect{W: 900, H: 760}
	h.section = "Session"
	h.root = settingsTree(nil, h)

	field := findKind(keyedScroll(h.root, settingsBodyKey), ui.KindTextField)
	if field == nil {
		t.Fatal("no field rendered")
	}
	if field.Width <= 200 {
		t.Errorf("field is %d wide; it should take the control column, not a fixed 200", field.Width)
	}
}

// TestRailTabsCarryTooltips: the rail draws glyphs only, so hovering has to
// say what each one is.
func TestRailTabsCarryTooltips(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	for _, tab := range byRole(h.root, "tab") {
		if tab.Tooltip != tab.Name {
			t.Errorf("tab %q has tooltip %q", tab.Name, tab.Tooltip)
		}
	}
}

// TestHexFieldAndSetterShareOneRule holds the field's "is this typed colour
// good" answer to the setter's "will I accept this write" answer, and holds
// both to what config.Load will read back. The three used to be three separate
// copies of the same pattern, which is a shape that fails silently: a value
// marks itself valid in the field and is then refused by the very write it was
// typed for, and nothing catches the drift until a user hits it.
func TestHexFieldAndSetterShareOneRule(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.ThemeGen.Source = "hex"
	seed := settings.DefaultFor(cfg).ByPath("appearance.seed")
	if seed == nil || seed.Kind != settings.KindHex {
		t.Fatalf("appearance.seed = %+v, want a hex entry under a hex source", seed)
	}

	for _, v := range []string{
		"#ffffff", "#000000", "#A1B2C3", "#a1b2c3d4",
		"  #ffffff  ", "#fff", "ffffff", "#gggggg", "", "#ffffff ff",
	} {
		field := settingsValidHex(v)
		c := cfg
		accepted := seed.Set(&c, v) == nil
		if field != accepted {
			t.Fatalf("%q: field says valid=%v, setter says accepted=%v", v, field, accepted)
		}
		if !accepted {
			continue
		}
		// What the setter stored has to survive the loader, or the pane has
		// written a configuration the shell will refuse to start from.
		path := filepath.Join(t.TempDir(), "config.json")
		if err := config.Write(path, c); err != nil {
			t.Fatalf("%q: write: %v", v, err)
		}
		got, err := config.Load(path)
		if err != nil {
			t.Fatalf("%q: the setter accepted a value the loader refuses: %v", v, err)
		}
		if got.ThemeGen.Seed != c.ThemeGen.Seed {
			t.Fatalf("%q: seed round-tripped as %q, want %q", v, got.ThemeGen.Seed, c.ThemeGen.Seed)
		}
	}
}

// TestControlCentreShortcutReachesEverySection says out loud what the code
// currently only implies. The shortcut page builds from settingsSections, so
// it cannot drift today — but nothing recorded that it must not, and a page
// that grew its own list would silently strand whichever section it forgot,
// with no error anywhere. It also holds each row to a glyph, because a name
// the icon subset lacks shapes to nothing and paints an invisible link.
func TestControlCentreShortcutReachesEverySection(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	reached := map[string]bool{}
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if name, ok := strings.CutPrefix(n.Action, "settings-section:"); ok {
			reached[name] = true
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(ccSettings(h))

	for _, name := range settingsSections {
		if !reached[name] {
			t.Errorf("section %q has no shortcut row in the control centre", name)
		}
		if settingsSectionIcons[name] == "" {
			t.Errorf("section %q has no glyph, so its shortcut row paints nothing", name)
		}
	}
	if len(reached) != len(settingsSections) {
		t.Errorf("shortcut rows = %d, sections = %d; the page has its own list",
			len(reached), len(settingsSections))
	}
}

// TestEmptySectionSaysWhy covers Displays, whose entries come from configured
// output overrides. With none configured, the section still needs an empty
// state that distinguishes it from a section that failed to build.
func TestEmptySectionSaysWhy(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	for _, section := range []string{"Displays"} {
		if got := h.set.Section(section); len(got) != 0 {
			t.Fatalf("%s built %d entries from a default configuration; "+
				"this test no longer covers the empty case", section, len(got))
		}
		col := settingsSectionColumn(nil, h, section, nil)
		var text string
		var walk func(*ui.Node)
		walk = func(n *ui.Node) {
			if n == nil {
				return
			}
			if n.Kind == ui.KindText && n.Text != "" && text == "" {
				text = n.Text
			}
			for _, c := range n.Children {
				walk(c)
			}
		}
		walk(col)
		if text == "" {
			t.Errorf("%s renders an empty column with no explanation", section)
		}
		if text != settingsEmptySection[section] {
			t.Errorf("%s says %q, want its own note %q", section, text, settingsEmptySection[section])
		}
	}
}

func TestScreensaverSectionHasRouteAndGlyph(t *testing.T) {
	t.Parallel()
	section, page, ok := settingsAddress("Screensaver")
	if !ok || section != "Screensaver" || page != "" {
		t.Fatalf("Screensaver address = (%q, %q, %v)", section, page, ok)
	}
	if got := settingsSectionIcons["Screensaver"]; got != "schedule" {
		t.Fatalf("Screensaver glyph = %q, want schedule", got)
	}
}

func TestScreensaverSettingsExplainsAvailabilityAndOffersAccessibleActions(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Screensaver"
	h.root = settingsTree(nil, h)
	text := renderText(h.root)
	for _, want := range []string{"Service state unavailable", "Effect", "Theme", "Artwork", "Preview", "Reset", "Apply"} {
		if !strings.Contains(text, want) {
			t.Errorf("Screensaver settings omit %q: %s", want, text)
		}
	}
}

// A control that has a natural size should wear it and sit at the end of the
// row, not stretch across the column or float at its left. Reported by the
// owner: toggles and dropdowns read as taking the full panel width.
func TestNaturalSizedControlsDoNotFillTheColumn(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	body := settingsBodyWidth(h)
	column := settingsControlWidth(h)

	for _, tc := range []struct {
		path  string
		fills bool
	}{
		{"bar.enabled", false},              // toggle
		{"appearance.mode", false},          // enum
		{"bar.height", true},                // slider
		{"wallpaper.image-directory", true}, // path field
	} {
		e := h.set.ByPath(tc.path)
		if e == nil {
			t.Fatalf("%s is not registered", tc.path)
		}
		row := settingsEntryRow(h, *e, settingsBodyWidth(h))
		var trailing *ui.Node
		for _, c := range row.Children {
			if c.Kind == ui.KindRow {
				trailing = c
			}
		}
		if trailing == nil {
			t.Fatalf("%s: row has no trailing column", tc.path)
		}
		if tc.fills && trailing.Width != column {
			t.Errorf("%s: trailing width = %d, want the control column %d", tc.path, trailing.Width, column)
		}
		if !tc.fills && trailing.Width != 0 {
			t.Errorf("%s: trailing width = %d, want it to size to the control", tc.path, trailing.Width)
		}
	}
	if column >= body {
		t.Errorf("control column %d is not narrower than the body %d", column, body)
	}
}

// An open picker must stay a control, not become a column as tall as the
// font list. The pane lays out inside a bounded surface, and a menu whose
// open height is one row per family does not fit in it — layout refuses the
// tree, rebuildPanel takes the error, and the pane paints nothing.
func TestAnOpenFontPickerFitsThePane(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Appearance"
	h.root = settingsTree(nil, h)

	var menu *ui.Node
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil || menu != nil {
			return
		}
		if n.Kind == ui.KindMenu && n.Action == "set:appearance.font-family" {
			menu = n
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(h.root)
	if menu == nil {
		t.Fatal("the Appearance section has no font family menu")
	}
	m := h.menus["appearance.font-family"]
	if m == nil {
		t.Fatal("no retained menu for the font family entry")
	}
	if !m.Filtering() {
		t.Skip("this machine offers 12 or fewer font families; the picker filters past 12")
	}
	m.Open()
	h.root = settingsTree(nil, h)

	size := panelTargetSize(PanelSettings)
	err := ui.LayoutColumn(h.root, ui.Rect{W: size.W, H: size.H}, func(s string, _ ui.TextAttrs) (int, int) {
		return len(s) * 8, 16
	})
	if err != nil {
		t.Fatalf("an open font picker does not lay out: %v", err)
	}
}

// The filter well takes the ladder's input height. Measured from its own text
// it is exactly one line tall, which reads as a rule across the list rather
// than as something to type into.
func TestTheFilterWellTakesTheLadderHeight(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	e := h.set.ByPath("bar.font-family")
	if e == nil {
		t.Fatal("bar.font-family is not registered")
	}
	options, values := settingsFontOptions(*e)
	if len(options) <= settingsMenuLimit {
		t.Skip("this machine offers 12 or fewer font families; the picker filter needs more than 12")
	}
	settingsPickerControl(h, *e, options, values, "", 200)
	m := h.menus["bar.font-family"]
	m.Open()
	n := settingsPickerControl(h, *e, options, values, "", 200)
	if len(n.Children) == 0 {
		t.Fatal("the open picker drew nothing")
	}
	if got, want := n.Children[0].Height, h.metrics().InputHeight; got != want {
		t.Errorf("filter well height = %d, want the ladder's %d", got, want)
	}
}

// The picker has to be reachable through the panel, not just through Menu.
// This walks the path a press and a keystroke actually take: activate opens
// the menu, keyPress routes text through editField into the well, and the
// tree that comes back carries the narrowed list. Unit tests over Menu prove
// the widget; only this proves the wiring between the panel and the widget.
func TestThePanelOpensAndFiltersTheFontPicker(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Appearance"
	h.root = settingsTree(nil, h)
	h.focus = ui.Focusables(h.root)
	h.roving = ui.Roving{Count: len(h.focus)}

	m := h.menus["appearance.font-family"]
	if m == nil {
		t.Fatal("the Appearance section built no font family menu, so the entry is not a picker")
	}
	if !m.Filtering() {
		t.Skip("this machine offers 12 or fewer font families; the picker filters past 12")
	}
	target := "appearance.font-family"

	// Focus the font family control the way the roving ring would.
	found := false
	for i, n := range h.focus {
		if n != nil && n.Action == "set:"+target {
			h.roving.Set(i)
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the font family control is not focusable, so the keyboard cannot reach it")
	}

	r := &Registry{panelHosts: map[PanelID]*PanelHost{PanelSettings: h}}
	if !h.activate(r) {
		t.Fatal("activating the font family control did nothing")
	}
	if !m.Opened() {
		t.Fatal("the picker did not open")
	}

	// Type into the well through the panel's own key path.
	for _, key := range []uint32{50, 24, 49, 24} { // m, o, n, o
		if !h.keyPress(r, key) {
			t.Fatalf("the panel dropped a keystroke while the picker was open")
		}
	}
	if got := m.filter.Text; got != "mono" {
		t.Fatalf("the well holds %q, want \"mono\"; the keys did not reach it", got)
	}

	node := h.menus[target].Node()
	if len(node.Children) < 1 {
		t.Fatal("the open picker drew nothing")
	}
	if node.Children[0].Kind != ui.KindTextField {
		t.Error("the first child is not the filter well")
	}
	for _, c := range node.Children[1:] {
		if !strings.Contains(strings.ToLower(c.Text), "mono") {
			t.Errorf("row %q survived the filter", c.Text)
		}
	}
	if len(node.Children)-1 >= len(settingsFontFamilies()) {
		t.Error("the filter narrowed nothing")
	}
	t.Logf("filtered to %d of %d families", len(node.Children)-1, len(settingsFontFamilies()))
}

func TestMouseWheelScrollsAnOpenSettingsMenu(t *testing.T) {
	t.Parallel()
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	panel := reqs[1].Open
	size := panelTargetSize(PanelSettings)
	if err := panel.Callbacks.Configure(size.W, size.H, 120); err != nil {
		t.Fatal(err)
	}
	h := reg.panelHosts[PanelSettings]
	options := []string{"option0", "option1", "option2", "option3", "option4", "option5", "option6", "option7"}
	m := NewMenu(options, 0)
	m.Open()

	reg.mu.Lock()
	h.section = "Appearance"
	h.menus["appearance.font-family"] = m
	h.menu, h.menuPath = m, "appearance.font-family"
	reg.rebuildPanel(h)
	n := byAction(h.root, "set:appearance.font-family")
	var popup ui.Rect
	if n != nil {
		popup = ui.MenuPopupBounds(n)
	}
	reg.mu.Unlock()
	if n == nil || popup.W <= 0 || popup.H <= 0 {
		t.Fatal("open menu has no laid-out popup")
	}

	handle := panel.Callbacks.Handle
	x, y := popup.X+popup.W/2, popup.Y+popup.H/2
	handle(wayland.Event{Kind: wayland.EventPointerEnter, X: float64(x), Y: float64(y)})
	assertCursor := func(want int) {
		t.Helper()
		reg.mu.Lock()
		defer reg.mu.Unlock()
		if m.cursor != want {
			t.Fatalf("menu cursor = %d, want %d", m.cursor, want)
		}
	}
	if !handle(wayland.Event{Kind: wayland.EventPointerAxis, AxisDiscrete: 1}) {
		t.Fatal("discrete wheel over the popup was not handled")
	}
	assertCursor(1)
	if !handle(wayland.Event{Kind: wayland.EventPointerAxis, AxisValue120: 120}) {
		t.Fatal("value120 wheel over the popup was not handled")
	}
	assertCursor(2)
	if !handle(wayland.Event{Kind: wayland.EventPointerAxis, AxisValue120: -120}) {
		t.Fatal("reverse value120 wheel over the popup was not handled")
	}
	assertCursor(1)
	for range 8 {
		if !handle(wayland.Event{Kind: wayland.EventPointerAxis, AxisDiscrete: -1}) {
			t.Fatal("reverse wheel over the popup was not handled")
		}
	}
	assertCursor(0)
	for range 8 {
		if !handle(wayland.Event{Kind: wayland.EventPointerAxis, AxisDiscrete: 1}) {
			t.Fatal("wheel over the popup was not handled")
		}
	}
	assertCursor(7)

	reg.mu.Lock()
	n = byAction(h.root, "set:appearance.font-family")
	cursor, selected := m.cursor, m.Index()
	rowCount, highlighted := 0, -1
	var visible []string
	if n != nil {
		rowCount = len(n.Children)
		visible = make([]string, len(n.Children))
		for i, child := range n.Children {
			visible[i] = child.Text
			if child.Value != 0 {
				highlighted = i
			}
		}
	}
	reg.mu.Unlock()
	if n == nil {
		t.Fatal("wheel removed the open menu")
	}
	if rowCount != menuVisibleRows {
		t.Fatalf("open menu rows = %d, want %d", rowCount, menuVisibleRows)
	}
	if got := visible[0]; got != "option2" {
		t.Errorf("first visible option = %q, want option2 after scrolling", got)
	}
	if got := visible[len(visible)-1]; got != "option7" {
		t.Errorf("last visible option = %q, want option7", got)
	}
	if highlighted != menuVisibleRows-1 {
		t.Errorf("highlighted row = %d, want %d", highlighted, menuVisibleRows-1)
	}
	if cursor != 7 {
		t.Errorf("menu cursor after wheel = %d, want 7", cursor)
	}
	if selected != 0 {
		t.Errorf("wheel committed option %d before activation", selected)
	}
}

func TestShortEnumsRenderSegmentedAndPickWrites(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	e := *h.set.ByPath("weather.unit")
	n := settingsControl(h, e, 200)
	if n.Kind != ui.KindSegmented || len(n.Children) != len(e.Options) {
		t.Fatalf("weather.unit control = kind %v with %d children, want a segmented of %d", n.Kind, len(n.Children), len(e.Options))
	}
	if n.Children[0].Action != "pick:weather.unit="+e.Options[0] {
		t.Fatalf("first segment action = %q", n.Children[0].Action)
	}
	selected := 0
	for _, c := range n.Children {
		if c.State&ui.StateSelected != 0 {
			selected++
		}
	}
	if selected != 1 {
		t.Fatalf("%d segments selected, want 1", selected)
	}
	menu := e
	menu.Present = settings.PresentMenu
	if settingsControl(h, menu, 200).Kind == ui.KindSegmented {
		t.Error("PresentMenu still rendered segmented")
	}
	if osd := h.set.ByPath("panels.osd"); osd == nil || settingsControl(h, *osd, 200).Kind == ui.KindSegmented {
		t.Error("the nine-option OSD position rendered segmented, or is missing")
	}
}

func TestPickActionCommitsTheValue(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{}); err != nil {
		t.Fatal(err)
	}
	_ = drainAux(t, reg, 2)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	h.focus = []*ui.Node{{Kind: ui.KindButton, Action: "pick:weather.unit=fahrenheit", Focusable: true}}
	h.roving = ui.Roving{Count: 1}
	if !h.activate(reg) {
		t.Fatal("pick was not handled")
	}
	if h.draft.Weather.Unit != "fahrenheit" {
		t.Fatalf("draft unit = %q after pick", h.draft.Weather.Unit)
	}
}

func TestGroupsRenderAsCardsWithRowsInside(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.section = "Appearance"
	h.place.Panel = ui.Rect{W: 1105, H: 760}
	h.root = settingsTree(nil, h)
	cards := 0
	inner := settingsCardInner(h)
	for _, n := range walk(h.root) {
		if n.Kind != ui.KindCapsule || n.Shape != ui.ShapeCard {
			continue
		}
		cards++
		col := n.Children[0]
		if col.Children[0].TextRole != theme.RoleSection || col.Children[0].Bold || theme.TypeFor(col.Children[0].TextRole).Weight < 700 || col.Children[0].Tone != ui.ToneAccent {
			t.Errorf("Appearance card does not open with its styled title: %+v", col.Children[0])
		}
		for _, row := range col.Children[1:] {
			if row.Kind == ui.KindRow && row.Width > inner {
				t.Errorf("row %d wide overruns its %d-wide card", row.Width, inner)
			}
		}
	}
	if cards == 0 {
		t.Fatal("Appearance rendered no group cards")
	}
	if err := ui.LayoutColumn(h.root, h.place.Panel, func(s string, _ ui.TextAttrs) (int, int) { return len(s) * 8, 18 }); err != nil {
		t.Fatal(err)
	}
}

func TestSearchHitsNameTheirPage(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.query = "frost"
	h.root = settingsTree(nil, h)
	for _, n := range walk(h.root) {
		if n.Text == "Bar › Appearance" {
			return
		}
	}
	t.Fatal("a Bar frost hit is not captioned Bar › Appearance")
}

func TestRailIsLabelledAndClustered(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	rail := settingsRail(h, "Bar", nil)
	var captions, tabs []string
	for _, n := range walk(rail) {
		if n.Role == "tab" {
			tabs = append(tabs, n.Name)
			if findNode(n, func(c *ui.Node) bool { return c.Kind == ui.KindText && c.Text == n.Name }) == nil {
				t.Errorf("rail tab %s has no visible label", n.Name)
			}
		}
		if n.Role == "heading" && n.TextRole == theme.RoleCaption {
			captions = append(captions, n.Text)
		}
	}
	if !slices.Equal(tabs, settings.SectionNames()) {
		t.Errorf("tabs %v, want %v", tabs, settings.SectionNames())
	}
	if !slices.Equal(captions, []string{"Look", "Shell", "Surfaces", "Extensions", "System"}) {
		t.Errorf("captions %v", captions)
	}
}

func TestBarOpensOnAppearanceAndPagesSwitch(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	if findByName(h.root, "Style") == nil {
		t.Fatal("Bar did not open on Appearance: no Style row")
	}
	for _, page := range []string{"Appearance", "Layout", "Displays"} {
		if findAction(h.root, "page:"+page) == nil {
			t.Errorf("no tab for page %s", page)
		}
	}
	h.settingsPage = "Layout"
	h.root = settingsTree(nil, h)
	if findByName(h.root, "Style") != nil {
		t.Error("Style shows on the Layout page")
	}
}

func TestSettingsAddressesResolvePages(t *testing.T) {
	t.Parallel()
	for req, want := range map[string][2]string{
		"Displays":   {"Bar", "Displays"},
		"Bar":        {"Bar", "Appearance"},
		"Bar/Layout": {"Bar", "Layout"},
		"Appearance": {"Appearance", ""},
	} {
		s, p, ok := settingsAddress(req)
		if !ok || s != want[0] || p != want[1] {
			t.Errorf("%q → %q %q %v, want %v", req, s, p, ok, want)
		}
	}
	for _, bad := range []string{"Nowhere", "Bar/Nowhere", "Appearance/Layout"} {
		if _, _, ok := settingsAddress(bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestOpeningTheOldDisplaysSectionLandsOnBarDisplays(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.HandlePanelByName("open", "settings", "Displays"); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	if h.section != "Bar" || h.settingsPage != "Displays" {
		t.Fatalf("landed on %q/%q", h.section, h.settingsPage)
	}
}

func TestClearingSearchReturnsToTheSamePage(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.settingsPage = "Layout"
	h.query = "frost"
	h.root = settingsTree(nil, h)
	if findAction(h.root, "page:Layout") != nil {
		t.Error("page tabs show while searching")
	}
	h.query = ""
	h.root = settingsTree(nil, h)
	if h.section != "Bar" || settingsCurrentPage(h, "Bar") != "Layout" {
		t.Fatalf("after search: %q/%q", h.section, settingsCurrentPage(h, "Bar"))
	}
	if n := findAction(h.root, "page:Layout"); n == nil || n.State&ui.StateSelected == 0 {
		t.Error("Layout is not the selected page after search")
	}
}

func TestSettingsSizeFollowsTheOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ w, h, wantW, wantH int }{
		{1536, 864, 1105, 760},
		{3440, 1440, 1120, 820},
		{1280, 720, 921, 633},
	} {
		if got := settingsPanelSize(tc.w, tc.h); got.W != tc.wantW || got.H != tc.wantH {
			t.Errorf("%dx%d → %+v, want %dx%d", tc.w, tc.h, got, tc.wantW, tc.wantH)
		}
	}
}

func TestSettingsPaintsAtLeastTheOpaqueFloor(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	h.theme = DefaultTheme()
	h.theme.Surfaces.Panel = 0x80
	if a := h.rootStyle(h.theme, false).SurfaceOpacity; a < settingsOpacityFloor {
		t.Fatalf("settings root alpha %#x, want at least %#x", a, settingsOpacityFloor)
	}
	other := &PanelHost{id: PanelClock, theme: h.theme}
	if a := other.rootStyle(other.theme, false).SurfaceOpacity; a != 0x80 {
		t.Fatalf("clock root alpha %#x changed", a)
	}
}

// TestIdentifierGroupCardsKeepTheirCase is sysc-872 on the surface: the Bar >
// Displays card for a connector and the Tray card for a token keep the case
// they are written in, because lowercasing an identifier changes it. Prose
// group names still render lowercase, and the accessible name stays the title
// as written in both cases.
func TestIdentifierGroupCardsKeepTheirCase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		section string
		page    string
		group   string
		entries func(*PanelHost)
	}{
		{
			name: "connector", section: "Bar", page: "Displays", group: "eDP-1",
			entries: func(h *PanelHost) {
				h.draft.Outputs = []config.OutputOverride{{Connector: "eDP-1", Bar: h.draft.Bar}}
				h.set = settings.DefaultFor(h.draft)
			},
		},
		{
			// The Tray pane renames a token card after the item (sysc-861),
			// so the title it must not lowercase is the renamed one.
			name: "tray token", section: "Tray", group: "proton.vpn.app.gtk (app ID)",
			entries: func(h *PanelHost) {
				h.draft.Tray.Hidden = []string{"id:proton.vpn.app.gtk"}
				h.set = settings.DefaultFor(h.draft)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSettingsHost()
			tc.entries(h)
			h.section, h.settingsPage = tc.section, tc.page
			h.root = settingsTree(nil, h)

			var heading *ui.Node
			for _, n := range walk(h.root) {
				if n.Role == "heading" && n.TextRole == theme.RoleSection && n.Name == tc.group {
					heading = n
				}
			}
			if heading == nil {
				t.Fatalf("no card is titled %q", tc.group)
			}
			if heading.Text != tc.group {
				t.Errorf("card title text = %q, want %q unchanged", heading.Text, tc.group)
			}
			if heading.Name != tc.group {
				t.Errorf("card title accessible name = %q, want %q", heading.Name, tc.group)
			}
		})
	}
}

// TestProseGroupCardsKeepTheLowercaseDisplay guards the other half of
// sysc-872: the fix must not turn the lowercase group titles into title case.
func TestProseGroupCardsKeepTheLowercaseDisplay(t *testing.T) {
	t.Parallel()
	h := newSettingsHost()
	var names []string
	for _, n := range walk(h.root) {
		if n.Role == "heading" && n.TextRole == theme.RoleSection {
			names = append(names, n.Name)
			if n.Text != strings.ToLower(n.Name) {
				t.Errorf("prose card %q renders %q, want lowercase", n.Name, n.Text)
			}
		}
	}
	if len(names) == 0 {
		t.Fatal("no group cards rendered")
	}
}
