package services

import (
	"context"
	"fmt"
	"time"

	gnm "github.com/Wifx/gonetworkmanager/v2"
)

const networkActivationTimeout = 2 * time.Minute
const networkActivationReasonGracePeriod = 100 * time.Millisecond

// nmBackend is the only production implementation of backend. It wraps the
// pinned gonetworkmanager binding; nothing above it knows that D-Bus exists.
type nmBackend struct {
	nm       gnm.NetworkManager
	settings gnm.Settings
	// importOpenVPN is replaced by tests: the real one runs nmcli.
	importOpenVPN func(ctx context.Context, path string) (uuid string, err error)
}

func newNMBackend() (backend, error) {
	nm, err := gnm.NewNetworkManager()
	if err != nil {
		return nil, fmt.Errorf("services: network manager: %w", err)
	}
	// The binding only connects to the bus and names an object, which succeeds
	// on any machine with a system bus. Reading a property proves the daemon
	// answers, so a machine without it falls through to the next tier.
	if _, err := nm.GetPropertyVersion(); err != nil {
		return nil, fmt.Errorf("services: network manager does not answer: %w", err)
	}
	set, err := gnm.NewSettings()
	if err != nil {
		return nil, fmt.Errorf("services: network settings: %w", err)
	}
	return &nmBackend{nm: nm, settings: set}, nil
}

func (b *nmBackend) Close() error { return nil }

// devices picks the first Wi-Fi and the first wired device. A machine with two
// of either is not a case this shell distinguishes.
func (b *nmBackend) devices() (wifi, wired gnm.Device) {
	devs, err := b.nm.GetDevices()
	if err != nil {
		return nil, nil
	}
	for _, d := range devs {
		t, err := d.GetPropertyDeviceType()
		if err != nil {
			continue
		}
		switch t {
		case gnm.NmDeviceTypeWifi:
			if wifi == nil {
				wifi = d
			}
		case gnm.NmDeviceTypeEthernet:
			if wired == nil {
				wired = d
			}
		}
	}
	return wifi, wired
}

// State prefers an activated wired link over Wi-Fi, which is what the machine
// is actually routing over when both are up.
func (b *nmBackend) State() (NetworkState, error) {
	st := NetworkState{Kind: ConnUnknown, Tier: TierNM}
	if en, err := b.nm.GetPropertyWirelessEnabled(); err == nil {
		st.WirelessEnabled = en
	}

	wifi, wired := b.devices()

	if wired != nil && deviceActivated(wired) {
		st.Kind = ConnWired
		st.Connected = true
		st.Interface, _ = wired.GetPropertyInterface()
		st.IPv4 = deviceIPv4(wired)
		return st, nil
	}

	if wifi != nil {
		st.Interface, _ = wifi.GetPropertyInterface()
		if deviceActivated(wifi) {
			st.Kind = ConnWireless
			st.Connected = true
			st.IPv4 = deviceIPv4(wifi)
			if ap := activeAccessPoint(wifi); ap != nil {
				st.SSID, _ = ap.GetPropertySSID()
				st.Strength, _ = ap.GetPropertyStrength()
			}
			return st, nil
		}
		// An active connection on a device that is not yet activated is the
		// activating case. Deriving it this way avoids depending on the
		// activation-state enum's spelling.
		if ac, err := wifi.GetPropertyActiveConnection(); err == nil && ac != nil {
			st.Kind = ConnWireless
			st.Resolving = true
			return st, nil
		}
	}

	if st.Kind == ConnUnknown {
		st.Kind = ConnNone
	}
	return st, nil
}

func (b *nmBackend) AccessPoints() ([]AccessPoint, error) {
	wifi, _ := b.devices()
	if wifi == nil {
		return nil, nil
	}
	w, err := gnm.NewDeviceWireless(wifi.GetPath())
	if err != nil {
		return nil, fmt.Errorf("services: wireless device: %w", err)
	}
	found, err := w.GetAllAccessPoints()
	if err != nil {
		return nil, fmt.Errorf("services: access points: %w", err)
	}

	saved := b.savedSSIDs()
	activeSSID := ""
	if ap := activeAccessPoint(wifi); ap != nil {
		activeSSID, _ = ap.GetPropertySSID()
	}

	out := make([]AccessPoint, 0, len(found))
	seen := make(map[string]struct{}, len(found))
	for _, ap := range found {
		ssid, err := ap.GetPropertySSID()
		if err != nil || ssid == "" {
			continue // a hidden network has no name to show
		}
		if _, dup := seen[ssid]; dup {
			continue // one row per name, not one per radio
		}
		seen[ssid] = struct{}{}

		strength, _ := ap.GetPropertyStrength()
		rsn, _ := ap.GetPropertyRSNFlags()
		wpa, _ := ap.GetPropertyWPAFlags()

		out = append(out, AccessPoint{
			DevicePath: string(wifi.GetPath()),
			SSID:       ssid,
			Strength:   strength,
			Secured:    rsn != uint32(gnm.Nm80211APSecNone) || wpa != uint32(gnm.Nm80211APSecNone),
			Active:     activeSSID != "" && ssid == activeSSID,
			Saved:      saved[ssid],
		})
	}
	return out, nil
}

func (b *nmBackend) Scan() error {
	wifi, _ := b.devices()
	if wifi == nil {
		return fmt.Errorf("services: no wireless device")
	}
	w, err := gnm.NewDeviceWireless(wifi.GetPath())
	if err != nil {
		return fmt.Errorf("services: wireless device: %w", err)
	}
	return w.RequestScan()
}

func (b *nmBackend) SetWirelessEnabled(on bool) error {
	return b.nm.SetPropertyWirelessEnabled(on)
}

// Activate connects to ap. A saved profile is activated directly; an unsaved
// one is added and activated, which is what makes NetworkManager ask a
// registered secret holder for the passphrase.
func (b *nmBackend) Activate(ap AccessPoint) error {
	wifi, _ := b.devices()
	if wifi == nil {
		return fmt.Errorf("services: no wireless device")
	}
	if conn := b.connectionFor(ap.SSID); conn != nil {
		_, err := b.nm.ActivateConnection(conn, wifi, nil)
		return err
	}

	settings := map[string]map[string]interface{}{
		"connection": {
			"id":   ap.SSID,
			"type": "802-11-wireless",
		},
		"802-11-wireless": {
			"ssid": []byte(ap.SSID),
			"mode": "infrastructure",
		},
	}
	if ap.Secured {
		// No psk here: the passphrase is answered over the bus by the secret
		// holder, so it never passes through this process's memory as part of
		// a settings map.
		settings["802-11-wireless-security"] = map[string]interface{}{
			"key-mgmt": "wpa-psk",
		}
	}
	_, err := b.nm.AddAndActivateConnection(settings, wifi)
	return err
}

func manualNetworkSettings(req ManualNetworkRequest) (map[string]map[string]interface{}, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	settings := map[string]map[string]interface{}{
		"connection": {
			"id":   req.SSID,
			"type": "802-11-wireless",
		},
		"802-11-wireless": {
			"ssid":   []byte(req.SSID),
			"mode":   "infrastructure",
			"hidden": true,
		},
	}
	if req.Security == ManualSecurityWPAPersonal {
		settings["802-11-wireless-security"] = map[string]interface{}{
			"key-mgmt": "wpa-psk",
		}
	}
	return settings, nil
}

func (b *nmBackend) ConnectManual(req ManualNetworkRequest) error {
	settings, err := manualNetworkSettings(req)
	if err != nil {
		return err
	}
	wifi, _ := b.devices()
	if wifi == nil {
		return fmt.Errorf("services: no wireless device")
	}
	connections, err := b.settings.ListConnections()
	if err != nil {
		return fmt.Errorf("services: list saved network profiles: %w", err)
	}
	connection, err := manualConnectionFor(connections, req)
	if err != nil {
		return err
	}
	if connection != nil {
		active, err := b.nm.ActivateConnection(connection, wifi, nil)
		if err != nil {
			return fmt.Errorf("services: activate saved Wi-Fi profile: %w", err)
		}
		return waitForActivation(active, "wireless network", networkActivationTimeout)
	}
	active, err := b.nm.AddAndActivateConnection(settings, wifi)
	if err != nil {
		return fmt.Errorf("services: add and activate manually entered network: %w", err)
	}
	return waitForActivation(active, "wireless network", networkActivationTimeout)
}

func manualConnectionFor(connections []gnm.Connection, req ManualNetworkRequest) (gnm.Connection, error) {
	for _, connection := range connections {
		profile, err := connection.GetSettings()
		if err != nil {
			return nil, fmt.Errorf("services: read saved network profile: %w", err)
		}
		if manualProfileMatches(profile, req) {
			return connection, nil
		}
	}
	return nil, nil
}

func manualProfileMatches(profile gnm.ConnectionSettings, req ManualNetworkRequest) bool {
	connection := profile["connection"]
	profileType, _ := connection["type"].(string)
	if profileType != "802-11-wireless" {
		return false
	}
	if ssid, ok := settingsSSID(profile); !ok || ssid != req.SSID {
		return false
	}
	wireless := profile["802-11-wireless"]
	mode, _ := wireless["mode"].(string)
	if mode != "" && mode != "infrastructure" {
		return false
	}
	// A visible profile can skip the hidden-network probe requested by this path.
	hidden, _ := wireless["hidden"].(bool)
	if !hidden {
		return false
	}
	security, hasSecurity := profile["802-11-wireless-security"]
	switch req.Security {
	case ManualSecurityOpen:
		return !hasSecurity
	case ManualSecurityWPAPersonal:
		keyMgmt, _ := security["key-mgmt"].(string)
		return hasSecurity && keyMgmt == "wpa-psk"
	default:
		return false
	}
}

func (b *nmBackend) VPNProfiles() ([]VPNProfile, error) {
	connections, err := b.settings.ListConnections()
	if err != nil {
		return nil, fmt.Errorf("services: list NetworkManager profiles: %w", err)
	}
	settings := make([]gnm.ConnectionSettings, 0, len(connections))
	for _, connection := range connections {
		profile, err := connection.GetSettings()
		if err != nil {
			return nil, fmt.Errorf("services: read NetworkManager profile settings: %w", err)
		}
		settings = append(settings, profile)
	}
	active, err := b.nm.GetPropertyActiveConnections()
	if err != nil {
		return nil, fmt.Errorf("services: list active NetworkManager connections: %w", err)
	}
	states := make(map[string]VPNStatus)
	links := make(map[string][2]string)
	for _, connection := range active {
		kind, err := activeVPNKind(connection)
		if err != nil {
			return nil, err
		}
		if kind == 0 {
			continue
		}
		uuid, err := connection.GetPropertyUUID()
		if err != nil {
			return nil, fmt.Errorf("services: read active NetworkManager connection identity: %w", err)
		}
		state, err := connection.GetPropertyState()
		if err != nil {
			return nil, fmt.Errorf("services: read active NetworkManager connection state: %w", err)
		}
		switch state {
		case gnm.NmActiveConnectionStateActivating:
			states[uuid] = VPNConnecting
		case gnm.NmActiveConnectionStateActivated:
			states[uuid] = VPNConnected
			if kind == VPNWireGuard {
				// The interface is up. Whether the server answers is for the
				// service to find out from the traffic counters.
				states[uuid] = VPNConnecting
			}
		case gnm.NmActiveConnectionStateDeactivating:
			states[uuid] = VPNDisconnecting
		}
		iface, address := activeLink(connection)
		links[uuid] = [2]string{iface, address}
	}
	profiles := nmVPNProfilesFromSettings(settings, states)
	for i := range profiles {
		link := links[profiles[i].UUID]
		profiles[i].Interface, profiles[i].Address = link[0], link[1]
	}
	return profiles, nil
}

func nmVPNProfilesFromSettings(settings []gnm.ConnectionSettings, states map[string]VPNStatus) []VPNProfile {
	profiles := make([]VPNProfile, 0)
	for _, setting := range settings {
		connection := setting["connection"]
		profileType, _ := connection["type"].(string)
		uuid, _ := connection["uuid"].(string)
		var kind VPNKind
		switch profileType {
		case nmTypeVPN:
			kind = VPNPlugin
		case nmTypeWireGuard:
			kind = VPNWireGuard
		}
		if kind == 0 || !validVPNUUID(uuid) {
			continue
		}
		name, _ := connection["id"].(string)
		if name == "" {
			name = uuid
		}
		status, ok := states[uuid]
		if !ok {
			status = VPNDisconnected
		}
		metric, ok := setting["ipv4"]["route-metric"].(int64)
		if !ok {
			metric = -1
		}
		profiles = append(profiles, VPNProfile{
			UUID: uuid, Name: name, Status: status, Kind: kind,
			FullTunnel: fullTunnel(setting), OwnMark: ownMark(setting), Networks: privateNetworks(setting), Metric: metric,
		})
	}
	return profiles
}

func (b *nmBackend) ConnectVPN(uuid string) error {
	connection, err := b.vpnConnection(uuid)
	if err != nil {
		return err
	}
	if connection == nil {
		return fmt.Errorf("services: installed VPN profile not found")
	}
	active, err := b.nm.ActivateConnection(connection, nil, nil)
	if err != nil {
		return fmt.Errorf("services: activate VPN profile: %w", err)
	}
	return waitForActivation(active, "VPN", networkActivationTimeout)
}

func waitForActivation(active gnm.ActiveConnection, kind string, timeout time.Duration) error {
	if active == nil {
		return fmt.Errorf("services: NetworkManager returned no active %s connection", kind)
	}
	changes := make(chan gnm.StateChange, 16)
	exit := make(chan struct{})
	if err := active.SubscribeState(changes, exit); err != nil {
		close(exit)
		return fmt.Errorf("services: monitor %s activation: %w", kind, err)
	}
	defer close(exit)

	// Subscribe first, then read state. This catches a fast activation or
	// failure that completed before the StateChanged subscription was installed.
	state, err := active.GetPropertyState()
	if err != nil {
		return fmt.Errorf("services: read %s activation state: %w", kind, err)
	}
	switch state {
	case gnm.NmActiveConnectionStateActivated:
		return nil
	case gnm.NmActiveConnectionStateDeactivated:
		// StateChanged may already be queued by the time this property read
		// observes deactivation. The library forwards D-Bus signals on another
		// goroutine, so give that signal a short window to reach our channel.
		reasonTimer := time.NewTimer(networkActivationReasonGracePeriod)
		defer reasonTimer.Stop()
		for {
			select {
			case change, ok := <-changes:
				if !ok {
					return activationResult(kind, gnm.NmActiveConnectionStateReasonUnknown)
				}
				if change.Path == active.GetPath() && change.State == gnm.NmActiveConnectionStateDeactivated {
					return activationResult(kind, change.Reason)
				}
			case <-reasonTimer.C:
				return activationResult(kind, gnm.NmActiveConnectionStateReasonUnknown)
			}
		}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case change := <-changes:
			if change.Path != active.GetPath() {
				continue
			}
			switch change.State {
			case gnm.NmActiveConnectionStateActivated:
				return nil
			case gnm.NmActiveConnectionStateDeactivated:
				return activationResult(kind, change.Reason)
			}
		case <-timer.C:
			return fmt.Errorf("services: %s activation timed out", kind)
		}
	}
}

func activationResult(kind string, reason gnm.NmActiveConnectionStateReason) error {
	switch reason {
	case gnm.NmActiveConnectionStateReasonNoSecrets:
		if kind == "VPN" {
			return fmt.Errorf("services: VPN profile needs credentials; add them in NetworkManager")
		}
		return fmt.Errorf("services: wireless network needs credentials; retry with its passphrase")
	case gnm.NmActiveConnectionStateReasonLoginFailed:
		if kind == "VPN" {
			return fmt.Errorf("services: VPN authentication failed; check the saved credentials")
		}
		return fmt.Errorf("services: wireless network authentication failed; check its passphrase")
	case gnm.NmActiveConnectionStateReasonConnectTimeout:
		return fmt.Errorf("services: %s connection timed out", kind)
	case gnm.NmActiveConnectionStateReasonServiceStartFailed, gnm.NmActiveConnectionStateReasonServiceStartTimeout:
		if kind == "VPN" {
			return fmt.Errorf("services: VPN service could not start; check the installed NetworkManager VPN plugin")
		}
		return fmt.Errorf("services: wireless network activation failed; check NetworkManager and device logs")
	case gnm.NmActiveConnectionStateReasonUserDisconnected:
		return nil
	case gnm.NmActiveConnectionStateReasonConnectionRemoved:
		return fmt.Errorf("services: %s profile was removed while connecting", kind)
	default:
		return fmt.Errorf("services: %s activation failed; check its NetworkManager profile and logs", kind)
	}
}

func (b *nmBackend) DisconnectVPN(uuid string) error {
	active, err := b.nm.GetPropertyActiveConnections()
	if err != nil {
		return fmt.Errorf("services: list active NetworkManager connections: %w", err)
	}
	for _, connection := range active {
		kind, err := activeVPNKind(connection)
		if err != nil {
			return err
		}
		if kind == 0 {
			continue
		}
		activeUUID, err := connection.GetPropertyUUID()
		if err != nil {
			return fmt.Errorf("services: read active NetworkManager connection identity: %w", err)
		}
		if activeUUID != uuid {
			continue
		}
		if err := b.nm.DeactivateConnection(connection); err != nil {
			return fmt.Errorf("services: deactivate VPN profile: %w", err)
		}
		return nil
	}
	return fmt.Errorf("services: VPN profile is not connected")
}

func (b *nmBackend) vpnConnection(uuid string) (gnm.Connection, error) {
	connections, err := b.settings.ListConnections()
	if err != nil {
		return nil, fmt.Errorf("services: list NetworkManager profiles: %w", err)
	}
	for _, connection := range connections {
		settings, err := connection.GetSettings()
		if err != nil {
			return nil, fmt.Errorf("services: read NetworkManager profile settings: %w", err)
		}
		profile := nmVPNProfilesFromSettings([]gnm.ConnectionSettings{settings}, nil)
		if len(profile) == 1 && profile[0].UUID == uuid {
			return connection, nil
		}
	}
	return nil, nil
}

func (b *nmBackend) Forget(ssid string) error {
	conn := b.connectionFor(ssid)
	if conn == nil {
		return fmt.Errorf("services: no saved network %q", ssid)
	}
	return conn.Delete()
}

// Watch forwards every NetworkManager signal as a bare wake. The service
// re-reads state rather than decoding signal bodies, so there is one decode
// path instead of two.
func (b *nmBackend) Watch(wake chan<- struct{}, stop <-chan struct{}) error {
	signals := b.nm.Subscribe()
	go func() {
		for {
			select {
			case <-stop:
				return
			case _, ok := <-signals:
				if !ok {
					return
				}
				select {
				case wake <- struct{}{}:
				default: // a wake is already pending; one re-read covers each
				}
			}
		}
	}()
	return nil
}

func (b *nmBackend) savedSSIDs() map[string]bool {
	out := make(map[string]bool)
	conns, err := b.settings.ListConnections()
	if err != nil {
		return out
	}
	for _, c := range conns {
		s, err := c.GetSettings()
		if err != nil {
			continue
		}
		if ssid, ok := settingsSSID(s); ok {
			out[ssid] = true
		}
	}
	return out
}

func (b *nmBackend) connectionFor(ssid string) gnm.Connection {
	conns, err := b.settings.ListConnections()
	if err != nil {
		return nil
	}
	for _, c := range conns {
		s, err := c.GetSettings()
		if err != nil {
			continue
		}
		if got, ok := settingsSSID(s); ok && got == ssid {
			return c
		}
	}
	return nil
}

// settingsSSID reads the SSID out of a connection profile. NetworkManager
// carries it as a byte array, but some producers write a string.
func settingsSSID(s gnm.ConnectionSettings) (string, bool) {
	wireless, ok := s["802-11-wireless"]
	if !ok {
		return "", false
	}
	switch v := wireless["ssid"].(type) {
	case []byte:
		return string(v), true
	case string:
		return v, true
	}
	return "", false
}

func deviceActivated(d gnm.Device) bool {
	st, err := d.GetPropertyState()
	return err == nil && st == gnm.NmDeviceStateActivated
}

func deviceIPv4(d gnm.Device) string {
	cfg, err := d.GetPropertyIP4Config()
	if err != nil || cfg == nil {
		return ""
	}
	addrs, err := cfg.GetPropertyAddressData()
	if err != nil || len(addrs) == 0 {
		return ""
	}
	return addrs[0].Address
}

func activeAccessPoint(d gnm.Device) gnm.AccessPoint {
	ac, err := d.GetPropertyActiveConnection()
	if err != nil || ac == nil {
		return nil
	}
	ap, err := ac.GetPropertySpecificObject()
	if err != nil {
		return nil
	}
	return ap
}
