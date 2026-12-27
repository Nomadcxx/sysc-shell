// Package privado reads PrivadoVPN's public server list and asks its servers
// for WireGuard keys.
package privado

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const (
	listURL        = "https://privadovpn.com/apps/servers_export.json"
	hostSuffix     = ".vpn.privado.io"
	userAgent      = "sysc-shell"
	requestTimeout = 10 * time.Second
	maxListBytes   = 1 << 20
	// savedLoadMargin is how much busier a server with a saved key may be and
	// still be chosen, so that keys are not requested needlessly.
	savedLoadMargin = 15
)

// Server is one entry of the list. Load is a percentage.
type Server struct {
	Country  string `json:"country"`
	City     string `json:"city"`
	Hostname string `json:"hostname"`
	IP       string `json:"ip"`
	Load     int    `json:"load"`
}

type City struct {
	Name    string
	Servers []Server
}

// Country is a country with servers in it. Code is "" for a name this package
// does not know.
type Country struct {
	Name, Code string
	Cities     []City
}

// Client talks to Privado. ListURL and keyURL are replaced by tests.
type Client struct {
	HTTP    *http.Client
	ListURL string
	keyURL  func(host string) string
}

func NewClient() *Client {
	return &Client{
		HTTP: &http.Client{
			Timeout: requestTimeout,
			// A redirect would carry the login to a host that was not checked.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		ListURL: listURL,
		keyURL:  func(host string) string { return "https://" + host + ":44121/api/1.0/login" },
	}
}

// validHost reports whether host is one of Privado's own servers: a single
// label under its domain. The list also names servers on other domains, and
// those are never sent a login.
func validHost(host string) bool {
	label, ok := strings.CutSuffix(host, hostSuffix)
	if !ok || label == "" || len(label) > 63 {
		return false
	}
	for _, c := range label {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// ParseServers reads the list and leaves out every entry the shell could not
// connect to. A list with none left is an error, so that it cannot replace a
// good one.
func ParseServers(body []byte) ([]Server, error) {
	if len(body) > maxListBytes {
		return nil, errors.New("privado: server list is too large")
	}
	var list struct {
		Servers []Server `json:"servers"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("privado: read server list: %w", err)
	}
	servers := slices.DeleteFunc(list.Servers, func(s Server) bool {
		_, err := netip.ParseAddr(s.IP)
		return err != nil || s.Country == "" || s.City == "" || !validHost(s.Hostname)
	})
	if len(servers) == 0 {
		return nil, errors.New("privado: server list has no usable servers")
	}
	return servers, nil
}

// Servers fetches the list. It returns the body too, for the caller's cache.
func (c *Client) Servers(ctx context.Context) ([]byte, []Server, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ListURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("privado: server list: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("privado: server list: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("privado: server list: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("privado: server list: %w", err)
	}
	servers, err := ParseServers(body)
	return body, servers, err
}

func byLoad(a, b Server) int {
	return cmp.Or(cmp.Compare(a.Load, b.Load), strings.Compare(a.Hostname, b.Hostname))
}

// Group arranges servers by country and city, both by name, with the least
// busy server of each city first.
func Group(servers []Server) []Country {
	sorted := slices.Clone(servers)
	slices.SortFunc(sorted, func(a, b Server) int {
		return cmp.Or(strings.Compare(a.Country, b.Country), strings.Compare(a.City, b.City), byLoad(a, b))
	})
	var out []Country
	for _, s := range sorted {
		if len(out) == 0 || out[len(out)-1].Name != s.Country {
			out = append(out, Country{Name: s.Country, Code: CountryCode(s.Country)})
		}
		country := &out[len(out)-1]
		if n := len(country.Cities); n == 0 || country.Cities[n-1].Name != s.City {
			country.Cities = append(country.Cities, City{Name: s.City})
		}
		city := &country.Cities[len(country.Cities)-1]
		city.Servers = append(city.Servers, s)
	}
	return out
}

// Pick chooses the least busy server, or a saved one that is nearly as free.
func Pick(servers []Server, saved func(host string) bool) (Server, bool) {
	if len(servers) == 0 {
		return Server{}, false
	}
	sorted := slices.SortedFunc(slices.Values(servers), byLoad)
	for _, s := range sorted {
		if s.Load-sorted[0].Load <= savedLoadMargin && saved(s.Hostname) {
			return s, true
		}
	}
	return sorted[0], true
}

// ProfileUUID is the identity of a server's NetworkManager profile: a version
// 5 UUID of its address, so the same server is always found again.
func ProfileUUID(host string) string {
	namespaceURL := []byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}
	id := sha1.Sum(append(namespaceURL, "https://"+host...))
	id[6] = id[6]&0x0f | 0x50
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

// InterfaceName is the tunnel's interface, within the kernel's 15 bytes.
func InterfaceName(host string) string {
	label, _, _ := strings.Cut(host, ".")
	name := "pv-" + label
	return name[:min(len(name), 15)]
}
