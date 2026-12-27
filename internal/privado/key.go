package privado

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
)

var (
	// ErrLoginRefused means Privado did not accept the username and password.
	ErrLoginRefused = errors.New("privado: login refused")
	// ErrKeyUnavailable means the server gave no usable key.
	ErrKeyUnavailable = errors.New("privado: could not get a key")
)

// Login is the VPN account's. It formats as nothing, so it cannot be logged by
// accident.
type Login struct{ Username, Password string }

func (Login) String() string   { return "privado login" }
func (Login) GoString() string { return "privado login" }

// Key is what one server issues for one account.
type Key struct{ PrivateKey, Address, ServerKey, Endpoint string }

func (Key) String() string   { return "privado key" }
func (Key) GoString() string { return "privado key" }

const defaultWireGuardPort = 51820

// Key asks a server for a WireGuard key. This is the request Privado's own
// apps make; it is not documented, so anything unexpected in the reply is
// treated as no key. Errors never carry the reply, because Privado repeats the
// username in it.
func (c *Client) Key(ctx context.Context, host string, l Login) (Key, error) {
	if !validHost(host) {
		return Key{}, fmt.Errorf("%w: not a Privado server", ErrKeyUnavailable)
	}
	body, err := json.Marshal(map[string]string{"Username": l.Username, "Password": l.Password})
	if err != nil {
		return Key{}, ErrKeyUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.keyURL(host), bytes.NewReader(body))
	if err != nil {
		return Key{}, ErrKeyUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrKeyUnavailable, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return Key{}, ErrLoginRefused
	default:
		return Key{}, fmt.Errorf("%w: HTTP %d", ErrKeyUnavailable, resp.StatusCode)
	}
	var reply struct {
		WGPrivateKey, WGIPAddress, ServerPublicKey, ServerIPAddress string
		ServerListeningPort                                         int
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply) != nil {
		return Key{}, fmt.Errorf("%w: unexpected reply", ErrKeyUnavailable)
	}
	address, _, _ := strings.Cut(reply.WGIPAddress, "/")
	client, clientErr := netip.ParseAddr(address)
	server, serverErr := netip.ParseAddr(reply.ServerIPAddress)
	port := reply.ServerListeningPort
	if port == 0 {
		port = defaultWireGuardPort
	}
	if !validKey(reply.WGPrivateKey) || !validKey(reply.ServerPublicKey) ||
		clientErr != nil || !client.Is4() || serverErr != nil || !server.Is4() || !server.IsGlobalUnicast() ||
		port < 1 || port > 65535 {
		return Key{}, fmt.Errorf("%w: unexpected reply", ErrKeyUnavailable)
	}
	return Key{
		PrivateKey: reply.WGPrivateKey, Address: client.String(), ServerKey: reply.ServerPublicKey,
		Endpoint: netip.AddrPortFrom(server, uint16(port)).String(),
	}, nil
}

func validKey(key string) bool {
	raw, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(raw) == 32
}
