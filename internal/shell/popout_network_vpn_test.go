package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/keyring"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func vpnServer(country, city, host string, load int) privado.Server {
	return privado.Server{Country: country, City: city, Hostname: host + ".vpn.privado.io", IP: "192.0.2.1", Load: load}
}

var (
	vpnAmsterdam = vpnServer("Netherlands", "Amsterdam", "ams-030", 22)
	vpnBerlin    = vpnServer("Germany", "Berlin", "ber-010", 18)
	vpnFrankfurt = vpnServer("Germany", "Frankfurt", "fra-011", 20)
	vpnStockholm = vpnServer("Sweden", "Stockholm", "arn-007", 19)
	vpnVienna    = vpnServer("Austria", "Vienna", "vie-001", 9)
	vpnServers   = []privado.Server{vpnAmsterdam, vpnBerlin, vpnServer("Germany", "Berlin", "ber-011", 30), vpnFrankfurt, vpnStockholm, vpnVienna}
)

// fakeLocations stands in for services.Locations, so that no test reads the
// real keyring or contacts Privado.
type fakeLocations struct {
	mu        sync.Mutex
	servers   []privado.Server
	listErr   error
	pending   *privado.Server
	failures  map[string]error
	result    error
	calls     []string
	login     privado.Login
	refreshes int
	done      chan struct{}
}

func (f *fakeLocations) record(call string) error {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	err := f.result
	f.mu.Unlock()
	f.done <- struct{}{}
	return err
}

func hosts(servers []privado.Server) string {
	var out []string
	for _, s := range servers {
		out = append(out, strings.SplitN(s.Hostname, ".", 2)[0])
	}
	return strings.Join(out, ",")
}

func (f *fakeLocations) Refresh(context.Context) error {
	f.mu.Lock()
	f.refreshes++
	f.mu.Unlock()
	f.done <- struct{}{}
	return f.listErr
}
func (f *fakeLocations) Cached() ([]privado.Country, error) {
	return privado.Group(f.servers), f.listErr
}
func (f *fakeLocations) Server(uuid string) (privado.Server, bool) {
	for _, s := range f.servers {
		if privado.ProfileUUID(s.Hostname) == uuid {
			return s, true
		}
	}
	return privado.Server{}, false
}
func (f *fakeLocations) Pending() (privado.Server, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		return privado.Server{}, false
	}
	return *f.pending, true
}
func (f *fakeLocations) Failure(country string) (privado.Server, error) {
	for _, s := range f.servers {
		if s.Country == country && f.failures[country] != nil {
			return s, f.failures[country]
		}
	}
	return privado.Server{}, nil
}
func (f *fakeLocations) Connect(_ context.Context, servers []privado.Server) error {
	return f.record("connect " + hosts(servers))
}
func (f *fakeLocations) SignIn(_ context.Context, login privado.Login, servers []privado.Server) error {
	f.mu.Lock()
	f.login = login
	f.mu.Unlock()
	return f.record("sign in " + hosts(servers))
}
func (f *fakeLocations) TurnOn(context.Context) error { return f.record("turn on") }
func (f *fakeLocations) Cancel()                      { _ = f.record("cancel") }

func vpnProfile(s privado.Server, status services.VPNStatus) services.VPNProfile {
	p := services.VPNProfile{UUID: privado.ProfileUUID(s.Hostname), Name: s.City + ", " + privado.CountryCode(s.Country),
		Kind: services.VPNWireGuard, FullTunnel: true, Status: status}
	if status != services.VPNDisconnected {
		p.Interface, p.Address = privado.InterfaceName(s.Hostname), "100.64.12.7"
	}
	return p
}

type vpnFixture struct {
	*testing.T
	r         *Registry
	h         *PanelHost
	locations *fakeLocations
	backend   *shellNetworkBackend
}

// vpnPanel opens a Network panel on its VPN tab.
func vpnPanel(t *testing.T, locale string, profiles ...services.VPNProfile) *vpnFixture {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := &vpnFixture{T: t, r: newPanelRegistry(t),
		locations: &fakeLocations{servers: vpnServers, failures: map[string]error{}, done: make(chan struct{}, 8)},
		backend: &shellNetworkBackend{vpnProfiles: profiles,
			state: services.NetworkState{Tier: services.TierNM, WirelessEnabled: true}}}
	network := services.NewNetwork(f.backend)
	network.State()
	if err := network.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.network, f.r.locations = network, f.locations
	f.h = &PanelHost{id: PanelNetwork, output: 7, networkTab: "vpn", theme: DefaultTheme(), stopAnim: make(chan struct{}),
		place: Placement{Panel: panelTargetSize(PanelNetwork)}, draft: config.Default()}
	f.h.draft.Session.Language = locale
	f.r.panelHosts[PanelNetwork] = f.h
	f.r.rebuildPanel(f.h)
	return f
}

// press runs an action the way a click does. It returns once the location
// service was called when wait is set.
func (f *vpnFixture) press(action string, wait bool) {
	f.Helper()
	f.r.mu.Lock()
	n := findActionNode(f.h.root, action)
	if n == nil {
		f.r.mu.Unlock()
		f.Fatalf("no control for %q; panel says %q", action, collectText(f.h.root))
	}
	if n.State.Has(ui.StateDisabled) {
		f.r.mu.Unlock()
		f.Fatalf("%q is disabled", action)
	}
	f.h.applyNetworkControl(f.r, n)
	f.r.mu.Unlock()
	if !wait {
		return
	}
	select {
	case <-f.locations.done:
	case <-time.After(2 * time.Second):
		f.Fatalf("%q never reached the location service", action)
	}
}

func (f *vpnFixture) rebuild() {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.rebuildPanel(f.h)
}

func (f *vpnFixture) search(text string) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.h.search = ui.NewField(text)
	f.r.rebuildPanel(f.h)
}

func (f *vpnFixture) texts() []string {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return collectText(f.h.root)
}

func (f *vpnFixture) wants(want ...string) {
	f.Helper()
	got := f.texts()
	for _, w := range want {
		if !slices.Contains(got, w) {
			f.Errorf("panel lacks %q; it says %q", w, got)
		}
	}
}

func (f *vpnFixture) lacks(unwanted ...string) {
	f.Helper()
	got := f.texts()
	for _, w := range unwanted {
		if slices.Contains(got, w) {
			f.Errorf("panel should not say %q", w)
		}
	}
}

func (f *vpnFixture) eventually(what string, ok func() bool) {
	f.Helper()
	for range 400 {
		f.r.mu.Lock()
		done := ok()
		f.r.mu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.Fatalf("%s never happened", what)
}

func TestFlagText(t *testing.T) {
	for code, want := range map[string]string{"NL": "🇳🇱", "nl": "🇳🇱", "": "", "N": "", "NLD": "", "N1": "", "é": ""} {
		if got := flagText(code); got != want {
			t.Errorf("flagText(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestNetworkVPNHeader(t *testing.T) {
	stockholm := vpnStockholm
	for _, tc := range []struct {
		name     string
		profiles []services.VPNProfile
		pending  *privado.Server
		want     []string
		on       float64
	}{
		{"connected", []services.VPNProfile{vpnProfile(vpnAmsterdam, services.VPNConnected)}, nil,
			[]string{"Amsterdam, Netherlands", "Connected", "🇳🇱", "VPN address", "100.64.12.7"}, 1},
		{"switching", []services.VPNProfile{vpnProfile(vpnAmsterdam, services.VPNConnected)}, &stockholm,
			[]string{"Switching to Stockholm", "Still on Amsterdam until it answers", "🇳🇱"}, 1},
		{"first connection", nil, &stockholm, []string{"Connecting to Stockholm", "Waiting for a reply", "🇸🇪"}, 1},
		{"silent", []services.VPNProfile{vpnProfile(vpnAmsterdam, services.VPNSilent)}, nil,
			[]string{"Amsterdam isn’t answering", "Traffic is held, not sent unprotected"}, 1},
		{"never used", nil, nil, []string{"VPN is off", "Not used yet", absent}, 0},
		{"imported", []services.VPNProfile{{UUID: "11111111-1111-4111-8111-111111111111", Name: "Paris, FR", FullTunnel: true, Status: services.VPNConnected}}, nil,
			[]string{"Paris, FR", "Connected", "🇫🇷"}, 1},
		{"imported connecting", []services.VPNProfile{{UUID: "11111111-1111-4111-8111-111111111111", Name: "Work", FullTunnel: true, Status: services.VPNConnecting}}, nil,
			[]string{"Connecting to Work", "Waiting for a reply"}, 1},
		{"split tunnel only", []services.VPNProfile{{UUID: "11111111-1111-4111-8111-111111111111", Name: "Home lab", Status: services.VPNConnected}}, nil,
			[]string{"VPN is off"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := vpnPanel(t, "en", tc.profiles...)
			f.locations.pending = tc.pending
			f.rebuild()
			f.wants(tc.want...)
			power := findActionNode(f.h.root, "network-vpn-power")
			if power == nil || power.Value != tc.on || power.Name == "" {
				t.Fatalf("VPN switch = %+v, want value %v", power, tc.on)
			}
			if findActionNode(f.h.root, "network-radio") != nil {
				t.Fatal("the VPN tab has the Wi-Fi switch")
			}
		})
	}
}

func TestNetworkVPNHeaderNamesACityStateOnce(t *testing.T) {
	singapore := vpnServer("Singapore", "Singapore", "sin-001", 5)
	f := vpnPanel(t, "en", vpnProfile(singapore, services.VPNConnected))
	f.locations.servers = []privado.Server{singapore}
	f.rebuild()
	f.wants("Singapore")
	f.lacks("Singapore, Singapore")
}

func TestNetworkVPNLastUsed(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
	// A plugin VPN counts as answered at once, so this is the short way to
	// have a last profile.
	last := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Work", Kind: services.VPNPlugin, FullTunnel: true, Status: services.VPNDisconnected}
	f.backend.mu.Lock()
	f.backend.vpnProfiles = []services.VPNProfile{last}
	f.backend.mu.Unlock()
	_ = f.r.network.RefreshVPNProfiles()
	if err := f.r.network.ConnectVPN(last.UUID); err != nil {
		t.Fatal(err)
	}
	f.rebuild()
	f.wants("VPN is off", "Last used Work")
}

func TestNetworkVPNRows(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
	f.wants("Amsterdam · 22% busy", "2 cities · 18% busy", "Vienna · 9% busy")
	got := f.texts()
	if !(slices.Index(got, "Netherlands") < slices.Index(got, "Austria") && slices.Index(got, "Austria") < slices.Index(got, "Germany")) {
		t.Fatalf("order = %q, want the connected country, then by name", got)
	}
	if findActionNode(f.h.root, "network-vpn-country:Netherlands") != nil || !hasIcon(f.h.root, "check") {
		t.Fatal("the connected country offers Connect, or has no check")
	}
	f.lacks("Berlin")
	f.press("network-vpn-expand:Germany", false)
	f.wants("Berlin", "2 servers · 18% busy", "Frankfurt", "1 server · 20% busy")
	f.press("network-vpn-expand:Germany", false)
	f.lacks("Berlin")
}

func TestNetworkVPNUnknownCountryShowsAnIcon(t *testing.T) {
	f := vpnPanel(t, "en")
	f.locations.servers = []privado.Server{vpnServer("Atlantis", "Poseidonis", "atl-001", 1)}
	f.rebuild()
	if !hasIcon(f.h.root, "public") {
		t.Fatal("a country without a flag has no icon")
	}
}

func TestNetworkVPNSearch(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
	f.search(" GER ")
	f.wants("Germany")
	f.lacks("Netherlands", "Austria", "Berlin")
	f.search("frank")
	f.wants("Germany", "Berlin", "Frankfurt")
	f.search("zzz")
	f.wants("No country or city matches that.")
	f.lacks("Germany")
}

func TestNetworkVPNSearchTypes(t *testing.T) {
	f := vpnPanel(t, "en")
	f.r.mu.Lock()
	f.h.focusByName("Search")
	ok := f.h.editField(f.r, func(field *ui.Field) { field.Insert("aus") })
	f.r.mu.Unlock()
	if !ok {
		t.Fatal("the search field takes no text")
	}
	f.wants("Austria")
	f.lacks("Sweden")
}

func TestNetworkVPNFailureShowsOnItsRow(t *testing.T) {
	for want, err := range map[string]error{
		"Stockholm · couldn’t get a key": privado.ErrKeyUnavailable,
		"Stockholm · didn’t answer":      services.ErrNoAnswer,
		"Stockholm · login refused":      privado.ErrLoginRefused,
		"Stockholm · keyring is locked":  keyring.ErrLocked,
		"Stockholm · couldn’t connect":   errors.New("something else"),
	} {
		f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
		f.locations.failures["Sweden"] = err
		f.rebuild()
		f.wants(want, "Retry", "Netherlands")
		got := f.texts()
		if slices.Index(got, "Sweden") > slices.Index(got, "Austria") {
			t.Errorf("the failed country is not beside the connected one: %q", got)
		}
		if strings.Contains(f.h.errLabel, "something") {
			t.Error("the raw error is shown")
		}
	}
}

func TestNetworkVPNChoosing(t *testing.T) {
	for _, tc := range []struct{ action, want string }{
		{"network-vpn-country:Germany", "connect ber-010,ber-011,fra-011"},
		{"network-vpn-city:Germany|Frankfurt", "connect fra-011"},
		{"network-vpn-least-busy", "connect vie-001,ber-010,ber-011,fra-011,ams-030,arn-007"},
		{"network-vpn-power", "turn on"},
	} {
		f := vpnPanel(t, "en")
		f.search("frank")
		f.press(tc.action, true)
		if got := f.locations.calls; !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%s: calls = %q, want %q", tc.action, got, tc.want)
		}
	}
}

func TestNetworkVPNPowerOff(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
	f.backend.vpnDone = make(chan struct{})
	f.press("network-vpn-power", false)
	select {
	case <-f.backend.vpnDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the VPN was not turned off")
	}
	if want := "disconnect:" + privado.ProfileUUID(vpnAmsterdam.Hostname); f.backend.vpnCalls[0] != want {
		t.Fatalf("calls = %q", f.backend.vpnCalls)
	}
}

func TestNetworkVPNPowerCancelsWhileWaiting(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNConnected))
	stockholm := vpnStockholm
	f.locations.pending = &stockholm
	f.rebuild()
	f.wants("Stockholm · connecting", "Cancel")
	if other := findActionNode(f.h.root, "network-vpn-country:Austria"); other == nil || !other.State.Has(ui.StateDisabled) {
		t.Fatal("another location can be chosen while one is connecting")
	}
	f.press("network-vpn-power", true)
	if !slices.Equal(f.locations.calls, []string{"cancel"}) || len(f.backend.vpnCalls) != 0 {
		t.Fatalf("calls = %q %q, want only a cancel", f.locations.calls, f.backend.vpnCalls)
	}
}

func TestNetworkVPNListFailed(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNDisconnected))
	f.locations.servers = nil
	f.rebuild()
	f.wants("Loading locations…")
	f.locations.listErr = errors.New("offline")
	f.rebuild()
	f.wants("Couldn’t load locations", "Amsterdam, NL")
	if findActionNode(f.h.root, "network-vpn-connect:"+privado.ProfileUUID(vpnAmsterdam.Hostname)) == nil {
		t.Fatal("a saved location cannot be connected without the list")
	}
	f.press("network-vpn-reload", true)
	if f.locations.refreshes != 1 {
		t.Fatal("the list was not requested again")
	}
}

func TestNetworkVPNTabLoadsTheList(t *testing.T) {
	f := vpnPanel(t, "en")
	f.h.networkTab = "wifi"
	f.rebuild()
	f.press("network-tab:vpn", true)
	if f.locations.refreshes != 1 {
		t.Fatal("opening the VPN tab did not load the locations")
	}
}

func TestNetworkVPNOtherProfiles(t *testing.T) {
	work := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Work", Status: services.VPNDisconnected}
	f := vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNDisconnected), work)
	f.lacks("Work")
	f.press("network-vpn-other", false)
	f.wants("Other connections", "Work")
	f.lacks("Germany", "Amsterdam, NL")
	f.press("network-vpn-back", false)
	f.wants("Germany")

	f = vpnPanel(t, "en", vpnProfile(vpnAmsterdam, services.VPNDisconnected))
	if findActionNode(f.h.root, "network-vpn-other") != nil {
		t.Fatal("a footer with nothing behind it")
	}
}

func openSignIn(t *testing.T) *vpnFixture {
	t.Helper()
	f := vpnPanel(t, "en")
	f.locations.result = &services.SignInError{Server: vpnStockholm}
	f.press("network-vpn-country:Sweden", true)
	f.eventually("the sign-in form", func() bool { return findActionNode(f.h.root, "network-vpn-password") != nil })
	f.locations.result = nil
	return f
}

func (f *vpnFixture) typeLogin(user, pass string) {
	f.Helper()
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	for action, text := range map[string]string{"network-vpn-username": user, "network-vpn-password": pass} {
		if !f.h.focusByAction(action) || !f.h.editField(f.r, func(field *ui.Field) { field.Insert(text) }) {
			f.Fatalf("%s takes no text", action)
		}
	}
}

func TestNetworkVPNSignIn(t *testing.T) {
	f := openSignIn(t)
	f.wants("Sign in to connect to Stockholm", "Your PrivadoVPN login, not the SOCKS5 one", "Sign in and connect")
	if n := f.h.focused(); n == nil || n.Action != "network-vpn-username" {
		t.Fatal("the form did not take focus")
	}
	f.press("network-vpn-login-submit", false)
	if len(f.locations.calls) != 1 || f.h.errLabel != "Enter your username and password." {
		t.Fatalf("an empty form gave calls %q and %q", f.locations.calls, f.h.errLabel)
	}
	f.typeLogin("the-user", "the-pass")
	if n := findActionNode(f.h.root, "network-vpn-password"); !n.Masked {
		t.Fatal("the password is readable")
	}
	f.press("network-vpn-login-submit", true)
	if got := f.locations.calls[1]; got != "sign in arn-007" || f.locations.login != (privado.Login{Username: "the-user", Password: "the-pass"}) {
		t.Fatalf("call = %q", got)
	}
	f.noLogin()
}

// noLogin fails when any part of a typed login is still in the panel.
func (f *vpnFixture) noLogin() {
	f.Helper()
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	if f.h.vpnUser != nil || f.h.vpnPass != nil || f.h.vpnSignIn != nil {
		f.Error("the panel kept the login")
	}
	if strings.Contains(f.h.errLabel, "the-") {
		f.Error("the error text has the login in it")
	}
}

func TestNetworkVPNSignInIsClearedWhenLeft(t *testing.T) {
	for name, leave := range map[string]func(*vpnFixture){
		"cancel":  func(f *vpnFixture) { f.press("network-vpn-login-cancel", false) },
		"tab":     func(f *vpnFixture) { f.press("network-tab:wifi", false) },
		"closing": func(f *vpnFixture) { f.r.ClosePanel(PanelNetwork) },
	} {
		t.Run(name, func(t *testing.T) {
			f := openSignIn(t)
			f.typeLogin("the-user", "the-pass")
			leave(f)
			f.noLogin()
		})
	}
}

func TestNetworkVPNRefusedLoginAsksAgain(t *testing.T) {
	f := vpnPanel(t, "en")
	f.locations.failures["Sweden"] = privado.ErrLoginRefused
	f.rebuild()
	f.press("network-vpn-country:Sweden", false)
	f.wants("Sign in to connect to Stockholm")
	if len(f.locations.calls) != 0 {
		t.Fatal("a refused login was tried again")
	}
}

func TestNetworkVPNUnsavedLoginIsReported(t *testing.T) {
	f := openSignIn(t)
	f.typeLogin("the-user", "the-pass")
	f.locations.result = services.ErrLoginNotSaved
	f.press("network-vpn-login-submit", true)
	f.eventually("the notice", func() bool {
		return f.h.errLabel == "Connected, but your login couldn’t be saved in the keyring."
	})
}

func TestNetworkVPNFitsInEveryLanguage(t *testing.T) {
	stockholm := vpnStockholm
	states := map[string]func(*vpnFixture){
		"connected": func(*vpnFixture) {},
		"expanded":  func(f *vpnFixture) { f.search("frank") },
		"switching": func(f *vpnFixture) { f.locations.pending = &stockholm },
		"failed": func(f *vpnFixture) {
			f.locations.failures["Sweden"] = keyring.ErrLocked
			f.locations.failures["Austria"] = privado.ErrKeyUnavailable
		},
		"sign in":  func(f *vpnFixture) { f.h.vpnSignIn = &stockholm },
		"no list":  func(f *vpnFixture) { f.locations.servers, f.locations.listErr = nil, errors.New("offline") },
		"no match": func(f *vpnFixture) { f.search("zzz") },
		"other":    func(f *vpnFixture) { f.h.vpnOther = true },
	}
	for _, locale := range []string{"en", "es", "pt", "ja", "ko", "ru"} {
		for name, set := range states {
			f := vpnPanel(t, locale, vpnProfile(vpnAmsterdam, services.VPNConnected),
				services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Home lab", Status: services.VPNConnected})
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

func vpnFits(t *testing.T, f *vpnFixture, what string) {
	t.Helper()
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	size := panelSizeFor(PanelNetwork, 1920, 1080, f.h.metrics())
	f.h.place.Panel = size
	f.r.rebuildPanel(f.h)
	if err := f.h.configure(size.W, size.H, int(ui.ScaleUnit)); err != nil {
		t.Errorf("%s: %v", what, err)
	} else {
		assertLaidOut(t, PanelNetwork, f.h.root)
	}
	for _, n := range ui.Focusables(f.h.root) {
		if n.Name == "" || n.Action == "" {
			t.Errorf("%s: a control has no name or action: %+v", what, n)
		}
	}
}

func (f *vpnFixture) proxy(answer error) {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.r.cfg.Network.Proxy = config.Proxy{Host: "proxy.example.net", Port: 1080}
	f.r.probeSOCKS = func(context.Context, string) error { return answer }
	f.r.rebuildPanel(f.h)
}

func TestNetworkOtherConnectionsFooter(t *testing.T) {
	lab := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Home lab", Status: services.VPNConnected}
	off := lab
	off.Status = services.VPNDisconnected
	for _, tc := range []struct {
		name     string
		profiles []services.VPNProfile
		proxy    bool
		answer   error
		want     string
	}{
		{"both", []services.VPNProfile{lab}, true, nil, "Proxy answering · Home lab on"},
		{"proxy down", []services.VPNProfile{off}, true, errors.New("refused"), "Proxy not answering"},
		{"lab only", []services.VPNProfile{lab}, false, nil, "Home lab on"},
		{"nothing on", []services.VPNProfile{off}, false, nil, "Other connections"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := vpnPanel(t, "en", tc.profiles...)
			if tc.proxy {
				f.proxy(tc.answer)
				f.press("network-tab:vpn", true)
			}
			f.eventually(tc.want, func() bool { return slices.Contains(collectText(f.h.root), tc.want) })
		})
	}
}

func TestNetworkOtherConnectionsPage(t *testing.T) {
	lab := services.VPNProfile{UUID: "11111111-1111-4111-8111-111111111111", Name: "Home lab", Networks: "10.20.0.0/24", Status: services.VPNConnected}
	work := services.VPNProfile{UUID: "22222222-2222-4222-8222-222222222222", Name: "Work", FullTunnel: true, Status: services.VPNDisconnected}
	f := vpnPanel(t, "en", lab, work)
	f.proxy(nil)
	f.press("network-tab:vpn", true)
	f.press("network-vpn-other", false)
	f.eventually("the proxy result", func() bool {
		return slices.Contains(collectText(f.h.root), "Answering · set up in qBittorrent")
	})
	f.wants("Privado proxy", "Home lab", "Only 10.20.0.0/24", "Work")
	toggle := findActionNode(f.h.root, "network-vpn-disconnect:"+lab.UUID)
	if toggle == nil || toggle.Kind != ui.KindToggle || toggle.Value != 1 || toggle.Name != "Home lab" {
		t.Fatalf("private network switch = %+v", toggle)
	}
	if n := findActionNode(f.h.root, "network-vpn-connect:"+work.UUID); n == nil || n.Kind != ui.KindButton {
		t.Fatal("an imported VPN cannot be connected")
	}
}

func TestNetworkOtherConnectionsProxyDown(t *testing.T) {
	f := vpnPanel(t, "en")
	f.proxy(errors.New("refused by proxy.example.net"))
	f.press("network-tab:vpn", true)
	f.press("network-vpn-other", false)
	f.eventually("the proxy result", func() bool { return slices.Contains(collectText(f.h.root), "Not answering") })
	if f.h.errLabel != "" {
		t.Fatalf("a proxy that is down is shown as a panel error: %q", f.h.errLabel)
	}
}

func TestNetworkProxyIsCheckedOnlyWhileTheTabIsOpen(t *testing.T) {
	f := vpnPanel(t, "en")
	probes := make(chan struct{}, 100)
	f.r.mu.Lock()
	f.r.cfg.Network.Proxy = config.Proxy{Host: "proxy.example.net", Port: 1080}
	f.r.proxyInterval = 10 * time.Millisecond
	f.r.probeSOCKS = func(context.Context, string) error { probes <- struct{}{}; return nil }
	f.r.mu.Unlock()
	f.press("network-tab:vpn", true)
	f.press("network-tab:vpn", true) // a second press must not start a second check
	for range 3 {
		select {
		case <-probes:
		case <-time.After(2 * time.Second):
			t.Fatal("the proxy was not checked again")
		}
	}
	f.press("network-tab:wifi", false)
	f.eventually("the check to stop", func() bool { return f.h.stopProxy == nil })
	for len(probes) > 0 {
		<-probes
	}
	time.Sleep(50 * time.Millisecond)
	if len(probes) != 0 {
		t.Fatal("the proxy is still checked after leaving the tab")
	}
}

func TestNetworkVPNSilentImportedProfileCanBeDisconnected(t *testing.T) {
	work := services.VPNProfile{UUID: "22222222-2222-4222-8222-222222222222", Name: "Work", FullTunnel: true, Status: services.VPNSilent}
	f := vpnPanel(t, "en", work)
	f.press("network-vpn-other", false)
	f.wants("Profile 22222222 · Not answering", "Disconnect")
	if findActionNode(f.h.root, "network-vpn-connect:"+work.UUID) != nil {
		t.Fatal("a running tunnel offers Connect")
	}
}

func TestNetworkVPNFailureInTheConnectedCountry(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnFrankfurt, services.VPNConnected))
	f.locations.failures["Germany"] = services.ErrNoAnswer // for Berlin, its first city
	f.rebuild()
	f.wants("Berlin · didn’t answer")
	f.press("network-vpn-expand:Germany", false)
	f.wants("Retry")
}

func TestNetworkVPNRefusedLoginOnACityAsksAgain(t *testing.T) {
	f := vpnPanel(t, "en", vpnProfile(vpnFrankfurt, services.VPNConnected))
	f.locations.failures["Germany"] = privado.ErrLoginRefused
	f.h.vpnExpanded = "Germany"
	f.rebuild()
	f.press("network-vpn-city:Germany|Berlin", false)
	f.wants("Sign in to connect to Berlin")
}

func TestNetworkVPNTunnelInTheWayIsNamed(t *testing.T) {
	f := vpnPanel(t, "en")
	f.locations.failures["Sweden"] = services.ErrTunnelInWay
	f.rebuild()
	f.wants("Stockholm · turn off the current VPN first")
}

func TestNetworkVPNWithoutNetworkManagerContactsNobody(t *testing.T) {
	f := vpnPanel(t, "en")
	f.backend.state.Tier = services.TierIWD
	f.r.network.State()
	f.rebuild()
	f.press("network-tab:vpn", false)
	time.Sleep(50 * time.Millisecond)
	f.locations.mu.Lock()
	defer f.locations.mu.Unlock()
	if f.locations.refreshes != 0 {
		t.Fatal("the server list was fetched where no location can be used")
	}
}

func TestNetworkVPNLoginIsClearedWhenTheControlCentrePageChanges(t *testing.T) {
	f := vpnPanel(t, "en")
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	f.h.id, f.h.section = PanelControlCenter, "network"
	f.h.vpnSignIn, f.h.vpnPass = &vpnStockholm, ui.NewField("typed")
	stopped := false
	f.h.stopProxy = func() { stopped = true }
	f.h.selectControlCentreSection(f.r, "home")
	if f.h.vpnPass != nil || f.h.vpnSignIn != nil || !stopped {
		t.Fatal("a typed password or the proxy check outlived the page")
	}
}
