package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

func TestPoolCommands(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	t.Setenv(providerPasswordEnv, "for-another-provider")
	mustRun(t, "rexy pool import free <file>", "provider", "add", "free", "--adapter", "static")
	if p, _ := st.Provider(ctx, "free"); p.Password != "" {
		t.Fatalf("static provider saved a password")
	}
	mustRun(t, "free  static   -", "provider", "list")

	file := filepath.Join(t.TempDir(), "list.txt")
	os.WriteFile(file, []byte("8.8.8.8:80\n8.8.4.4:80\n10.0.0.1:80\n"), 0o600)
	stdout, stderr, err := run(t, "", "pool", "import", "free", file)
	if err != nil || stdout != "2 proxies read: 2 new, 0 already there, 0 old ones removed\n" ||
		!strings.Contains(stderr, "1 on private") || !strings.Contains(stderr, "rexy pool check free") {
		t.Fatalf("import: stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
	}

	eps, _ := st.ProviderEndpoints(ctx, "free")
	eps[0].CheckedAt = time.Now()
	eps[0].EndpointCheck = store.EndpointCheck{Alive: true, LatencyMs: 120, Exit: store.Exit{IP: "8.8.8.8", Country: "US", City: "Bad\x1b[31m"}}
	if err := st.SaveEndpointChecks(ctx, eps[:1]); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = run(t, "", "pool", "list", "free", "--country", "us")
	if err != nil || strings.Count(stdout, "\n") != 2 || !strings.Contains(stdout, "http://8.8.8.8:80") ||
		strings.Contains(stdout, "\x1b") || !strings.Contains(stderr, "1 alive, 0 dead, 1 unchecked") {
		t.Fatalf("list: stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
	}
	mustRun(t, "unchecked", "pool", "list", "free", "--all")

	stdout, _, err = run(t, "socks5://8.8.8.8:1080\n8.8.8.8:80", "pool", "import", "free", "-", "--replace")
	if err != nil || !strings.Contains(stdout, "1 new, 1 already there, 1 old ones removed") {
		t.Fatalf("replace: stdout = %q, err = %v", stdout, err)
	}
	if _, _, err := run(t, "<html>", "pool", "import", "free", "-", "--replace"); err == nil {
		t.Fatal("a list without proxies replaced the pool")
	}
	if c, _ := st.CountEndpoints(ctx, "free"); c.Total() != 2 || c.Alive != 1 {
		t.Fatalf("counts = %+v", c)
	}
}

func TestPoolSourceCommands(t *testing.T) {
	st := testStore(t)
	body := "8.8.8.8:80\n127.0.0.1:80\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }))
	defer srv.Close()
	source := srv.URL + "/secret-token/list?key=secret-token"

	mustRun(t, "added", "provider", "add", "free", "--adapter", "static")
	mustRun(t, "1 proxies read: 1 new", "pool", "source", "add", "free", source)
	body = "8.8.4.4:80\n"
	mustRun(t, "1 new, 0 already there, 1 old ones removed", "pool", "source", "add", "free", source)
	stdout, _, err := run(t, "", "pool", "source", "list", "free")
	if err != nil || strings.Count(stdout, "\n") != 2 || !strings.Contains(stdout, "127.0.0.1:") || strings.Contains(stdout, "secret-token") {
		t.Fatalf("source list = %q, err = %v", stdout, err)
	}
	if _, _, err := run(t, "", "pool", "import", "free", source); err == nil || strings.Contains(err.Error(), "secret-token") || !strings.Contains(err.Error(), "pool source add") {
		t.Fatalf("import from URL: err = %v", err)
	}
	mustRun(t, "source 1 removed with 1 proxies", "pool", "source", "remove", "free", "1")

	srv.Close()
	if _, _, err := run(t, "", "pool", "source", "add", "free", source); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("unreachable source: err = %v", err)
	}
	if sources, _ := st.ProviderSources(context.Background(), "free"); len(sources) != 0 {
		t.Fatal("a source that never worked was saved")
	}
}

func TestPoolErrors(t *testing.T) {
	testStore(t)
	mustRun(t, "added", "provider", "add", "main", "--account", "a", "--password", "b")
	mustRun(t, "added", "provider", "add", "free", "--adapter", "static")
	for want, args := range map[string][]string{
		"provider add nope --adapter static": {"pool", "list", "nope"},
		"which has no pool":                  {"pool", "check", "main"},
		"pool is empty":                      {"pool", "check", "free"},
		"has no live proxies":                {"provider", "test", "free"},
		"invalid URL":                        {"pool", "source", "add", "free", "ftp://example.com/x"},
		"source 9 not found":                 {"pool", "source", "remove", "free", "9"},
		"invalid --protocol":                 {"pool", "import", "free", "-", "--protocol", "socks4"},
		"takes no endpoint or account":       {"provider", "add", "x", "--adapter", "static", "--account", "a"},
	} {
		if _, _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want %q", args, err, want)
		}
	}
}
