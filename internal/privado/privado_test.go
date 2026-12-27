package privado

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func listFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/servers.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseServersKeepsOnlyPrivadoHosts(t *testing.T) {
	got, err := ParseServers(listFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("servers = %+v, want the five on Privado's own domain", got)
	}
	for _, s := range got {
		if !strings.HasSuffix(s.Hostname, ".vpn.privado.io") {
			t.Errorf("kept %q", s.Hostname)
		}
	}
}

func TestParseServersDropsBadEntries(t *testing.T) {
	body := `{"servers":[
		{"country":"Sweden","city":"Stockholm","hostname":"arn-001.vpn.privado.io","ip":"192.0.2.1","load":4},
		{"country":"Sweden","city":"Stockholm","hostname":"arn-002.vpn.privado.io","ip":"nonsense","load":4},
		{"country":"Sweden","city":"","hostname":"arn-003.vpn.privado.io","ip":"192.0.2.3","load":4},
		{"country":"","city":"Stockholm","hostname":"arn-004.vpn.privado.io","ip":"192.0.2.4","load":4},
		{"country":"Sweden","city":"Stockholm","hostname":"a@b/c.vpn.privado.io","ip":"192.0.2.5","load":4}]}`
	got, err := ParseServers([]byte(body))
	if err != nil || len(got) != 1 || got[0].Hostname != "arn-001.vpn.privado.io" {
		t.Fatalf("servers = %+v, %v", got, err)
	}
	for name, bad := range map[string]string{
		"empty list": `{"servers":[]}`, "no list": `{}`, "html": "<html>", "nothing": "",
		"too large": `{"servers":[],"x":"` + strings.Repeat("a", 1<<20) + `"}`,
	} {
		if _, err := ParseServers([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestGroupSortsLocations(t *testing.T) {
	got := Group([]Server{
		{"Germany", "Frankfurt", "fra-2.vpn.privado.io", "192.0.2.1", 20},
		{"Austria", "Vienna", "vie-1.vpn.privado.io", "192.0.2.2", 9},
		{"Germany", "Berlin", "ber-1.vpn.privado.io", "192.0.2.3", 18},
		{"Germany", "Frankfurt", "fra-1.vpn.privado.io", "192.0.2.4", 20},
		{"Germany", "Frankfurt", "fra-3.vpn.privado.io", "192.0.2.5", 1},
	})
	if len(got) != 2 || got[0].Name != "Austria" || got[1].Code != "DE" || got[1].Cities[0].Name != "Berlin" {
		t.Fatalf("groups = %+v", got)
	}
	var hosts []string
	for _, s := range got[1].Cities[1].Servers {
		hosts = append(hosts, strings.SplitN(s.Hostname, ".", 2)[0])
	}
	if !slices.Equal(hosts, []string{"fra-3", "fra-1", "fra-2"}) {
		t.Fatalf("Frankfurt servers = %v, want them by load, then name", hosts)
	}
}

func TestPickPrefersASavedServerWhenLoadsAreClose(t *testing.T) {
	servers := func(savedLoad int) []Server {
		return []Server{{Hostname: "saved", Load: savedLoad}, {Hostname: "fresh", Load: 5}}
	}
	saved := func(host string) bool { return host == "saved" }
	for _, tc := range []struct {
		load  int
		saved func(string) bool
		want  string
	}{{20, saved, "saved"}, {21, saved, "fresh"}, {20, func(string) bool { return false }, "fresh"}} {
		if got, ok := Pick(servers(tc.load), tc.saved); !ok || got.Hostname != tc.want {
			t.Errorf("load %d picked %q, want %q", tc.load, got.Hostname, tc.want)
		}
	}
	if _, ok := Pick(nil, saved); ok {
		t.Error("picked a server from an empty list")
	}
}

func TestEveryListedCountryHasACode(t *testing.T) {
	// The country names in Privado's list on 27 December 2026.
	names := "Albania|Argentina|Australia|Austria|Belgium|Brazil|Bulgaria|Canada|Czech Republic|Denmark|Finland|France|Germany|Greece|Hong Kong, SAR China|Hungary|Iceland|India|Indonesia|Ireland|Israel|Italy|Japan|Korea (South)|Latvia|Malaysia|Mexico|Netherlands|New Zealand|Norway|Philippines|Poland|Portugal|Romania|Russian Federation|Serbia|Singapore|Slovakia|Slovenia|South Africa|Spain|Sweden|Switzerland|Taiwan, Republic of China|Thailand|Turkey|USA|Ukraine|United Kingdom"
	list := strings.Split(names, "|")
	if len(list) != 49 {
		t.Fatalf("list has %d names, want 49", len(list))
	}
	seen := map[string]string{}
	for _, name := range list {
		code := CountryCode(name)
		if len(code) != 2 {
			t.Errorf("%s has code %q", name, code)
		}
		if other := seen[code]; other != "" {
			t.Errorf("%s and %s share %q", name, other, code)
		}
		seen[code] = name
	}
	for name, want := range map[string]string{"Hong Kong, SAR China": "HK", "Korea (South)": "KR", "Russian Federation": "RU",
		"Taiwan, Republic of China": "TW", "USA": "US", "United Kingdom": "GB", "Czech Republic": "CZ", "Turkey": "TR",
		"Switzerland": "CH", "South Africa": "ZA", "Austria": "AT", "Australia": "AU", "Slovakia": "SK", "Slovenia": "SI", "Atlantis": ""} {
		if got := CountryCode(name); got != want {
			t.Errorf("CountryCode(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestProfileIdentityIsStable(t *testing.T) {
	a, b := ProfileUUID("ams-030.vpn.privado.io"), ProfileUUID("ams-031.vpn.privado.io")
	if a == b || a != ProfileUUID("ams-030.vpn.privado.io") {
		t.Fatalf("identities %q and %q", a, b)
	}
	if len(a) != 36 || a[14] != '5' || !strings.ContainsRune("89ab", rune(a[19])) {
		t.Fatalf("%q is not a version 5 UUID", a)
	}
	// Every saved server is found again by this value, so it must not change.
	if want := "6d1310ac-f772-5c89-ace9-0a372f8efe88"; a != want {
		t.Fatalf("identity = %q, want %q", a, want)
	}
	for host, want := range map[string]string{
		"ams-030.vpn.privado.io": "pv-ams-030", "a-very-long-server-name.vpn.privado.io": "pv-a-very-long-",
	} {
		if got := InterfaceName(host); got != want || len(got) > 15 {
			t.Errorf("InterfaceName(%q) = %q, want %q", host, got, want)
		}
	}
}

const (
	testUser = "the-user-name"
	testPass = "the-pass-word"
	testHost = "ams-030.vpn.privado.io"
)

var testKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

func keyReply(change func(map[string]any)) string {
	reply := map[string]any{"Status": "OK", "WGPrivateKey": testKey, "WGIPAddress": "100.64.12.7", "ServerPublicKey": testKey,
		"ServerIPAddress": "192.0.2.10", "ServerListeningPort": 51820}
	if change != nil {
		change(reply)
	}
	raw, _ := json.Marshal(reply)
	return string(raw)
}

func keyClient(t *testing.T, handler http.HandlerFunc) (*Client, *int) {
	t.Helper()
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	c := NewClient()
	c.HTTP.Transport = server.Client().Transport
	c.keyURL = func(string) string { return server.URL + "/api/1.0/login" }
	return c, &requests
}

func TestKeyRequest(t *testing.T) {
	c, _ := keyClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var sent map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/api/1.0/login" || r.UserAgent() != "sysc-shell" || json.Unmarshal(body, &sent) != nil {
			t.Errorf("request = %s %s %q", r.Method, r.URL.Path, r.UserAgent())
		}
		if len(sent) != 2 || sent["Username"] != testUser || sent["Password"] != testPass {
			t.Error("the login was not sent as Username and Password alone")
		}
		_, _ = io.WriteString(w, keyReply(nil))
	})
	got, err := c.Key(context.Background(), testHost, Login{testUser, testPass})
	if err != nil {
		t.Fatal(err)
	}
	if got != (Key{PrivateKey: testKey, Address: "100.64.12.7", ServerKey: testKey, Endpoint: "192.0.2.10:51820"}) {
		t.Fatal("the reply was not read correctly")
	}
}

func TestKeyURLIsThePrivadoHost(t *testing.T) {
	if got := NewClient().keyURL(testHost); got != "https://ams-030.vpn.privado.io:44121/api/1.0/login" {
		t.Fatalf("key URL = %q", got)
	}
}

func TestKeyNeverSendsTheLoginElsewhere(t *testing.T) {
	c, requests := keyClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, keyReply(nil)) })
	for _, host := range []string{"evil.com", "x.vpn.privado.io.evil.com", "evil.com/.vpn.privado.io", "evil.com#.vpn.privado.io",
		"a@evil.com:1/.vpn.privado.io", ".vpn.privado.io", "vpn.privado.io", ""} {
		if _, err := c.Key(context.Background(), host, Login{testUser, testPass}); !errors.Is(err, ErrKeyUnavailable) {
			t.Errorf("host %q: %v", host, err)
		}
	}
	if *requests != 0 {
		t.Fatalf("%d requests were sent to hosts that are not Privado's", *requests)
	}
}

func TestKeyDoesNotFollowRedirects(t *testing.T) {
	c, requests := keyClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	if _, err := c.Key(context.Background(), testHost, Login{testUser, testPass}); !errors.Is(err, ErrKeyUnavailable) || *requests != 1 {
		t.Fatalf("err = %v after %d requests, want one refused redirect", err, *requests)
	}
}

func TestKeyErrorsAreTypedAndHideTheLogin(t *testing.T) {
	short := base64.StdEncoding.EncodeToString([]byte("short"))
	for _, tc := range []struct {
		name  string
		code  int
		reply string
		want  error
	}{
		{"unauthorized", 401, testUser + testPass, ErrLoginRefused},
		{"forbidden", 403, testUser + testPass, ErrLoginRefused},
		{"not found", 404, testUser + testPass, ErrKeyUnavailable},
		{"server error", 500, testUser + testPass, ErrKeyUnavailable},
		{"not json", 200, testUser + testPass, ErrKeyUnavailable},
		{"no key", 200, keyReply(func(m map[string]any) { delete(m, "WGPrivateKey") }), ErrKeyUnavailable},
		{"short key", 200, keyReply(func(m map[string]any) { m["WGPrivateKey"] = short }), ErrKeyUnavailable},
		{"bad server key", 200, keyReply(func(m map[string]any) { m["ServerPublicKey"] = "x" }), ErrKeyUnavailable},
		{"bad address", 200, keyReply(func(m map[string]any) { m["WGIPAddress"] = "x" }), ErrKeyUnavailable},
		{"bad endpoint", 200, keyReply(func(m map[string]any) { m["ServerIPAddress"] = "127.0.0.1" }), ErrKeyUnavailable},
		{"bad port", 200, keyReply(func(m map[string]any) { m["ServerListeningPort"] = 70000 }), ErrKeyUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := keyClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.reply)
			})
			_, err := c.Key(context.Background(), testHost, Login{testUser, testPass})
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), testUser) || strings.Contains(err.Error(), testPass) {
				t.Fatal("the error carries the login")
			}
		})
	}
}

func TestKeyTimesOut(t *testing.T) {
	release := make(chan struct{})
	c, _ := keyClient(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	c.HTTP.Timeout = 50 * time.Millisecond
	if _, err := c.Key(context.Background(), testHost, Login{testUser, testPass}); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("error = %v", err)
	}
}

func TestServersFetch(t *testing.T) {
	body, status := listFixture(t), 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	c := NewClient()
	c.ListURL = server.URL
	raw, servers, err := c.Servers(context.Background())
	if err != nil || len(servers) != 5 || string(raw) != string(body) {
		t.Fatalf("servers = %d, raw = %d bytes, err = %v", len(servers), len(raw), err)
	}
	status = 503
	if _, _, err := c.Servers(context.Background()); err == nil {
		t.Fatal("an error page was read as a server list")
	}
}
