package shell

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// flatText is a tree's text on one line, so a sentence can be looked for
// however it was wrapped.
func flatText(n *ui.Node) string {
	var texts []string
	for _, node := range walk(n) {
		if node.Text != "" {
			texts = append(texts, node.Text)
		}
	}
	return strings.Join(texts, " ")
}

func installedTimer() store.Listing {
	l := modelListing("org.sysc.timer", "Timer", "sysc", "productivity", "1.4.0")
	l.Installed = &store.Record{Source: "sysc", Version: "1.4.0", Previous: &store.Record{Version: "1.3.0"}}
	l.Status = store.StatusInstalled
	return l
}

func TestPluginRowFoldsRoutineDetails(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: []store.Listing{installedTimer()}})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	routine := []string{"plugins-remove:org.sysc.timer", "plugins-rollback:org.sysc.timer"}
	for _, action := range routine {
		if pluginStoreHasAction(h.root, action) {
			t.Errorf("%s shows before the plugin is unfolded", action)
		}
	}
	if strings.Contains(treeText(h.root), "Requires") {
		t.Error("requirements show before the plugin is unfolded")
	}
	pressFocusedAction(t, reg, h, "plugins-settings:org.sysc.timer")
	for _, action := range routine {
		if !pluginStoreHasAction(h.root, action) {
			t.Errorf("unfolding the plugin does not offer %s", action)
		}
	}
	if !strings.Contains(treeText(h.root), "Requires: sh") {
		t.Error("unfolding the plugin does not list its requirements")
	}
	if got := h.focused().Action; got != "plugins-settings:org.sysc.timer" {
		t.Errorf("unfolding moved focus to %q", got)
	}
}

func TestPluginRowKeepsAMissingCommandInSight(t *testing.T) {
	l := installedTimer()
	l.Entry.Release.Requires.Commands = []string{"sh", "sysc-no-such-command-2399"}
	l.Resolution.Release = &l.Entry.Release
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: []store.Listing{l}})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if !strings.Contains(treeText(h.root), "sysc-no-such-command-2399") {
		t.Fatal("a folded row hides that a required command is missing")
	}
}

func TestPluginOperationShowsProgressAndItsFailure(t *testing.T) {
	l := installedTimer()
	l.UpdateAvailable, l.Status = true, store.StatusUpdateAvailable
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: []store.Listing{l}})
	keepInvalidationsDrained(t, reg)
	done := make(chan error, 1)
	reg.mu.Lock()
	reg.startPluginOpLocked(h, "org.sysc.timer", "Updating…", func() (<-chan error, error) { return done, nil })
	if !strings.Contains(treeText(h.root), "Updating…") || pluginStoreHasAction(h.root, "plugins-update:org.sysc.timer") {
		t.Error("a queued update shows no progress, or can be queued again")
	}
	reg.mu.Unlock()
	done <- errors.New("disk full")
	deadline := time.Now().Add(5 * time.Second)
	for {
		reg.mu.Lock()
		text, offered := treeText(h.root), pluginStoreHasAction(h.root, "plugins-update:org.sysc.timer")
		reg.mu.Unlock()
		if strings.Contains(text, "disk full") && offered {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the failure was not shown: offered again %t", offered)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPluginManagerDropsStaleNotes(t *testing.T) {
	l := installedTimer()
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: []store.Listing{l}})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.pluginManagerError = "old failure"
	h.pluginUpdateAllNeedsConsent = []string{pluginStoreKey(l)} // since updated
	reg.handlePluginManager(h, &ui.Node{Action: "plugins-settings:org.sysc.timer"})
	text := treeText(h.root)
	if strings.Contains(text, "old failure") {
		t.Error("an old error outlived the next action")
	}
	if pluginStoreHasAction(h.root, "plugins-review:"+pluginStoreKey(l)) {
		t.Error("a plugin with no update left still asks for review")
	}
}

func TestAddSourceChecksTheFieldsBeforeWarning(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.pluginManagerTab = "sources"
	h.fields = map[string]*ui.Field{
		"plugins-source-name": ui.NewField("bad name"),
		"plugins-source-url":  ui.NewField("https://example.com/plugins"),
	}
	reg.handlePluginManager(h, &ui.Node{Action: "plugins-source-add"})
	if h.pluginManagerSourceWarning || h.pluginSourceAddError == "" {
		t.Fatalf("warning %t, error %q: want the bad name reported first", h.pluginManagerSourceWarning, h.pluginSourceAddError)
	}
	if got := h.focused().Action; got != "plugins-source-name" {
		t.Errorf("focus is on %q, want the field to correct", got)
	}
}

func TestRemovingASourceAsksFirst(t *testing.T) {
	cfg := config.Default()
	cfg.Plugins.Sources = []config.PluginSource{{Name: "work", URL: "https://example.com/plugins", Enabled: true}}
	reg, h, _ := openPluginManagerTestPanel(t, cfg, store.State{})
	reg.configPath = t.TempDir() + "/config.json"
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.pluginManagerTab = "sources"
	reg.rebuildPanel(h)
	pressFocusedAction(t, reg, h, "plugins-source-remove:work")
	if len(reg.cfg.Plugins.Sources) != 1 {
		t.Fatal("the source went without a confirmation")
	}
	if got := h.focused().Action; got != "plugins-source-remove-cancel" {
		t.Errorf("the confirmation opened on %q, want Cancel", got)
	}
	pressFocusedAction(t, reg, h, "plugins-source-remove-confirm:work")
	if len(reg.cfg.Plugins.Sources) != 0 {
		t.Fatal("the confirmed removal did nothing")
	}
}

func TestStoreSearchCoversIDCategoryAndWordOrder(t *testing.T) {
	timer := modelListing("org.sysc.timer", "Timer", "sysc", "productivity", "1.4.0")
	other := modelListing("org.sysc.radio", "Radio", "sysc", "media", "1.0.0")
	for _, text := range []string{"org.sysc.timer", "productivity", "productivity timer"} {
		got := browseListings([]store.Listing{timer, other}, BrowseQuery{Text: text})
		if len(got) != 1 || got[0].Entry.ID != timer.Entry.ID {
			t.Errorf("search %q found %d plugins, want only Timer", text, len(got))
		}
	}
}

func TestStoreSortsDatesNewestFirst(t *testing.T) {
	older := modelListing("org.sysc.older", "Aaa", "sysc", "media", "1.0.0")
	newer := modelListing("org.sysc.newer", "Zzz", "sysc", "media", "1.0.0")
	older.Entry.UpdatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer.Entry.UpdatedAt = older.Entry.UpdatedAt.AddDate(0, 1, 0)
	reg, h, _ := openPluginStoreTestPanel(t, store.State{Listings: []store.Listing{older, newer}}, ui.Rect{W: 1440, H: 900})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	pluginStoreActivateAction(t, reg, h, "store-sort")
	if got := browseListings(reg.pluginStoreSnapshot.Listings, h.pluginStoreQuery); got[0].Entry.ID != newer.Entry.ID {
		t.Fatalf("sorting by update lists %s first", got[0].Entry.ID)
	}
}

func TestStoreKeyboardMovesBetweenSearchAndResults(t *testing.T) {
	l := modelListing("org.sysc.timer", "Timer", "sysc", "productivity", "1.4.0")
	reg, h, _ := openPluginStoreTestPanel(t, store.State{Listings: []store.Listing{l}}, ui.Rect{W: 1440, H: 900})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	card := "store-card:" + pluginStoreKey(l)
	for _, key := range []uint32{keyDown, keyEnter} {
		h.keyPress(reg, keyUp)
		if h.focused().Kind != ui.KindTextField {
			t.Fatal("Up from the first row did not reach the search field")
		}
		h.keyPress(reg, key)
		if got := h.focused().StableKey(); got != card {
			t.Fatalf("key %d from search focused %q, want the first result", key, got)
		}
	}
	if h.pluginStoreDetail != "" {
		t.Fatal("Enter in the search field opened a plugin instead of reaching the results")
	}
}

func TestStoreDetailOffersEnableAndSettingsForAnInstalledPlugin(t *testing.T) {
	l := installedTimer()
	reg, h, _ := openPluginStoreTestPanel(t, store.State{Listings: []store.Listing{l}}, ui.Rect{W: 1440, H: 900})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.pluginStoreDetail = pluginStoreKey(l)
	reg.rebuildPanel(h)
	if !pluginStoreHasAction(h.root, "store-enable") || !pluginStoreHasAction(h.root, "store-remove") || pluginStoreHasAction(h.root, "store-primary") {
		t.Fatal("an installed, disabled plugin does not offer Enable beside a secondary Remove")
	}
	reg.cfg.Plugins.Enabled = []string{l.Entry.ID}
	reg.rebuildPanel(h)
	pluginStoreActivateAction(t, reg, h, "store-plugin-settings")
	sh := reg.panelHosts[PanelSettings]
	if sh == nil || sh.section != "Plugins" || !sh.pluginManagerExpanded[l.Entry.ID] {
		t.Fatal("Settings did not open at the plugin")
	}
}

func TestStoreWithoutSourcesLeadsToThem(t *testing.T) {
	reg, h, _ := openPluginStoreTestPanel(t, store.State{}, ui.Rect{W: 1440, H: 900})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.cfg.Plugins.Sources = []config.PluginSource{{Name: config.BuiltinPluginSource.Name, Enabled: false}}
	reg.rebuildPanel(h)
	pluginStoreActivateAction(t, reg, h, "store-sources")
	sh := reg.panelHosts[PanelSettings]
	if sh == nil || sh.section != "Plugins" || sh.pluginManagerTab != "sources" {
		t.Fatal("the empty store does not lead to the source list")
	}
}

func TestStoreCardStatusSitsAtTheCardEdge(t *testing.T) {
	l := modelListing("org.sysc.timer", "Timer", "sysc", "productivity", "1.4.0")
	_, h, _ := openPluginStoreTestPanel(t, store.State{Listings: []store.Listing{l}}, ui.Rect{W: 1440, H: 900})
	card := findNode(h.root, func(n *ui.Node) bool { return n.Key == "store-card:"+pluginStoreKey(l) })
	if card == nil {
		grid := keyedScroll(h.root, "plugin-store-grid")
		card = findNode(grid.Item(0), func(n *ui.Node) bool { return n.Key == "store-card:"+pluginStoreKey(l) })
	}
	status := findNode(card, func(n *ui.Node) bool { return n.Text == "Not installed" })
	if status == nil || status.Bounds.W == 0 {
		t.Fatalf("the card has no laid-out status: %+v", status)
	}
	edge, got := card.Bounds.X+card.Bounds.W-pluginStoreCardPadding, status.Bounds.X+status.Bounds.W
	if edge-got > 8 {
		t.Fatalf("the status ends at %d, %d short of the card's edge", got, edge-got)
	}
}

func TestInstalledPluginsCanBeFiltered(t *testing.T) {
	var listings []store.Listing
	for _, name := range []string{"Calendar", "Docker", "Github", "Notes", "Timer", "Weather Radar"} {
		l := modelListing("org.sysc."+strings.ToLower(strings.Fields(name)[0]), name, "sysc", "productivity", "1.4.0")
		l.Installed = &store.Record{Source: "sysc", Version: "1.4.0"}
		listings = append(listings, l)
	}
	reg, h, panel := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: listings})
	renderPluginManagerPanel(t, panel)
	type_ := func(text string) {
		t.Helper()
		reg.mu.Lock()
		defer reg.mu.Unlock()
		if !h.focusByAction(pluginManagerFilterAction) {
			t.Fatal("six installed plugins offer no filter")
		}
		h.editField(reg, func(f *ui.Field) { f.SelectAll(); f.Insert(text) })
		if n := h.focused(); n == nil || n.Action != pluginManagerFilterAction {
			t.Fatalf("typing %q moved the keyboard to %+v", text, n)
		}
	}
	shown := func(name string) bool { return strings.Contains(flatText(h.root), name) }
	type_("radar weather")
	if !shown("Weather Radar") || shown("Docker") {
		t.Error("the filter does not keep only the plugin with all its words")
	}
	type_("org.sysc.docker")
	if !shown("Docker") || shown("Weather Radar") {
		t.Error("the filter does not match an id")
	}
	type_("zzz")
	if !shown("No installed plugin matches") {
		t.Error("a filter with no match says nothing")
	}
	reg.mu.Lock()
	h.showInstalledPlugin(reg, "org.sysc.notes")
	reg.mu.Unlock()
	if !shown("Notes") || !shown("Docker") {
		t.Error("opening a plugin from Settings search leaves it filtered out")
	}
}
