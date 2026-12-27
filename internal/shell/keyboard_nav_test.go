package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func navNode(role, action string, on bool) *ui.Node {
	n := &ui.Node{Kind: ui.KindButton, Role: role, Action: action, Name: action, Focusable: true}
	if on {
		n.State |= ui.StateSelected
	}
	return n
}

// Tab stops once at a rail or a row of choices, on its current choice.
func TestTabTreatsAGroupAsOneStop(t *testing.T) {
	focus := []*ui.Node{
		navNode("", "search", false),
		navNode("tab", "section:a", false), navNode("tab", "section:b", true), navNode("tab", "section:c", false),
		navNode("radio", "pick:x.y=1", false), navNode("radio", "pick:x.y=2", true),
		navNode("radio", "pick:x.z=1", false), navNode("radio", "pick:x.z=2", false),
		navNode("", "apply", false), navNode("", "cancel", false),
	}
	for _, tc := range []struct{ from, step, want int }{
		{0, 1, 2}, {2, 1, 5}, {1, 1, 5}, {5, 1, 6}, {6, 1, 8}, {8, 1, 9}, {9, 1, 0},
		{0, -1, 9}, {8, -1, 6}, {6, -1, 5}, {4, -1, 2}, {3, -1, 0},
	} {
		if got := tabStop(focus, tc.from, tc.step); got != tc.want {
			t.Errorf("Tab %+d from %d = %d, want %d", tc.step, tc.from, got, tc.want)
		}
	}
	if got := tabStop(focus[1:4], 0, 1); got != 1 {
		t.Errorf("a lone group = %d, want its current choice", got)
	}
	if got := tabStop(nil, 0, 1); got != 0 {
		t.Errorf("an empty panel = %d", got)
	}
}

// The page is two presses from the search box, whichever page it is.
func TestTabLeavesTheSettingsRailInOnePress(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Panels"
	reg.rebuildPanel(h)
	h.keyPress(reg, keyTab)
	if n := h.focused(); n.Action != "section:Panels" {
		t.Fatalf("first Tab = %q, want the page's own rail entry", n.Action)
	}
	h.keyPress(reg, keyTab)
	if n := h.focused(); n.Role == "tab" || n.Kind == ui.KindTextField {
		t.Fatalf("second Tab = %q, want the page", n.Action)
	}
	h.focusByAction("section:Panels")
	h.keyPress(reg, keyDown)
	if n := h.focused(); n.Action != "section:Monitor" {
		t.Fatalf("Down in the rail = %q, want the next entry", n.Action)
	}
}

// Walking a page with Down used to change every slider on the way.
func TestUpAndDownPassASliderWithoutChangingIt(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelSettings]
	h.section = "Panels"
	reg.rebuildPanel(h)
	const slider = "set:panels.padding"
	for _, key := range []uint32{keyDown, keyUp} {
		if !h.focusByAction(slider) || h.focused().Kind != ui.KindSlider {
			t.Fatal("no padding slider")
		}
		was := reg.cfg.Panels.Padding
		h.keyPress(reg, key)
		if h.focused().Action == slider || reg.cfg.Panels.Padding != was {
			t.Fatalf("key %d: focus %q, padding %d to %d", key, h.focused().Action, was, reg.cfg.Panels.Padding)
		}
	}
	h.focusByAction(slider)
	was := h.focused().Value
	h.keyPress(reg, keyRight)
	if n := h.focused(); n.Action != slider || n.Value <= was {
		t.Fatalf("Right: %q at %v, want the slider raised from %v", n.Action, n.Value, was)
	}
}

func TestWallpaperArrowsKeepTheSelectionInViewAndOwnEnter(t *testing.T) {
	root := t.TempDir()
	for i := range 48 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("p%02d.png", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg, svc, _ := openWallpaperPanel(t, []string{root})
	h := wallpaperHost(t, reg)
	reg.mu.Lock()
	h.wallpaperOutput = "DP-1"
	visible := func() bool {
		list := wallpaperListNode(t, h)
		top := h.wallpaperSel / wallpaperColumns * list.ItemHeight
		return top >= list.ScrollOffset && top+list.ItemHeight <= list.ScrollOffset+list.Bounds.H
	}
	for i := range 11 {
		h.keyPress(reg, keyDown)
		if h.wallpaperSel != (i+1)*wallpaperColumns || !visible() {
			t.Errorf("Down %d: selected %d, in view %t", i+1, h.wallpaperSel, visible())
			break
		}
	}
	h.keyPress(reg, keyRight)
	if h.wallpaperSel%wallpaperColumns != 1 {
		t.Errorf("Right from the empty search box left the selection at %d", h.wallpaperSel)
	}
	// A toolbar button had focus; the arrows hand Enter back to the grid.
	h.focusByAction("wallpaper-close")
	h.keyPress(reg, keyLeft)
	want := wallpaperMedia(h)[h.wallpaperSel].Path
	h.keyPress(reg, keyEnter)
	open := reg.panelHosts[PanelWallpaper] == h
	reg.mu.Unlock()
	if !open {
		t.Fatal("Enter pressed the button that had focus before the arrows")
	}
	awaitAssignment(t, svc, "DP-1", want)
}

// Focus was kept by position, so a list that refreshed under it left Enter on
// another device.
func TestFocusStaysOnItsDeviceWhenTheListRefreshes(t *testing.T) {
	reg := newPanelRegistry(t)
	device := func(id string) services.BluetoothDevice {
		return services.BluetoothDevice{ID: services.DeviceID(id), Alias: id, Address: id, Paired: true}
	}
	state := func(ids ...string) services.BluetoothState {
		st := services.BluetoothState{Available: true, AgentReady: true, Adapter: services.BluetoothAdapter{Powered: true}}
		for _, id := range ids {
			st.Devices = append(st.Devices, device(id))
		}
		return st
	}
	reg.mu.Lock()
	reg.bluetoothState = state("mouse", "speaker")
	reg.mu.Unlock()
	if err := reg.OpenPanel(PanelBluetooth, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelBluetooth]
	if !h.focusByAction("bluetooth-connect:speaker") {
		t.Fatal("no speaker row")
	}
	reg.bluetoothState = state("keyboard", "mouse", "speaker")
	reg.rebuildPanel(h)
	if n := h.focused(); n.Action != "bluetooth-connect:speaker" {
		t.Fatalf("focus moved to %q", n.Action)
	}
}

func TestEscapeCancelsAPromptBeforeThePanel(t *testing.T) {
	reg := newPanelRegistry(t)
	if err := reg.OpenPanel(PanelNetwork, 7, Trigger{OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h := reg.panelHosts[PanelNetwork]
	h.manualEntry = true
	h.manualSSID = ui.NewField("")
	reg.rebuildPanel(h)
	if findAction(h.root, "network-manual-cancel") == nil {
		t.Fatal("the manual form is not showing")
	}
	h.keyPress(reg, keyEsc)
	if reg.panelHosts[PanelNetwork] != h || h.manualEntry {
		t.Fatal("Escape should cancel the form and leave the panel open")
	}
	h.keyPress(reg, keyEsc)
	if reg.panelHosts[PanelNetwork] != nil {
		t.Fatal("a second Escape should close the panel")
	}
}

func TestEscapeClosesAnOpenListBeforeThePanel(t *testing.T) {
	reg, _, _ := openWallpaperPanel(t, []string{seedWallpaperRoot(t)})
	h := wallpaperHost(t, reg)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	h.focusByAction("wallpaper-menu:folder")
	h.keyPress(reg, keyEnter)
	if h.wallpaperMenu != "folder" {
		t.Fatal("the folder list did not open")
	}
	h.keyPress(reg, keyDown)
	if n := h.focused(); n == nil || n.Action == "wallpaper-menu:folder" || h.wallpaperSel != 0 {
		t.Fatal("Down should walk the open list and leave the pictures alone")
	}
	h.keyPress(reg, keyEsc)
	if reg.panelHosts[PanelWallpaper] != h || h.wallpaperMenu != "" || h.focused().Action != "wallpaper-menu:folder" {
		t.Fatalf("after Escape: list %q, focus %q", h.wallpaperMenu, h.focused().Action)
	}
	h.keyPress(reg, keyEsc)
	if reg.panelHosts[PanelWallpaper] != nil {
		t.Fatal("a second Escape should close the panel")
	}
}
