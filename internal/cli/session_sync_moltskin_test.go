package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeMoltskin follows the API of Moltskin 1.0.20: it hides passwords, pages
// the profiles and refuses proxy changes for a running profile.
type fakeMoltskin struct {
	profiles []map[string]any
	proxies  []map[string]any
	writes   int
}

func startMoltskin(t *testing.T, profiles []map[string]any, proxies []map[string]any) (*fakeMoltskin, string) {
	t.Helper()
	m := &fakeMoltskin{profiles: profiles, proxies: proxies}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, status int, code string) {
		reply(w, status, map[string]any{"error": map[string]any{"code": code, "message": "x"}})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/profiles", func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.FormValue("page"))
		size, _ := strconv.Atoi(r.FormValue("page_size"))
		start := min((page-1)*size, len(m.profiles))
		items := m.profiles[start:min(start+size, len(m.profiles))]
		reply(w, http.StatusOK, map[string]any{"data": map[string]any{"items": items, "total": len(m.profiles)}})
	})
	mux.HandleFunc("GET /api/v1/proxies", func(w http.ResponseWriter, _ *http.Request) {
		out := []map[string]any{}
		for _, p := range m.proxies {
			p = maps.Clone(p)
			delete(p, "password")
			out = append(out, p)
		}
		reply(w, http.StatusOK, map[string]any{"data": out})
	})
	mux.HandleFunc("POST /api/v1/proxies", func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		if len([]rune(p["name"].(string))) > 80 {
			reply(w, http.StatusUnprocessableEntity, map[string]any{"detail": "name too long"})
			return
		}
		m.writes++
		p["id"] = fmt.Sprintf("px_%d", m.writes)
		m.proxies = append(m.proxies, p)
		reply(w, http.StatusCreated, map[string]any{"data": map[string]any{"id": p["id"]}})
	})
	mux.HandleFunc("PATCH /api/v1/proxies/{id}", func(w http.ResponseWriter, r *http.Request) {
		var change map[string]any
		json.NewDecoder(r.Body).Decode(&change)
		for _, p := range m.profiles {
			if proxy, _ := p["proxy"].(map[string]any); proxy["id"] == r.PathValue("id") && p["status"] == "running" {
				fail(w, http.StatusConflict, "PROFILE_RUNNING")
				return
			}
		}
		for _, p := range m.proxies {
			if p["id"] == r.PathValue("id") {
				m.writes++
				maps.Copy(p, change)
				reply(w, http.StatusOK, map[string]any{"data": map[string]any{"id": p["id"]}})
				return
			}
		}
		fail(w, http.StatusNotFound, "PROXY_NOT_FOUND")
	})
	mux.HandleFunc("PATCH /api/v1/profiles/{id}", func(w http.ResponseWriter, r *http.Request) {
		var change struct {
			ProxyID string `json:"proxy_id"`
		}
		json.NewDecoder(r.Body).Decode(&change)
		for _, p := range m.profiles {
			if p["id"] != r.PathValue("id") {
				continue
			}
			if p["status"] == "running" || p["name"] == "Started meanwhile" {
				fail(w, http.StatusConflict, "PROFILE_RUNNING")
				return
			}
			m.writes++
			p["proxy"] = map[string]any{"id": change.ProxyID}
			reply(w, http.StatusOK, map[string]any{"data": p})
			return
		}
		fail(w, http.StatusNotFound, "PROFILE_NOT_FOUND")
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			fail(w, http.StatusUnauthorized, "UNAUTHORIZED")
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return m, srv.URL
}

func (m *fakeMoltskin) proxyOf(profile string) map[string]any {
	for _, p := range m.profiles {
		if p["name"] != profile || p["proxy"] == nil {
			continue
		}
		for _, proxy := range m.proxies {
			if proxy["id"] == p["proxy"].(map[string]any)["id"] {
				return proxy
			}
		}
	}
	return nil
}

func moltskinProfile(id, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "status": "ready", "proxy": nil}
}

// setMoltskinData makes a data folder like the one Moltskin keeps.
func setMoltskinData(t *testing.T, apiURL, token string) {
	t.Helper()
	dir := t.TempDir()
	u, err := url.Parse(apiURL)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"api.token": token, "manager-port": u.Port()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MOLTSKIN_DATA_DIR", dir)
	t.Setenv(moltskinTokenEnv, "")
}

func TestSessionSyncMoltskin(t *testing.T) {
	open := moltskinProfile("pf_000000000003", "Open")
	open["status"] = "running"
	own := moltskinProfile("pf_000000000004", "Own proxy")
	own["proxy"] = map[string]any{"id": "px_own"}
	long := strings.Repeat("é", 80)
	profiles := []map[string]any{
		moltskinProfile("pf_starter_ai_01", "Shop 1"),
		moltskinProfile("pf_starter_ai_02", "Shop 2"),
		open, own,
		moltskinProfile("pf_000000000005", long),
	}
	for i := range 500 {
		profiles = append(profiles, moltskinProfile(fmt.Sprintf("pf_more_%d", i), fmt.Sprintf("More %d", i)))
	}
	profiles = append(profiles, moltskinProfile("pf_last", "Last"))
	m, apiURL := startMoltskin(t, profiles, []map[string]any{
		{"id": "px_own", "name": "Mine", "protocol": "socks5", "host": "192.0.2.1", "port": 1080, "username": nil, "refresh_url": ""},
	})
	setMoltskinData(t, apiURL, "token")
	t.Setenv(gatewayPasswordEnv, "secret")
	base := []string{"session", "sync", "moltskin", "--gateway", startSessionGateway(t)}
	for _, name := range []string{"Shop 1", "Shop 2", "Open", "Own proxy", "Last", long} {
		base = append(base, "--profile", name)
	}
	sync := func(username string) (string, string) {
		t.Helper()
		out, errOut, err := run(t, "", append(slices.Clone(base), username)...)
		if err != nil {
			t.Fatal(err)
		}
		return out, errOut
	}

	out, errOut := sync("country-us")
	if strings.Count(out, "created") != 4 || strings.Count(out, "skipped") != 2 {
		t.Errorf("first sync:\n%s", out)
	}
	if !strings.Contains(errOut, "no refresh URLs") {
		t.Errorf("stderr = %q", errOut)
	}
	first := m.proxyOf("Shop 1")
	if first["username"] != "country-us-sid-moltskin_pf_starter_ai_01-ttl-3600" || first["password"] != "secret" ||
		first["protocol"] != "http" || first["refresh_url"] != "" {
		t.Errorf("proxy = %v", first)
	}
	if m.proxyOf("Shop 2")["username"] == first["username"] || m.proxyOf("Last") == nil {
		t.Errorf("proxies = %v", m.proxies)
	}

	m.profiles[0]["status"] = "running"
	proxies := len(m.proxies)
	if out, _ = sync("country-us"); strings.Count(out, "unchanged") != 1 || strings.Count(out, "updated") != 3 || len(m.proxies) != proxies {
		t.Errorf("second sync:\n%s", out)
	}
	if out, _ = sync("country-de"); strings.Count(out, "skipped") != 3 {
		t.Errorf("sync with a change for a running profile:\n%s", out)
	}
	if got := m.proxyOf("Shop 2")["username"]; got != "country-de-sid-moltskin_pf_starter_ai_02-ttl-3600" {
		t.Errorf("username = %v", got)
	}

	// A copied profile shares the proxy of the original until it is synced.
	running := moltskinProfile("pf_copy", "Copy")
	running["status"] = "running"
	running["proxy"] = m.profiles[1]["proxy"]
	m.profiles = append(m.profiles, running)
	base = []string{"session", "sync", "moltskin", "--gateway", base[4], "--profile", "Shop 2", "--profile", "Copy"}
	if out, _ = sync("country-de"); strings.Count(out, "unchanged") != 1 || strings.Count(out, "skipped") != 1 {
		t.Errorf("sync while a copy is running:\n%s", out)
	}
	if m.proxyOf("Own proxy")["host"] != "192.0.2.1" {
		t.Error("sync changed a proxy it did not make")
	}
}

func TestSessionSyncMoltskinFailures(t *testing.T) {
	m, apiURL := startMoltskin(t, []map[string]any{moltskinProfile("pf_1", "Shop"), moltskinProfile("pf_2", "Started meanwhile")}, nil)
	setMoltskinData(t, apiURL, "token")
	t.Setenv(gatewayPasswordEnv, "secret")
	base := []string{"session", "sync", "moltskin", "--gateway", startSessionGateway(t)}

	// The token in the data folder belongs to the local Moltskin only.
	if _, _, err := run(t, "", append(slices.Clone(base), "--moltskin-url", apiURL)...); err == nil || !strings.Contains(err.Error(), "no Moltskin API token") {
		t.Errorf("token for another address: %v", err)
	}
	if m.writes != 0 {
		t.Errorf("a failed sync made %d changes", m.writes)
	}
	out, _, err := run(t, "", base...)
	if err == nil || !strings.Contains(err.Error(), "1 of 2") || !strings.Contains(out, "answered 409: PROFILE_RUNNING") || m.proxyOf("Shop") == nil {
		t.Errorf("one failing profile: %v\n%s", err, out)
	}
	setMoltskinData(t, apiURL, "other")
	if _, _, err := run(t, "", base...); err == nil || !strings.Contains(err.Error(), "rejected the token") {
		t.Errorf("wrong token: %v", err)
	}
	setMoltskinData(t, "http://127.0.0.1:1", "token")
	if _, _, err := run(t, "", base...); err == nil || !strings.Contains(err.Error(), "open it first") {
		t.Errorf("closed app: %v", err)
	}
}
