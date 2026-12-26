package shell

import (
	"strings"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/plugin/store"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func typeSettingsQuery(reg *Registry, h *PanelHost, text string) {
	h.focusByName("Search")
	h.editField(reg, func(f *ui.Field) { f.Clear(); f.Insert(text) })
}

func pressFocusedAction(t *testing.T, reg *Registry, h *PanelHost, action string) {
	t.Helper()
	for i, n := range h.focus {
		if n.Action == action {
			h.roving.Set(i)
			h.activate(reg)
			return
		}
	}
	t.Fatalf("no focusable control with action %q", action)
}

func TestSettingsSearchFindsPagesAndPlugins(t *testing.T) {
	timer := modelListing("org.sysc.timer", "Timer", "sysc", "productivity", "1.4.0")
	timer.Installed = &store.Record{Source: "sysc", Version: "1.4.0"}
	timer.Status = store.StatusInstalled
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{Listings: []store.Listing{timer}})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	for query, action := range map[string]string{
		"plugins": "search-section:Plugins", "lock screen": "search-section:Lock Screen",
		"night light": "search-section:Night Light", "timer": "search-plugin:org.sysc.timer",
	} {
		h.section = "Bar"
		typeSettingsQuery(reg, h, query)
		if !pluginStoreHasAction(h.root, action) {
			t.Errorf("searching %q does not offer %q", query, action)
			continue
		}
		if pluginStoreHasText(h.root, "Nothing matches") {
			t.Errorf("searching %q shows a result and the empty note", query)
		}
		pressFocusedAction(t, reg, h, action)
		want := "Plugins"
		if section, ok := strings.CutPrefix(action, "search-section:"); ok {
			want = section
		}
		if h.section != want || h.query != "" || h.search.Text != "" {
			t.Errorf("%q opened section %q with query %q, want %q and no query", action, h.section, h.query, want)
		}
	}
}

func TestChoosingARailSectionEndsTheSearch(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	typeSettingsQuery(reg, h, "opacity")
	pressFocusedAction(t, reg, h, "section:Weather")
	if h.section != "Weather" || h.query != "" || keyedScroll(h.root, settingsSearchBodyKey) != nil {
		t.Fatalf("section %q, query %q: the search results still cover the chosen section", h.section, h.query)
	}
}

// A control that disappears by being used must not send the keyboard back to
// the search field.
func TestSettingsFocusStaysOnTheRowWhoseControlWentAway(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.section = "Appearance"
	reg.rebuildPanel(h)
	const path = "appearance.radius"
	up := "step:up:" + path
	pressFocusedAction(t, reg, h, up)
	for i := 0; i < 200 && h.focused().Action == up; i++ {
		h.activate(reg)
	}
	if got := h.focused().Action; got != "step:down:"+path {
		t.Fatalf("at the maximum focus moved to %q (%q)", got, h.focused().Name)
	}
	pressFocusedAction(t, reg, h, "reset:"+path)
	if got := h.focused().Action; !strings.HasSuffix(got, ":"+path) {
		t.Fatalf("after Reset focus moved to %q (%q)", got, h.focused().Name)
	}
}

func TestPageDownMovesLessThanOneViewport(t *testing.T) {
	reg, h, _ := openPluginManagerTestPanel(t, config.Default(), store.State{})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.section = "Appearance"
	reg.rebuildPanel(h)
	h.keyPress(reg, keyPageDown)
	body := keyedScroll(h.root, settingsBodyKey)
	if body.ScrollOffset <= 0 || body.ScrollOffset >= body.Bounds.H {
		t.Fatalf("Page Down moved %d in a viewport of %d", body.ScrollOffset, body.Bounds.H)
	}
	typeSettingsQuery(reg, h, "a")
	h.roving.Set(len(h.focus) - 1)
	h.keyPress(reg, keyPageDown)
	if got := keyedScroll(h.root, settingsSearchBodyKey).ScrollOffset; got == 0 {
		t.Fatal("Page Down did not scroll the search results")
	}
}

func TestSettingsSearchMatchesWordsInAnyOrder(t *testing.T) {
	for query, want := range map[string]string{"dark mode": "Colour mode", "mode dark": "Colour mode"} {
		found := false
		for _, e := range settings.Default().Search(query) {
			found = found || e.Label == want
		}
		if !found {
			t.Errorf("search %q does not find %q", query, want)
		}
	}
}
