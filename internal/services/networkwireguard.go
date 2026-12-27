package services

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	gnm "github.com/Wifx/gonetworkmanager/v2"
)

const (
	nmTypeVPN       = "vpn"
	nmTypeWireGuard = "wireguard"

	// tunnelMark is shared by every full tunnel. With a mark each, the
	// handshake of a new tunnel is routed into the old one and never answered.
	tunnelMark = uint32(0xca6c)
	familyIPv4 = int32(2)
	familyIPv6 = int32(10)
	// Routing rule actions, as the kernel numbers them.
	ruleToTable     = uint8(1)
	ruleUnreachable = uint8(7)
	// tunnelKeepalive is in seconds. Without one, a tunnel that comes up beside
	// another carries no traffic and never starts its handshake.
	tunnelKeepalive = uint32(25)
	// mainTable is the kernel's main routing table.
	mainTable = uint32(254)
	// tunnelDNSPriority is negative so that the tunnel's resolvers are the only
	// ones used while it is up.
	tunnelDNSPriority = int32(-50)
)

// tunnelResolvers are reached through the tunnel. They must not be resolvers
// the home connection also uses, because those have a route of their own on
// the wired link that would win over the tunnel.
var tunnelResolvers = []string{"9.9.9.9", "149.112.112.112"}

// WireGuardProfile is a tunnel to be saved in NetworkManager. It carries a
// private key, so it formats as its identity alone.
type WireGuardProfile struct {
	UUID, Name, Interface, Address, PrivateKey, PeerKey, Endpoint string
}

func (p WireGuardProfile) String() string   { return p.Name + " (" + p.UUID + ")" }
func (p WireGuardProfile) GoString() string { return p.String() }

// bypassRules keep traffic that sysc-vpn-bypass has marked off the tunnel. The
// marks are Mullvad's and Obscura's. Without these rules the encrypted packets
// of an excluded app are marked again and sent back into the tunnel, which
// then carries nothing else.
func bypassRules(family int32) []map[string]any {
	rule := func(priority, mark uint32) map[string]any {
		return map[string]any{
			"family": family, "action": ruleToTable, "priority": priority,
			"fwmark": mark, "fwmask": uint32(0xffffffff), "table": mainTable,
		}
	}
	return []map[string]any{rule(30000, 0x6d6f6c65), rule(30001, 0x6f627363)}
}

// ipv6BlockRules stop IPv6 from leaving by the home connection beside a tunnel
// that carries only IPv4. The local network, bypassed apps and the tunnel's own
// packets still pass. NetworkManager removes the rules with the tunnel.
func ipv6BlockRules() []map[string]any {
	return append(bypassRules(familyIPv6),
		map[string]any{"family": familyIPv6, "action": ruleToTable, "priority": uint32(31004),
			"table": mainTable, "suppress-prefixlength": int32(0)},
		map[string]any{"family": familyIPv6, "action": ruleUnreachable, "priority": uint32(31005),
			"fwmark": tunnelMark, "fwmask": uint32(0xffffffff), "invert": true})
}

// withRules adds rules to a profile's own, once each.
func withRules(existing any, add []map[string]any) []map[string]any {
	rules, _ := existing.([]map[string]any)
	kept := make([]map[string]any, 0, len(rules)+len(add))
	for _, rule := range rules {
		duplicate := slices.ContainsFunc(add, func(own map[string]any) bool {
			return rule["priority"] == own["priority"] && rule["fwmark"] == own["fwmark"]
		})
		if !duplicate {
			kept = append(kept, rule)
		}
	}
	return append(kept, add...)
}

func wireGuardSettings(p WireGuardProfile) gnm.ConnectionSettings {
	return gnm.ConnectionSettings{
		"connection": {
			"id": p.Name, "uuid": p.UUID, "type": nmTypeWireGuard,
			"interface-name": p.Interface, "autoconnect": false,
		},
		"wireguard": {
			"private-key": p.PrivateKey, "fwmark": tunnelMark,
			"peers": []map[string]any{{
				"public-key": p.PeerKey, "endpoint": p.Endpoint,
				"allowed-ips": []string{"0.0.0.0/0"}, "persistent-keepalive": tunnelKeepalive,
			}},
		},
		"ipv4": {
			"method":        "manual",
			"address-data":  []map[string]any{{"address": p.Address, "prefix": uint32(32)}},
			"dns-data":      tunnelResolvers,
			"dns-priority":  tunnelDNSPriority,
			"routing-rules": bypassRules(familyIPv4),
		},
		"ipv6": {"method": "disabled", "routing-rules": ipv6BlockRules()},
	}
}

// fullTunnel reports whether a profile takes the whole connection, rather than
// the route to one private network.
func fullTunnel(settings gnm.ConnectionSettings) bool {
	switch settings["connection"]["type"] {
	case nmTypeVPN:
		never, _ := settings["ipv4"]["never-default"].(bool)
		return !never
	case nmTypeWireGuard:
		return slices.ContainsFunc(allowedIPs(settings), func(prefix string) bool {
			return prefix == "0.0.0.0/0" || prefix == "::/0"
		})
	}
	return false
}

// allowedIPs is every prefix a WireGuard profile routes to its peers.
func allowedIPs(settings gnm.ConnectionSettings) (all []string) {
	peers, _ := settings["wireguard"]["peers"].([]map[string]any)
	for _, peer := range peers {
		allowed, _ := peer["allowed-ips"].([]string)
		all = append(all, allowed...)
	}
	return all
}

func privateNetworks(settings gnm.ConnectionSettings) string {
	if fullTunnel(settings) {
		return ""
	}
	return strings.Join(allowedIPs(settings), ", ")
}

// SaveWireGuard adds a profile, or replaces the one with the same UUID.
func (b *nmBackend) SaveWireGuard(p WireGuardProfile) error {
	if !validVPNUUID(p.UUID) {
		return errors.New("services: invalid VPN profile identity")
	}
	existing, err := b.vpnConnection(p.UUID)
	if err != nil {
		return err
	}
	if existing != nil {
		err = existing.Update(wireGuardSettings(p))
	} else {
		_, err = b.settings.AddConnection(wireGuardSettings(p))
	}
	if err != nil {
		return fmt.Errorf("services: save WireGuard profile: %w", err)
	}
	return nil
}

// PrepareTunnel gives a full WireGuard tunnel the mark, rules and metric it
// needs to come up beside another. The change is in memory only: the metric
// belongs to one connection attempt. Other profiles are left as they are.
//
// It writes the profile before activation. Reapplying settings to a running
// WireGuard device aborts NetworkManager 1.58.1.
func (b *nmBackend) PrepareTunnel(uuid string, metric int64) error {
	connection, err := b.vpnConnection(uuid)
	if err != nil {
		return err
	}
	if connection == nil {
		return errors.New("services: installed VPN profile not found")
	}
	settings, err := connection.GetSettings()
	if err != nil {
		return fmt.Errorf("services: read NetworkManager profile settings: %w", err)
	}
	if settings["connection"]["type"] != nmTypeWireGuard || !fullTunnel(settings) {
		return nil
	}
	// An update replaces the whole profile, and settings are read without
	// secrets, so the key has to be put back.
	secrets, err := connection.GetSecrets(nmTypeWireGuard)
	if err != nil {
		return fmt.Errorf("services: read WireGuard profile key: %w", err)
	}
	key, _ := secrets[nmTypeWireGuard]["private-key"].(string)
	if key == "" {
		return errors.New("services: WireGuard profile has no stored key")
	}
	next := make(gnm.ConnectionSettings, len(settings))
	for name, setting := range settings {
		next[name] = maps.Clone(setting)
	}
	for _, name := range []string{"ipv4", "ipv6"} {
		if next[name] == nil {
			next[name] = map[string]any{}
		}
		for _, legacy := range []string{"addresses", "routes", "dns"} {
			delete(next[name], legacy)
		}
	}
	next["wireguard"]["private-key"] = key
	next["wireguard"]["peers"] = preparedPeers(settings, secrets)
	next["wireguard"]["fwmark"] = tunnelMark
	next["ipv4"]["route-metric"] = metric
	next["ipv4"]["routing-rules"] = withRules(next["ipv4"]["routing-rules"], bypassRules(familyIPv4))
	if !slices.Contains(allowedIPs(settings), "::/0") {
		next["ipv6"]["routing-rules"] = withRules(next["ipv6"]["routing-rules"], ipv6BlockRules())
	}
	if err := connection.UpdateUnsaved(next); err != nil {
		return fmt.Errorf("services: prepare WireGuard profile: %w", err)
	}
	return nil
}

// preparedPeers returns a profile's peers with their preshared keys put back
// and a keepalive on each.
func preparedPeers(settings, secrets gnm.ConnectionSettings) []map[string]any {
	peers, _ := settings[nmTypeWireGuard]["peers"].([]map[string]any)
	stored, _ := secrets[nmTypeWireGuard]["peers"].([]map[string]any)
	next := make([]map[string]any, 0, len(peers))
	for _, peer := range peers {
		peer = maps.Clone(peer)
		for _, secret := range stored {
			if psk, ok := secret["preshared-key"]; ok && secret["public-key"] == peer["public-key"] {
				peer["preshared-key"] = psk
			}
		}
		if interval, _ := peer["persistent-keepalive"].(uint32); interval == 0 {
			peer["persistent-keepalive"] = tunnelKeepalive
		}
		next = append(next, peer)
	}
	return next
}

// activeVPNKind is the kind of an active connection, or 0 when it is not a
// VPN. NetworkManager's Vpn property is false for WireGuard, so the type
// decides.
func activeVPNKind(connection gnm.ActiveConnection) (VPNKind, error) {
	if isVPN, err := connection.GetPropertyVPN(); err != nil {
		return 0, fmt.Errorf("services: read active NetworkManager connection type: %w", err)
	} else if isVPN {
		return VPNPlugin, nil
	}
	kind, err := connection.GetPropertyType()
	if err != nil {
		return 0, fmt.Errorf("services: read active NetworkManager connection type: %w", err)
	}
	if kind == nmTypeWireGuard {
		return VPNWireGuard, nil
	}
	return 0, nil
}

// activeLink reads where an active connection attaches. Either may be empty
// while it is still coming up.
func activeLink(connection gnm.ActiveConnection) (iface, address string) {
	if devices, err := connection.GetPropertyDevices(); err == nil && len(devices) > 0 {
		iface, _ = devices[0].GetPropertyInterface()
	}
	if config, err := connection.GetPropertyIP4Config(); err == nil && config != nil {
		if addresses, err := config.GetPropertyAddressData(); err == nil && len(addresses) > 0 {
			address = addresses[0].Address
		}
	}
	return iface, address
}

func ownMark(settings gnm.ConnectionSettings) bool {
	mark, _ := settings[nmTypeWireGuard]["fwmark"].(uint32)
	return settings["connection"]["type"] == nmTypeWireGuard && fullTunnel(settings) && mark != tunnelMark
}
