package pool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/ipinfo"
)

func newKeeper(t *testing.T, lookup *ipinfo.Client) (*Keeper, *[]string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.UpsertProvider(context.Background(), store.Provider{Name: "free", Adapter: "static"}); err != nil {
		t.Fatal(err)
	}
	var notes []string
	return &Keeper{
		Store: st, Provider: "free",
		Checker: &Checker{Lookup: lookup, Concurrency: 10, Timeout: 5 * time.Second},
		Notify:  func(m string, _ bool) { notes = append(notes, m) },
	}, &notes
}

func TestKeeperRound(t *testing.T) {
	ctx := context.Background()
	service := startLookup(t, 200)
	k, notes := newKeeper(t, &ipinfo.Client{BaseURL: service.URL, Transport: service.Client().Transport.(*http.Transport)})
	good := startProxy(t, service.Listener.Addr().String())
	if _, err := k.Store.ImportEndpoints(ctx, "free", []store.ProviderEndpoint{{Protocol: "http", Addr: good}, {Protocol: "http", Addr: "127.0.0.1:1"}}, store.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if again, err := k.round(ctx); again || err != nil {
		t.Fatalf("round: again = %v, err = %v", again, err)
	}
	if c, _ := k.Store.CountEndpoints(ctx, "free"); c != (store.EndpointCounts{Alive: 1, Dead: 1}) {
		t.Fatalf("counts = %+v", c)
	}
	before, _ := k.Store.ProviderEndpoints(ctx, "free")
	k.round(ctx)
	after, _ := k.Store.ProviderEndpoints(ctx, "free")
	for i := range after {
		if !after[i].CheckedAt.Equal(before[i].CheckedAt) {
			t.Errorf("%s was checked again too soon", after[i].Addr)
		}
	}
	if got := strings.Join(*notes, "\n"); got != "pool free: 1 live proxies" {
		t.Errorf("notes = %q", got)
	}
}

func TestKeeperKeepsResultsWhenOffline(t *testing.T) {
	ctx := context.Background()
	k, _ := newKeeper(t, &ipinfo.Client{BaseURL: "https://127.0.0.1:1"})
	k.Store.ImportEndpoints(ctx, "free", []store.ProviderEndpoint{{Protocol: "http", Addr: "127.0.0.1:1"}}, store.ImportOptions{})
	eps, _ := k.Store.ProviderEndpoints(ctx, "free")
	eps[0].Alive, eps[0].CheckedAt = true, time.Now().Add(-time.Hour)
	k.Store.SaveEndpointChecks(ctx, eps)
	if _, err := k.round(ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := k.Store.CountEndpoints(ctx, "free"); c.Alive != 1 {
		t.Fatalf("being offline marked the proxy dead: %+v", c)
	}
}

func TestKeeperRefreshesSources(t *testing.T) {
	ctx := context.Background()
	k, notes := newKeeper(t, &ipinfo.Client{BaseURL: "https://127.0.0.1:1"})
	status, fetches := 500, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches++
		w.WriteHeader(status)
		io.WriteString(w, "8.8.8.8:80\n")
	}))
	defer srv.Close()
	if _, err := k.Store.UpsertSource(ctx, "free", srv.URL+"/secret", "socks5"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		k.refreshSources(ctx)
	}
	if fetches != 1 || !strings.Contains((*notes)[0], "returned 500") || strings.Contains((*notes)[0], "secret") {
		t.Fatalf("%d fetches, notes = %q", fetches, *notes)
	}
	status, k.retrySourceAt = 200, nil
	for range 2 {
		k.refreshSources(ctx)
	}
	eps, _ := k.Store.ProviderEndpoints(ctx, "free")
	if fetches != 2 || len(eps) != 1 || eps[0].Protocol != "socks5" {
		t.Fatalf("%d fetches, endpoints = %+v", fetches, eps)
	}
}
