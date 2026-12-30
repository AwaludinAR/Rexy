package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AwaludinAR/rexy/internal/store"
)

func run(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := NewRoot()
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func testStore(t *testing.T) *store.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("REXY_HOME", home)
	t.Setenv(providerPasswordEnv, "")
	t.Setenv(providerAdapterEnv, "")
	st, err := store.Open(filepath.Join(home, "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func mustRun(t *testing.T, want string, args ...string) {
	t.Helper()
	out, _, err := run(t, "", args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("%v printed %q, want %q", args, out, want)
	}
}

func TestProviderAddThenPartialUpdate(t *testing.T) {
	st := testStore(t)
	mustRun(t, "added and set as default", "provider", "add", "main", "--endpoint", "h:1", "--account", "acme", "--password", "pw")
	mustRun(t, "updated: endpoint\n", "provider", "add", "main", "--endpoint", "proxy.test:443")
	mustRun(t, "unchanged", "provider", "add", "main", "--account", "acme")

	p, err := st.Provider(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if p.Account != "acme" || p.Password != "pw" || p.Endpoint != "proxy.test:443" {
		t.Fatalf("stored provider = %+v", p)
	}
}

func TestProviderNewAccountNeedsPassword(t *testing.T) {
	stored := &store.Provider{Name: "main", Adapter: "shifter", Account: "acme", Password: "pw"}
	in := providerInput{Name: "main", Account: "other"}
	in.inherit(stored)
	in.inheritPassword(stored)
	if in.Password != "" {
		t.Fatal("the stored password was reused for another account")
	}
}

func TestProviderAddPasswordStdin(t *testing.T) {
	st := testStore(t)
	if _, _, err := run(t, "s3cret\n", "provider", "add", "main", "--endpoint", "h:1", "--account", "acme", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	p, err := st.Provider(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if p.Password != "s3cret" {
		t.Fatalf("password = %q", p.Password)
	}
}

func TestProviderRemoveDefault(t *testing.T) {
	testStore(t)
	for _, name := range []string{"a", "b", "c"} {
		mustRun(t, "added", "provider", "add", name, "--endpoint", "h:1", "--account", "x", "--password", "y")
	}
	_, stderr, err := run(t, "", "provider", "remove", "a")
	if err != nil || !strings.Contains(stderr, "no default provider now") {
		t.Fatalf("stderr = %q, err = %v", stderr, err)
	}
	_, stderr, err = run(t, "", "provider", "remove", "b")
	if err != nil || stderr != "" {
		t.Fatalf("stderr = %q, err = %v", stderr, err)
	}
	mustRun(t, "*", "provider", "list")
}

func TestProviderListEmpty(t *testing.T) {
	testStore(t)
	stdout, stderr, err := run(t, "", "provider", "list")
	if err != nil || stdout != "" || !strings.Contains(stderr, "rexy provider add") {
		t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
	}
}

func TestProviderErrors(t *testing.T) {
	testStore(t)
	for want, args := range map[string][]string{
		"did you mean: list":         {"provider", "lst"},
		`provider "zzz" not found`:   {"provider", "use", "zzz"},
		`provider "yyy" not found`:   {"provider", "remove", "yyy"},
		`invalid provider name "a-b`: {"provider", "add", "a-b"},
	} {
		if _, _, err := run(t, "", args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want %q", args, err, want)
		}
	}
}
