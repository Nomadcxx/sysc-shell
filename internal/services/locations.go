package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/keyring"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
)

const (
	privadoKeyring      = "sysc-privado"
	privadoKeyringLabel = "PrivadoVPN"
	locationListMaxAge  = time.Hour
)

var (
	// ErrSignInNeeded means a location needs a key and no login is stored.
	ErrSignInNeeded = errors.New("services: sign in to PrivadoVPN first")
	// ErrLoginNotSaved means a login worked but the keyring did not keep it.
	ErrLoginNotSaved = errors.New("services: the PrivadoVPN login was not saved")
)

// SignInError is ErrSignInNeeded with the server that asked for it, so that
// signing in continues to the same place.
type SignInError struct{ Server privado.Server }

func (e *SignInError) Error() string { return ErrSignInNeeded.Error() }
func (e *SignInError) Unwrap() error { return ErrSignInNeeded }

type locationFailure struct {
	server privado.Server
	err    error
}

type privadoAPI interface {
	Servers(ctx context.Context) ([]byte, []privado.Server, error)
	Key(ctx context.Context, host string, l privado.Login) (privado.Key, error)
}

type loginStore interface {
	Lookup(ctx context.Context, service string) (username, secret string, err error)
	Save(ctx context.Context, service, label, username, secret string) error
	Close() error
}

// Locations connects to PrivadoVPN servers by place. Each server becomes a
// NetworkManager profile the first time it is used. After that, connecting
// needs neither the login nor Privado's key service.
//
// Refresh, Connect, SignIn and TurnOn wait on the network, so they must run
// off Registry.mu and the Wayland owner. The rest only read cached state.
type Locations struct {
	network    *Network
	privado    privadoAPI
	openLogins func() (loginStore, error)
	now        func() time.Time

	// attempt is held for the length of one connection attempt.
	attempt   sync.Mutex
	refreshMu sync.Mutex

	mu        sync.Mutex
	loaded    bool
	servers   []privado.Server
	countries []privado.Country
	byProfile map[string]privado.Server
	fetchedAt time.Time
	listErr   error
	failures  map[string]locationFailure
	pending   *privado.Server
	cancel    context.CancelFunc
	// refused stops a login that Privado turned down from being sent again.
	refused bool
}

func NewLocations(n *Network) *Locations {
	return &Locations{
		network: n,
		privado: privado.NewClient(),
		openLogins: func() (loginStore, error) {
			store, err := keyring.Open()
			if err != nil {
				return nil, err
			}
			return store, nil
		},
		now:      time.Now,
		failures: make(map[string]locationFailure),
	}
}

func locationCachePath() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "sysc-shell", "privado", "servers.json")
}

// load starts from the list an earlier run saved. An unreadable file counts as
// none.
func (l *Locations) load() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loaded {
		return
	}
	l.loaded = true
	path := locationCachePath()
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if servers, err := privado.ParseServers(raw); err == nil {
		l.setServers(servers, info.ModTime())
	}
}

// setServers must run under mu.
func (l *Locations) setServers(servers []privado.Server, at time.Time) {
	l.servers, l.countries, l.fetchedAt = servers, privado.Group(servers), at
	l.byProfile = make(map[string]privado.Server, len(servers))
	for _, s := range servers {
		l.byProfile[privado.ProfileUUID(s.Hostname)] = s
	}
}

// Server finds the listed server a profile is for.
func (l *Locations) Server(uuid string) (privado.Server, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.byProfile[uuid]
	return s, ok
}

// Refresh fetches the server list when the last one is over an hour old. A
// failure keeps the list it has.
func (l *Locations) Refresh(ctx context.Context) error {
	l.refreshMu.Lock()
	defer l.refreshMu.Unlock()
	l.load()
	l.mu.Lock()
	age := l.now().Sub(l.fetchedAt)
	fresh := len(l.servers) > 0 && age >= 0 && age < locationListMaxAge
	l.mu.Unlock()
	if fresh {
		return nil
	}
	raw, servers, err := l.privado.Servers(ctx)
	l.mu.Lock()
	l.listErr = err
	if err == nil {
		l.setServers(servers, l.now())
	}
	l.mu.Unlock()
	if err == nil {
		// Without the file the next start fetches again, which is all it costs.
		_ = writeStateFile(locationCachePath(), raw)
	}
	l.network.poke()
	return err
}

// Cached returns the last good list and the error of the last fetch, if it
// failed. The list is shared: callers must not change it.
func (l *Locations) Cached() ([]privado.Country, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.countries, l.listErr
}

// Failure is the last attempt at a country, if it failed.
func (l *Locations) Failure(country string) (privado.Server, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.failures[country]
	return f.server, f.err
}

// Pending is the server being connected to, from the choice until it answers.
func (l *Locations) Pending() (privado.Server, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		return privado.Server{}, false
	}
	return *l.pending, true
}

// Cancel ends the attempt in progress. The earlier tunnel stays up.
func (l *Locations) Cancel() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
}

// Connect goes to the least busy of servers, preferring one that already has
// a profile.
func (l *Locations) Connect(ctx context.Context, servers []privado.Server) error {
	server, ok := privado.Pick(servers, l.saved)
	if !ok {
		return errors.New("services: no VPN server to connect to")
	}
	return l.try(ctx, server, func(ctx context.Context) error { return l.connect(ctx, server) })
}

// SignIn connects with a new login, and stores it once Privado has accepted
// it.
func (l *Locations) SignIn(ctx context.Context, login privado.Login, servers []privado.Server) error {
	server, ok := privado.Pick(servers, l.saved)
	if !ok {
		return errors.New("services: no VPN server to connect to")
	}
	var stored error
	err := l.try(ctx, server, func(ctx context.Context) error {
		if err := l.issue(ctx, server, login); err != nil {
			return err
		}
		stored = l.store(ctx, login)
		return l.network.connectVPN(ctx, privado.ProfileUUID(server.Hostname))
	})
	if err == nil && stored != nil {
		return fmt.Errorf("%w: %w", ErrLoginNotSaved, stored)
	}
	return err
}

// TurnOn is the main switch: the tunnel used last, or the least busy location
// before there is one.
func (l *Locations) TurnOn(ctx context.Context) error {
	l.load()
	l.mu.Lock()
	servers := l.servers
	l.mu.Unlock()
	l.network.reloadLastVPN()
	last := l.network.LastVPN()
	if s, ok := l.Server(last); ok {
		return l.Connect(ctx, []privado.Server{s})
	}
	for _, p := range l.network.CachedVPNProfiles() {
		if p.UUID == last {
			return l.network.connectVPN(ctx, last)
		}
	}
	return l.Connect(ctx, servers)
}

func (l *Locations) saved(host string) bool {
	uuid := privado.ProfileUUID(host)
	return slices.ContainsFunc(l.network.CachedVPNProfiles(), func(p VPNProfile) bool { return p.UUID == uuid })
}

// try runs one attempt and records how it ended.
func (l *Locations) try(ctx context.Context, server privado.Server, run func(context.Context) error) error {
	if !l.attempt.TryLock() {
		return ErrVPNBusy
	}
	defer l.attempt.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	l.pending, l.cancel = &server, cancel
	delete(l.failures, server.Country)
	l.mu.Unlock()
	l.network.poke()

	err := run(ctx)
	if ctx.Err() != nil {
		err = nil
	}
	l.mu.Lock()
	l.pending, l.cancel = nil, nil
	if err != nil && !errors.Is(err, ErrSignInNeeded) && !errors.Is(err, ErrVPNBusy) {
		l.failures[server.Country] = locationFailure{server, err}
	}
	l.mu.Unlock()
	l.network.poke()
	return err
}

func (l *Locations) connect(ctx context.Context, server privado.Server) error {
	uuid := privado.ProfileUUID(server.Hostname)
	if _, running := l.network.vpnReplacement(uuid); tunnelInWay(running) {
		return ErrTunnelInWay // before asking for a key that could not be used
	}
	var unanswered error
	if l.saved(server.Hostname) {
		err := l.network.connectVPN(ctx, uuid)
		if !errors.Is(err, ErrNoAnswer) || ctx.Err() != nil {
			return err
		}
		// The saved key may have expired. Ask for another, once.
		unanswered = err
	}
	login, err := l.login(ctx)
	if errors.Is(err, ErrSignInNeeded) {
		err = &SignInError{Server: server}
	}
	if err == nil {
		err = l.issue(ctx, server, login)
	}
	if err != nil {
		if unanswered != nil && !errors.Is(err, privado.ErrLoginRefused) && !errors.Is(err, ErrSignInNeeded) {
			return unanswered
		}
		return err
	}
	return l.network.connectVPN(ctx, uuid)
}

// login reads the stored login. The keyring may ask the user to unlock it.
func (l *Locations) login(ctx context.Context) (privado.Login, error) {
	l.mu.Lock()
	refused := l.refused
	l.mu.Unlock()
	if refused {
		return privado.Login{}, privado.ErrLoginRefused
	}
	store, err := l.openLogins()
	if errors.Is(err, keyring.ErrUnavailable) {
		return privado.Login{}, ErrSignInNeeded // nowhere to keep one, so ask each time
	}
	if err != nil {
		return privado.Login{}, err
	}
	defer store.Close()
	username, secret, err := store.Lookup(ctx, privadoKeyring)
	if errors.Is(err, keyring.ErrNotFound) || errors.Is(err, keyring.ErrUnavailable) {
		return privado.Login{}, ErrSignInNeeded
	}
	return privado.Login{Username: username, Password: secret}, err
}

func (l *Locations) store(ctx context.Context, login privado.Login) error {
	store, err := l.openLogins()
	if err != nil {
		return err
	}
	defer store.Close()
	return store.Save(ctx, privadoKeyring, privadoKeyringLabel, login.Username, login.Password)
}

// issue gets a key from a server and saves it as a profile.
func (l *Locations) issue(ctx context.Context, server privado.Server, login privado.Login) error {
	key, err := l.privado.Key(ctx, server.Hostname, login)
	l.mu.Lock()
	if err == nil || errors.Is(err, privado.ErrLoginRefused) {
		l.refused = err != nil
	}
	l.mu.Unlock()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	place := privado.CountryCode(server.Country)
	if place == "" {
		place = server.Country
	}
	err = l.network.SaveWireGuard(WireGuardProfile{
		UUID: privado.ProfileUUID(server.Hostname), Name: server.City + ", " + place,
		Interface: privado.InterfaceName(server.Hostname), Address: key.Address,
		PrivateKey: key.PrivateKey, PeerKey: key.ServerKey, Endpoint: key.Endpoint,
	})
	if err != nil {
		return err
	}
	return l.network.RefreshVPNProfiles()
}
