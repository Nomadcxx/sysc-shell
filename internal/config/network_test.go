package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNetworkProxy(t *testing.T) {
	cfg, err := Parse([]byte(`{"network":{"proxy":{"host":"proxy.example.net","port":1080}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Proxy{Host: "proxy.example.net", Port: 1080}); cfg.Network.Proxy != want {
		t.Fatalf("proxy = %+v", cfg.Network.Proxy)
	}
	if cfg.Network.Proxy.Address() != "proxy.example.net:1080" {
		t.Fatalf("address = %q", cfg.Network.Proxy.Address())
	}
	// The shell rewrites the file when a setting changes.
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || again.Network != cfg.Network {
		t.Fatalf("saving lost the proxy: %+v, %v", again.Network, err)
	}
}

func TestNetworkProxyAbsent(t *testing.T) {
	for _, body := range []string{`{}`, `{"network":{}}`} {
		cfg, err := Parse([]byte(body))
		if err != nil || cfg.Network.Proxy.Address() != "" {
			t.Errorf("%s: proxy %+v, err %v", body, cfg.Network.Proxy, err)
		}
	}
}

func TestNetworkProxyErrors(t *testing.T) {
	for _, proxy := range []string{
		`{}`, `{"port":1080}`, `{"host":"","port":1080}`, `{"host":" ","port":1080}`, `{"host":"a b","port":1080}`, `{"host":"h"}`, `{"host":"h","port":0}`,
		`{"host":"h","port":65536}`, `{"host":"h","port":-1}`, `{"host":"h","port":1080,"password":"x"}`, `{"host":"user:pass@h","port":1080}`,
	} {
		_, err := Parse([]byte(`{"network":{"proxy":` + proxy + `}}`))
		if err == nil {
			t.Errorf("%s was accepted", proxy)
		} else if strings.Contains(err.Error(), "pass@") {
			t.Errorf("the error repeats what was typed: %v", err)
		}
	}
}

func TestNetworkVPNServices(t *testing.T) {
	if Default().Network.VPNServices.Privado {
		t.Error("PrivadoVPN is on without being asked for")
	}
	cfg, err := Parse([]byte(`{"network":{"vpn-services":{"privado":true}}}`))
	if err != nil || !cfg.Network.VPNServices.Privado {
		t.Fatalf("network = %+v, err %v", cfg.Network, err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || again.Network != cfg.Network {
		t.Fatalf("saving lost the choice: %+v, %v", again.Network, err)
	}
	if _, err := Parse([]byte(`{"network":{"vpn-services":{"unheard-of":true}}}`)); err == nil {
		t.Error("an unknown VPN service was accepted")
	}
}
