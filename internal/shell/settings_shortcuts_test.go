package shell

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShortcutsPageRemovesAnApp(t *testing.T) {
	r, h := openSettingsForPreview(t)
	path := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(path, []byte(`{"org.example.Call":[{"id":"talk","description":"Push to talk","key":"<Control>t"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.shortcutsPath = path
	h.section = shortcutsSection
	r.rebuildPanel(h)
	shown := findText(h.root, "Push to talk")
	r.mu.Unlock()
	if shown == nil {
		t.Fatal("the page does not list what the app may do")
	}
	pressFocusedAction(t, r, h, shortcutsForgetAction+"org.example.Call")
	r.mu.Lock()
	defer r.mu.Unlock()
	if findText(h.root, "Push to talk") != nil || len(r.shortcutStore().Allowed()) != 0 {
		t.Error("the app is still allowed")
	}
}
