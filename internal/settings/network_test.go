package settings

import (
	"slices"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/config"
)

func TestNetworkSectionSwitchesPrivadoOn(t *testing.T) {
	if !slices.Contains(SectionNames(), "Network") {
		t.Fatal("Settings has no Network page")
	}
	entries := Default().Section("Network")
	if len(entries) != 1 || entries[0].Label != "PrivadoVPN" || entries[0].Group != "VPN services" || entries[0].Kind != KindBool {
		t.Fatalf("Network page = %+v", entries)
	}
	cfg := config.Default()
	if got := entries[0].Get(cfg); got != "false" {
		t.Errorf("PrivadoVPN starts %s, want false", got)
	}
	if err := entries[0].Set(&cfg, "true"); err != nil || !cfg.Network.VPNServices.Privado {
		t.Errorf("switching it on: %+v, %v", cfg.Network, err)
	}
}
