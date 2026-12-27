package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/keyring"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
)

var (
	amsterdam = privado.Server{Country: "Netherlands", City: "Amsterdam", Hostname: "ams-030.vpn.privado.io", IP: "192.0.2.1", Load: 22}
	stockholm = privado.Server{Country: "Sweden", City: "Stockholm", Hostname: "arn-007.vpn.privado.io", IP: "192.0.2.2", Load: 19}
)

const locationList = `{"servers":[
	{"country":"Netherlands","city":"Amsterdam","hostname":"ams-030.vpn.privado.io","ip":"192.0.2.1","load":22},
	{"country":"Sweden","city":"Stockholm","hostname":"arn-007.vpn.privado.io","ip":"192.0.2.2","load":19}]}`

type fakePrivado struct {
	list     string
	listErr  error
	fetches  int
	keyErr   error
	keyHosts []string
	logins   []privado.Login
	block    chan struct{}
	started  chan struct{}
}

func (f *fakePrivado) Servers(context.Context) ([]byte, []privado.Server, error) {
	f.fetches++
	if f.listErr != nil {
		return nil, nil, f.listErr
	}
	servers, err := privado.ParseServers([]byte(f.list))
	return []byte(f.list), servers, err
}

func (f *fakePrivado) Key(ctx context.Context, host string, l privado.Login) (privado.Key, error) {
	f.keyHosts = append(f.keyHosts, host)
	f.logins = append(f.logins, l)
	if f.block != nil {
		close(f.started)
		select {
		case <-ctx.Done():
			return privado.Key{}, privado.ErrKeyUnavailable
		case <-f.block:
		}
	}
	if f.keyErr != nil {
		return privado.Key{}, f.keyErr
	}
	return privado.Key{PrivateKey: "private", Address: "100.64.12.7", ServerKey: "peer", Endpoint: "192.0.2.10:51820"}, nil
}

type fakeLogins struct {
	login     privado.Login
	lookupErr error
	saveErr   error
	saved     []privado.Login
}

func (f *fakeLogins) Lookup(context.Context, string) (string, string, error) {
	return f.login.Username, f.login.Password, f.lookupErr
}
func (f *fakeLogins) Save(_ context.Context, service, _, username, secret string) error {
	if service != "sysc-privado" {
		return errors.New("wrong service")
	}
	f.saved = append(f.saved, privado.Login{Username: username, Password: secret})
	return f.saveErr
}
func (f *fakeLogins) Close() error { return nil }

func (b *switchBackend) SaveWireGuard(p WireGuardProfile) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "save "+p.Name)
	b.savedTunnels = append(b.savedTunnels, p)
	for i := range b.profiles {
		if b.profiles[i].UUID == p.UUID {
			return nil
		}
	}
	b.profiles = append(b.profiles, VPNProfile{UUID: p.UUID, Name: p.Name, Kind: VPNWireGuard, FullTunnel: true, Status: VPNDisconnected, Metric: -1})
	return nil
}

type locationFixture struct {
	*Locations
	backend *switchBackend
	privado *fakePrivado
	logins  *fakeLogins
}

func locationsWith(t *testing.T, profiles ...VPNProfile) *locationFixture {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	b := newSwitchBackend(profiles...)
	f := &locationFixture{backend: b, privado: &fakePrivado{list: locationList}, logins: &fakeLogins{login: privado.Login{Username: "name", Password: "secret"}}}
	f.Locations = NewLocations(switchNetwork(t, b))
	f.Locations.privado = f.privado
	f.Locations.openLogins = func() (loginStore, error) { return f.logins, nil }
	return f
}

func savedProfile(s privado.Server) VPNProfile {
	return VPNProfile{UUID: privado.ProfileUUID(s.Hostname), Name: s.City, FullTunnel: true, Metric: -1}
}

func failure(f *locationFixture, country string) error {
	_, err := f.Failure(country)
	return err
}

func failedAt(f *locationFixture, country string) privado.Server {
	server, _ := f.Failure(country)
	return server
}

func TestLocationsServerByProfile(t *testing.T) {
	f := locationsWith(t)
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.Server(privado.ProfileUUID(stockholm.Hostname)); !ok || got != stockholm {
		t.Fatalf("server = %+v %v, want Stockholm", got, ok)
	}
	if _, ok := f.Server(newTunnel); ok {
		t.Fatal("an imported profile was taken for a listed server")
	}
}

func TestLocationsSavedServerNeedsNoLogin(t *testing.T) {
	f := locationsWith(t, savedProfile(amsterdam))
	f.backend.answer(privado.ProfileUUID(amsterdam.Hostname))
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); err != nil {
		t.Fatal(err)
	}
	if len(f.privado.keyHosts) != 0 {
		t.Fatal("requested a key for a server that has one")
	}
}

func TestLocationsNewServerGetsAKeyAndAProfile(t *testing.T) {
	f := locationsWith(t)
	uuid := privado.ProfileUUID(amsterdam.Hostname)
	f.backend.answer(uuid)
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, f.backend, "save Amsterdam, NL", "prepare "+uuid[:4]+" 50", "connect "+uuid[:4])
	want := WireGuardProfile{UUID: uuid, Name: "Amsterdam, NL", Interface: "pv-ams-030", Address: "100.64.12.7",
		PrivateKey: "private", PeerKey: "peer", Endpoint: "192.0.2.10:51820"}
	if got := f.backend.savedTunnels[0]; got != want {
		t.Fatal("the saved profile does not match the key")
	}
	if !slices.Equal(f.privado.keyHosts, []string{amsterdam.Hostname}) || f.privado.logins[0] != f.logins.login {
		t.Fatal("the key was not requested from the server with the stored login")
	}
}

func TestLocationsWithoutALoginAskForOne(t *testing.T) {
	for name, tc := range map[string]struct{ stored, want error }{
		"none":   {keyring.ErrNotFound, ErrSignInNeeded},
		"locked": {keyring.ErrLocked, keyring.ErrLocked},
	} {
		f := locationsWith(t)
		f.logins.lookupErr = tc.stored
		if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}
		var needed *SignInError
		if err := f.Connect(context.Background(), []privado.Server{amsterdam}); errors.Is(tc.want, ErrSignInNeeded) &&
			(!errors.As(err, &needed) || needed.Server != amsterdam) {
			t.Errorf("%s: error does not name the server to sign in for", name)
		}
		if len(f.backend.log())+len(f.privado.keyHosts) != 0 {
			t.Errorf("%s: something was changed or requested", name)
		}
	}
}

func TestLocationsStaleKeyIsReplacedOnce(t *testing.T) {
	f := locationsWith(t, savedProfile(amsterdam))
	uuid := privado.ProfileUUID(amsterdam.Hostname)[:4]
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("error = %v, want ErrNoAnswer", err)
	}
	try := []string{"prepare " + uuid + " 50", "connect " + uuid, "disconnect " + uuid}
	wantCalls(t, f.backend, slices.Concat(try, []string{"save Amsterdam, NL"}, try)...)
	if len(f.privado.keyHosts) != 1 {
		t.Fatalf("requested %d keys, want 1", len(f.privado.keyHosts))
	}
	if failedAt(f, "Netherlands") != amsterdam || !errors.Is(failure(f, "Netherlands"), ErrNoAnswer) || failure(f, "Sweden") != nil {
		t.Fatal("the failure is not recorded against its country alone")
	}
}

func TestLocationsRefusedLoginIsNotRetried(t *testing.T) {
	f := locationsWith(t)
	f.privado.keyErr = privado.ErrLoginRefused
	for range 3 {
		if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.Is(err, privado.ErrLoginRefused) {
			t.Fatalf("error = %v", err)
		}
	}
	if len(f.privado.keyHosts) != 1 {
		t.Fatalf("a refused login was sent %d times", len(f.privado.keyHosts))
	}
	f.privado.keyErr = nil
	f.backend.answer(privado.ProfileUUID(amsterdam.Hostname))
	fresh := privado.Login{Username: "new-name", Password: "new-secret"}
	if err := f.SignIn(context.Background(), fresh, []privado.Server{amsterdam}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.logins.saved, []privado.Login{fresh}) || failure(f, "Netherlands") != nil {
		t.Fatal("the accepted login was not stored, or the failure was not cleared")
	}
}

func TestLocationsSignInStoresOnlyAnAcceptedLogin(t *testing.T) {
	f := locationsWith(t)
	f.privado.keyErr = privado.ErrLoginRefused
	if err := f.SignIn(context.Background(), privado.Login{Username: "a", Password: "b"}, []privado.Server{amsterdam}); !errors.Is(err, privado.ErrLoginRefused) {
		t.Fatalf("error = %v", err)
	}
	if len(f.logins.saved) != 0 {
		t.Fatal("stored a login that Privado refused")
	}
}

func TestLocationsCancelDuringTheKeyRequest(t *testing.T) {
	f := locationsWith(t)
	f.privado.block, f.privado.started = make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- f.Connect(context.Background(), []privado.Server{amsterdam}) }()
	<-f.privado.started
	if got, ok := f.Pending(); !ok || got != amsterdam {
		t.Fatalf("pending = %+v %v", got, ok)
	}
	if err := f.Connect(context.Background(), []privado.Server{stockholm}); !errors.Is(err, ErrVPNBusy) {
		t.Fatalf("second connect = %v, want ErrVPNBusy", err)
	}
	f.Cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancelled connect = %v, want no error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not end the key request")
	}
	if _, ok := f.Pending(); ok || failure(f, "Netherlands") != nil || len(f.backend.log()) != 0 {
		t.Fatal("a cancelled connect left something behind")
	}
}

// NetworkManager has not reported the profile as connecting yet, so there is
// nothing to disconnect at the moment of the cancel.
func TestLocationsCancelWhileTheTunnelStarts(t *testing.T) {
	uuid := privado.ProfileUUID(amsterdam.Hostname)
	for call, want := range map[string][]string{
		"prepare": {"prepare " + uuid[:4] + " 60"},
		"connect": {"prepare " + uuid[:4] + " 60", "connect " + uuid[:4], "disconnect " + uuid[:4]},
	} {
		t.Run(call, func(t *testing.T) {
			f := locationsWith(t, savedProfile(amsterdam),
				VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnected, Metric: 50})
			f.backend.answer(uuid)
			f.backend.during = map[string]func(){call: f.Cancel}
			if err := f.Connect(context.Background(), []privado.Server{amsterdam}); err != nil {
				t.Fatalf("cancelled connect = %v, want no error", err)
			}
			wantCalls(t, f.backend, want...)
			if f.network.LastVPN() != "" {
				t.Fatal("a cancelled location became the last one used")
			}
		})
	}
}

func TestLocationsTurnOn(t *testing.T) {
	f := locationsWith(t, savedProfile(amsterdam))
	f.backend.answer(privado.ProfileUUID(amsterdam.Hostname))
	f.backend.answer(privado.ProfileUUID(stockholm.Hostname))
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Never used: the least busy location, preferring one with a saved key.
	if err := f.TurnOn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.network.LastVPN(); got != privado.ProfileUUID(amsterdam.Hostname) {
		t.Fatalf("turned on %q", got)
	}
	if err := f.Connect(context.Background(), []privado.Server{stockholm}); err != nil {
		t.Fatal(err)
	}
	last := privado.ProfileUUID(stockholm.Hostname)
	if err := f.network.DisconnectVPN(last); err != nil {
		t.Fatal(err)
	}
	if err := f.TurnOn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls := f.backend.log(); calls[len(calls)-1] != "connect "+last[:4] {
		t.Fatalf("calls = %q, want the last location turned on", calls)
	}
}

func TestLocationsTurnOnAnImportedProfile(t *testing.T) {
	f := locationsWith(t, VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1})
	f.backend.answer(newTunnel)
	if err := f.network.ConnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	if err := f.network.DisconnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	if err := f.TurnOn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls := f.backend.log(); calls[len(calls)-1] != "connect 8888" {
		t.Fatalf("calls = %q", calls)
	}
}

func TestLocationsRefreshKeepsTheLastGoodList(t *testing.T) {
	f := locationsWith(t)
	ctx := context.Background()
	now := time.Now()
	f.now = func() time.Time { return now }
	if err := f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(59 * time.Minute)
	if err := f.Refresh(ctx); err != nil || f.privado.fetches != 1 {
		t.Fatalf("fetched %d times within the hour, err %v", f.privado.fetches, err)
	}
	now = now.Add(2 * time.Minute)
	f.privado.listErr = errors.New("offline")
	if err := f.Refresh(ctx); err == nil || f.privado.fetches != 2 {
		t.Fatalf("fetches = %d, err = %v", f.privado.fetches, err)
	}
	if got, err := f.Cached(); len(got) != 2 || err == nil {
		t.Fatalf("cached %d countries, err %v; want the old list and the error", len(got), err)
	}

	// A new process starts from the file.
	again := NewLocations(f.network)
	again.privado = &fakePrivado{listErr: errors.New("offline")}
	again.now = f.now
	_ = again.Refresh(ctx)
	if got, _ := again.Cached(); len(got) != 2 {
		t.Fatalf("a restart lost the saved list: %d countries", len(got))
	}
}

func TestLocationsIgnoreACorruptCache(t *testing.T) {
	f := locationsWith(t)
	path := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "sysc-shell", "privado", "servers.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Cached(); len(got) != 2 || err != nil || f.privado.fetches != 1 {
		t.Fatalf("countries = %d, err = %v, fetches = %d", len(got), err, f.privado.fetches)
	}
}

func TestLocationErrorsNeverCarryTheLogin(t *testing.T) {
	f := locationsWith(t)
	f.logins.saveErr = keyring.ErrLocked
	f.backend.answer(privado.ProfileUUID(amsterdam.Hostname))
	err := f.SignIn(context.Background(), privado.Login{Username: "user-x", Password: "pass-x"}, []privado.Server{amsterdam})
	if !errors.Is(err, ErrLoginNotSaved) || strings.Contains(err.Error(), "-x") {
		t.Fatalf("error = %v", err)
	}
	if failure(f, "Netherlands") != nil {
		t.Fatal("a location that connected is shown as failed")
	}
	// The key was good, so the connection goes ahead without a stored login.
	if calls := f.backend.log(); !strings.HasPrefix(calls[len(calls)-1], "connect ") {
		t.Fatalf("calls = %q", calls)
	}
}

func TestLocationsBesideATunnelInTheWayAskForNoKey(t *testing.T) {
	f := locationsWith(t, VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, OwnMark: true})
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.Is(err, ErrTunnelInWay) {
		t.Fatalf("error = %v, want ErrTunnelInWay", err)
	}
	if len(f.privado.keyHosts) != 0 || !errors.Is(failure(f, "Netherlands"), ErrTunnelInWay) {
		t.Fatal("a key was requested, or the row does not say what is wrong")
	}
}

func TestLocationsWithoutAKeyringAskForTheLogin(t *testing.T) {
	f := locationsWith(t)
	f.Locations.openLogins = func() (loginStore, error) { return nil, keyring.ErrUnavailable }
	var needed *SignInError
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.As(err, &needed) || needed.Server != amsterdam {
		t.Fatalf("error = %v, want a sign-in for Amsterdam", err)
	}
	f.backend.answer(privado.ProfileUUID(amsterdam.Hostname))
	if err := f.SignIn(context.Background(), f.logins.login, []privado.Server{amsterdam}); !errors.Is(err, ErrLoginNotSaved) {
		t.Fatalf("sign in = %v, want connected with ErrLoginNotSaved", err)
	}
}

func TestLocationsStaleKeyWithoutALoginAsksForOne(t *testing.T) {
	f := locationsWith(t, savedProfile(amsterdam))
	f.logins.lookupErr = keyring.ErrNotFound
	if err := f.Connect(context.Background(), []privado.Server{amsterdam}); !errors.Is(err, ErrSignInNeeded) {
		t.Fatalf("error = %v, want ErrSignInNeeded", err)
	}
}
