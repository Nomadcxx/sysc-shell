// Package privado lets another program choose a PrivadoVPN location the way
// the shell's Network panel does. NetworkManager holds the tunnels, so both can
// run at once and each shows what the other did.
package privado

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/keyring"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
	"github.com/Nomadcxx/sysc-shell/internal/services"
)

type (
	Server  = privado.Server
	City    = privado.City
	Country = privado.Country
	// Login formats as a fixed word, never as its contents.
	Login = privado.Login
	// SignInError is ErrSignInNeeded with the server that asked for it.
	SignInError = services.SignInError
)

var (
	ErrSignInNeeded   = services.ErrSignInNeeded
	ErrLoginNotSaved  = services.ErrLoginNotSaved
	ErrNoAnswer       = services.ErrNoAnswer
	ErrBusy           = services.ErrVPNBusy
	ErrTunnelInWay    = services.ErrTunnelInWay
	ErrLoginRefused   = privado.ErrLoginRefused
	ErrKeyUnavailable = privado.ErrKeyUnavailable
	ErrKeyringLocked  = keyring.ErrLocked
)

// ProfileUUID is the NetworkManager profile a server is saved as.
func ProfileUUID(host string) string { return privado.ProfileUUID(host) }

type Status int

const (
	Off Status = iota
	Connecting
	Connected
	// Silent is a tunnel that is up but whose server stopped answering.
	Silent
)

// Place is where a tunnel goes. A tunnel that is not PrivadoVPN's has its name
// as the city and no country.
type Place struct{ City, Country, Code string }

type Snapshot struct {
	Status Status
	// Place is the location Status is about, and Up the tunnel that carries
	// traffic now. They differ while switching.
	Place, Up Place
	// Last is the location the main switch turns on, if one has been used.
	Last               Place
	Address, Interface string
	Countries          []Country
	ListErr            error
}

type network interface {
	CachedVPNProfiles() []services.VPNProfile
	RefreshVPNProfiles() error
	DisconnectVPN(uuid string) error
	LastVPN() string
	Changes() <-chan services.NetworkState
	Close()
}

type locations interface {
	Refresh(ctx context.Context) error
	Cached() ([]Country, error)
	Server(uuid string) (Server, bool)
	Pending() (Server, bool)
	Failure(country string) (Server, error)
	Connect(ctx context.Context, servers []Server) error
	SignIn(ctx context.Context, login Login, servers []Server) error
	TurnOn(ctx context.Context) error
	Cancel()
}

// Client controls the VPN. Snapshot and Failure read cached state; the other
// methods wait on the network or on NetworkManager.
type Client struct {
	network network
	locations
	changes chan struct{}
	stop    chan struct{}
}

func newClient(n network, l locations) *Client {
	return &Client{network: n, locations: l, changes: make(chan struct{}, 1), stop: make(chan struct{})}
}

// Open connects to NetworkManager. It contacts nobody else.
func Open() (*Client, error) {
	n, err := services.NewVPNNetwork()
	if err != nil {
		return nil, err
	}
	if _, err := n.Acquire(); err != nil {
		n.Close()
		return nil, err
	}
	c := newClient(n, services.NewLocations(n))
	go c.watch()
	return c, nil
}

// refreshEvery covers what NetworkManager does not announce, such as a file
// written by the shell.
const refreshEvery = 5 * time.Second

func (c *Client) watch() {
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		_ = c.network.RefreshVPNProfiles()
		select {
		case c.changes <- struct{}{}:
		default:
		}
		select {
		case <-c.stop:
			return
		case <-tick.C:
		case <-c.network.Changes():
		}
	}
}

// Changes reports that a new Snapshot may differ from the last.
func (c *Client) Changes() <-chan struct{} { return c.changes }

// Close leaves a tunnel that is up as it is.
func (c *Client) Close() {
	c.Cancel()
	close(c.stop)
	c.network.Close()
}

func (c *Client) Snapshot() Snapshot {
	var s Snapshot
	s.Countries, s.ListErr = c.Cached()
	last := c.network.LastVPN()
	if server, ok := c.Server(last); ok {
		s.Last = placeOf(server)
	} else {
		for _, p := range c.network.CachedVPNProfiles() {
			if p.UUID == last {
				s.Last = c.place(p)
			}
		}
	}
	up, coming := c.tunnels()
	if up != nil {
		s.Status, s.Up = Connected, c.place(*up)
		if up.Status == services.VPNSilent {
			s.Status = Silent
		}
		s.Place, s.Address, s.Interface = s.Up, up.Address, up.Interface
	}
	if server, ok := c.Pending(); ok {
		s.Status, s.Place = Connecting, placeOf(server)
	} else if coming != nil {
		s.Status, s.Place = Connecting, c.place(*coming)
	}
	return s
}

// TurnOff ends what the main switch shows: a connect in progress, or else the
// tunnel that is up.
func (c *Client) TurnOff() error {
	if _, ok := c.Pending(); ok {
		c.Cancel()
		return nil
	}
	up, coming := c.tunnels()
	switch {
	case coming != nil:
		return c.network.DisconnectVPN(coming.UUID)
	case up != nil:
		return c.network.DisconnectVPN(up.UUID)
	}
	return nil
}

func (c *Client) tunnels() (up, coming *services.VPNProfile) {
	for _, p := range c.network.CachedVPNProfiles() {
		if !p.FullTunnel {
			continue
		}
		switch p.Status {
		case services.VPNConnected, services.VPNSilent:
			up = &p
		case services.VPNConnecting:
			coming = &p
		}
	}
	return up, coming
}

func (c *Client) place(p services.VPNProfile) Place {
	if server, ok := c.Server(p.UUID); ok {
		return placeOf(server)
	}
	// Before the list has loaded, a saved location still says where it goes.
	if i := strings.LastIndex(p.Name, ", "); i > 0 && len(p.Name)-i == 4 {
		return Place{City: p.Name[:i], Code: strings.ToUpper(p.Name[i+2:])}
	}
	return Place{City: p.Name}
}

func placeOf(s Server) Place {
	return Place{City: s.City, Country: s.Country, Code: privado.CountryCode(s.Country)}
}

// Traffic is what the tunnel has received and sent, in bytes.
func Traffic(iface string) (rx, tx uint64, err error) { return services.TunnelTraffic(iface) }

// CountryServers is every server of a country.
func CountryServers(c Country) (all []Server) {
	for _, city := range c.Cities {
		all = append(all, city.Servers...)
	}
	return all
}

// AllServers is every server of the list, for the least busy one anywhere.
func AllServers(countries []Country) (all []Server) {
	for _, c := range countries {
		all = slices.Concat(all, CountryServers(c))
	}
	return all
}

// NeedsSignIn returns the server that asked for a login, if that is what err
// says.
func NeedsSignIn(err error) (Server, bool) {
	var needed *SignInError
	if errors.As(err, &needed) {
		return needed.Server, true
	}
	return Server{}, false
}
