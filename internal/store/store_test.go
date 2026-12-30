package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProviders(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "rexy.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("db perms = %o, want 600", perm)
	}

	if _, err := st.Provider(ctx, "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Provider(missing) = %v, want ErrNotFound", err)
	}
	if def, err := st.DefaultProvider(ctx); err != nil || def != "" {
		t.Fatalf("DefaultProvider = %q, %v; want empty", def, err)
	}

	p := Provider{Name: "main", Adapter: "shifter", Account: "acme", Endpoint: "proxy.example.com:443", Password: "pw1"}
	if err := st.UpsertProvider(ctx, p); err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}
	if err := st.SetDefaultProvider(ctx, "main"); err != nil {
		t.Fatalf("SetDefaultProvider: %v", err)
	}
	updated := p
	updated.Password = "pw2"
	if err := st.UpsertProvider(ctx, updated); err != nil {
		t.Fatalf("UpsertProvider update: %v", err)
	}

	got, err := st.Provider(ctx, "main")
	if err != nil {
		t.Fatalf("Provider: %v", err)
	}
	if got.Password != "pw2" || got.Account != "acme" || got.Endpoint != "proxy.example.com:443" || got.Adapter != "shifter" {
		t.Fatalf("unexpected provider: %+v", got)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("timestamps not set: %+v", got)
	}

	all, err := st.Providers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Name != "main" {
		t.Fatalf("Providers = %+v", all)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st2.Close()
	if def, err := st2.DefaultProvider(ctx); err != nil || def != "main" {
		t.Fatalf("persisted default = %q, %v", def, err)
	}

	if err := st2.RemoveProvider(ctx, "main"); err != nil {
		t.Fatalf("RemoveProvider: %v", err)
	}
	if def, err := st2.DefaultProvider(ctx); err != nil || def != "" {
		t.Fatalf("default after remove = %q, %v; want empty", def, err)
	}
	if err := st2.RemoveProvider(ctx, "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second RemoveProvider = %v, want ErrNotFound", err)
	}
	if err := st2.SetDefaultProvider(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetDefaultProvider(missing) = %v, want ErrNotFound", err)
	}
}

func TestDataSource(t *testing.T) {
	for path, want := range map[string]string{
		"/home/a b/rexy.db":  "file:///home/a%20b/rexy.db?",
		"C:/Users/a/rexy.db": "file:///C:/Users/a/rexy.db?",
	} {
		if got := dataSource(path); !strings.HasPrefix(got, want) {
			t.Errorf("dataSource(%q) = %q, want prefix %q", path, got, want)
		}
	}
}
