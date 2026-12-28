package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	oldTunnel = "77777777-7777-4777-8777-777777777777"
	newTunnel = "88888888-8888-4888-8888-888888888888"
	homeLab   = "99999999-9999-4999-8999-999999999999"
)

// switchBackend keeps NetworkManager's view of a few profiles and records the
// order in which they are changed. A tunnel's server answers when answers says
// so.
type switchBackend struct {
	fakeBackend
	mu       sync.Mutex
	profiles []VPNProfile
	answers  map[string]bool
	calls    []string
	// during runs inside the named call, before it takes effect.
	during map[string]func()
}

func (b *switchBackend) hook(call string) {
	if f := b.during[call]; f != nil {
		f()
	}
}

func newSwitchBackend(profiles ...VPNProfile) *switchBackend {
	for i := range profiles {
		p := &profiles[i]
		if p.Kind == 0 {
			p.Kind = VPNWireGuard
		}
		if p.Status == 0 {
			p.Status = VPNDisconnected
		}
		if p.Status != VPNDisconnected {
			p.Interface = "if-" + p.UUID[:4]
		}
	}
	return &switchBackend{profiles: profiles, answers: map[string]bool{oldTunnel: true, homeLab: true}}
}

func (b *switchBackend) VPNProfiles() ([]VPNProfile, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.profiles), nil
}

func (b *switchBackend) set(uuid string, change func(*VPNProfile)) {
	for i := range b.profiles {
		if b.profiles[i].UUID == uuid {
			change(&b.profiles[i])
		}
	}
}

func (b *switchBackend) RemoveVPN(uuid string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "remove "+uuid[:4])
	b.profiles = slices.DeleteFunc(b.profiles, func(p VPNProfile) bool { return p.UUID == uuid })
	return nil
}

func (b *switchBackend) PrepareTunnel(uuid string, metric int64) error {
	b.hook("prepare")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, fmt.Sprintf("prepare %s %d", uuid[:4], metric))
	b.set(uuid, func(p *VPNProfile) { p.Metric = metric })
	return nil
}

func (b *switchBackend) ConnectVPN(uuid string) error {
	b.hook("connect")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "connect "+uuid[:4])
	b.set(uuid, func(p *VPNProfile) {
		p.Status, p.Interface = VPNConnecting, "if-"+uuid[:4]
		if p.Kind == VPNPlugin {
			p.Status = VPNConnected
		}
	})
	return nil
}

func (b *switchBackend) DisconnectVPN(uuid string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "disconnect "+uuid[:4])
	b.set(uuid, func(p *VPNProfile) { p.Status, p.Interface = VPNDisconnected, "" })
	return nil
}

func (b *switchBackend) counters(iface string) (rx, tx uint64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for uuid, ok := range b.answers {
		if ok && iface == "if-"+uuid[:4] {
			return 92, 148, nil
		}
	}
	return 0, 148, nil
}

func (b *switchBackend) log() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *switchBackend) answer(uuid string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers[uuid] = true
}

func switchNetwork(t *testing.T, b *switchBackend) *Network {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	n := NewNetwork(b)
	t.Cleanup(n.Close)
	n.counters = b.counters
	n.answerTimeout = 300 * time.Millisecond
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantCalls(t *testing.T, b *switchBackend, want ...string) {
	t.Helper()
	if got := b.log(); !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func waitForCall(t *testing.T, b *switchBackend, call string) {
	t.Helper()
	for range 200 {
		if slices.Contains(b.log(), call) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%q never happened; calls = %q", call, b.log())
}

func TestVPNSwitchFirstConnect(t *testing.T) {
	b := newSwitchBackend(VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1})
	b.answer(newTunnel)
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, b, "prepare 8888 50", "connect 8888")
	if n.LastVPN() != newTunnel {
		t.Fatalf("last VPN = %q", n.LastVPN())
	}
}

func TestVPNSwitchDropsTheOldTunnelOnlyAfterAReply(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, Metric: 50},
		VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1},
		VPNProfile{UUID: homeLab, Status: VPNConnecting, Metric: 900},
	)
	n := switchNetwork(t, b)
	n.answerTimeout = 5 * time.Second
	done := make(chan error, 1)
	go func() { done <- n.ConnectVPN(newTunnel) }()
	waitForCall(t, b, "connect 8888")
	time.Sleep(50 * time.Millisecond)
	wantCalls(t, b, "prepare 8888 60", "connect 8888")
	b.answer(newTunnel)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantCalls(t, b, "prepare 8888 60", "connect 8888", "disconnect 7777")
}

func TestVPNSwitchKeepsTheOldTunnelWhenTheNewOneIsSilent(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, Metric: 60},
		VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1},
	)
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(newTunnel); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("error = %v, want ErrNoAnswer", err)
	}
	wantCalls(t, b, "prepare 8888 70", "connect 8888", "disconnect 8888")
	if n.LastVPN() != "" {
		t.Fatalf("a failed attempt became the last VPN: %q", n.LastVPN())
	}
}

func TestVPNSwitchCancelKeepsTheOldTunnel(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, Metric: 50},
		VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1},
	)
	n := switchNetwork(t, b)
	n.answerTimeout = 30 * time.Second
	done := make(chan error, 1)
	go func() { done <- n.ConnectVPN(newTunnel) }()
	waitForCall(t, b, "connect 8888")
	if err := n.ConnectVPN(homeLab); !errors.Is(err, ErrVPNBusy) {
		t.Fatalf("second connect = %v, want ErrVPNBusy", err)
	}
	if err := n.ConnectVPN(newTunnel); err != nil {
		t.Fatalf("repeating the same connect = %v, want no error", err)
	}
	if err := n.DisconnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancelled connect = %v, want no error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not end the wait")
	}
	wantCalls(t, b, "prepare 8888 60", "connect 8888", "disconnect 8888")
}

func TestVPNSwitchLeavesPrivateNetworksAlone(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, Metric: 50},
		VPNProfile{UUID: homeLab, Metric: -1},
	)
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(homeLab); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, b, "connect 9999")
	if n.LastVPN() != "" {
		t.Fatal("a private network became the VPN the main switch turns on")
	}
}

func TestVPNSwitchToAPluginVPNDropsTheTunnel(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, Metric: 50},
		VPNProfile{UUID: newTunnel, FullTunnel: true, Kind: VPNPlugin, Metric: -1},
	)
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, b, "prepare 8888 60", "connect 8888", "disconnect 7777")
}

func TestLastVPNSurvivesARestart(t *testing.T) {
	b := newSwitchBackend(VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1})
	b.answer(newTunnel)
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	again := NewNetwork(b)
	defer again.Close()
	if again.LastVPN() != newTunnel {
		t.Fatalf("last VPN after a restart = %q", again.LastVPN())
	}
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "sysc-shell", "network", "vpn.json")
	for _, bad := range []string{"{", `{"last_uuid":"../../x"}`, ""} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		corrupt := NewNetwork(b)
		if got := corrupt.LastVPN(); got != "" {
			t.Errorf("state %q gave last VPN %q", bad, got)
		}
		corrupt.Close()
	}
}

func TestVPNSwitchRefusesBesideATunnelWithItsOwnMark(t *testing.T) {
	b := newSwitchBackend(
		VPNProfile{UUID: oldTunnel, FullTunnel: true, Status: VPNConnecting, OwnMark: true, Metric: -1},
		VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1})
	n := switchNetwork(t, b)
	if err := n.ConnectVPN(newTunnel); !errors.Is(err, ErrTunnelInWay) {
		t.Fatalf("error = %v, want ErrTunnelInWay", err)
	}
	wantCalls(t, b)
}

func TestVPNConnectLeavesASilentTunnelRunning(t *testing.T) {
	b := newSwitchBackend(VPNProfile{UUID: newTunnel, FullTunnel: true, Status: VPNSilent, Metric: 50})
	n := switchNetwork(t, b)
	n.mu.Lock()
	n.vpns[0].Status = VPNSilent
	n.mu.Unlock()
	if err := n.ConnectVPN(newTunnel); err != nil {
		t.Fatal(err)
	}
	wantCalls(t, b)
}
