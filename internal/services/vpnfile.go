package services

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gnm "github.com/Wifx/gonetworkmanager/v2"
)

var (
	ErrNotVPNFile     = errors.New("services: not a WireGuard or OpenVPN file")
	ErrVPNFileDamaged = errors.New("services: the VPN file is incomplete or not supported")
	ErrNoOpenVPN      = errors.New("services: NetworkManager has no OpenVPN support installed")
)

// maxVPNFileBytes leaves room for the certificates an OpenVPN file can hold.
const maxVPNFileBytes = 256 << 10

// VPNFile is a VPN from a file the user chose, checked but not saved. It holds
// keys, so it formats as its name alone.
type VPNFile struct {
	Name string
	// LeftOut says that the file asks to run commands. They never are.
	LeftOut bool
	// NeedsLogin says that the server wants a username and a password.
	NeedsLogin bool

	settings gnm.ConnectionSettings // WireGuard
	path     string                 // OpenVPN: NetworkManager's importer reads it
}

func (f VPNFile) String() string   { return f.Name }
func (f VPNFile) GoString() string { return f.Name }

// VPNLogin is stored by NetworkManager with the connection.
type VPNLogin struct{ Username, Password string }

func (VPNLogin) String() string   { return "VPN login" }
func (VPNLogin) GoString() string { return "VPN login" }

// ReadVPNFile reads a WireGuard .conf or an OpenVPN .ovpn file. Its errors name
// a setting at most, never what the file says.
func ReadVPNFile(path string) (VPNFile, error) {
	extension := strings.ToLower(filepath.Ext(path))
	if extension != ".conf" && extension != ".ovpn" {
		return VPNFile{}, ErrNotVPNFile
	}
	info, err := os.Stat(path)
	if err != nil {
		return VPNFile{}, err
	}
	if !info.Mode().IsRegular() {
		return VPNFile{}, ErrNotVPNFile
	}
	file, err := os.Open(path)
	if err != nil {
		return VPNFile{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxVPNFileBytes+1))
	if err != nil {
		return VPNFile{}, err
	}
	if len(raw) > maxVPNFileBytes {
		return VPNFile{}, ErrNotVPNFile
	}
	f := VPNFile{Name: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))}
	body := strings.TrimPrefix(string(raw), "\ufeff")
	if extension == ".conf" && strings.Contains(strings.ToLower(body), "[interface]") {
		f.settings, f.LeftOut, err = parseWireGuard(body, f.Name)
		return f, err
	}
	return readOpenVPN(f, path, body)
}

func readOpenVPN(f VPNFile, path, body string) (VPNFile, error) {
	remote := false
	for line := range strings.Lines(body) {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "remote", "<connection>":
			remote = true
		case "auth-user-pass":
			// Even with a file named after it: NetworkManager does not read it.
			f.NeedsLogin = true
		case "up", "down", "route-up", "route-pre-down", "ipchange", "tls-verify", "plugin":
			f.LeftOut = true
		}
	}
	if !remote {
		return VPNFile{}, ErrNotVPNFile
	}
	f.path = path
	return f, nil
}

func damaged(setting string) error { return fmt.Errorf("%w: %s", ErrVPNFileDamaged, setting) }

// wgParser collects the two address families apart, as NetworkManager does.
type wgParser struct {
	wireguard        map[string]any
	peers            []map[string]any
	address4         []map[string]any
	address6         []map[string]any
	dns4, dns6, find []string
	leftOut          bool
}

func parseWireGuard(body, name string) (gnm.ConnectionSettings, bool, error) {
	p := wgParser{wireguard: map[string]any{}}
	section := ""
	for line := range strings.Lines(body) {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		if line == "" || line[0] == ';' {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(line)
			switch section {
			case "[interface]":
			case "[peer]":
				p.peers = append(p.peers, map[string]any{})
			default:
				return nil, false, damaged("unknown section")
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if !ok || section == "" {
			return nil, false, damaged("unreadable line")
		}
		read := p.readInterface
		if section == "[peer]" {
			read = p.readPeer
		}
		if !read(key, value) {
			// A key is a setting's name. Anything else on the left could be
			// part of a secret.
			if !regexp.MustCompile(`^[a-z0-9]{1,24}$`).MatchString(key) {
				key = "unreadable line"
			}
			return nil, false, damaged(key)
		}
	}
	settings, err := p.settings(name)
	return settings, p.leftOut, err
}

func (p *wgParser) readInterface(key, value string) bool {
	switch key {
	case "privatekey":
		p.wireguard["private-key"], p.wireguard["private-key-flags"] = value, uint32(0)
		return validWireGuardKey(value)
	case "address":
		for _, item := range listItems(value) {
			prefix, ok := parsePrefix(item)
			if !ok {
				return false
			}
			entry := map[string]any{"address": prefix.Addr().String(), "prefix": uint32(prefix.Bits())}
			if prefix.Addr().Is4() {
				p.address4 = append(p.address4, entry)
			} else {
				p.address6 = append(p.address6, entry)
			}
		}
	case "dns":
		for _, item := range listItems(value) {
			address, err := netip.ParseAddr(item)
			switch {
			case err != nil:
				p.find = append(p.find, item)
			case address.Is4():
				p.dns4 = append(p.dns4, item)
			default:
				p.dns6 = append(p.dns6, item)
			}
		}
	case "mtu", "listenport":
		n, err := strconv.ParseUint(value, 10, 16)
		p.wireguard[map[string]string{"mtu": "mtu", "listenport": "listen-port"}[key]] = uint32(n)
		return err == nil
	case "preup", "postup", "predown", "postdown":
		p.leftOut = true
	case "table":
		// Another table, or none, leaves the routing to the user's own commands,
		// and those are not run.
		return strings.EqualFold(value, "auto")
	case "fwmark", "saveconfig": // NetworkManager decides these itself
	default:
		return false
	}
	return true
}

func (p *wgParser) readPeer(key, value string) bool {
	peer := p.peers[len(p.peers)-1]
	switch key {
	case "publickey":
		peer["public-key"] = value
		return validWireGuardKey(value)
	case "presharedkey":
		peer["preshared-key"], peer["preshared-key-flags"] = value, uint32(0)
		return validWireGuardKey(value)
	case "allowedips":
		allowed, _ := peer["allowed-ips"].([]string)
		for _, item := range listItems(value) {
			prefix, ok := parsePrefix(item)
			if !ok {
				return false
			}
			allowed = append(allowed, prefix.Masked().String())
		}
		peer["allowed-ips"] = allowed
	case "endpoint":
		host, port, err := net.SplitHostPort(value)
		number, bad := strconv.ParseUint(port, 10, 16)
		if err != nil || bad != nil || host == "" || number == 0 {
			return false
		}
		peer["endpoint"] = value
	case "persistentkeepalive":
		if strings.EqualFold(value, "off") {
			return true
		}
		n, err := strconv.ParseUint(value, 10, 16)
		peer["persistent-keepalive"] = uint32(n)
		return err == nil
	default:
		return false
	}
	return true
}

func (p *wgParser) settings(name string) (gnm.ConnectionSettings, error) {
	switch {
	case p.wireguard["private-key"] == nil:
		return nil, damaged("privatekey")
	case len(p.address4)+len(p.address6) == 0:
		return nil, damaged("address")
	case len(p.peers) == 0:
		return nil, damaged("peer")
	}
	for _, peer := range p.peers {
		if peer["public-key"] == nil {
			return nil, damaged("publickey")
		}
		// A route for a family without an address carries nothing. Left in, it
		// would say that the tunnel covers IPv6, and stop the shell blocking it.
		allowed, _ := peer["allowed-ips"].([]string)
		var kept []string
		for _, prefix := range allowed {
			if six := strings.Contains(prefix, ":"); six && len(p.address6) > 0 || !six && len(p.address4) > 0 {
				kept = append(kept, prefix)
			}
		}
		peer["allowed-ips"] = joinDefault(joinDefault(kept, "0.0.0.0/1", "128.0.0.0/1", "0.0.0.0/0"), "::/1", "8000::/1", "::/0")
	}
	p.wireguard["peers"] = p.peers
	uuid := newVPNUUID()
	settings := gnm.ConnectionSettings{
		"connection": {"id": name, "uuid": uuid, "type": nmTypeWireGuard, "interface-name": "wg-" + uuid[:8], "autoconnect": false},
		"wireguard":  p.wireguard,
		"ipv4":       {"method": "disabled"},
		"ipv6":       {"method": "disabled"},
	}
	full := fullTunnel(settings)
	for family, own := range map[string]struct {
		addresses []map[string]any
		dns       []string
	}{"ipv4": {p.address4, p.dns4}, "ipv6": {p.address6, p.dns6}} {
		if len(own.addresses) == 0 {
			continue
		}
		s := settings[family]
		s["method"], s["address-data"] = "manual", own.addresses
		if len(own.dns) > 0 {
			s["dns-data"] = own.dns
			if full {
				s["dns-priority"] = tunnelDNSPriority
			}
		}
		if len(p.find) > 0 {
			s["dns-search"] = p.find
		}
	}
	return settings, nil
}

// joinDefault turns a default route written as two halves back into one, which
// is how the rest of the shell knows a tunnel that takes everything.
func joinDefault(prefixes []string, low, high, whole string) []string {
	if !slices.Contains(prefixes, low) || !slices.Contains(prefixes, high) {
		return prefixes
	}
	rest := slices.DeleteFunc(slices.Clone(prefixes), func(p string) bool { return p == low || p == high || p == whole })
	return append(rest, whole)
}

func listItems(value string) (items []string) {
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// parsePrefix reads an address with or without a prefix length.
func parsePrefix(value string) (netip.Prefix, bool) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix, true
	}
	address, err := netip.ParseAddr(value)
	if err != nil || address.Zone() != "" {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(address, address.BitLen()), true
}

func validWireGuardKey(value string) bool {
	raw, err := base64.StdEncoding.DecodeString(value)
	return err == nil && len(raw) == 32
}

func newVPNUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails: the program stops instead
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// AddVPN saves a VPN from a file. It does not connect.
func (n *Network) AddVPN(ctx context.Context, f VPNFile, login VPNLogin) error {
	if err := n.be.AddVPN(ctx, f, login); err != nil {
		return err
	}
	return n.RefreshVPNProfiles()
}

// RemoveVPN deletes a saved VPN, which also turns it off.
func (n *Network) RemoveVPN(uuid string) error {
	if err := n.be.RemoveVPN(uuid); err != nil {
		return err
	}
	if n.LastVPN() == uuid {
		n.setLastVPN("")
	}
	return n.RefreshVPNProfiles()
}

func (b *nmBackend) AddVPN(ctx context.Context, f VPNFile, login VPNLogin) error {
	if f.settings != nil {
		settings := maps.Clone(f.settings)
		settings["connection"] = maps.Clone(settings["connection"])
		settings["connection"]["id"] = f.Name
		if _, err := b.settings.AddConnection(settings); err != nil {
			return fmt.Errorf("services: save VPN: %w", err)
		}
		return nil
	}
	run := b.importOpenVPN
	if run == nil {
		run = importOpenVPN
	}
	uuid, err := run(ctx, f.path)
	if err != nil {
		return err
	}
	connection, err := b.vpnConnection(uuid)
	if err != nil {
		return err
	}
	if connection == nil {
		return errors.New("services: the imported VPN is missing")
	}
	return b.finishOpenVPN(connection, f, login)
}

// finishOpenVPN completes an imported profile, or deletes it: half of one
// would sit in the list without its login.
func (b *nmBackend) finishOpenVPN(connection gnm.Connection, f VPNFile, login VPNLogin) error {
	settings, err := connection.GetSettings()
	if err != nil {
		return errors.Join(fmt.Errorf("services: read imported VPN: %w", err), connection.Delete())
	}
	for _, family := range []string{"ipv4", "ipv6"} {
		if settings[family] == nil {
			settings[family] = map[string]any{"method": "auto"}
		}
		for _, legacy := range []string{"addresses", "routes", "dns"} {
			delete(settings[family], legacy)
		}
	}
	settings["connection"]["id"], settings["connection"]["autoconnect"] = f.Name, false
	if fullTunnel(settings) {
		// The file does not say whether the server gives out IPv6, and most do
		// not. Blocked, programs use IPv4 inside the tunnel.
		settings["ipv6"]["routing-rules"] = withRules(settings["ipv6"]["routing-rules"], ipv6BlockRules())
	}
	if f.NeedsLogin {
		old, _ := settings[nmTypeVPN]["data"].(map[string]string)
		data := maps.Clone(old)
		if data == nil {
			data = map[string]string{}
		}
		data["username"], data["password-flags"] = login.Username, "0"
		settings[nmTypeVPN]["data"] = data
		settings[nmTypeVPN]["secrets"] = map[string]string{"password": login.Password}
	}
	if err := connection.Update(settings); err != nil {
		return errors.Join(fmt.Errorf("services: save VPN: %w", err), connection.Delete())
	}
	return nil
}

func (b *nmBackend) RemoveVPN(uuid string) error {
	connection, err := b.vpnConnection(uuid)
	if err != nil {
		return err
	}
	if connection == nil {
		return errors.New("services: installed VPN profile not found")
	}
	if err := connection.Delete(); err != nil {
		return fmt.Errorf("services: remove VPN: %w", err)
	}
	return nil
}

// importOpenVPN has NetworkManager's own importer read the file: the format is
// its add-on's to know.
func importOpenVPN(ctx context.Context, path string) (string, error) {
	installed := false
	for _, dir := range []string{"/usr/lib/NetworkManager/VPN", "/etc/NetworkManager/VPN"} {
		_, err := os.Stat(filepath.Join(dir, "nm-openvpn-service.name"))
		installed = installed || err == nil
	}
	if !installed {
		return "", ErrNoOpenVPN
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nmcli", "connection", "import", "type", "openvpn", "file", path)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	uuid := importedUUID(string(out))
	if err != nil || uuid == "" {
		return "", ErrVPNFileDamaged
	}
	return uuid, nil
}

var uuidPattern = regexp.MustCompile(`\(([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\)`)

// importedUUID finds the new profile in what nmcli says.
func importedUUID(output string) string {
	// The last one: the name before it comes from the file, and can hold
	// another profile's.
	matches := uuidPattern.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1][1]
}
