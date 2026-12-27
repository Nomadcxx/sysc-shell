package services

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	// firstTunnelMetric is NetworkManager's own default for WireGuard. A
	// tunnel replacing another uses a higher metric, so traffic stays on the
	// old one until it is taken down.
	firstTunnelMetric = 50
	tunnelMetricStep  = 10

	tunnelAnswerTimeout = 10 * time.Second
	tunnelAnswerPoll    = 100 * time.Millisecond
)

var (
	// ErrNoAnswer means the tunnel came up but its server sent nothing back.
	ErrNoAnswer = errors.New("services: the VPN server did not answer")
	// ErrVPNBusy means another profile is still connecting.
	ErrVPNBusy = errors.New("services: another VPN connection is in progress")
)

// ErrTunnelInWay means a VPN that something else started has to be turned off
// before another can come up.
var ErrTunnelInWay = errors.New("services: another VPN has to be turned off first")

// ConnectVPN brings a profile up. A full tunnel replaces the one before it, and
// only once its own server has answered. If that never happens it is taken
// down again and the earlier tunnel is left as it was.
//
// DisconnectVPN on the same profile cancels the wait, which is why the two use
// separate locks. A cancelled connect is not an error.
func (n *Network) ConnectVPN(uuid string) error {
	return n.connectVPN(context.Background(), uuid)
}

// connectVPN is ConnectVPN with a second way to cancel: ending ctx also stops a
// connect that NetworkManager has not started yet.
func (n *Network) connectVPN(ctx context.Context, uuid string) error {
	if !validVPNUUID(uuid) {
		return errors.New("services: invalid VPN profile identity")
	}
	if !n.vpnConnectMu.TryLock() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.connecting == uuid {
			return nil
		}
		return ErrVPNBusy
	}
	defer n.vpnConnectMu.Unlock()
	n.setConnecting(uuid)
	defer n.setConnecting("")

	profile, replaced := n.vpnReplacement(uuid)
	switch profile.Status {
	case VPNConnecting, VPNConnected, VPNSilent:
		return nil
	}
	if profile.Kind == VPNWireGuard && tunnelInWay(replaced) {
		return ErrTunnelInWay
	}
	if profile.FullTunnel {
		metric := int64(firstTunnelMetric)
		for _, old := range replaced {
			metric = max(metric, max(old.Metric, firstTunnelMetric)+tunnelMetricStep)
		}
		if err := n.be.PrepareTunnel(uuid, metric); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := n.be.ConnectVPN(uuid); err != nil {
		return err
	}
	_ = n.RefreshVPNProfiles()
	if !profile.FullTunnel {
		return nil
	}
	if profile.Kind == VPNWireGuard {
		up, err := n.awaitAnswer(ctx, uuid)
		if err != nil || !up {
			return err
		}
	}
	n.setLastVPN(uuid)
	var failed error
	for _, old := range replaced {
		failed = errors.Join(failed, n.be.DisconnectVPN(old.UUID))
	}
	_ = n.RefreshVPNProfiles()
	return failed
}

func (n *Network) setConnecting(uuid string) {
	n.mu.Lock()
	n.connecting = uuid
	n.mu.Unlock()
}

// vpnReplacement finds a profile and the running full tunnels it would replace.
func (n *Network) vpnReplacement(uuid string) (profile VPNProfile, replaced []VPNProfile) {
	for _, p := range n.CachedVPNProfiles() {
		switch {
		case p.UUID == uuid:
			profile = p
		case p.FullTunnel && p.Status != VPNDisconnected && p.Status != VPNDisconnecting:
			replaced = append(replaced, p)
		}
	}
	return profile, replaced
}

// tunnelInWay reports whether a running tunnel would swallow the handshake of
// another WireGuard tunnel.
func tunnelInWay(running []VPNProfile) bool {
	return slices.ContainsFunc(running, func(p VPNProfile) bool { return p.OwnMark })
}

// awaitAnswer waits for the server's first reply. It reports false without an
// error when the connect was cancelled.
func (n *Network) awaitAnswer(ctx context.Context, uuid string) (up bool, err error) {
	poll := time.NewTicker(tunnelAnswerPoll)
	defer poll.Stop()
	deadline := time.NewTimer(n.answerTimeout)
	defer deadline.Stop()
	takeDown := func() error {
		n.vpnDisconnectMu.Lock()
		defer n.vpnDisconnectMu.Unlock()
		err := n.be.DisconnectVPN(uuid)
		_ = n.RefreshVPNProfiles()
		return err
	}
	for {
		if ctx.Err() != nil {
			return false, takeDown()
		}
		n.observeTunnels(time.Now())
		switch status, saved := n.cachedVPNStatus(uuid); {
		case saved && status == VPNConnected:
			return true, nil
		case !saved, status == VPNDisconnected, status == VPNDisconnecting:
			// Without a profile it was removed, which cancels as turning it off does.
			return false, nil
		}
		select {
		case <-poll.C:
		case <-n.tunnelStop:
			return false, nil
		case <-ctx.Done():
		case <-deadline.C:
			return false, errors.Join(ErrNoAnswer, takeDown())
		}
	}
}

// LastVPN is the full tunnel the main switch turns on, or "" before one has
// been used.
func (n *Network) LastVPN() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lastVPN
}

type vpnState struct {
	LastUUID string `json:"last_uuid"`
}

// vpnStatePath is $XDG_STATE_HOME/sysc-shell/network/vpn.json. The last VPN
// changes without the user editing anything, so it is state.
func vpnStatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "sysc-shell", "network", "vpn.json")
}

func loadLastVPN() string {
	raw, err := os.ReadFile(vpnStatePath())
	if err != nil {
		return ""
	}
	var state vpnState
	if json.Unmarshal(raw, &state) != nil || !validVPNUUID(state.LastUUID) {
		return ""
	}
	return state.LastUUID
}

// reloadLastVPN picks up a tunnel that another program, such as the PrivadoVPN
// plugin, turned on.
func (n *Network) reloadLastVPN() {
	if last := loadLastVPN(); last != "" {
		n.mu.Lock()
		n.lastVPN = last
		n.mu.Unlock()
	}
}

// setLastVPN remembers a tunnel. Losing the file costs one choice of location,
// so a failed write does not fail the connection.
func (n *Network) setLastVPN(uuid string) {
	n.mu.Lock()
	n.lastVPN = uuid
	n.mu.Unlock()
	raw, err := json.Marshal(vpnState{LastUUID: uuid})
	if err != nil {
		return
	}
	_ = writeStateFile(vpnStatePath(), raw)
}

// writeStateFile replaces a file in one step, so a reader never sees half of
// it.
func writeStateFile(path string, data []byte) error {
	if path == "" {
		return errors.New("services: no home directory for state")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
