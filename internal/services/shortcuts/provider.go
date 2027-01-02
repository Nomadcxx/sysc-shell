// Package shortcuts lets the user allow the global shortcuts an app asks for.
//
// xdg-desktop-portal-gnome grabs the keys from the compositor, and first asks
// org.gnome.Settings.GlobalShortcutsProvider which ones the user allows. GNOME
// Settings is that service on GNOME; here it is the shell.
package shortcuts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

const (
	busName                    = "org.gnome.Settings.GlobalShortcutsProvider"
	iface                      = "org.gnome.Settings.GlobalShortcutsProvider"
	objectPath dbus.ObjectPath = "/org/gnome/Settings/GlobalShortcutsProvider"
	// portalName is the one program that may ask.
	portalName = "org.freedesktop.impl.portal.desktop.gnome"

	maxShortcuts   = 64
	maxIDLength    = 255
	maxDescription = 120
	maxWaiting     = 8
)

// Shortcut is one action of an app. Key is "" while it has none.
type Shortcut struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Key         string `json:"key"`
}

// Request waits for the user. Exactly one of Allow and Deny counts.
type Request struct {
	App       string
	Shortcuts []Shortcut
	// Change is set when the app wants its allowed shortcuts changed; Deny
	// then keeps them.
	Change bool

	once    sync.Once
	done    chan struct{}
	allowed []Shortcut
	ok      bool
}

// NewRequest makes a request that waits for its answer.
func NewRequest(app string, shortcuts []Shortcut, change bool) *Request {
	return &Request{App: app, Shortcuts: shortcuts, Change: change, done: make(chan struct{})}
}

func (r *Request) finish(allowed []Shortcut, ok bool) {
	r.once.Do(func() {
		r.allowed, r.ok = append([]Shortcut(nil), allowed...), ok
		close(r.done)
	})
}

func (r *Request) Allow(shortcuts []Shortcut) { r.finish(shortcuts, true) }
func (r *Request) Deny()                      { r.finish(nil, false) }

// Done closes when the request is answered or the portal has gone.
func (r *Request) Done() <-chan struct{} { return r.done }

// Answer is what the user allowed, once Done is closed; ok is false when they
// refused.
func (r *Request) Answer() (allowed []Shortcut, ok bool) {
	<-r.done
	return r.allowed, r.ok
}

type Options struct {
	StatePath string // default StatePath()
	Logf      func(string, ...any)
}

type Provider struct {
	path     string
	logf     func(string, ...any)
	requests chan *Request
	turn     chan struct{} // held by the request the user sees
	waiting  chan struct{}

	conn *dbus.Conn
	ctx  context.Context

	mu     sync.Mutex
	active map[*Request]string // the caller's bus name
}

func New(options Options) *Provider {
	p := &Provider{path: options.StatePath, logf: options.Logf, requests: make(chan *Request),
		turn: make(chan struct{}, 1), waiting: make(chan struct{}, maxWaiting), active: map[*Request]string{}}
	if p.path == "" {
		p.path = StatePath()
	}
	if p.logf == nil {
		p.logf = func(string, ...any) {}
	}
	return p
}

// Requests delivers one request at a time; the next follows its answer.
func (p *Provider) Requests() <-chan *Request { return p.requests }

// Run serves until ctx ends or the bus goes away.
func (p *Provider) Run(ctx context.Context) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p.conn, p.ctx = conn, ctx

	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	if err := conn.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged")); err != nil {
		return err
	}
	object := busObject{p}
	if err := conn.Export(object, objectPath, iface); err != nil {
		return err
	}
	node := &introspect.Node{Name: string(objectPath), Interfaces: []introspect.Interface{
		{Name: iface, Methods: introspect.Methods(object)}}}
	if err := conn.Export(introspect.NewIntrospectable(node), objectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		return err
	}
	// Queued, not refused: during a restart the old shell still has the name.
	reply, err := conn.RequestName(busName, 0)
	if err != nil {
		return err
	}
	if reply == dbus.RequestNameReplyInQueue {
		p.logf("shortcuts: %s belongs to another program; waiting for it", busName)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case signal, ok := <-signals:
			if !ok {
				if ctx.Err() != nil {
					return nil
				}
				return errors.New("shortcuts: the session bus is gone")
			}
			if signal.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(signal.Body) != 3 {
				continue
			}
			name, _ := signal.Body[0].(string)
			if owner, _ := signal.Body[2].(string); owner == "" {
				p.callerLeft(name)
			}
		}
	}
}

func (p *Provider) callerLeft(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for request, caller := range p.active {
		if caller == name {
			request.Deny()
		}
	}
}

func (p *Provider) isPortal(sender dbus.Sender) bool {
	var owner string
	err := p.conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, portalName).Store(&owner)
	return err == nil && owner == string(sender)
}

// put shows the request to the user and waits for the answer.
func (p *Provider) put(request *Request, sender dbus.Sender) bool {
	p.mu.Lock()
	p.active[request] = string(sender)
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.active, request)
		p.mu.Unlock()
	}()
	// A caller that left before it was listed has had its signal already.
	if !p.isPortal(sender) {
		return false
	}
	select {
	case p.requests <- request:
	case <-request.done:
		return false
	case <-p.ctx.Done():
		return false
	}
	select {
	case <-request.done:
	case <-p.ctx.Done():
		request.Deny()
	}
	_, ok := request.Answer()
	return ok
}

type entry struct {
	ID      string
	Options map[string]dbus.Variant
}

func entries(shortcuts []Shortcut) []entry {
	out := []entry{}
	for _, s := range shortcuts {
		if s.Key == "" {
			continue
		}
		// The interface's XML calls this shortcut; the portal reads shortcuts.
		out = append(out, entry{s.ID, map[string]dbus.Variant{
			"description": dbus.MakeVariant(s.Description),
			"shortcuts":   dbus.MakeVariant([]string{s.Key}),
		}})
	}
	return out
}

func fail(format string, args ...any) *dbus.Error {
	return dbus.MakeFailedError(fmt.Errorf(format, args...))
}

// busObject carries only the interface's D-Bus methods.
type busObject struct{ p *Provider }

func (o busObject) BindShortcuts(sender dbus.Sender, app, _ string, asked []entry) ([]entry, *dbus.Error) {
	return o.p.answer(sender, app, func(known []Shortcut) (*Request, error) {
		if len(asked) == 0 || len(asked) > maxShortcuts {
			return nil, fmt.Errorf("%d shortcuts asked for", len(asked))
		}
		request := NewRequest(app, nil, false)
		fresh, seen, taken := false, map[string]bool{}, map[string]bool{}
		for _, e := range asked {
			if e.ID == "" || len(e.ID) > maxIDLength || seen[e.ID] {
				return nil, errors.New("missing, long or repeated shortcut id")
			}
			seen[e.ID] = true
			s := Shortcut{ID: e.ID, Description: Showable(text(e.Options["description"]))}
			if s.Description == "" {
				s.Description = Showable(e.ID)
			}
			if at := find(known, e.ID); at >= 0 {
				s.Key = known[at].Key
			} else {
				fresh, s.Key = true, suggested(text(e.Options["preferred_trigger"]))
			}
			if s.Key != "" && taken[s.Key] {
				s.Key = ""
			}
			taken[s.Key] = true
			request.Shortcuts = append(request.Shortcuts, s)
		}
		if !fresh {
			request.Allow(request.Shortcuts)
		}
		return request, nil
	})
}

func (o busObject) ConfigureShortcuts(sender dbus.Sender, app, _ string) ([]entry, *dbus.Error) {
	return o.p.answer(sender, app, func(known []Shortcut) (*Request, error) {
		request := NewRequest(app, known, true)
		if len(known) == 0 {
			request.Allow(nil)
		}
		return request, nil
	})
}

// answer runs one call from the portal. build gets what the app was allowed
// before; a request it has answered itself is not shown.
func (p *Provider) answer(sender dbus.Sender, app string, build func([]Shortcut) (*Request, error)) ([]entry, *dbus.Error) {
	if !p.isPortal(sender) {
		return nil, fail("only the desktop portal may ask")
	}
	if app == "" || len(app) > maxIDLength {
		return nil, fail("the app is not identified")
	}
	select {
	case p.waiting <- struct{}{}:
		defer func() { <-p.waiting }()
	default:
		return nil, fail("too many requests are waiting")
	}
	select {
	case p.turn <- struct{}{}:
		defer func() { <-p.turn }()
	case <-p.ctx.Done():
		return nil, fail("the shell is closing")
	}
	saved := p.load()
	request, err := build(append([]Shortcut(nil), saved[app]...))
	if err != nil {
		return nil, dbus.MakeFailedError(err)
	}
	if request.ok {
		return entries(request.allowed), nil
	}
	if !p.put(request, sender) {
		if request.Change {
			return entries(saved[app]), nil
		}
		return nil, fail("the user did not allow the shortcuts")
	}
	// The user may have removed an app while the question was open.
	stateMu.Lock()
	defer stateMu.Unlock()
	saved = p.load()
	for _, s := range request.allowed {
		s.Key = valid(s.Key)
		if at := find(saved[app], s.ID); at >= 0 {
			saved[app][at] = s
		} else {
			saved[app] = append(saved[app], s)
		}
	}
	if err := p.save(saved); err != nil {
		p.logf("shortcuts: the answer will be asked for again: %v", err)
	}
	return entries(request.allowed), nil
}

func find(shortcuts []Shortcut, id string) int {
	for i, s := range shortcuts {
		if s.ID == id {
			return i
		}
	}
	return -1
}

// text reads a string, or the first of several.
func text(v dbus.Variant) string {
	switch value := v.Value().(type) {
	case string:
		return value
	case []string:
		if len(value) > 0 {
			return value[0]
		}
	}
	return ""
}

// Showable keeps an app's words on one line and free of characters that hide
// or reorder text.
func Showable(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) > maxDescription {
		runes = append(runes[:maxDescription-1], '…')
	}
	return string(runes)
}

// StatePath is $XDG_STATE_HOME/sysc-shell/global-shortcuts.json. Removing an
// app's entry makes the app ask again.
func StatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "sysc-shell", "global-shortcuts.json")
}

// load reads what each app was allowed. The file is read anew each time, so an
// edit counts at once; a damaged one only means asking again.
func (p *Provider) load() map[string][]Shortcut {
	saved := map[string][]Shortcut{}
	raw, err := os.ReadFile(p.path)
	if err != nil {
		return saved
	}
	if err := json.Unmarshal(raw, &saved); err != nil || saved == nil {
		p.logf("shortcuts: ignoring %s: %v", p.path, err)
		return map[string][]Shortcut{}
	}
	for _, shortcuts := range saved {
		for i := range shortcuts {
			shortcuts[i].Key = valid(shortcuts[i].Key)
			shortcuts[i].Description = Showable(shortcuts[i].Description)
		}
	}
	return saved
}

func (p *Provider) save(saved map[string][]Shortcut) error {
	if p.path == "" {
		return errors.New("no home directory for state")
	}
	raw, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(p.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(raw, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), p.path)
}
