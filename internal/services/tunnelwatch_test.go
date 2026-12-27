package services

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// observeEach feeds one sample a second and returns every status seen. rx and
// tx give the counters at a second.
func observeEach(w *tunnelWatch, seconds int, rx, tx func(s int) uint64) []VPNStatus {
	start := time.Unix(1_800_000_000, 0)
	got := make([]VPNStatus, 0, seconds+1)
	for s := 0; s <= seconds; s++ {
		got = append(got, w.Observe(start.Add(time.Duration(s)*time.Second), rx(s), tx(s)))
	}
	return got
}

func steady(v uint64) func(int) uint64 { return func(int) uint64 { return v } }

func TestTunnelWatchConnectsOnTheFirstReply(t *testing.T) {
	var w tunnelWatch
	got := observeEach(&w, 4, func(s int) uint64 {
		if s < 3 {
			return 0
		}
		return 92
	}, steady(148))
	want := []VPNStatus{VPNConnecting, VPNConnecting, VPNConnecting, VPNConnected, VPNConnected}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("status at %d s = %v, want %v", i, got[i], want[i])
		}
	}
}

// A healthy idle tunnel sends keepalives that nobody replies to.
func TestTunnelWatchIdleTunnelStaysConnected(t *testing.T) {
	var w tunnelWatch
	for s, got := range observeEach(&w, 900, steady(92), func(s int) uint64 { return 1000 + 32*uint64(s/25) }) {
		if got != VPNConnected {
			t.Fatalf("idle tunnel became %v at %d s", got, s)
		}
	}
}

func TestTunnelWatchUnansweredHandshakesBecomeSilent(t *testing.T) {
	var w tunnelWatch
	tx := func(s int) uint64 { return 1000 + 148*uint64(s/5) }
	got := observeEach(&w, 30, steady(92), tx)
	if got[19] != VPNConnected || got[20] != VPNSilent || got[30] != VPNSilent {
		t.Fatalf("status at 19, 20 and 30 s = %v %v %v, want connected then silent", got[19], got[20], got[30])
	}
	if s := w.Observe(time.Unix(1_800_000_031, 0), 93, tx(31)); s != VPNConnected {
		t.Fatalf("status after a reply = %v, want connected", s)
	}
}

func TestTunnelWatchTrafficBothWaysStaysConnected(t *testing.T) {
	var w tunnelWatch
	for s, got := range observeEach(&w, 60, func(s int) uint64 { return 92 + uint64(s/10) }, func(s int) uint64 { return 10_000 * uint64(s) }) {
		if got != VPNConnected {
			t.Fatalf("busy tunnel became %v at %d s", got, s)
		}
	}
}

func TestTunnelWatchSleepRestartsTheWindow(t *testing.T) {
	var w tunnelWatch
	start := time.Unix(1_800_000_000, 0)
	w.Observe(start, 92, 1000)
	woke := start.Add(time.Hour)
	if got := w.Observe(woke, 92, 6000); got != VPNConnected {
		t.Fatalf("status on waking = %v, want connected", got)
	}
	for s := 1; s < 20; s++ {
		if got := w.Observe(woke.Add(time.Duration(s)*time.Second), 92, 6000+500*uint64(s)); got != VPNConnected {
			t.Fatalf("became %v %d s after waking", got, s)
		}
	}
	if got := w.Observe(woke.Add(20*time.Second), 92, 16000); got != VPNSilent {
		t.Fatalf("status 20 s after waking = %v, want silent", got)
	}
}

// An interface that was removed and made again starts counting from zero.
func TestTunnelWatchNewInterfaceStartsOver(t *testing.T) {
	var w tunnelWatch
	start := time.Unix(1_800_000_000, 0)
	w.Observe(start, 5000, 5000)
	if got := w.Observe(start.Add(time.Second), 0, 148); got != VPNConnecting {
		t.Fatalf("status = %v, want connecting", got)
	}
}

func TestTunnelCountersRejectBadName(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../x", "a/b", "sixteen-bytes-xx"} {
		if _, _, err := readTunnelCounters(name); err == nil {
			t.Errorf("read counters for %q", name)
		}
	}
	if _, _, err := readTunnelCounters("lo"); err != nil {
		t.Errorf("counters for lo: %v", err)
	}
}

func activeTunnel() VPNProfile {
	return VPNProfile{UUID: wgUUID, Name: "Amsterdam, NL", Status: VPNConnecting, Kind: VPNWireGuard, FullTunnel: true, Interface: "pv-ams-030"}
}

func TestTunnelStatusReachesSnapshot(t *testing.T) {
	n := NewNetwork(&fakeBackend{vpns: []VPNProfile{activeTunnel()}})
	defer n.Close()
	var rx, tx atomic.Uint64
	n.counters = func(string) (uint64, uint64, error) { return rx.Load(), tx.Load(), nil }
	status := func() VPNStatus { return n.CachedVPNProfiles()[0].Status }
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	if status() != VPNConnecting {
		t.Fatalf("status before a reply = %v", status())
	}
	rx.Store(92)
	now := time.Now()
	if active, changed := n.observeTunnels(now); !active || !changed || status() != VPNConnected {
		t.Fatalf("after a reply: active=%v changed=%v status=%v", active, changed, status())
	}
	if _, changed := n.observeTunnels(now.Add(time.Second)); changed {
		t.Fatal("reported a change when nothing changed")
	}
	for s := 2; s <= 22; s++ {
		tx.Add(500)
		n.observeTunnels(now.Add(time.Duration(s) * time.Second))
	}
	if status() != VPNSilent {
		t.Fatalf("status with no reply = %v, want silent", status())
	}
}

func TestTunnelStatusSurvivesUnreadableCounters(t *testing.T) {
	n := NewNetwork(&fakeBackend{vpns: []VPNProfile{activeTunnel()}})
	defer n.Close()
	n.counters = func(string) (uint64, uint64, error) { return 0, 0, errors.New("gone") }
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	if got := n.CachedVPNProfiles()[0].Status; got != VPNConnecting {
		t.Fatalf("status = %v, want connecting", got)
	}
}

func TestTunnelSamplingStopsWithTheTunnel(t *testing.T) {
	f := &fakeBackend{vpns: []VPNProfile{activeTunnel()}}
	n := NewNetwork(f)
	defer n.Close()
	n.counters = func(string) (uint64, uint64, error) { return 92, 148, nil }
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	f.vpns = []VPNProfile{{UUID: wgUUID, Name: "Amsterdam, NL", Status: VPNDisconnected, Kind: VPNWireGuard}}
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	if active, _ := n.observeTunnels(time.Now()); active {
		t.Fatal("still sampling with no tunnel up")
	}
}
