package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestProviderEndpoints(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertProvider(ctx, Provider{Name: "free", Adapter: "static"}); err != nil {
		t.Fatal(err)
	}
	importList := func(replace bool, wantAdded, wantRemoved int64, addrs ...string) {
		t.Helper()
		var eps []ProviderEndpoint
		for _, a := range addrs {
			eps = append(eps, ProviderEndpoint{Protocol: "http", Addr: a})
		}
		res, err := st.ImportEndpoints(ctx, "free", eps, ImportOptions{Replace: replace})
		if err != nil || res != (ImportResult{Added: wantAdded, Removed: wantRemoved}) {
			t.Fatalf("import %v = %+v, err %v; want %d, %d", addrs, res, err, wantAdded, wantRemoved)
		}
	}
	importList(false, 3, 0, "1.1.1.1:80", "2.2.2.2:80", "3.3.3.3:80")

	eps, err := st.ProviderEndpoints(ctx, "free")
	if err != nil || len(eps) != 3 {
		t.Fatalf("endpoints = %v, err = %v", eps, err)
	}
	for i := range eps[:2] {
		eps[i].CheckedAt = time.Now()
	}
	eps[0].EndpointCheck = EndpointCheck{Alive: true, LatencyMs: 90, Exit: Exit{IP: "9.9.9.9", Country: "us", ASN: 7}}
	eps[1].EndpointCheck = EndpointCheck{Error: "timeout"}
	if err := st.SaveEndpointChecks(ctx, eps[:2]); err != nil {
		t.Fatal(err)
	}
	if c, err := st.CountEndpoints(ctx, "free"); err != nil || c != (EndpointCounts{Alive: 1, Dead: 1, Unchecked: 1}) {
		t.Fatalf("counts = %+v, err = %v", c, err)
	}

	importList(true, 1, 2, "1.1.1.1:80", "4.4.4.4:80")
	alive, err := st.AliveEndpoints(ctx, "free")
	if err != nil || len(alive) != 1 || alive[0].Addr != "1.1.1.1:80" || alive[0].Exit.ASN != 7 {
		t.Fatalf("alive after replace = %+v, err = %v", alive, err)
	}
	if eps, _ = st.ProviderEndpoints(ctx, "free"); eps[0].Addr != "4.4.4.4:80" {
		t.Fatalf("first to check = %s, want the unchecked one", eps[0].Addr)
	}

	if err := st.RemoveProvider(ctx, "free"); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.CountEndpoints(ctx, "free"); c.Total() != 0 {
		t.Fatalf("%d endpoints outlived their provider", c.Total())
	}
}

func TestProviderSources(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.UpsertProvider(ctx, Provider{Name: "free", Adapter: "static"}); err != nil {
		t.Fatal(err)
	}
	id, err := st.UpsertSource(ctx, "free", "https://example.com/a", "http")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := st.UpsertSource(ctx, "free", "https://example.com/a", "socks5"); err != nil || again != id {
		t.Fatalf("same URL: id = %d, err = %v, want %d", again, err, id)
	}
	importList := func(source int64, addrs ...string) ImportResult {
		t.Helper()
		var eps []ProviderEndpoint
		for _, a := range addrs {
			eps = append(eps, ProviderEndpoint{Protocol: "http", Addr: a})
		}
		res, err := st.ImportEndpoints(ctx, "free", eps, ImportOptions{SourceID: source, Replace: source == 0})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	importList(0, "1.1.1.1:80")
	importList(id, "1.1.1.1:80", "2.2.2.2:80", "3.3.3.3:80")
	eps, _ := st.ProviderEndpoints(ctx, "free")
	for i := range eps {
		eps[i].CheckedAt = time.Now().Add(-time.Hour)
		eps[i].Alive = eps[i].Addr == "2.2.2.2:80"
	}
	if err := st.SaveEndpointChecks(ctx, eps); err != nil {
		t.Fatal(err)
	}

	if res := importList(id, "4.4.4.4:80"); res != (ImportResult{Added: 1, Removed: 1}) {
		t.Fatalf("refresh = %+v, want only the dead 3.3.3.3 removed", res)
	}
	if res := importList(0, "5.5.5.5:80"); res != (ImportResult{Added: 1, Removed: 1}) {
		t.Fatalf("manual replace = %+v, want only the manual 1.1.1.1 removed", res)
	}
	alive, _ := st.StaleAliveEndpoints(ctx, "free", time.Now(), 10)
	dead, _ := st.StaleDeadEndpoints(ctx, "free", time.Now(), 1)
	if len(alive) != 1 || len(dead) != 1 || !dead[0].CheckedAt.IsZero() {
		t.Fatalf("stale alive = %+v, dead = %+v", alive, dead)
	}
	if fresh, _ := st.StaleAliveEndpoints(ctx, "free", time.Now().Add(-2*time.Hour), 10); len(fresh) != 0 {
		t.Fatalf("recently checked endpoints are stale: %+v", fresh)
	}

	st.SaveSourceFetch(ctx, id, "")
	st.SaveSourceFetch(ctx, id, "timeout")
	sources, err := st.ProviderSources(ctx, "free")
	if err != nil || len(sources) != 1 || sources[0].Endpoints != 2 || sources[0].FetchedAt.IsZero() || sources[0].FetchError != "timeout" {
		t.Fatalf("sources = %+v, err = %v", sources, err)
	}
	if removed, err := st.RemoveSource(ctx, "free", id); err != nil || removed != 2 {
		t.Fatalf("removed %d, err = %v", removed, err)
	}
	if c, _ := st.CountEndpoints(ctx, "free"); c.Total() != 1 {
		t.Fatalf("%d endpoints left, want the manual one", c.Total())
	}
	if _, err := st.RemoveSource(ctx, "other", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
