package services

import "testing"

func TestLastVPNFollowsAnotherProgram(t *testing.T) {
	b := newSwitchBackend(VPNProfile{UUID: newTunnel, FullTunnel: true, Metric: -1})
	n := switchNetwork(t, b)
	other := NewNetwork(b)
	defer other.Close()
	other.setLastVPN(newTunnel)
	if err := n.RefreshVPNProfiles(); err != nil {
		t.Fatal(err)
	}
	if n.LastVPN() != newTunnel {
		t.Fatalf("last VPN = %q, want the one the other program turned on", n.LastVPN())
	}
}
