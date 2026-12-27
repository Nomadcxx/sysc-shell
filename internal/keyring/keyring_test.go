package keyring

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/sockpath"
	"github.com/godbus/dbus/v5"
)

const service = "sysc-test"

// fakeItem and fakeService stand in for gnome-keyring on a private bus, so the
// tests cover the real D-Bus calls without touching anyone's keyring.
type fakeItem struct {
	path       dbus.ObjectPath
	attributes map[string]string
	secret     string
	modified   uint64
	label      string
	locked     bool
}

type fakeService struct {
	conn    *dbus.Conn
	mu      sync.Mutex
	items   []*fakeItem
	locked  bool // the collection
	dismiss bool
	prompts int
	next    int
}

const (
	collectionPath = dbus.ObjectPath("/org/freedesktop/secrets/collection/login")
	sessionPath    = dbus.ObjectPath("/org/freedesktop/secrets/session/s1")
	promptPath     = dbus.ObjectPath("/org/freedesktop/secrets/prompt/p1")
)

func (f *fakeService) OpenSession(algorithm string, _ dbus.Variant) (dbus.Variant, dbus.ObjectPath, *dbus.Error) {
	if algorithm != "plain" {
		return dbus.Variant{}, "/", dbus.MakeFailedError(errors.New("unsupported"))
	}
	return dbus.MakeVariant(""), sessionPath, nil
}

func (f *fakeService) SearchItems(want map[string]string) (unlocked, locked []dbus.ObjectPath, _ *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, item := range f.items {
		match := true
		for k, v := range want {
			match = match && item.attributes[k] == v
		}
		if match && item.locked {
			locked = append(locked, item.path)
		} else if match {
			unlocked = append(unlocked, item.path)
		}
	}
	return unlocked, locked, nil
}

func (f *fakeService) Unlock(paths []dbus.ObjectPath) ([]dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	return nil, promptPath, nil
}

func (f *fakeService) ReadAlias(name string) (dbus.ObjectPath, *dbus.Error) {
	if name != "default" {
		return "/", nil
	}
	return collectionPath, nil
}

type fakePrompt struct{ f *fakeService }

func (p fakePrompt) Prompt(string) *dbus.Error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.prompts++
	if !p.f.dismiss {
		p.f.locked = false
		for _, item := range p.f.items {
			item.locked = false
		}
	}
	_ = p.f.conn.Emit(promptPath, "org.freedesktop.Secret.Prompt.Completed", p.f.dismiss, dbus.MakeVariant([]dbus.ObjectPath{}))
	return nil
}

func (p fakePrompt) Dismiss() *dbus.Error { return nil }

type fakeCollection struct{ f *fakeService }

func (c fakeCollection) CreateItem(props map[string]dbus.Variant, s secret, replace bool) (dbus.ObjectPath, dbus.ObjectPath, *dbus.Error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if c.f.locked {
		return "/", "/", dbus.NewError("org.freedesktop.Secret.Error.IsLocked", nil)
	}
	attributes, _ := props["org.freedesktop.Secret.Item.Attributes"].Value().(map[string]string)
	label, _ := props["org.freedesktop.Secret.Item.Label"].Value().(string)
	for _, item := range c.f.items {
		if replace && maps.Equal(item.attributes, attributes) {
			item.secret, item.label = string(s.Value), label
			return item.path, "/", nil
		}
	}
	item := c.f.add(attributes, string(s.Value), 99, false)
	item.label = label
	return item.path, "/", nil
}

// fakeItemMethods serves one item path. Every path is exported before the bus
// name is taken, because godbus races when an object is exported during a call.
type fakeItemMethods struct {
	f    *fakeService
	path dbus.ObjectPath
}

// find must run under mu.
func (m fakeItemMethods) find() *fakeItem {
	for _, item := range m.f.items {
		if item.path == m.path {
			return item
		}
	}
	return &fakeItem{locked: true}
}

func (m fakeItemMethods) property(name string) (any, bool) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	switch name {
	case "Attributes":
		return m.find().attributes, true
	case "Modified":
		return m.find().modified, true
	}
	return nil, false
}

func (m fakeItemMethods) GetSecret(session dbus.ObjectPath) (secret, *dbus.Error) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	item := m.find()
	if item.locked {
		return secret{}, dbus.NewError("org.freedesktop.Secret.Error.IsLocked", nil)
	}
	return secret{Session: session, Value: []byte(item.secret), ContentType: "text/plain"}, nil
}

func (m fakeItemMethods) Delete() (dbus.ObjectPath, *dbus.Error) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	for i, item := range m.f.items {
		if item.path == m.path {
			m.f.items = append(m.f.items[:i], m.f.items[i+1:]...)
			break
		}
	}
	return "/", nil
}

type properties func(name string) (any, bool)

func (p properties) Get(_, name string) (dbus.Variant, *dbus.Error) {
	if v, ok := p(name); ok {
		return dbus.MakeVariant(v), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

func itemPath(n int) dbus.ObjectPath { return dbus.ObjectPath(fmt.Sprintf("%s/%d", collectionPath, n)) }

func (f *fakeService) put(attributes map[string]string, value string, modified uint64, locked bool) *fakeItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.add(attributes, value, modified, locked)
}

// add must run under mu.
func (f *fakeService) add(attributes map[string]string, value string, modified uint64, locked bool) *fakeItem {
	f.next++
	item := &fakeItem{path: itemPath(f.next),
		attributes: attributes, secret: value, modified: modified, locked: locked}
	f.items = append(f.items, item)
	return item
}

// privateBus starts a session bus for one test and returns its address. Its
// configuration names no service directories, so it cannot start the real
// keyring.
func privateBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon is not on PATH")
	}
	dir := sockpath.Dir(t, "dbus")
	config := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(config, []byte(`<busconfig><type>session</type><listen>unix:path=`+filepath.Join(dir, "bus")+`</listen>
<policy context="default"><allow send_destination="*"/><allow receive_sender="*"/><allow own="*"/></policy></busconfig>`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(daemon, "--config-file="+config, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(address)
}

func connect(t *testing.T, address string) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func fakeKeyring(t *testing.T) (*Store, *fakeService) {
	t.Helper()
	address := privateBus(t)
	f := &fakeService{conn: connect(t, address)}
	for _, export := range []struct {
		v     any
		path  dbus.ObjectPath
		iface string
	}{
		{f, "/org/freedesktop/secrets", "org.freedesktop.Secret.Service"},
		{fakePrompt{f}, promptPath, "org.freedesktop.Secret.Prompt"},
		{fakeCollection{f}, collectionPath, "org.freedesktop.Secret.Collection"},
		{properties(func(name string) (any, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.locked, name == "Locked"
		}), collectionPath, "org.freedesktop.DBus.Properties"},
	} {
		if err := f.conn.Export(export.v, export.path, export.iface); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 9 {
		methods := fakeItemMethods{f, itemPath(i)}
		if err := errors.Join(f.conn.Export(methods, methods.path, "org.freedesktop.Secret.Item"),
			f.conn.Export(properties(methods.property), methods.path, "org.freedesktop.DBus.Properties")); err != nil {
			t.Fatal(err)
		}
	}
	if reply, err := f.conn.RequestName("org.freedesktop.secrets", 0); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("own the secrets name: %v %v", reply, err)
	}
	return &Store{conn: connect(t, address)}, f
}

func testContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func (f *fakeService) lock(collection, dismiss bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked, f.dismiss = collection, dismiss
}

func (f *fakeService) promptCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prompts
}

// This is what `secret-tool store --label=… service sysc-test username NAME`
// leaves behind: the two attributes and a schema name.
func storedByHand(name string) map[string]string {
	return map[string]string{"service": service, "username": name, "xdg:schema": "org.freedesktop.Secret.Generic"}
}

func TestLookupReadsTheNewestLogin(t *testing.T) {
	s, f := fakeKeyring(t)
	f.put(storedByHand("older"), "old-secret", 10, false)
	f.put(storedByHand("newer"), "new-secret", 20, false)
	f.put(map[string]string{"service": "another", "username": "other"}, "x", 30, false)
	user, value, err := s.Lookup(testContext(t), service)
	if err != nil || user != "newer" || value != "new-secret" {
		t.Fatalf("login = %q, value right = %v, err = %v", user, value == "new-secret", err)
	}
	if f.promptCount() != 0 {
		t.Fatal("asked to unlock a keyring that was open")
	}
}

func TestLookupWithNothingStored(t *testing.T) {
	s, _ := fakeKeyring(t)
	if _, _, err := s.Lookup(testContext(t), service); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestLookupUnlocksWithAPrompt(t *testing.T) {
	s, f := fakeKeyring(t)
	f.put(storedByHand("name"), "the-secret", 10, true)
	if user, value, err := s.Lookup(testContext(t), service); err != nil || user != "name" || value != "the-secret" {
		t.Fatalf("login = %q, err = %v", user, err)
	}
	if f.promptCount() != 1 {
		t.Fatalf("prompts = %d, want 1", f.promptCount())
	}
}

func TestLookupDismissedPromptIsLocked(t *testing.T) {
	s, f := fakeKeyring(t)
	f.put(storedByHand("name"), "the-secret", 10, true)
	f.lock(false, true)
	_, _, err := s.Lookup(testContext(t), service)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("error = %v, want ErrLocked", err)
	}
	if strings.Contains(err.Error(), "the-secret") {
		t.Fatal("the error carries the secret")
	}
}

func TestSaveReplacesEveryLoginForTheService(t *testing.T) {
	s, f := fakeKeyring(t)
	f.put(storedByHand("previous"), "old-secret", 10, false)
	f.put(storedByHand("name"), "old-secret", 10, false)
	other := f.put(map[string]string{"service": "another", "username": "name"}, "keep", 30, false)
	for range 2 {
		if err := s.Save(testContext(t), service, "PrivadoVPN", "name", "new-secret"); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.items) != 2 || f.items[0] != other {
		t.Fatalf("%d items left, want the new login and the other service's", len(f.items))
	}
	saved := f.items[1]
	if !maps.Equal(saved.attributes, map[string]string{"service": service, "username": "name"}) || saved.label != "PrivadoVPN" || saved.secret != "new-secret" {
		t.Fatalf("saved attributes %v label %q", saved.attributes, saved.label)
	}
}

func TestSaveUnlocksTheCollection(t *testing.T) {
	s, f := fakeKeyring(t)
	f.lock(true, false)
	if err := s.Save(testContext(t), service, "PrivadoVPN", "name", "new-secret"); err != nil {
		t.Fatal(err)
	}
	f.lock(true, true)
	err := s.Save(testContext(t), service, "PrivadoVPN", "name", "new-secret")
	if !errors.Is(err, ErrLocked) || strings.Contains(err.Error(), "new-secret") {
		t.Fatalf("error = %v, want ErrLocked", err)
	}
}

func TestNoKeyringService(t *testing.T) {
	s := &Store{conn: connect(t, privateBus(t))}
	if _, _, err := s.Lookup(testContext(t), service); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("lookup error = %v, want ErrUnavailable", err)
	}
	if err := s.Save(testContext(t), service, "PrivadoVPN", "name", "new-secret"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("save error = %v, want ErrUnavailable", err)
	}
}
