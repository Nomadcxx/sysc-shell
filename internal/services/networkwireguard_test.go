package services

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	gnm "github.com/Wifx/gonetworkmanager/v2"
)

const (
	wgUUID    = "44444444-4444-4444-8444-444444444444"
	otherUUID = "55555555-5555-4555-8555-555555555555"
)

func wgPeers(allowed ...string) []map[string]any {
	return []map[string]any{{"public-key": "peer-key", "allowed-ips": allowed}}
}

func TestNMVPNProfilesIncludeWireGuard(t *testing.T) {
	got := nmVPNProfilesFromSettings([]gnm.ConnectionSettings{
		{"connection": {"id": "Amsterdam, NL", "uuid": wgUUID, "type": "wireguard"}, "ipv4": {"route-metric": int64(60)}},
		{"connection": {"id": "Office", "uuid": otherUUID, "type": "vpn"}},
		{"connection": {"id": "Wired", "uuid": "33333333-3333-4333-8333-333333333333", "type": "802-3-ethernet"}},
	}, nil)
	if len(got) != 2 {
		t.Fatalf("profiles = %+v, want the WireGuard and the VPN profile", got)
	}
	if got[0].Kind != VPNWireGuard || got[0].Metric != 60 || got[1].Kind != VPNPlugin || got[1].Metric != -1 {
		t.Fatalf("kinds and metrics = %+v", got)
	}
}

func TestNMFullTunnel(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings gnm.ConnectionSettings
		want     bool
	}{
		{"wireguard ipv4 default", gnm.ConnectionSettings{"connection": {"type": "wireguard"}, "wireguard": {"peers": wgPeers("0.0.0.0/0")}}, true},
		{"wireguard ipv6 default", gnm.ConnectionSettings{"connection": {"type": "wireguard"}, "wireguard": {"peers": wgPeers("10.0.0.0/8", "::/0")}}, true},
		{"wireguard private network", gnm.ConnectionSettings{"connection": {"type": "wireguard"}, "wireguard": {"peers": wgPeers("10.20.0.0/24")}}, false},
		{"wireguard without peers", gnm.ConnectionSettings{"connection": {"type": "wireguard"}}, false},
		{"vpn", gnm.ConnectionSettings{"connection": {"type": "vpn"}}, true},
		{"vpn never default", gnm.ConnectionSettings{"connection": {"type": "vpn"}, "ipv4": {"never-default": true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.settings["connection"]["uuid"] = wgUUID
			got := nmVPNProfilesFromSettings([]gnm.ConnectionSettings{tc.settings}, nil)
			if len(got) != 1 || got[0].FullTunnel != tc.want {
				t.Fatalf("profiles = %+v, want full tunnel %v", got, tc.want)
			}
		})
	}
}

// wgActive is an active WireGuard link as NetworkManager reports it: its Vpn
// property is false.
type wgActive struct {
	gnm.ActiveConnection
	kind, uuid string
	state      gnm.NmActiveConnectionState
}

func (a *wgActive) GetPropertyVPN() (bool, error)                          { return false, nil }
func (a *wgActive) GetPropertyType() (string, error)                       { return a.kind, nil }
func (a *wgActive) GetPropertyUUID() (string, error)                       { return a.uuid, nil }
func (a *wgActive) GetPropertyDevices() ([]gnm.Device, error)              { return []gnm.Device{wgDevice{}}, nil }
func (a *wgActive) GetPropertyIP4Config() (gnm.IP4Config, error)           { return wgIP4{}, nil }
func (a *wgActive) GetPropertyState() (gnm.NmActiveConnectionState, error) { return a.state, nil }

type wgDevice struct{ gnm.Device }

func (wgDevice) GetPropertyInterface() (string, error) { return "pv-ams-030", nil }

type wgIP4 struct{ gnm.IP4Config }

func (wgIP4) GetPropertyAddressData() ([]gnm.IP4AddressData, error) {
	return []gnm.IP4AddressData{{Address: "100.64.12.7", Prefix: 32}}, nil
}

type wgManager struct {
	gnm.NetworkManager
	active      []gnm.ActiveConnection
	deactivated []gnm.ActiveConnection
}

func (m *wgManager) GetPropertyActiveConnections() ([]gnm.ActiveConnection, error) {
	return m.active, nil
}
func (m *wgManager) DeactivateConnection(c gnm.ActiveConnection) error {
	m.deactivated = append(m.deactivated, c)
	return nil
}

// wgSettings and wgConnection record what would be written to NetworkManager.
type wgSettings struct {
	gnm.Settings
	connections []gnm.Connection
	added       []gnm.ConnectionSettings
}

func (s *wgSettings) ListConnections() ([]gnm.Connection, error) { return s.connections, nil }
func (s *wgSettings) AddConnection(c gnm.ConnectionSettings) (gnm.Connection, error) {
	s.added = append(s.added, c)
	return nil, nil
}

type wgConnection struct {
	gnm.Connection
	settings gnm.ConnectionSettings
	key      string
	peerKeys []map[string]any // what GetSecrets returns for each peer
	saved    []gnm.ConnectionSettings
	unsaved  []gnm.ConnectionSettings
}

func (c *wgConnection) GetSettings() (gnm.ConnectionSettings, error) { return c.settings, nil }
func (c *wgConnection) GetSecrets(name string) (gnm.ConnectionSettings, error) {
	secrets := map[string]any{"private-key": c.key}
	if c.peerKeys != nil {
		secrets["peers"] = c.peerKeys
	}
	return gnm.ConnectionSettings{name: secrets}, nil
}
func (c *wgConnection) Update(s gnm.ConnectionSettings) error {
	c.saved = append(c.saved, s)
	return nil
}
func (c *wgConnection) UpdateUnsaved(s gnm.ConnectionSettings) error {
	c.unsaved = append(c.unsaved, s)
	return nil
}

func TestNMWireGuardStateIgnoresVpnProperty(t *testing.T) {
	link := &wgActive{kind: "wireguard", uuid: wgUUID, state: gnm.NmActiveConnectionStateActivated}
	wired := &wgActive{kind: "802-3-ethernet", uuid: otherUUID, state: gnm.NmActiveConnectionStateActivated}
	manager := &wgManager{active: []gnm.ActiveConnection{wired, link}}
	b := &nmBackend{nm: manager, settings: &wgSettings{connections: []gnm.Connection{
		&wgConnection{settings: gnm.ConnectionSettings{"connection": {"id": "Amsterdam, NL", "uuid": wgUUID, "type": "wireguard"}}},
	}}}
	got, err := b.VPNProfiles()
	if err != nil {
		t.Fatal(err)
	}
	// An interface that is up does not show that the server answered.
	if len(got) != 1 || got[0].Status != VPNConnecting || got[0].Interface != "pv-ams-030" || got[0].Address != "100.64.12.7" {
		t.Fatalf("profiles = %+v, want one connecting tunnel with its interface and address", got)
	}
	if err := b.DisconnectVPN(wgUUID); err != nil {
		t.Fatal(err)
	}
	if len(manager.deactivated) != 1 || manager.deactivated[0] != gnm.ActiveConnection(link) {
		t.Fatalf("deactivated = %v, want the tunnel alone", manager.deactivated)
	}
	if err := b.DisconnectVPN(otherUUID); err == nil {
		t.Fatal("disconnected a wired connection as though it were a VPN")
	}
}

var testWG = WireGuardProfile{
	UUID: wgUUID, Name: "Amsterdam, NL", Interface: "pv-ams-030", Address: "100.64.12.7",
	PrivateKey: "private-key-value", PeerKey: "peer-key-value", Endpoint: "192.0.2.10:51820",
}

func wantBypassRules(t *testing.T, got any) {
	t.Helper()
	rules, _ := got.([]map[string]any)
	want := []map[string]any{
		{"family": int32(2), "action": uint8(1), "priority": uint32(30000), "fwmark": uint32(0x6d6f6c65), "fwmask": uint32(0xffffffff), "table": uint32(254)},
		{"family": int32(2), "action": uint8(1), "priority": uint32(30001), "fwmark": uint32(0x6f627363), "fwmask": uint32(0xffffffff), "table": uint32(254)},
	}
	if len(rules) < 2 || !reflect.DeepEqual(rules[len(rules)-2:], want) {
		t.Fatalf("routing rules = %v, want them to end with %v", rules, want)
	}
}

func TestWireGuardSettings(t *testing.T) {
	s := wireGuardSettings(testWG)
	if c := s["connection"]; c["autoconnect"] != false || c["type"] != "wireguard" || c["uuid"] != wgUUID || c["interface-name"] != "pv-ams-030" {
		t.Fatalf("connection = %v", c)
	}
	if s["wireguard"]["fwmark"] != uint32(0xca6c) || s["wireguard"]["private-key"] != testWG.PrivateKey {
		t.Fatal("wireguard setting lacks the shared mark or the key")
	}
	peer := s["wireguard"]["peers"].([]map[string]any)[0]
	if peer["persistent-keepalive"] != uint32(25) || peer["endpoint"] != testWG.Endpoint || !reflect.DeepEqual(peer["allowed-ips"], []string{"0.0.0.0/0"}) {
		t.Fatalf("peer = %v", peer)
	}
	if got := s["ipv4"]["address-data"]; !reflect.DeepEqual(got, []map[string]any{{"address": "100.64.12.7", "prefix": uint32(32)}}) {
		t.Fatalf("address = %v", got)
	}
	// A negative priority makes these the only resolvers while the tunnel is
	// up, so lookups cannot leave by the home connection.
	if s["ipv4"]["dns-priority"] != int32(-50) || !reflect.DeepEqual(s["ipv4"]["dns-data"], []string{"9.9.9.9", "149.112.112.112"}) {
		t.Fatalf("dns = %v priority %v", s["ipv4"]["dns-data"], s["ipv4"]["dns-priority"])
	}
	if s["ipv6"]["method"] != "disabled" {
		t.Fatalf("ipv6 = %v", s["ipv6"])
	}
	wantBypassRules(t, s["ipv4"]["routing-rules"])
}

func TestSaveWireGuardAddsThenReplacesByUUID(t *testing.T) {
	settings := &wgSettings{}
	b := &nmBackend{settings: settings}
	if err := b.SaveWireGuard(testWG); err != nil {
		t.Fatal(err)
	}
	if len(settings.added) != 1 {
		t.Fatalf("added %d profiles, want 1", len(settings.added))
	}
	existing := &wgConnection{settings: gnm.ConnectionSettings{"connection": {"uuid": wgUUID, "type": "wireguard"}}}
	settings.connections = []gnm.Connection{existing}
	if err := b.SaveWireGuard(testWG); err != nil {
		t.Fatal(err)
	}
	if len(settings.added) != 1 || len(existing.saved) != 1 {
		t.Fatalf("added %d, replaced %d; want the saved profile replaced", len(settings.added), len(existing.saved))
	}
}

func TestPrepareTunnelKeepsKey(t *testing.T) {
	own := map[string]any{"priority": uint32(100), "table": uint32(7)}
	stale := bypassRules(familyIPv4)[0]
	c := &wgConnection{key: "private-key-value", settings: gnm.ConnectionSettings{
		"connection": {"uuid": wgUUID, "type": "wireguard"},
		"wireguard":  {"peers": wgPeers("0.0.0.0/0")},
		"ipv4": {"dns-data": []string{"10.0.0.53"}, "dns": []uint32{1}, "addresses": [][]uint32{}, "routes": [][]uint32{},
			"routing-rules": []map[string]any{own, stale}},
		"ipv6": {"method": "disabled", "addresses": []any{}, "routes": []any{}},
	}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{c}}}
	if err := b.PrepareTunnel(wgUUID, 60); err != nil {
		t.Fatal(err)
	}
	if len(c.unsaved) != 1 || len(c.saved) != 0 {
		t.Fatalf("updates: unsaved %d saved %d, want one in-memory update", len(c.unsaved), len(c.saved))
	}
	got := c.unsaved[0]
	if got["wireguard"]["private-key"] != "private-key-value" || got["wireguard"]["fwmark"] != uint32(0xca6c) {
		t.Fatal("the update dropped the private key or the mark")
	}
	if got["ipv4"]["route-metric"] != int64(60) || !reflect.DeepEqual(got["ipv4"]["dns-data"], []string{"10.0.0.53"}) {
		t.Fatalf("ipv4 = %v", got["ipv4"])
	}
	// The legacy forms do not survive a round trip through the binding.
	for _, key := range []string{"addresses", "routes", "dns"} {
		if _, ok := got["ipv4"][key]; ok {
			t.Errorf("ipv4 still carries legacy %q", key)
		}
		if _, ok := got["ipv6"][key]; ok {
			t.Errorf("ipv6 still carries legacy %q", key)
		}
	}
	rules := got["ipv4"]["routing-rules"].([]map[string]any)
	if len(rules) != 3 || !reflect.DeepEqual(rules[0], own) {
		t.Fatalf("rules = %v, want the profile's own rule and one copy of each bypass rule", rules)
	}
	wantBypassRules(t, rules)
}

func TestPrepareTunnelLeavesOtherProfilesAlone(t *testing.T) {
	split := &wgConnection{settings: gnm.ConnectionSettings{"connection": {"uuid": wgUUID, "type": "wireguard"}, "wireguard": {"peers": wgPeers("10.20.0.0/24")}}}
	plugin := &wgConnection{settings: gnm.ConnectionSettings{"connection": {"uuid": otherUUID, "type": "vpn"}}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{split, plugin}}}
	for _, uuid := range []string{wgUUID, otherUUID} {
		if err := b.PrepareTunnel(uuid, 50); err != nil {
			t.Fatal(err)
		}
	}
	if len(split.unsaved)+len(plugin.unsaved) != 0 {
		t.Fatal("rewrote a private network or a plugin VPN profile")
	}
	if err := b.PrepareTunnel("66666666-6666-4666-8666-666666666666", 50); err == nil {
		t.Fatal("prepared a profile that does not exist")
	}
}

func TestPrepareTunnelRefusesToDropAMissingKey(t *testing.T) {
	c := &wgConnection{settings: gnm.ConnectionSettings{"connection": {"uuid": wgUUID, "type": "wireguard"}, "wireguard": {"peers": wgPeers("0.0.0.0/0")}}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{c}}}
	if err := b.PrepareTunnel(wgUUID, 50); err == nil || len(c.unsaved) != 0 {
		t.Fatalf("err = %v, updates = %d; an unreadable key must not be overwritten", err, len(c.unsaved))
	}
}

func TestWireGuardProfileHidesKey(t *testing.T) {
	if got := fmt.Sprintf("%v %+v %#v %v", testWG, testWG, testWG, &testWG); strings.Contains(got, "key-value") {
		t.Fatal("formatting the profile printed a key")
	}
}

func TestPrivateNetworks(t *testing.T) {
	profile := func(prefixes ...string) gnm.ConnectionSettings {
		return gnm.ConnectionSettings{"connection": {"type": nmTypeWireGuard},
			"wireguard": {"peers": []map[string]any{{"allowed-ips": prefixes}}}}
	}
	if got := privateNetworks(profile("10.20.0.0/24", "10.30.0.0/24")); got != "10.20.0.0/24, 10.30.0.0/24" {
		t.Errorf("private tunnel networks = %q", got)
	}
	if got := privateNetworks(profile("0.0.0.0/0", "10.20.0.0/24")); got != "" {
		t.Errorf("full tunnel networks = %q", got)
	}
}

// wantIPv6Block checks that a tunnel without IPv6 stops IPv6 from leaving by
// the home connection, apart from the local network, bypassed apps and the
// tunnel's own packets.
func wantIPv6Block(t *testing.T, got any) {
	t.Helper()
	rules, _ := got.([]map[string]any)
	all := uint32(0xffffffff)
	want := []map[string]any{
		{"family": int32(10), "action": uint8(1), "priority": uint32(30000), "fwmark": uint32(0x6d6f6c65), "fwmask": all, "table": uint32(254)},
		{"family": int32(10), "action": uint8(1), "priority": uint32(30001), "fwmark": uint32(0x6f627363), "fwmask": all, "table": uint32(254)},
		{"family": int32(10), "action": uint8(1), "priority": uint32(31004), "table": uint32(254), "suppress-prefixlength": int32(0)},
		{"family": int32(10), "action": uint8(7), "priority": uint32(31005), "fwmark": uint32(0xca6c), "fwmask": all, "invert": true},
	}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("ipv6 rules = %v, want %v", rules, want)
	}
}

func TestTunnelWithoutIPv6BlocksIt(t *testing.T) {
	wantIPv6Block(t, wireGuardSettings(testWG)["ipv6"]["routing-rules"])

	prepared := func(ipv6 map[string]any, prefixes ...string) map[string]any {
		c := &wgConnection{key: "k", settings: gnm.ConnectionSettings{
			"connection": {"uuid": wgUUID, "type": "wireguard"}, "wireguard": {"peers": wgPeers(prefixes...)}, "ipv6": ipv6}}
		b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{c}}}
		if err := b.PrepareTunnel(wgUUID, 50); err != nil {
			t.Fatal(err)
		}
		return c.unsaved[0]["ipv6"]
	}
	first := prepared(map[string]any{"method": "disabled"}, "0.0.0.0/0")
	wantIPv6Block(t, first["routing-rules"])
	wantIPv6Block(t, prepared(first, "0.0.0.0/0")["routing-rules"]) // not added twice
	if got := prepared(map[string]any{"method": "manual"}, "0.0.0.0/0", "::/0")["routing-rules"]; got != nil {
		t.Fatalf("a tunnel that carries IPv6 blocks it: %v", got)
	}
}

func TestPrepareTunnelKeepsPeerSecretsAndAddsAKeepalive(t *testing.T) {
	c := &wgConnection{key: "k", peerKeys: []map[string]any{{"public-key": "B", "preshared-key": "psk-b"}},
		settings: gnm.ConnectionSettings{"connection": {"uuid": wgUUID, "type": "wireguard"},
			"wireguard": {"peers": []map[string]any{
				{"public-key": "A", "allowed-ips": []string{"10.0.0.0/8"}, "persistent-keepalive": uint32(15)},
				{"public-key": "B", "allowed-ips": []string{"0.0.0.0/0"}},
			}}}}
	b := &nmBackend{settings: &wgSettings{connections: []gnm.Connection{c}}}
	if err := b.PrepareTunnel(wgUUID, 50); err != nil {
		t.Fatal(err)
	}
	peers := c.unsaved[0]["wireguard"]["peers"].([]map[string]any)
	if peers[1]["preshared-key"] != "psk-b" || peers[0]["preshared-key"] != nil {
		t.Error("the update lost a peer's preshared key, or gave it to another peer")
	}
	// Without a keepalive a tunnel beside another never starts its handshake.
	if peers[0]["persistent-keepalive"] != uint32(15) || peers[1]["persistent-keepalive"] != uint32(25) {
		t.Errorf("keepalives = %v, %v; want 15 kept and 25 added", peers[0]["persistent-keepalive"], peers[1]["persistent-keepalive"])
	}
}

func TestNMOwnMark(t *testing.T) {
	for name, tc := range map[string]struct {
		mark   any
		prefix string
		want   bool
	}{
		"automatic": {nil, "0.0.0.0/0", true}, "other": {uint32(7), "0.0.0.0/0", true},
		"shared": {uint32(0xca6c), "0.0.0.0/0", false}, "private network": {nil, "10.0.0.0/8", false},
	} {
		wg := map[string]any{"peers": wgPeers(tc.prefix)}
		if tc.mark != nil {
			wg["fwmark"] = tc.mark
		}
		if got := ownMark(gnm.ConnectionSettings{"connection": {"type": "wireguard"}, "wireguard": wg}); got != tc.want {
			t.Errorf("%s: own mark = %v, want %v", name, got, tc.want)
		}
	}
}
