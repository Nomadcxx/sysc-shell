package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

const addedVPN = "[Interface]\nPrivateKey=GFsV6dTnhvFdc4NnQ0gV5TzOq6hXW2vVYz1wCq0c0kM=\nAddress=10.0.0.2/32\nPostUp=true\n[Peer]\nPublicKey=vNfUuMHVKq9i6o1VxAT0m0C1x2mAyjV3h7hZ0k1a1ng=\nAllowedIPs=0.0.0.0/0\n"

// choose has the file picker return a file with this content.
func (f *vpnFixture) choose(name, body string) {
	f.Helper()
	path := filepath.Join(f.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		f.Fatal(err)
	}
	f.r.pickVPNFile = func(context.Context, string) (string, error) { return path, nil }
}

func (f *vpnFixture) backendCalls() []string {
	f.backend.mu.Lock()
	defer f.backend.mu.Unlock()
	return slices.Clone(f.backend.vpnCalls)
}

func (f *vpnFixture) asked(call string) {
	f.Helper()
	f.eventually(call, func() bool { return slices.Contains(f.backendCalls(), call) })
}

func TestAddWireGuardVPN(t *testing.T) {
	f := vpnPanel(t, "en")
	f.choose("oslo.conf", addedVPN)
	f.press("network-vpn-add", false)
	f.eventually("the form", func() bool { return findActionNode(f.h.root, "network-vpn-name") != nil })
	f.wants("Add a VPN", "Commands in this file were left out.")
	if findActionNode(f.h.root, "network-vpn-password") != nil {
		t.Error("WireGuard needs no login")
	}
	f.r.mu.Lock()
	if n := findActionNode(f.h.root, "network-vpn-name"); n.Text != "oslo" {
		t.Errorf("suggested name = %q, want the file's", n.Text)
	}
	if !f.h.focusByAction("network-vpn-name") || !f.h.editField(f.r, func(field *ui.Field) { field.Clear(); field.Insert(" Oslo office ") }) {
		t.Fatal("the name takes no text")
	}
	f.r.mu.Unlock()
	f.press("network-vpn-login-submit", false)
	f.asked("add:Oslo office:")
	f.eventually("the list again", func() bool { return findActionNode(f.h.root, "network-vpn-country:Sweden") != nil })
}

func TestAddOpenVPNAsksForALogin(t *testing.T) {
	f := vpnPanel(t, "en")
	f.choose("office.ovpn", "client\nremote vpn.example.net 1194\nauth-user-pass\n")
	f.press("network-vpn-add", false)
	f.eventually("the form", func() bool { return findActionNode(f.h.root, "network-vpn-password") != nil })
	f.press("network-vpn-login-submit", false)
	if f.h.errLabel != "Enter your username and password." || len(f.backendCalls()) != 0 {
		t.Fatalf("an empty login gave %q and calls %q", f.h.errLabel, f.backendCalls())
	}
	f.typeLogin("the-user", "the-pass")
	f.press("network-vpn-login-submit", false)
	f.asked("add:office:the-user")
	f.noLogin()
}

func TestAddVPNProblems(t *testing.T) {
	for name, tc := range map[string]struct{ file, body, want string }{
		"another file": {"a.txt", "hello", "That isn’t a WireGuard (.conf) or OpenVPN (.ovpn) file."},
		"damaged":      {"a.conf", "[Interface]\n", "That file is incomplete, or uses something that isn’t supported."},
	} {
		f := vpnPanel(t, "en")
		f.choose(tc.file, tc.body)
		f.press("network-vpn-add", false)
		f.eventually(name, func() bool { return f.h.errLabel == tc.want })
	}
	f := vpnPanel(t, "en")
	f.r.pickVPNFile = func(context.Context, string) (string, error) { return "", errFilesCancelled }
	f.press("network-vpn-add", false)
	f.choose("oslo.ovpn", "remote x 1\n")
	f.backend.mu.Lock()
	f.backend.vpnControlErr = services.ErrNoOpenVPN
	f.backend.mu.Unlock()
	f.press("network-vpn-add", false)
	f.eventually("the form", func() bool { return findActionNode(f.h.root, "network-vpn-name") != nil })
	if f.h.errLabel != "" {
		t.Errorf("closing the picker says %q", f.h.errLabel)
	}
	f.press("network-vpn-login-submit", false)
	f.eventually("the add-on to install", func() bool {
		return f.h.errLabel == "OpenVPN files need NetworkManager’s OpenVPN add-on. Install networkmanager-openvpn."
	})
}

// Without a VPN service the tab is the plain list, and still offers both ways
// to get a VPN.
func TestAddVPNWithoutAService(t *testing.T) {
	f := vpnPanel(t, "en")
	f.r.mu.Lock()
	f.r.locations = nil
	f.r.rebuildPanel(f.h)
	f.r.mu.Unlock()
	f.wants("No VPN yet")
	if all := strings.Join(f.texts(), " "); !strings.Contains(all, "Add one from a file, or switch on a service in Settings, under Network.") {
		t.Errorf("no hint: %q", all)
	}
	if findActionNode(f.h.root, "network-vpn-add") == nil {
		t.Fatal("no way to add a VPN")
	}
}

func TestRemoveVPNAsksFirst(t *testing.T) {
	work := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Work", FullTunnel: true, Status: services.VPNDisconnected}
	f := vpnPanel(t, "en", work)
	f.press("network-vpn-other", false)
	f.press("network-vpn-remove:"+work.UUID, false)
	f.wants("Remove Work?", "This can’t be undone.")
	f.press("network-vpn-remove-cancel", false)
	f.lacks("Remove Work?")
	if len(f.backendCalls()) != 0 {
		t.Fatalf("asking already did %q", f.backendCalls())
	}
	f.press("network-vpn-remove:"+work.UUID, false)
	f.backend.mu.Lock()
	f.backend.vpnControlErr = errors.New("secret detail")
	f.backend.mu.Unlock()
	f.press("network-vpn-remove-yes:"+work.UUID, false)
	f.asked("remove:" + work.UUID)
	f.eventually("the problem in words", func() bool { return f.h.errLabel == "Couldn’t remove that VPN." })
}

func TestVPNAddFitsInEveryLanguage(t *testing.T) {
	work := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Work", FullTunnel: true, Status: services.VPNDisconnected}
	states := map[string]func(*vpnFixture){
		"form":       func(f *vpnFixture) { f.h.vpnAdd = &services.VPNFile{Name: "Work", LeftOut: true, NeedsLogin: true} },
		"no service": func(f *vpnFixture) { f.r.locations = nil },
		"remove":     func(f *vpnFixture) { f.h.vpnOther, f.h.vpnRemoving = true, work.UUID },
		"other":      func(f *vpnFixture) { f.h.vpnOther = true },
	}
	for _, locale := range []string{"en", "es", "pt", "ja", "ko", "ru"} {
		for name, set := range states {
			f := vpnPanel(t, locale, work)
			set(f)
			for _, scale := range []int{100, 150} {
				f.r.mu.Lock()
				f.r.cfg.Bar.FontSize = config.Default().Bar.FontSize * scale / 100
				f.r.cfg.Theme.Composition.FontScale = scale
				f.h.theme = f.r.panelThemeFor(7)
				f.r.mu.Unlock()
				vpnFits(t, f, fmt.Sprintf("%s %s %d%%", locale, name, scale))
			}
		}
	}
}

// A connect can fail while the picker is open. Closing the picker must not
// take that message away.
func TestClosingThePickerKeepsAMessage(t *testing.T) {
	f := vpnPanel(t, "en")
	open, closed := make(chan struct{}), make(chan struct{})
	f.r.pickVPNFile = func(context.Context, string) (string, error) { <-open; close(closed); return "", errFilesCancelled }
	f.press("network-vpn-add", false)
	f.r.mu.Lock()
	f.h.errLabel = "The VPN server didn’t answer."
	f.r.mu.Unlock()
	close(open)
	<-closed
	time.Sleep(50 * time.Millisecond)
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	if f.h.errLabel == "" {
		t.Error("the message is gone")
	}
}
