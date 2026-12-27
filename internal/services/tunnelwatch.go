package services

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	tunnelSampleEvery = time.Second
	// tunnelSampleGap is a pause between samples that means the machine slept.
	tunnelSampleGap = 5 * time.Second
	// tunnelSilentAfter and tunnelSilentBytes separate a dead tunnel from an
	// idle one. Idle sends a 32-byte keepalive every 25 seconds and expects no
	// reply. Dead sends a 148-byte handshake every 5 seconds.
	tunnelSilentAfter = 20 * time.Second
	tunnelSilentBytes = 400
)

type tunnelSample struct {
	at time.Time
	tx uint64
}

// tunnelWatch works out from a WireGuard interface's byte counters whether the
// server is answering. The handshake time would say so directly, but reading
// it needs privileges the shell does not have.
type tunnelWatch struct {
	status VPNStatus
	last   time.Time
	rx     uint64
	// sent holds what was sent since the last reply, trimmed to the window.
	sent []tunnelSample
}

func (w *tunnelWatch) Observe(now time.Time, rx, tx uint64) VPNStatus {
	restarted := len(w.sent) > 0 && (rx < w.rx || tx < w.sent[len(w.sent)-1].tx)
	if w.status == 0 || restarted {
		w.status, w.rx, w.sent = VPNConnecting, 0, nil
	}
	answered := rx > w.rx
	if answered {
		w.status = VPNConnected
	}
	if answered || now.Sub(w.last) > tunnelSampleGap {
		w.sent = w.sent[:0]
	}
	w.last, w.rx = now, rx
	w.sent = append(w.sent, tunnelSample{now, tx})

	cutoff := now.Add(-tunnelSilentAfter)
	for len(w.sent) > 1 && !w.sent[1].at.After(cutoff) {
		w.sent = w.sent[1:]
	}
	oldest := w.sent[0]
	if w.status == VPNConnected && !oldest.at.After(cutoff) && tx-oldest.tx >= tunnelSilentBytes {
		w.status = VPNSilent
	}
	return w.status
}

// TunnelTraffic is what a tunnel's interface has received and sent, in bytes.
func TunnelTraffic(iface string) (rx, tx uint64, err error) { return readTunnelCounters(iface) }

// readTunnelCounters reads an interface's received and sent byte counts.
func readTunnelCounters(iface string) (rx, tx uint64, err error) {
	if iface == "" || len(iface) > 15 || iface == "." || iface == ".." || strings.ContainsRune(iface, '/') {
		return 0, 0, errors.New("services: invalid network interface name")
	}
	read := func(name string) (uint64, error) {
		raw, err := os.ReadFile(filepath.Join("/sys/class/net", iface, "statistics", name))
		if err != nil {
			return 0, err
		}
		return strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	}
	if rx, err = read("rx_bytes"); err != nil {
		return 0, 0, err
	}
	tx, err = read("tx_bytes")
	return rx, tx, err
}

// sampledTunnel reports whether a profile's state comes from its counters.
func sampledTunnel(p VPNProfile) bool {
	return p.Kind == VPNWireGuard && p.Interface != "" &&
		p.Status != VPNDisconnected && p.Status != VPNDisconnecting
}

// applyTunnelStatus replaces the state of each running WireGuard profile with
// what its counters show. It reads files, so it must not run under n.mu.
func (n *Network) applyTunnelStatus(profiles []VPNProfile, now time.Time) (active bool) {
	type counted struct{ rx, tx uint64 }
	counts := make(map[string]counted)
	for _, p := range profiles {
		if !sampledTunnel(p) {
			continue
		}
		active = true
		if rx, tx, err := n.counters(p.Interface); err == nil {
			counts[p.UUID] = counted{rx, tx}
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	running := make(map[string]*tunnelWatch)
	for i, p := range profiles {
		if !sampledTunnel(p) {
			continue
		}
		w := n.tunnels[p.UUID]
		if w == nil {
			w = &tunnelWatch{}
		}
		running[p.UUID] = w
		if c, ok := counts[p.UUID]; ok {
			profiles[i].Status = w.Observe(now, c.rx, c.tx)
		} else if w.status != 0 {
			profiles[i].Status = w.status
		}
	}
	n.tunnels = running
	return active
}

// observeTunnels takes one sample of every running tunnel and updates the
// cached profiles.
func (n *Network) observeTunnels(now time.Time) (active, changed bool) {
	n.vpnRefreshMu.Lock()
	defer n.vpnRefreshMu.Unlock()
	before := n.CachedVPNProfiles()
	after := n.CachedVPNProfiles()
	active = n.applyTunnelStatus(after, now)
	for i := range after {
		changed = changed || after[i].Status != before[i].Status
	}
	if changed {
		n.mu.Lock()
		n.vpns = after
		n.mu.Unlock()
	}
	return active, changed
}

// sampleTunnels runs while a WireGuard tunnel is up, and wakes readers only
// when its state changes.
func (n *Network) sampleTunnels() {
	tick := time.NewTicker(tunnelSampleEvery)
	defer tick.Stop()
	for {
		select {
		case <-n.tunnelStop:
			return
		case now := <-tick.C:
			active, changed := n.observeTunnels(now)
			if changed {
				n.poke()
			}
			if !active {
				n.mu.Lock()
				// A profile may have come up since the sample was taken.
				if !slices.ContainsFunc(n.vpns, sampledTunnel) {
					n.sampling = false
					n.mu.Unlock()
					return
				}
				n.mu.Unlock()
			}
		}
	}
}
