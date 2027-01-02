package shortcuts

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
)

// stateMu covers each read-then-write of the file: the portal's answer and the
// user's removal come from different goroutines.
var stateMu sync.Mutex

// AppShortcuts is what the user allowed one app.
type AppShortcuts struct {
	App       string
	Shortcuts []Shortcut
}

// Allowed lists what each app was allowed, in the order of the apps' ids.
func (p *Provider) Allowed() []AppShortcuts {
	stateMu.Lock()
	defer stateMu.Unlock()
	saved := p.load()
	var out []AppShortcuts
	for _, app := range slices.SortedFunc(maps.Keys(saved), strings.Compare) {
		if len(saved[app]) > 0 {
			out = append(out, AppShortcuts{App: app, Shortcuts: saved[app]})
		}
	}
	return out
}

// Forget removes what an app was allowed, so that it has to ask again. Keys
// the app already holds stay with it until it closes.
func (p *Provider) Forget(app string) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	saved := p.load()
	if _, ok := saved[app]; !ok {
		return nil
	}
	delete(saved, app)
	if err := p.save(saved); err != nil {
		return fmt.Errorf("shortcuts: %w", err)
	}
	return nil
}
