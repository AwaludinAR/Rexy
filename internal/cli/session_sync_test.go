package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/grammar"
)

type donutProfile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	ProxyID string `json:"proxy_id"`
	VPNID   string `json:"vpn_id"`
	Running bool   `json:"is_running"`
}

type donutProxy struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Settings    donutProxySettings `json:"proxy_settings"`
	RotationURL string             `json:"rotation_url"`
}

type donutProxySettings struct {
	Type     string `json:"proxy_type"`
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// fakeDonut follows the rules of Donut 0.38: unique proxy names, and no new
// proxy for a running profile.
type fakeDonut struct {
	mu       sync.Mutex
	profiles []donutProfile
	proxies  []donutProxy
	writes   int
}

func startDonut(t *testing.T, profiles []donutProfile, proxies []donutProxy) (*fakeDonut, string) {
	t.Helper()
	d := &fakeDonut{profiles: profiles, proxies: proxies}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("GET /v1/profiles", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"profiles": d.profiles, "total": len(d.profiles)})
	})
	mux.HandleFunc("GET /v1/proxies", func(w http.ResponseWriter, _ *http.Request) { reply(w, d.proxies) })
	mux.HandleFunc("POST /v1/proxies", func(w http.ResponseWriter, r *http.Request) {
		var p donutProxy
		json.NewDecoder(r.Body).Decode(&p)
		if slices.ContainsFunc(d.proxies, func(o donutProxy) bool { return o.Name == p.Name }) {
			http.Error(w, "already exists", http.StatusBadRequest)
			return
		}
		d.writes++
		p.ID = fmt.Sprintf("new-%d", d.writes)
		d.proxies = append(d.proxies, p)
		reply(w, p)
	})
	mux.HandleFunc("PUT /v1/proxies/{id}", func(w http.ResponseWriter, r *http.Request) {
		var p donutProxy
		json.NewDecoder(r.Body).Decode(&p)
		d.writes++
		for i := range d.proxies {
			if d.proxies[i].ID == r.PathValue("id") {
				d.proxies[i].Settings, d.proxies[i].RotationURL = p.Settings, p.RotationURL
				reply(w, d.proxies[i])
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("POST /v1/profiles/distribute-proxies", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Pairs []struct {
				ProfileID string `json:"profile_id"`
				ProxyID   string `json:"proxy_id"`
			} `json:"pairs"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		d.writes++
		for i := range d.profiles {
			if d.profiles[i].ID != in.Pairs[0].ProfileID {
				continue
			}
			if d.profiles[i].Name == "Started meanwhile" {
				reply(w, map[string]any{"results": []any{map[string]any{"ok": false, "error": `{"code":"PROFILE_RUNNING"}`}}})
				return
			}
			d.profiles[i].ProxyID = in.Pairs[0].ProxyID
			reply(w, map[string]any{"results": []any{map[string]any{"ok": true, "error": nil}}})
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return d, srv.URL
}

func (d *fakeDonut) proxyOf(t *testing.T, profile string) donutProxy {
	t.Helper()
	for _, p := range d.profiles {
		if p.Name != profile {
			continue
		}
		for _, proxy := range d.proxies {
			if proxy.ID == p.ProxyID {
				return proxy
			}
		}
	}
	return donutProxy{}
}

func startSessionGateway(t *testing.T) string {
	t.Helper()
	st := testStore(t)
	if err := st.UpsertProvider(t.Context(), store.Provider{Name: "main", Adapter: "shifter"}); err != nil {
		t.Fatal(err)
	}
	unused := dialerFunc(func(grammar.Spec, string) (net.Conn, error) { return nil, net.ErrClosed })
	return serveGateway(t, proxy.Config{
		Salt:            []byte("salt"),
		Password:        "secret",
		DefaultProvider: "main",
		Providers:       map[string]proxy.Dialer{"main": unused},
		Sessions:        st,
	})
}

func TestSessionSyncDonut(t *testing.T) {
	own := donutProxy{ID: "own", Name: "Rexy Shop 1", Settings: donutProxySettings{Type: "socks5", Host: "192.0.2.1", Port: 1080, Username: "country-fr-sid-mine"}}
	gone := donutProxy{ID: "gone", Name: "Rexy Old", Settings: donutProxySettings{Username: "sid-donut_ffffffffffff"}}
	d, donutURL := startDonut(t, []donutProfile{
		{ID: "11111111-1111-4111-8111-111111111111", Name: "Shop 1"},
		{ID: "22222222-2222-4222-8222-222222222222", Name: "Shop 2"},
		{ID: "33333333-3333-4333-8333-333333333333", Name: "Own proxy", ProxyID: "own"},
		{ID: "44444444-4444-4444-8444-444444444444", Name: "VPN", VPNID: "v"},
		{ID: "55555555-5555-4555-8555-555555555555", Name: "Open", Running: true},
	}, []donutProxy{own, gone})
	gateway := startSessionGateway(t)
	t.Setenv(gatewayPasswordEnv, "secret")
	t.Setenv(donutTokenEnv, "token")
	sync := func(args ...string) (string, string) {
		t.Helper()
		out, errOut, err := run(t, "", append([]string{"session", "sync", "donut", "--gateway", gateway, "--donut-url", donutURL}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out, errOut
	}
	status := func(out, profile string) string {
		for line := range strings.Lines(out) {
			if rest, ok := strings.CutPrefix(line, profile+" "); ok {
				return strings.Fields(rest)[0]
			}
		}
		return ""
	}

	out, errOut := sync("country-us")
	for profile, want := range map[string]string{"Shop 1": "created", "Shop 2": "created", "Own proxy": "skipped", "VPN": "skipped", "Open": "skipped"} {
		if got := status(out, profile); got != want {
			t.Errorf("%s: %q, want %q in\n%s", profile, got, want, out)
		}
	}
	if !strings.Contains(errOut, "Rexy Old") || strings.Contains(errOut, "Shop") {
		t.Errorf("stderr = %q", errOut)
	}
	first := d.proxyOf(t, "Shop 1")
	if first.Settings.Username != "country-us-sid-donut_111111111111-ttl-3600" || first.Settings.Password != "secret" ||
		first.Settings.Type != "http" || first.Name == own.Name || !strings.HasPrefix(first.RotationURL, gateway+"/session/rotate?") {
		t.Errorf("proxy = %+v", first)
	}
	if second := d.proxyOf(t, "Shop 2"); second.Settings.Username == first.Settings.Username {
		t.Errorf("two profiles share %q", second.Settings.Username)
	}
	if resp, err := http.Get(first.RotationURL); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("rotation link: %v, %v", resp, err)
	}

	writes := d.writes
	if out, _ = sync("country-us"); status(out, "Shop 1") != "unchanged" || d.writes != writes {
		t.Errorf("a second sync made %d writes:\n%s", d.writes-writes, out)
	}

	if out, _ = sync("country-de-ttl-600", "--profile", "Shop 1"); status(out, "Shop 1") != "updated" || status(out, "Shop 2") != "" {
		t.Errorf("sync of one profile:\n%s", out)
	}
	if p := d.proxyOf(t, "Shop 1"); p.ID != first.ID || p.Settings.Username != "country-de-sid-donut_111111111111-ttl-600" {
		t.Errorf("proxy = %+v", p)
	}

	// Donut copies the proxy along with a profile.
	d.profiles = append(d.profiles, donutProfile{ID: "66666666-6666-4666-8666-666666666666", Name: "Copy", ProxyID: first.ID})
	if out, _ = sync("country-de-ttl-600"); status(out, "Copy") != "created" || d.proxyOf(t, "Copy").ID == first.ID {
		t.Errorf("sync of a copy:\n%s", out)
	}
	if d.proxyOf(t, "Own proxy") != own {
		t.Errorf("sync changed a proxy it did not make: %+v", d.proxyOf(t, "Own proxy"))
	}
}

func TestSessionSyncDonutFailures(t *testing.T) {
	d, donutURL := startDonut(t, []donutProfile{{ID: "1", Name: "Shop"}, {ID: "2", Name: "Started meanwhile"}}, nil)
	gateway := startSessionGateway(t)
	t.Setenv(gatewayPasswordEnv, "secret")
	t.Setenv(donutTokenEnv, "token")
	base := []string{"session", "sync", "donut", "--gateway", gateway, "--donut-url", donutURL}
	for _, c := range []struct {
		want string
		args []string
	}{
		{"leave out the sid", []string{"sid-a"}},
		{"rejected the password", []string{"--password", "wrong"}},
		{"no profile", []string{"--profile", "Nope"}},
		{"open it and turn on the local API", []string{"--donut-url", "http://127.0.0.1:1"}},
		{"unknown provider", []string{"provider-nope"}},
	} {
		if _, _, err := run(t, "", append(slices.Clone(base), c.args...)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want %q", c.args, err, c.want)
		}
	}
	if d.writes != 0 {
		t.Errorf("failed syncs made %d changes", d.writes)
	}
	out, _, err := run(t, "", base...)
	if err == nil || !strings.Contains(err.Error(), "1 of 2") || !strings.Contains(out, "PROFILE_RUNNING") || d.proxyOf(t, "Shop").ID == "" {
		t.Errorf("one failing profile: %v\n%s", err, out)
	}
	t.Setenv(donutTokenEnv, "other")
	if _, _, err := run(t, "", base...); err == nil || !strings.Contains(err.Error(), "rejected the token") {
		t.Errorf("wrong token: %v", err)
	}
}
