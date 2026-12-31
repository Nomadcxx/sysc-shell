package shortcuts

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func privateBus(t *testing.T) {
	t.Helper()
	command, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(command, "--session", "--nofork", "--nopidfile", "--print-address=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); address <- strings.TrimSpace(line) }()
	select {
	case value := <-address:
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", value)
	case <-time.After(5 * time.Second):
		t.Fatal("dbus-daemon did not report its address")
	}
}

func connect(t *testing.T) *dbus.Conn {
	t.Helper()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// start serves a provider and returns it with a connection that is the portal.
func start(t *testing.T) (*Provider, *dbus.Conn, string) {
	t.Helper()
	privateBus(t)
	path := filepath.Join(t.TempDir(), "state", "shortcuts.json")
	p := New(Options{StatePath: path, Logf: t.Logf})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop")
		}
	})
	portal := connect(t)
	if _, err := portal.RequestName(portalName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var owned bool
		if err := portal.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, busName).Store(&owned); err == nil && owned {
			return p, portal, path
		}
		if time.Now().After(deadline) {
			t.Fatal("the provider took no name")
		}
	}
}

func ask(id, description, trigger string) entry {
	options := map[string]dbus.Variant{"description": dbus.MakeVariant(description)}
	if trigger != "" {
		options["preferred_trigger"] = dbus.MakeVariant(trigger)
	}
	return entry{id, options}
}

func bind(conn *dbus.Conn, app string, entries ...entry) *dbus.Call {
	return conn.Object(busName, objectPath).Go(iface+".BindShortcuts", 0, make(chan *dbus.Call, 1), app, "", entries)
}

func next(t *testing.T, p *Provider) *Request {
	t.Helper()
	select {
	case request := <-p.Requests():
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("no request reached the shell")
		return nil
	}
}

// reply returns each shortcut's keys by id.
func reply(t *testing.T, call *dbus.Call) (map[string][]string, error) {
	t.Helper()
	select {
	case <-call.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
	}
	if call.Err != nil {
		return nil, call.Err
	}
	var entries []entry
	if err := call.Store(&entries); err != nil {
		t.Fatal(err)
	}
	keys := map[string][]string{}
	for _, e := range entries {
		value, _ := e.Options["shortcuts"].Value().([]string)
		keys[e.ID] = value
	}
	return keys, nil
}

func TestAllowedShortcutsAreReturnedAndRemembered(t *testing.T) {
	p, portal, path := start(t)
	call := bind(portal, "org.example.Voice", ask("talk", "Push to talk", "<ctrl><shift>F9"), ask("mute", "Mute", ""))
	request := next(t, p)
	want := []Shortcut{{"talk", "Push to talk", "<Control><Shift>F9"}, {"mute", "Mute", ""}}
	if request.App != "org.example.Voice" || request.Change || !reflect.DeepEqual(request.Shortcuts, want) {
		t.Fatalf("request = %+v, want %+v", request, want)
	}
	request.Shortcuts[1].Key = "<Super>m"
	request.Allow(request.Shortcuts)
	got, err := reply(t, call)
	if err != nil || !reflect.DeepEqual(got, map[string][]string{"talk": {"<Control><Shift>F9"}, "mute": {"<Super>m"}}) {
		t.Fatalf("reply = %v, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v, %v", info, err)
	}

	// The app asks for the same again at its next start: no window.
	got, err = reply(t, bind(portal, "org.example.Voice", ask("talk", "Push to talk", "<ctrl><shift>F9"), ask("mute", "Mute", "")))
	if err != nil || got["mute"][0] != "<Super>m" {
		t.Fatalf("second reply = %v, %v", got, err)
	}
	// A new shortcut asks again, with the chosen keys filled in.
	call = bind(portal, "org.example.Voice", ask("mute", "Mute", ""), ask("deafen", "Deafen", "F7"))
	request = next(t, p)
	if want := []Shortcut{{"mute", "Mute", "<Super>m"}, {"deafen", "Deafen", "F7"}}; !reflect.DeepEqual(request.Shortcuts, want) {
		t.Fatalf("third request = %+v, want %+v", request.Shortcuts, want)
	}
	request.Deny()
	if _, err := reply(t, call); err == nil {
		t.Fatal("a refused request returned shortcuts")
	}
	// Another app's answer is its own.
	call = bind(portal, "org.example.Other", ask("talk", "Push to talk", ""))
	if request = next(t, p); request.Shortcuts[0].Key != "" {
		t.Fatalf("another app got %+v", request.Shortcuts)
	}
	request.Deny()
	_, _ = reply(t, call)
}

func TestAShortcutLeftWithoutAKeyIsNotBound(t *testing.T) {
	p, portal, _ := start(t)
	call := bind(portal, "app", ask("a", "A", ""), ask("b", "B", "F5"))
	request := next(t, p)
	request.Allow(request.Shortcuts)
	got, err := reply(t, call)
	if err != nil || !reflect.DeepEqual(got, map[string][]string{"b": {"F5"}}) {
		t.Fatalf("reply = %v, %v", got, err)
	}
}

func TestOnlyThePortalMayAsk(t *testing.T) {
	p, _, _ := start(t)
	if _, err := reply(t, bind(connect(t), "app", ask("a", "A", "F5"))); err == nil {
		t.Fatal("another program was answered")
	}
	select {
	case request := <-p.Requests():
		t.Fatalf("another program opened a window: %+v", request)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRequestsThatMakeNoSenseAreRefused(t *testing.T) {
	_, portal, _ := start(t)
	many := make([]entry, maxShortcuts+1)
	for i := range many {
		many[i] = ask(strings.Repeat("x", i+1), "", "")
	}
	for name, call := range map[string]*dbus.Call{
		"no app":    bind(portal, "", ask("a", "A", "F5")),
		"none":      bind(portal, "app"),
		"too many":  bind(portal, "app", many...),
		"same id":   bind(portal, "app", ask("a", "A", "F5"), ask("a", "B", "F6")),
		"no id":     bind(portal, "app", ask("", "A", "F5")),
		"long id":   bind(portal, "app", ask(strings.Repeat("a", maxIDLength+1), "A", "F5")),
		"long name": bind(portal, strings.Repeat("a", maxIDLength+1), ask("a", "A", "F5")),
	} {
		if _, err := reply(t, call); err == nil {
			t.Errorf("%s: answered", name)
		}
	}
}

func TestDescriptionsAreMadeSafeToShow(t *testing.T) {
	p, portal, _ := start(t)
	call := bind(portal, "app", ask("a", "Two\nlines\u202e"+strings.Repeat("x", 500), ""), ask("b", " ", ""))
	request := next(t, p)
	if d := request.Shortcuts[0].Description; strings.ContainsAny(d, "\n\u202e") || len([]rune(d)) > maxDescription || !strings.HasPrefix(d, "Two lines") {
		t.Fatalf("description = %q", d)
	}
	if d := request.Shortcuts[1].Description; d != "b" {
		t.Fatalf("an empty description shows as %q, want the id", d)
	}
	request.Deny()
	_, _ = reply(t, call)
}

func TestRequestsWaitTheirTurn(t *testing.T) {
	p, portal, _ := start(t)
	first := bind(portal, "one", ask("a", "A", "F5"))
	request := next(t, p)
	second := bind(portal, "two", ask("a", "A", "F5"))
	select {
	case early := <-p.Requests():
		t.Fatalf("a second request came through: %+v", early)
	case <-time.After(50 * time.Millisecond):
	}
	request.Deny()
	_, _ = reply(t, first)
	if request = next(t, p); request.App != "two" {
		t.Fatalf("next request is from %q", request.App)
	}
	request.Allow(request.Shortcuts)
	if _, err := reply(t, second); err != nil {
		t.Fatal(err)
	}
}

func TestARequestEndsWhenThePortalLeaves(t *testing.T) {
	p, portal, _ := start(t)
	bind(portal, "app", ask("a", "A", "F5"))
	request := next(t, p)
	_ = portal.Close()
	select {
	case <-request.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the request outlived the portal")
	}
}

func TestChangingShortcutsKeepsThemUnlessAllowed(t *testing.T) {
	p, portal, _ := start(t)
	configure := func() *dbus.Call {
		return portal.Object(busName, objectPath).Go(iface+".ConfigureShortcuts", 0, make(chan *dbus.Call, 1), "app", "")
	}
	if got, err := reply(t, configure()); err != nil || len(got) != 0 {
		t.Fatalf("an unknown app got %v, %v", got, err)
	}
	call := bind(portal, "app", ask("a", "A", "F5"))
	request := next(t, p)
	request.Allow(request.Shortcuts)
	_, _ = reply(t, call)
	for _, tc := range []struct {
		allow bool
		want  string
	}{{false, "F5"}, {true, "F6"}, {false, "F6"}} {
		call = configure()
		request = next(t, p)
		if !request.Change || len(request.Shortcuts) != 1 {
			t.Fatalf("request = %+v", request)
		}
		request.Shortcuts[0].Key = "F6"
		if tc.allow {
			request.Allow(request.Shortcuts)
		} else {
			request.Deny()
		}
		if got, err := reply(t, call); err != nil || got["a"][0] != tc.want {
			t.Fatalf("after allow=%t: %v, %v; want %s", tc.allow, got, err, tc.want)
		}
	}
}

func TestDamagedStateAsksAgain(t *testing.T) {
	p, portal, path := start(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"app":[{"id":"a","key":"<Nope>x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	call := bind(portal, "app", ask("a", "A", "F5"))
	request := next(t, p)
	request.Deny()
	_, _ = reply(t, call)
}

func TestOneKeyServesOneShortcut(t *testing.T) {
	p, portal, _ := start(t)
	call := bind(portal, "app", ask("a", "A", "F5"), ask("b", "B", "F5"))
	request := next(t, p)
	if request.Shortcuts[0].Key != "F5" || request.Shortcuts[1].Key != "" {
		t.Fatalf("shortcuts = %+v", request.Shortcuts)
	}
	request.Deny()
	_, _ = reply(t, call)
}
