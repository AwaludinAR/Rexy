package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/sysproxy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
)

type fakeSystem struct {
	mu      sync.Mutex
	current string
	bypass  []string
}

func (f *fakeSystem) Read() (json.RawMessage, error) { return json.Marshal(f.addr()) }

func (f *fakeSystem) Use(addr string, bypass []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current, f.bypass = addr, bypass
	return nil
}

func (f *fakeSystem) Matches(settings json.RawMessage) (bool, error) {
	now, err := f.Read()
	return string(now) == string(settings), err
}

func (f *fakeSystem) Restore(settings json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return json.Unmarshal(settings, &f.current)
}

func (f *fakeSystem) addr() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}

func useFakeSystem(t *testing.T) *fakeSystem {
	t.Helper()
	f := &fakeSystem{current: "original"}
	hostSystem = func() sysproxy.System { return f }
	t.Cleanup(func() { hostSystem = sysproxy.Host })
	return f
}

// startConnect returns once the system proxy points at rexy.
func startConnect(t *testing.T, system *fakeSystem, args ...string) (addr string, wait func() (string, error)) {
	t.Helper()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, _, err := run(t, "", append([]string{"connect"}, args...)...)
		done <- result{out, err}
	}()
	for deadline := time.Now().Add(5 * time.Second); system.addr() == "original"; time.Sleep(5 * time.Millisecond) {
		select {
		case r := <-done:
			t.Fatalf("connect ended early: %q, %v", r.out, r.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("connect did not change the system proxy")
		}
	}
	return system.addr(), func() (string, error) {
		select {
		case r := <-done:
			return r.out, r.err
		case <-time.After(5 * time.Second):
			t.Fatal("connect did not stop")
			return "", nil
		}
	}
}

func connectStatus(t *testing.T, addr string) int {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestConnectUsesAProviderUntilDisconnect(t *testing.T) {
	testStore(t)
	system := useFakeSystem(t)
	mustRun(t, "added", "provider", "add", "main", "--endpoint", startUpstream(t, "200 OK"), "--account", "a", "--password", "b")

	addr, wait := startConnect(t, system, "country-us", "--bypass", "*.example.com,example.org")
	if got := strings.Join(system.bypass, " "); got != "*.example.com example.org" {
		t.Errorf("bypass = %q", got)
	}
	if status := connectStatus(t, addr); status != http.StatusOK {
		t.Errorf("status without a login = %d, want 200", status)
	}
	if _, _, err := run(t, "", "connect"); err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Errorf("second connect: err = %v", err)
	}
	mustRun(t, "disconnected", "disconnect")
	out, err := wait()
	if err != nil || !strings.Contains(out, "connected through main (country-us)") {
		t.Errorf("connect printed %q, %v", out, err)
	}
	if system.addr() != "original" {
		t.Errorf("system proxy = %q, want the original", system.addr())
	}
	mustRun(t, "not connected", "disconnect")
}

func TestConnectThroughAnotherRexy(t *testing.T) {
	testStore(t)
	system := useFakeSystem(t)
	t.Setenv(gatewayPasswordEnv, "secret")

	url, requests := startRemote(t, "secret")

	// This computer has no provider called "other", only the gateway does.
	addr, wait := startConnect(t, system, "provider-other-country-de-label-laptop", "--gateway", url)
	if status := connectStatus(t, addr); status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	for range 2 {
		if r := <-requests; r.provider != "other" || r.spec.Country != "de" || r.label != "laptop" {
			t.Errorf("gateway got %+v", r)
		}
	}
	mustRun(t, "disconnected", "disconnect")
	if _, err := wait(); err != nil {
		t.Error(err)
	}
}

func TestConnectPicksOneOfTheCountries(t *testing.T) {
	logins := make(chan string, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, _ := (&http.Request{Header: http.Header{"Authorization": r.Header["Proxy-Authorization"]}}).BasicAuth()
		logins <- user
	}))
	defer srv.Close()
	for name, args := range map[string][]string{
		"provider":     {"connect", "country-us_de"},
		"exit DNS":     {"connect", "country-us_de", "--dns", "exit"},
		"gateway":      {"connect", "country-us_de", "--gateway", srv.URL},
		"with session": {"connect", "country-us_de-sid-a"},
	} {
		t.Run(name, func(t *testing.T) {
			testStore(t)
			system := useFakeSystem(t)
			t.Setenv(gatewayPasswordEnv, "secret")
			mustRun(t, "added", "provider", "add", "main", "--endpoint", srv.Listener.Addr().String(), "--account", "a", "--password", "b")
			if name == "exit DNS" {
				// The fake provider can't look up names, so this ends after the checks.
				if _, _, err := run(t, "", args...); err == nil {
					t.Fatal("connect worked without DNS")
				}
			} else {
				addr, wait := startConnect(t, system, args[1:]...)
				connectStatus(t, addr)
				mustRun(t, "disconnected", "disconnect")
				if _, err := wait(); err != nil {
					t.Error(err)
				}
			}
			if len(logins) < 2 {
				t.Errorf("only %d logins", len(logins))
			}
			for len(logins) > 0 {
				if login := <-logins; strings.Contains(login, "us_de") || !strings.Contains(login, "country-") {
					t.Errorf("login = %q, want one country", login)
				}
			}
		})
	}
}

type dialerFunc func(spec grammar.Spec, label string) (net.Conn, error)

func (f dialerFunc) Dial(_ context.Context, _ string, spec grammar.Spec, label string) (net.Conn, error) {
	return f(spec, label)
}

func TestConnectChangesNothingWhenItFails(t *testing.T) {
	testStore(t)
	system := useFakeSystem(t)
	t.Setenv(gatewayPasswordEnv, "")
	if _, _, err := run(t, "", "connect"); err == nil || !strings.Contains(err.Error(), "no providers configured") {
		t.Errorf("no providers: err = %v", err)
	}
	denied := startUpstream(t, "407 Denied")
	mustRun(t, "added", "provider", "add", "main", "--endpoint", denied, "--account", "a", "--password", "b")
	for want, args := range map[string][]string{
		"rejected the login":               {},
		"the gateway rejected the passwor": {"--gateway", "http://" + denied},
		"takes no login":                   {"--gateway", "https://user:pass@proxy.example.com"},
		"invalid --gateway":                {"--gateway", "proxy.example.com:443"},
		"invalid --bypass":                 {"--bypass", "a.example.com;b.example.com"},
		"add --gateway":                    {"--password", "secret"},
		"unknown key":                      {"bogus-x"},
	} {
		if _, _, err := run(t, "", append([]string{"connect"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want %q", args, err, want)
		}
	}
	if system.addr() != "original" {
		t.Errorf("system proxy = %q", system.addr())
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("REXY_HOME"), "system-proxy.json")); !os.IsNotExist(err) {
		t.Errorf("saved settings: %v", err)
	}
}

func TestConnectWithExitDNSNeedsAWorkingLookup(t *testing.T) {
	testStore(t)
	system := useFakeSystem(t)
	mustRun(t, "added", "provider", "add", "main", "--endpoint", startUpstream(t, "200 OK"), "--account", "a", "--password", "b")

	_, _, err := run(t, "", "connect", "--dns", "exit")
	if err == nil || !strings.Contains(err.Error(), "does not work with --dns exit") {
		t.Errorf("err = %v", err)
	}
	if _, _, err := run(t, "", "connect", "--dns", "other"); err == nil || !strings.Contains(err.Error(), "must be provider or exit") {
		t.Errorf("err = %v", err)
	}
	if system.addr() != "original" {
		t.Errorf("system proxy = %q, want the original", system.addr())
	}
}
