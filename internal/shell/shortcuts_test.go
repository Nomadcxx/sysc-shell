package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/services/polkit"
	"github.com/Nomadcxx/sysc-shell/internal/services/shortcuts"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

type askedShortcuts struct {
	r       *Registry
	h       *shortcutHost
	request *shortcuts.Request
	aux     []wayland.AuxRequest
}

// askShortcuts opens the window for an app on a 1000x800 output.
func askShortcuts(t *testing.T, change bool, rows ...shortcuts.Shortcut) *askedShortcuts {
	t.Helper()
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	newHosts(t, r, map[uint32]string{1: "eDP-1"})
	a := &askedShortcuts{r: r, h: r.shortcutHost, request: shortcuts.NewRequest("org.example.Voice", rows, change)}
	a.h.request = func(req wayland.AuxRequest) { a.aux = append(a.aux, req) }
	r.presentShortcutPrompt(a.request)
	if !a.h.open_ {
		t.Fatal("the window did not open")
	}
	if err := a.h.configureLocking(1000, 800, 120); err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *askedShortcuts) press(sym uint32, name string, mods ui.Mods) {
	a.h.handleLocking(wayland.Event{Kind: wayland.EventKeyPress, Key: 200, Sym: sym, KeyName: name, Mods: mods})
}

func (a *askedShortcuts) click(t *testing.T, id string) {
	t.Helper()
	node := a.h.nodes[id]
	if node == nil || node.Bounds.W == 0 {
		t.Fatalf("no button %q: %+v", id, node)
	}
	at := wayland.Event{X: float64(node.Bounds.X + 3), Y: float64(node.Bounds.Y + 3), Button: buttonLeft}
	at.Kind = wayland.EventPointerPress
	a.h.handleLocking(at)
	at.Kind = wayland.EventPointerRelease
	a.h.handleLocking(at)
}

// answer is what the app gets; ok is false when it was refused.
func (a *askedShortcuts) answer(t *testing.T) ([]shortcuts.Shortcut, bool) {
	t.Helper()
	select {
	case <-a.request.Done():
	default:
		t.Fatal("the request is still open")
	}
	if a.h.open_ {
		t.Fatal("the window is still open")
	}
	if last := a.aux[len(a.aux)-1]; last.Open != nil || last.ID != shortcutSurfaceID {
		t.Fatalf("the surface was not closed: %+v", last)
	}
	return a.request.Answer()
}

func (a *askedShortcuts) pending(t *testing.T) {
	t.Helper()
	select {
	case <-a.request.Done():
		t.Fatal("the request was answered")
	default:
	}
}

func TestShortcutWindowAllowsWithAClick(t *testing.T) {
	a := askShortcuts(t, false, shortcuts.Shortcut{ID: "talk", Description: "Push to talk", Key: "<Control>F9"})
	if findNode(a.h.root, func(n *ui.Node) bool { return n.Text == "Push to talk" }) == nil ||
		a.h.nodes["0"].Text != "Ctrl+F9" {
		t.Fatal("the window does not show the shortcut and its key")
	}
	a.click(t, "allow")
	if rows, ok := a.answer(t); !ok || rows[0].Key != "<Control>F9" {
		t.Fatalf("answer = %+v, %t", rows, ok)
	}
}

func TestShortcutWindowDoesNotAllowStrayTyping(t *testing.T) {
	for _, sym := range []uint32{ui.SymReturn, ' ', ui.SymEscape} {
		a := askShortcuts(t, false, shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"})
		a.press('x', "x", 0)
		a.pending(t)
		a.press(sym, "", 0)
		if _, ok := a.answer(t); ok {
			t.Fatalf("keysym %#x allowed the shortcuts", sym)
		}
	}
}

func TestShortcutWindowTakesTheNextKey(t *testing.T) {
	a := askShortcuts(t, false,
		shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"}, shortcuts.Shortcut{ID: "b", Description: "B"})
	keys := func() [2]string { return [2]string{a.h.rows[0].Key, a.h.rows[1].Key} }

	a.click(t, "1")
	a.press(0xffe3, "", 0) // Ctrl alone
	if !a.h.capturing {
		t.Fatal("a modifier ended the capture")
	}
	a.press('"', "2", ui.ModCtrl|ui.ModShift)
	if got := keys(); got != [2]string{"F5", "<Control><Shift>2"} {
		t.Fatalf("keys = %v", got)
	}
	a.click(t, "1") // a key another row has moves here
	a.press(0xffc2, "F5", 0)
	if got := keys(); got != [2]string{"", "F5"} {
		t.Fatalf("after taking F5: %v", got)
	}
	a.click(t, "1")
	a.press(ui.SymEscape, "Escape", 0)
	if got := keys(); got != [2]string{"", "F5"} || !a.h.open_ {
		t.Fatalf("Esc: %v, open %t", got, a.h.open_)
	}
	a.click(t, "1")
	a.press(ui.SymBackSpace, "BackSpace", 0)
	if got := keys(); got != [2]string{"", ""} {
		t.Fatalf("Backspace: %v", got)
	}
	a.click(t, "0")
	a.press('g', "g", 0)
	if findNode(a.h.root, func(n *ui.Node) bool { return n.Tone == ui.ToneWarning }) == nil {
		t.Fatal("no warning about a key that other windows type with")
	}
	a.click(t, "allow")
	if rows, ok := a.answer(t); !ok || rows[0].Key != "g" {
		t.Fatalf("answer = %+v, %t", rows, ok)
	}
}

func TestShortcutWindowWorksWithTheKeyboard(t *testing.T) {
	a := askShortcuts(t, true, shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"})
	if a.h.nodes["allow"].Text != "Save" {
		t.Fatalf("a change offers %q", a.h.nodes["allow"].Text)
	}
	for _, want := range []string{"0", "allow", "deny", "0"} {
		a.press(ui.SymTab, "Tab", 0)
		if a.h.focus != want {
			t.Fatalf("focus = %q, want %q", a.h.focus, want)
		}
	}
	a.press(ui.SymISOLeftTab, "Tab", ui.ModShift)
	a.press(ui.SymUp, "Up", 0)
	a.press(ui.SymReturn, "Return", 0)
	if _, ok := a.answer(t); !ok {
		t.Fatal("Enter on Save did not save")
	}
}

func TestShortcutWindowScrollsALongList(t *testing.T) {
	rows := make([]shortcuts.Shortcut, 40)
	for i := range rows {
		rows[i] = shortcuts.Shortcut{ID: string(rune('A' + i)), Description: "Action", Key: ""}
	}
	a := askShortcuts(t, false, rows...)
	fits := func() {
		t.Helper()
		if b := a.h.nodes["deny"].Bounds; b.Y+b.H > 800 {
			t.Fatalf("Deny is off the screen: %+v", b)
		}
	}
	fits()
	if a.h.nodes["39"] != nil {
		t.Fatal("every row is shown")
	}
	a.press(ui.SymISOLeftTab, "Tab", ui.ModShift)
	a.press(ui.SymISOLeftTab, "Tab", ui.ModShift)
	if a.h.focus != "39" || a.h.nodes["39"] == nil {
		t.Fatalf("focus %q is not shown", a.h.focus)
	}
	fits()
	a.h.handleLocking(wayland.Event{Kind: wayland.EventPointerAxis, AxisValue: -15})
	if a.h.nodes["39"] != nil {
		t.Fatal("the wheel did not scroll")
	}
}

func TestShortcutWindowWaitsForTheLockScreen(t *testing.T) {
	a := askShortcuts(t, false, shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"})
	a.r.mu.Lock()
	a.r.lockerRunning = true
	a.r.polkitHoldLocked(true)
	a.r.mu.Unlock()
	if last := a.aux[len(a.aux)-1]; last.Open != nil {
		t.Fatal("the window stayed over the lock screen")
	}
	a.pending(t)
	a.r.mu.Lock()
	a.r.lockerRunning = false
	a.r.polkitHoldLocked(false)
	a.r.mu.Unlock()
	if last := a.aux[len(a.aux)-1]; last.Open == nil {
		t.Fatal("the window did not come back")
	}
	a.click(t, "allow")
	if _, ok := a.answer(t); !ok {
		t.Fatal("not allowed")
	}
}

func TestShortcutWindowWaitsForAPasswordPrompt(t *testing.T) {
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	newHosts(t, r, map[uint32]string{1: "eDP-1"})
	r.polkitHost.request = func(wayland.AuxRequest) {}
	r.shortcutHost.request = func(wayland.AuxRequest) {}
	r.mu.Lock()
	r.polkitHost.openLocked(polkit.Request{Cookie: "c", Identities: []polkit.Identity{{Kind: "unix-user", Name: "alex"}}}, 1, "eDP-1", 0)
	r.mu.Unlock()
	request := shortcuts.NewRequest("app", []shortcuts.Shortcut{{ID: "a", Description: "A"}}, false)
	r.presentShortcutPrompt(request)
	if r.shortcutHost.open_ || !r.polkitHost.open_ {
		t.Fatal("the window replaced the password prompt")
	}
	for len(r.shortcutEvents) > 0 {
		<-r.shortcutEvents
	}
	r.mu.Lock()
	r.polkitHost.finishLocked(false)
	r.mu.Unlock()
	select {
	case <-r.shortcutEvents:
	default:
		t.Fatal("the end of the password prompt does not bring the window")
	}
	r.presentShortcutPrompt(request)
	if !r.shortcutHost.open_ {
		t.Fatal("the window did not open afterwards")
	}
}

func TestShortcutWindowRefusesWhenTheRequestEndsOrTheShellCloses(t *testing.T) {
	a := askShortcuts(t, false, shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"})
	a.request.Deny() // the portal went away
	a.r.finishShortcutPrompt(a.request)
	if _, ok := a.answer(t); ok {
		t.Fatal("allowed")
	}
	b := askShortcuts(t, false, shortcuts.Shortcut{ID: "a", Description: "A", Key: "F5"})
	b.r.Close()
	if _, ok := b.answer(t); ok {
		t.Fatal("closing the shell allowed the shortcuts")
	}
}

func TestShortcutWindowNamesTheApp(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	if err := os.MkdirAll(filepath.Join(data, "applications"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "applications", "org.example.Voice.desktop"),
		[]byte("[Desktop Entry]\nName=Voice Chat\nIcon=voice\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := askShortcuts(t, false, shortcuts.Shortcut{ID: "a", Description: "Push to talk", Key: "<Control><Shift>F9"},
		shortcuts.Shortcut{ID: "b", Description: "Mute the microphone until it is pressed again", Key: "<Super>m"},
		shortcuts.Shortcut{ID: "c", Description: "Deafen"})
	for _, want := range []string{"Voice Chat", "org.example.Voice"} {
		if findNode(a.h.root, func(n *ui.Node) bool { return n.Text == want }) == nil {
			t.Errorf("the window does not show %q", want)
		}
	}
	const w, h = 1000, 800
	pixels := make([]byte, w*h*4)
	if err := a.h.renderLocking(pixels, w, h, w*4); err != nil {
		t.Fatal(err)
	}
	if out := os.Getenv("SYSC_SHORTCUT_RAW"); out != "" {
		if err := os.WriteFile(out, pixels, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A start applies no configuration, so the service must not wait for one.
func TestShortcutServiceStartsWithTheFirstOutput(t *testing.T) {
	r := NewRegistry(config.Default())
	t.Cleanup(r.Close)
	newHosts(t, r, map[uint32]string{1: "eDP-1"})
	r.shortcutsOnce.Do(func() { t.Fatal("the service was not started") })
}
