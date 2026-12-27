package privado

import (
	"context"
	"errors"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/services"
)

var sydney = Server{Country: "Australia", City: "Sydney", Hostname: "syd-001.vpn.privado.io", Load: 37}

type fakeNetwork struct {
	profiles []services.VPNProfile
	off      []string
	changes  chan services.NetworkState
	closed   bool
}

func (f *fakeNetwork) CachedVPNProfiles() []services.VPNProfile { return f.profiles }
func (f *fakeNetwork) RefreshVPNProfiles() error                { return nil }
func (f *fakeNetwork) DisconnectVPN(uuid string) error          { f.off = append(f.off, uuid); return nil }
func (f *fakeNetwork) LastVPN() string                          { return ProfileUUID(sydney.Hostname) }
func (f *fakeNetwork) Changes() <-chan services.NetworkState    { return f.changes }
func (f *fakeNetwork) Close()                                   { f.closed = true }

type fakeLocations struct {
	pending  *Server
	canceled int
}

func (f *fakeLocations) Refresh(context.Context) error { return nil }
func (f *fakeLocations) Cached() ([]Country, error) {
	return []Country{{Name: "Australia", Code: "AU", Cities: []City{{Name: "Sydney", Servers: []Server{sydney}}}}}, nil
}
func (f *fakeLocations) Server(uuid string) (Server, bool) {
	return sydney, uuid == ProfileUUID(sydney.Hostname)
}
func (f *fakeLocations) Pending() (Server, bool) {
	if f.pending == nil {
		return Server{}, false
	}
	return *f.pending, true
}
func (f *fakeLocations) Failure(string) (Server, error)                { return Server{}, nil }
func (f *fakeLocations) Connect(context.Context, []Server) error       { return nil }
func (f *fakeLocations) SignIn(context.Context, Login, []Server) error { return nil }
func (f *fakeLocations) TurnOn(context.Context) error                  { return nil }
func (f *fakeLocations) Cancel()                                       { f.canceled++ }

func profile(status services.VPNStatus) services.VPNProfile {
	return services.VPNProfile{UUID: ProfileUUID(sydney.Hostname), Name: "Sydney, AU", Kind: services.VPNWireGuard,
		FullTunnel: true, Status: status, Interface: "privado-syd", Address: "100.64.12.7"}
}

func TestSnapshotStates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  services.VPNStatus
		pending *Server
		want    Status
	}{
		{"off", services.VPNDisconnected, nil, Off},
		{"waiting for the server", services.VPNConnecting, nil, Connecting},
		{"answered", services.VPNConnected, nil, Connected},
		{"stopped answering", services.VPNSilent, nil, Silent},
		{"asking for a key", services.VPNDisconnected, &sydney, Connecting},
	} {
		c := newClient(&fakeNetwork{profiles: []services.VPNProfile{profile(tc.status)}}, &fakeLocations{pending: tc.pending})
		s := c.Snapshot()
		if s.Status != tc.want {
			t.Errorf("%s: status %v, want %v", tc.name, s.Status, tc.want)
		}
		if tc.want != Off && (s.Place.City != "Sydney" || s.Place.Code != "AU") {
			t.Errorf("%s: place %+v", tc.name, s.Place)
		}
		if s.Last.City != "Sydney" || len(s.Countries) != 1 {
			t.Errorf("%s: last %+v, %d countries", tc.name, s.Last, len(s.Countries))
		}
	}
}

// Switching from one place to another keeps the first one up until the second
// answers, and both are worth showing.
func TestSnapshotWhileSwitching(t *testing.T) {
	c := newClient(&fakeNetwork{profiles: []services.VPNProfile{profile(services.VPNConnected)}},
		&fakeLocations{pending: &Server{Country: "Sweden", City: "Stockholm"}})
	s := c.Snapshot()
	if s.Status != Connecting || s.Place.City != "Stockholm" || s.Up.City != "Sydney" || s.Address != "100.64.12.7" {
		t.Errorf("switching = %+v", s)
	}
}

// Until the list has been fetched, the saved connection says where it went.
func TestSnapshotNamesTheLastPlaceWithoutAList(t *testing.T) {
	p := profile(services.VPNDisconnected)
	s := newClient(&fakeNetwork{profiles: []services.VPNProfile{p}}, noList{&fakeLocations{}}).Snapshot()
	if s.Last != (Place{City: "Sydney", Code: "AU"}) {
		t.Errorf("last = %+v", s.Last)
	}
}

type noList struct{ *fakeLocations }

func (noList) Cached() ([]Country, error)   { return nil, nil }
func (noList) Server(string) (Server, bool) { return Server{}, false }

// A tunnel from elsewhere is still the VPN that is on.
func TestSnapshotNamesAnImportedTunnel(t *testing.T) {
	p := profile(services.VPNConnected)
	p.UUID, p.Name = "11111111-1111-4111-8111-111111111111", "Work"
	s := newClient(&fakeNetwork{profiles: []services.VPNProfile{p}}, &fakeLocations{}).Snapshot()
	if s.Status != Connected || s.Place.City != "Work" || s.Place.Code != "" {
		t.Errorf("imported tunnel = %+v", s)
	}
}

func TestTurnOff(t *testing.T) {
	n, l := &fakeNetwork{profiles: []services.VPNProfile{profile(services.VPNConnected)}}, &fakeLocations{}
	c := newClient(n, l)
	if err := c.TurnOff(); err != nil || len(n.off) != 1 {
		t.Fatalf("turn off: %v, disconnected %q", err, n.off)
	}
	// While another location is coming up, the switch cancels that and leaves
	// the tunnel that is up alone.
	l.pending = &sydney
	if err := c.TurnOff(); err != nil || l.canceled != 1 || len(n.off) != 1 {
		t.Fatalf("cancel: %v, cancelled %d, disconnected %q", err, l.canceled, n.off)
	}
}

func TestErrorsKeepTheirMeaning(t *testing.T) {
	if !errors.Is(ErrNoAnswer, services.ErrNoAnswer) || !errors.Is(&services.SignInError{}, ErrSignInNeeded) {
		t.Error("a caller cannot tell the errors apart")
	}
}
