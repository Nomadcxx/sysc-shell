package shell

import (
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/services"
)

func TestVPNServiceFollowsItsSetting(t *testing.T) {
	r := newPanelRegistry(t)
	made := 0
	fake := &fakeLocations{failures: map[string]error{}, done: make(chan struct{}, 8)}
	r.newLocations = func(*services.Network) vpnLocations { made++; return fake }
	r.mu.Lock()
	defer r.mu.Unlock()
	r.network = services.NewNetwork(&shellNetworkBackend{state: services.NetworkState{Tier: services.TierNM}})

	r.syncVPNServicesLocked()
	if r.locations != nil || made != 0 {
		t.Fatal("PrivadoVPN runs although it is switched off")
	}
	r.cfg.Network.VPNServices.Privado = true
	r.syncVPNServicesLocked()
	r.syncVPNServicesLocked()
	if r.locations == nil || made != 1 {
		t.Fatalf("switched on: locations %v, made %d times, want once", r.locations, made)
	}
	r.cfg.Network.VPNServices.Privado = false
	r.syncVPNServicesLocked()
	if r.locations != nil {
		t.Error("switching off left PrivadoVPN running")
	}
	if len(fake.calls) == 0 || fake.calls[len(fake.calls)-1] != "cancel" {
		t.Errorf("switching off did not cancel a connect in progress: %q", fake.calls)
	}
}

// The dashboard shows the same tab, so a service switched on while it is open
// has to load there too.
func TestVPNServiceLoadsInTheOpenDashboard(t *testing.T) {
	f := vpnPanel(t, "en")
	f.r.mu.Lock()
	fake := f.locations
	f.r.locations = nil
	f.r.newLocations = func(*services.Network) vpnLocations { return fake }
	delete(f.r.panelHosts, PanelNetwork)
	f.h.id, f.h.section = PanelControlCenter, "network"
	f.r.panelHosts[PanelControlCenter] = f.h
	f.r.cfg.Network.VPNServices.Privado = true
	f.r.syncVPNServicesLocked()
	f.r.mu.Unlock()
	f.eventually("the locations to load", func() bool { return fake.refreshes > 0 })
}
