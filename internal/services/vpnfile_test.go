package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	gnm "github.com/Wifx/gonetworkmanager/v2"
)

const (
	fileKey  = "GFsV6dTnhvFdc4NnQ0gV5TzOq6hXW2vVYz1wCq0c0kM="
	filePeer = "vNfUuMHVKq9i6o1VxAT0m0C1x2mAyjV3h7hZ0k1a1ng="
	filePSK  = "6JvG0lF1h3Yp2q8c5k7d9n4b0m1v2x3z4a5s6d7f8g0="
)

func vpnFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadWireGuardFile(t *testing.T) {
	f, err := ReadVPNFile(vpnFile(t, "Work Oslo.conf", `# exported
[Interface]
PrivateKey = `+fileKey+`
Address = 10.8.0.2/24, fd00::2/64
DNS = 10.8.0.1, fd00::1, corp.example
MTU = 1380
PostUp = touch /tmp/never

[peer]
publickey=`+filePeer+` # office
PresharedKey = `+filePSK+`
AllowedIPs = 0.0.0.0/0, ::/0
Endpoint = vpn.example.net:51820
PersistentKeepalive = 25
`))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "Work Oslo" || !f.LeftOut || f.NeedsLogin {
		t.Errorf("file = %+v; want its name, and that its commands were left out", f)
	}
	s := f.settings
	if c := s["connection"]; c["type"] != nmTypeWireGuard || c["autoconnect"] != false || !validVPNUUID(c["uuid"].(string)) || len(c["interface-name"].(string)) > 15 {
		t.Errorf("connection = %v", c)
	}
	if s["wireguard"]["private-key"] != fileKey || s["wireguard"]["mtu"] != uint32(1380) {
		t.Error("the key or the MTU was lost")
	}
	peer := s["wireguard"]["peers"].([]map[string]any)[0]
	want := map[string]any{"public-key": filePeer, "preshared-key": filePSK, "preshared-key-flags": uint32(0), "endpoint": "vpn.example.net:51820",
		"allowed-ips": []string{"0.0.0.0/0", "::/0"}, "persistent-keepalive": uint32(25)}
	if !reflect.DeepEqual(peer, want) {
		t.Error("the peer was not read as written")
	}
	v4, v6 := s["ipv4"], s["ipv6"]
	if v4["method"] != "manual" || !reflect.DeepEqual(v4["address-data"], []map[string]any{{"address": "10.8.0.2", "prefix": uint32(24)}}) {
		t.Errorf("ipv4 = %v", v4)
	}
	if v6["method"] != "manual" || !reflect.DeepEqual(v6["address-data"], []map[string]any{{"address": "fd00::2", "prefix": uint32(64)}}) {
		t.Errorf("ipv6 = %v", v6)
	}
	if !reflect.DeepEqual(v4["dns-data"], []string{"10.8.0.1"}) || !reflect.DeepEqual(v6["dns-data"], []string{"fd00::1"}) ||
		!reflect.DeepEqual(v4["dns-search"], []string{"corp.example"}) || v4["dns-priority"] != tunnelDNSPriority {
		t.Errorf("dns: v4 %v, v6 %v", v4, v6)
	}
	if !fullTunnel(s) {
		t.Error("a file for all traffic is not a full tunnel")
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v %v", f, f, f, &f), fileKey) {
		t.Error("formatting the file printed its key")
	}
}

// A file for one network must not take over every name lookup.
func TestReadPrivateNetworkFile(t *testing.T) {
	f, err := ReadVPNFile(vpnFile(t, "home.conf", "[Interface]\nPrivateKey="+fileKey+"\nAddress=10.20.0.5\nDNS=10.20.0.1\n[Peer]\nPublicKey="+filePeer+"\nAllowedIPs=10.20.0.0/24\n[Peer]\nPublicKey="+filePSK+"\nAllowedIPs=10.30.0.0/24\n"))
	if err != nil {
		t.Fatal(err)
	}
	if fullTunnel(f.settings) || len(f.settings["wireguard"]["peers"].([]map[string]any)) != 2 || f.LeftOut {
		t.Errorf("settings = two private peers expected")
	}
	if _, set := f.settings["ipv4"]["dns-priority"]; set {
		t.Error("a private network took over all name lookups")
	}
	if a := f.settings["ipv4"]["address-data"]; !reflect.DeepEqual(a, []map[string]any{{"address": "10.20.0.5", "prefix": uint32(32)}}) {
		t.Errorf("address without a prefix = %v", a)
	}
	if f.settings["ipv6"]["method"] != "disabled" {
		t.Error("IPv6 without an address should be off")
	}
}

func TestReadVPNFileErrors(t *testing.T) {
	good := "[Interface]\nPrivateKey=" + fileKey + "\nAddress=10.0.0.2/32\n[Peer]\nPublicKey=" + filePeer + "\nAllowedIPs=0.0.0.0/0\n"
	for name, tc := range map[string]struct {
		file, body string
		want       error
	}{
		"not a VPN file":  {"notes.conf", "hello = there\n", ErrNotVPNFile},
		"empty":           {"empty.conf", "", ErrNotVPNFile},
		"another type":    {"photo.png", good, ErrNotVPNFile},
		"no peer":         {"a.conf", "[Interface]\nPrivateKey=" + fileKey + "\nAddress=10.0.0.2/32\n", ErrVPNFileDamaged},
		"no key":          {"a.conf", strings.Replace(good, "PrivateKey="+fileKey+"\n", "", 1), ErrVPNFileDamaged},
		"short key":       {"a.conf", strings.Replace(good, fileKey, "c2hvcnQ=", 1), ErrVPNFileDamaged},
		"bad address":     {"a.conf", strings.Replace(good, "10.0.0.2/32", "10.0.0.900", 1), ErrVPNFileDamaged},
		"bad endpoint":    {"a.conf", good + "Endpoint=nowhere\n", ErrVPNFileDamaged},
		"unknown setting": {"a.conf", strings.Replace(good, "[Peer]", "Jc=4\n[Peer]", 1), ErrVPNFileDamaged},
		"no address":      {"a.conf", strings.Replace(good, "Address=10.0.0.2/32\n", "", 1), ErrVPNFileDamaged},
		"too big":         {"a.conf", good + strings.Repeat("#\n", 1<<18), ErrNotVPNFile},
	} {
		_, err := ReadVPNFile(vpnFile(t, tc.file, tc.body))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		} else if strings.Contains(err.Error(), fileKey) || strings.Contains(err.Error(), "c2hvcnQ") {
			t.Errorf("%s: the error repeats the key", name)
		}
	}
	if _, err := ReadVPNFile(t.TempDir()); err == nil {
		t.Error("a folder was read as a file")
	}
}

func TestReadOpenVPNFile(t *testing.T) {
	f, err := ReadVPNFile(vpnFile(t, "office.ovpn", "client\nremote vpn.example.net 1194\nauth-user-pass\n"))
	if err != nil || f.Name != "office" || !f.NeedsLogin || f.settings != nil {
		t.Fatalf("file = %+v, %v", f, err)
	}
	f, err = ReadVPNFile(vpnFile(t, "certs.ovpn", "client\nremote vpn.example.net 1194\nup /tmp/never.sh\n"))
	if err != nil || f.NeedsLogin || !f.LeftOut {
		t.Fatalf("file = %+v, %v; want no login, and that its command was left out", f, err)
	}
	if _, err := ReadVPNFile(vpnFile(t, "x.ovpn", "nothing here\n")); !errors.Is(err, ErrNotVPNFile) {
		t.Errorf("err = %v", err)
	}
}

func TestAddWireGuardFile(t *testing.T) {
	settings := &wgSettings{}
	b := &nmBackend{settings: settings}
	f := VPNFile{Name: "Oslo", settings: gnm.ConnectionSettings{"connection": {"id": "old", "uuid": wgUUID, "type": nmTypeWireGuard}}}
	if err := b.AddVPN(context.Background(), f, VPNLogin{}); err != nil {
		t.Fatal(err)
	}
	if len(settings.added) != 1 || settings.added[0]["connection"]["id"] != "Oslo" {
		t.Fatalf("added = %v", settings.added)
	}
}

func TestAddOpenVPNFile(t *testing.T) {
	saved := &wgConnection{settings: gnm.ConnectionSettings{
		"connection": {"id": "office", "uuid": wgUUID, "type": nmTypeVPN},
		"vpn":        {"service-type": "org.freedesktop.NetworkManager.openvpn", "data": map[string]string{"remote": "vpn.example.net"}},
		"ipv4":       {"method": "auto", "addresses": [][]uint32{}},
	}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{saved}}}
	var ran []string
	b.importOpenVPN = func(_ context.Context, path string) (string, error) { ran = append(ran, path); return wgUUID, nil }
	f := VPNFile{Name: "Office", NeedsLogin: true, path: "/home/u/office.ovpn"}
	if err := b.AddVPN(context.Background(), f, VPNLogin{Username: "me", Password: "hunter2"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []string{"/home/u/office.ovpn"}) || len(saved.saved) != 1 {
		t.Fatalf("imported %q, saved %d times", ran, len(saved.saved))
	}
	got := saved.saved[0]
	data := got["vpn"]["data"].(map[string]string)
	if got["connection"]["id"] != "Office" || got["connection"]["autoconnect"] != false || data["username"] != "me" || data["remote"] != "vpn.example.net" || data["password-flags"] != "0" {
		t.Errorf("connection %v, data %v", got["connection"], data)
	}
	if secrets := got["vpn"]["secrets"].(map[string]string); secrets["password"] != "hunter2" {
		t.Error("the password was not stored with the connection")
	}
	b.importOpenVPN = func(context.Context, string) (string, error) { return "", ErrNoOpenVPN }
	if err := b.AddVPN(context.Background(), f, VPNLogin{}); !errors.Is(err, ErrNoOpenVPN) {
		t.Errorf("without the add-on: %v", err)
	}
	if got := fmt.Sprintf("%v %+v %#v", VPNLogin{Password: "hunter2"}, VPNLogin{Password: "hunter2"}, VPNLogin{Password: "hunter2"}); strings.Contains(got, "hunter2") {
		t.Error("formatting a login printed the password")
	}
}

func TestImportedUUID(t *testing.T) {
	if got := importedUUID("Connection 'a (b)' (" + wgUUID + ") successfully added.\n"); got != wgUUID {
		t.Errorf("uuid = %q", got)
	}
	if got := importedUUID("Error: nothing"); got != "" {
		t.Errorf("uuid = %q from an error", got)
	}
}

func TestRemoveVPN(t *testing.T) {
	vpn := &deletable{wgConnection: wgConnection{settings: gnm.ConnectionSettings{"connection": {"id": "Oslo", "uuid": wgUUID, "type": nmTypeWireGuard}}}}
	wired := &deletable{wgConnection: wgConnection{settings: gnm.ConnectionSettings{"connection": {"id": "Wired", "uuid": otherUUID, "type": "802-3-ethernet"}}}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{wired, vpn}}}
	if err := b.RemoveVPN(wgUUID); err != nil || !vpn.deleted {
		t.Fatalf("remove: %v, deleted %v", err, vpn.deleted)
	}
	if err := b.RemoveVPN(otherUUID); err == nil || wired.deleted {
		t.Error("a wired connection was removed as though it were a VPN")
	}
}

type deletable struct {
	wgConnection
	deleted bool
}

func (d *deletable) Delete() error { d.deleted = true; return nil }

func TestRemovingTheLastVPNForgetsIt(t *testing.T) {
	b := newSwitchBackend(VPNProfile{UUID: newTunnel, FullTunnel: true})
	n := switchNetwork(t, b)
	n.setLastVPN(newTunnel)
	if err := n.RemoveVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	if n.LastVPN() != "" || !slices.Contains(b.log(), "remove "+newTunnel[:4]) {
		t.Errorf("last = %q, calls %q", n.LastVPN(), b.log())
	}
}

// Many providers route IPv6 without giving an address for it. The tunnel then
// carries none, and must be treated as such, or IPv6 leaves beside it.
func TestIPv6RouteWithoutAnAddressIsDropped(t *testing.T) {
	f, err := ReadVPNFile(vpnFile(t, "a.conf", "[Interface]\nPrivateKey="+fileKey+"\nAddress=10.0.0.2/32\n[Peer]\nPublicKey="+filePeer+"\nAllowedIPs=0.0.0.0/0,::/0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := allowedIPs(f.settings); !slices.Equal(got, []string{"0.0.0.0/0"}) {
		t.Errorf("allowed = %q; IPv6 would not be blocked", got)
	}
}

func readWireGuard(t *testing.T, body string) (VPNFile, error) {
	t.Helper()
	return ReadVPNFile(vpnFile(t, "a.conf", body))
}

// WireGuard for Windows writes the default route as two halves when its kill
// switch is off. It is still the whole connection.
func TestHalvedDefaultRouteIsAFullTunnel(t *testing.T) {
	f, err := readWireGuard(t, "[Interface]\nPrivateKey="+fileKey+"\nAddress=10.0.0.2/32, fd00::2/128\nDNS=10.0.0.1\n[Peer]\nPublicKey="+filePeer+"\nAllowedIPs=0.0.0.0/1, 128.0.0.0/1, ::/1, 8000::/1, 10.0.0.0/24\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := allowedIPs(f.settings); !slices.Equal(got, []string{"10.0.0.0/24", "0.0.0.0/0", "::/0"}) {
		t.Errorf("allowed = %q", got)
	}
	if !fullTunnel(f.settings) || f.settings["ipv4"]["dns-priority"] != tunnelDNSPriority {
		t.Error("the tunnel would run as a private network, with DNS and IPv6 beside it")
	}
}

func TestWireGuardFileFromWindows(t *testing.T) {
	if _, err := readWireGuard(t, "\ufeff; made by hand\r\n[Interface]\r\nPrivateKey="+fileKey+"\r\nAddress=10.0.0.2/32\r\nTable=auto\r\n[Peer]\r\nPublicKey="+filePeer+"\r\nAllowedIPs=0.0.0.0/0\r\n"); err != nil {
		t.Error(err)
	}
}

// Table = off asks for no routes at all. Taking everything instead would be
// the opposite of what the file says.
func TestWireGuardFileWithItsOwnRoutingIsRefused(t *testing.T) {
	_, err := readWireGuard(t, "[Interface]\nPrivateKey="+fileKey+"\nAddress=10.0.0.2/32\nTable=off\n[Peer]\nPublicKey="+filePeer+"\nAllowedIPs=0.0.0.0/0\n")
	if !errors.Is(err, ErrVPNFileDamaged) {
		t.Errorf("err = %v", err)
	}
}

// NetworkManager does not read the file a login may be kept in.
func TestOpenVPNLoginFileStillNeedsALogin(t *testing.T) {
	for _, line := range []string{"auth-user-pass creds.txt", "auth-user-pass # your login"} {
		if f, err := ReadVPNFile(vpnFile(t, "a.ovpn", "remote vpn.example.net\n"+line+"\n")); err != nil || !f.NeedsLogin {
			t.Errorf("%q: needs login = %v, %v", line, f.NeedsLogin, err)
		}
	}
}

// NetworkManager applies a VPN's own rules, so IPv6 can be stopped from
// leaving beside an OpenVPN tunnel too.
func TestAddedOpenVPNBlocksIPv6(t *testing.T) {
	saved := &deletable{wgConnection: wgConnection{settings: gnm.ConnectionSettings{
		"connection": {"id": "office", "uuid": wgUUID, "type": nmTypeVPN}, "vpn": {}, "ipv4": {"method": "auto"},
	}}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{saved}},
		importOpenVPN: func(context.Context, string) (string, error) { return wgUUID, nil }}
	if err := b.AddVPN(context.Background(), VPNFile{Name: "Office", path: "x"}, VPNLogin{}); err != nil {
		t.Fatal(err)
	}
	if rules, _ := saved.saved[0]["ipv6"]["routing-rules"].([]map[string]any); !reflect.DeepEqual(rules, ipv6BlockRules()) {
		t.Errorf("IPv6 rules = %v", rules)
	}
}

type unreadable struct{ deletable }

func (*unreadable) GetSettings() (gnm.ConnectionSettings, error) { return nil, errors.New("gone") }

func TestFailedOpenVPNImportLeavesNothing(t *testing.T) {
	b := &nmBackend{}
	profile := &unreadable{}
	if err := b.finishOpenVPN(profile, VPNFile{Name: "Office"}, VPNLogin{}); err == nil || !profile.deleted {
		t.Errorf("err = %v, deleted = %v", err, profile.deleted)
	}
}

// A file can be named after a VPN that already exists.
func TestImportedUUIDIsNmclisOwn(t *testing.T) {
	if got := importedUUID("Connection 'x (" + otherUUID + ")' (" + wgUUID + ") successfully added.\n"); got != wgUUID {
		t.Errorf("uuid = %q, from the file's name", got)
	}
}

func TestRemovingAVPNEndsItsConnect(t *testing.T) {
	n := switchNetwork(t, newSwitchBackend())
	n.answerTimeout = 5 * time.Second
	start := time.Now()
	if up, err := n.awaitAnswer(context.Background(), newTunnel); up || err != nil || time.Since(start) > time.Second {
		t.Errorf("up %v, err %v after %v; want a quiet end", up, err, time.Since(start))
	}
}
