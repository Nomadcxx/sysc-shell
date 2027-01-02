package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// A VPN that could not be added leaves the form as it was typed.
func TestFailedVPNAddKeepsTheForm(t *testing.T) {
	f := vpnPanel(t, "en")
	f.choose("office.ovpn", "client\nremote vpn.example.net 1194\nauth-user-pass\n")
	f.press("network-vpn-add", false)
	f.eventually("the form", func() bool { return findActionNode(f.h.root, "network-vpn-password") != nil })
	f.typeLogin("the-user", "the-pass")
	f.backend.mu.Lock()
	f.backend.vpnControlErr = services.ErrNoOpenVPN
	f.backend.mu.Unlock()
	f.press("network-vpn-login-submit", false)
	f.eventually("the problem", func() bool { return f.h.errLabel != "" })
	f.r.mu.Lock()
	user := findActionNode(f.h.root, "network-vpn-username")
	again := findActionNode(f.h.root, "network-vpn-login-submit")
	if user == nil || user.Text != "the-user" || again == nil || again.State&ui.StateDisabled != 0 {
		t.Errorf("after a failure: username %+v, add %+v", user, again)
	}
	f.r.mu.Unlock()
	f.backend.mu.Lock()
	f.backend.vpnControlErr = nil
	f.backend.mu.Unlock()
	f.press("network-vpn-login-submit", false)
	f.eventually("the list", func() bool { return findActionNode(f.h.root, "network-vpn-login-submit") == nil })
	f.noLogin()
}

// A control keeps its width when its value leaves the default, and a setting
// another one switches off takes no input.
func TestSettingsRowsKeepTheirWidthAndSayWhatApplies(t *testing.T) {
	_, h := openSettingsForPreview(t)
	entry := func(path string) settings.Entry {
		if e := h.set.ByPath(path); e != nil {
			return *e
		}
		t.Fatalf("no entry %s", path)
		return settings.Entry{}
	}
	h.draft = config.Default()
	fade := func() *ui.Node {
		return byAction(settingsEntryRow(h, entry("wallpaper.fade-duration"), settingsBodyWidth(h)), "set:wallpaper.fade-duration")
	}
	h.draft.Wallpaper.Fade = true
	before := fade().Width
	h.draft.Wallpaper.FadeDuration++
	if got := fade(); got.Width != before || got.State&ui.StateDisabled != 0 {
		t.Errorf("changed field: width %d, was %d, state %v", got.Width, before, got.State)
	}
	h.draft.Wallpaper.Fade = false
	if got := fade(); got.State&ui.StateDisabled == 0 || got.Focusable {
		t.Error("fade seconds takes input with cross-fade off")
	}
}

// The seek bar takes what its two times leave of the card, hours included.
func TestMediaSeekBarFillsItsCard(t *testing.T) {
	_, h := openSettingsForPreview(t)
	m := h.metrics()
	for _, length := range []int64{200_000_000, 2 * 3600 * 1_000_000} {
		state := services.MediaState{Available: true, CanSeek: true, LengthUS: length}
		card := mediaPlayback(state, 0, m, mediaSeekWidth(h, state, m))
		w, _, err := ui.Measure(card, h.measureText())
		if err != nil || w != ccBodyWidth(h) {
			t.Errorf("card measures %d, %v, want the page's %d", w, err, ccBodyWidth(h))
		}
	}
}
