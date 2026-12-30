package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/decodo"
)

func setProviderEnv(t *testing.T, adapter, account, password, endpoint string) {
	t.Helper()
	t.Setenv(providerAdapterEnv, adapter)
	t.Setenv(providerAccountEnv, account)
	t.Setenv(providerPasswordEnv, password)
	t.Setenv(providerEndpointEnv, endpoint)
}

func mustSaveEnvProvider(t *testing.T, st *store.Store, want string) {
	t.Helper()
	got, err := saveEnvProvider(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("change = %q, want %q", got, want)
	}
}

func TestEnvProviderIsSavedOnEveryStart(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	setProviderEnv(t, "decodo", "acme", "old", "proxy.test:443")
	mustSaveEnvProvider(t, st, `provider "main" added (from the environment)`)
	mustSaveEnvProvider(t, st, "")
	if def, _ := st.DefaultProvider(ctx); def != "main" {
		t.Fatalf("default = %q", def)
	}

	setProviderEnv(t, "decodo", "acme", "new", "")
	mustSaveEnvProvider(t, st, `provider "main" updated: endpoint, password (from the environment)`)
	p, err := st.Provider(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if p.Password != "new" || p.Endpoint != decodo.DefaultEndpoint {
		t.Fatalf("stored provider = %+v", p)
	}

	setProviderEnv(t, "", "", "", "")
	mustSaveEnvProvider(t, st, "")
	if _, err := st.Provider(ctx, "main"); err != nil {
		t.Fatalf("provider is gone after the environment was cleared: %v", err)
	}
}

func TestEnvProviderKeepsTheChosenDefault(t *testing.T) {
	st := testStore(t)
	mustRun(t, "set as default", "provider", "add", "other", "--endpoint", "h:1", "--account", "a", "--password", "p")
	setProviderEnv(t, "shifter", "acme", "pw", "")
	mustSaveEnvProvider(t, st, `provider "main" added (from the environment)`)
	if def, _ := st.DefaultProvider(context.Background()); def != "other" {
		t.Fatalf("default = %q, want other", def)
	}
}

func TestEnvProviderNeedsAnAdapter(t *testing.T) {
	st := testStore(t)
	setProviderEnv(t, "", "acme", "pw", "")
	mustSaveEnvProvider(t, st, "")
	if providers, _ := st.Providers(context.Background()); len(providers) != 0 {
		t.Fatalf("saved %+v", providers)
	}
}

func TestEnvProviderStatic(t *testing.T) {
	st := testStore(t)
	setProviderEnv(t, "static", "", "", "")
	mustSaveEnvProvider(t, st, `provider "main" added (from the environment)`)
	ctx := context.Background()
	proxies := []store.ProviderEndpoint{{Protocol: "http", Addr: "203.0.113.10:8080"}}
	if _, err := st.ImportEndpoints(ctx, "main", proxies, store.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	mustSaveEnvProvider(t, st, "")
	if saved, _ := st.ProviderEndpoints(ctx, "main"); len(saved) != 1 {
		t.Fatalf("got %d proxies, want 1", len(saved))
	}
}

func TestEnvProviderRexy(t *testing.T) {
	st := testStore(t)
	setProviderEnv(t, "rexy", "", "", "https://proxy.example.com")
	mustSaveEnvProvider(t, st, `provider "main" added (from the environment)`)
	mustSaveEnvProvider(t, st, "")
}

func TestServeReportsBadProviderEnv(t *testing.T) {
	testStore(t)
	for _, c := range []struct{ adapter, account, password, endpoint, want string }{
		{"", "", "", "", "no providers configured; run: rexy provider add, or set " + providerAdapterEnv},
		{"decodo", "", "", "", "needs " + providerAccountEnv + " and " + providerPasswordEnv},
		{"decodo", "acme", "", "", "needs " + providerPasswordEnv},
		{"rexy", "", "s3cret", "", "needs " + providerEndpointEnv},
		{"nope", "acme", "s3cret", "", `unknown adapter "nope"`},
		{"decodo", "acme", "s3cret", "no-port", "invalid endpoint"},
	} {
		setProviderEnv(t, c.adapter, c.account, c.password, c.endpoint)
		_, _, err := run(t, "", "serve", "--listen", "127.0.0.1:0")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v", c, err)
		} else if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error shows the password: %v", err)
		}
	}
}
