package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSessions(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, name := range []string{"main", "other"} {
		if err := st.UpsertProvider(ctx, Provider{Name: name, Adapter: "shifter"}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(provider, want string) {
		t.Helper()
		if got, err := st.UpstreamSID(ctx, provider, "shop1"); err != nil || got != want {
			t.Errorf("UpstreamSID(%s) = %q, %v; want %q", provider, got, err, want)
		}
	}
	expect("main", "shop1")
	for _, sid := range []string{"first", "second"} {
		if err := st.RotateSession(ctx, "main", "shop1", sid); err != nil {
			t.Fatal(err)
		}
		expect("main", sid)
	}
	expect("other", "shop1")

	// serve saves the provider from the environment on every start.
	if err := st.UpsertProvider(ctx, Provider{Name: "main", Adapter: "shifter"}); err != nil {
		t.Fatal(err)
	}
	expect("main", "second")
	if err := st.RemoveProvider(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	expect("main", "shop1")
}
