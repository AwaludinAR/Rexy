package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/update"
)

func TestUpdateDecidesByVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest/download/checksums.txt" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, "%s  rexy_0.10.0_%s_%s.tar.gz\n", strings.Repeat("0", 64), runtime.GOOS, runtime.GOARCH)
	}))
	defer srv.Close()
	const pseudo = "v0.10.1-0.20260102150405-abcdef123456"
	for _, c := range []struct{ current, check, update string }{
		{"v0.9.0", "v0.10.0 is available", "can't download"},
		{"v0.10.0", "up to date", "up to date"},
		{"v0.11.0", "up to date", "up to date"},
		{pseudo, "built from source", "built from source"},
		{"v0.9.0+dirty", "built from source", "built from source"},
		{"(devel)", "built from source", "built from source"},
	} {
		u := updater{source: update.Source{URL: srv.URL}, current: c.current, binary: t.TempDir() + "/rexy"}
		for want, do := range map[string]func(*cobra.Command) error{"check " + c.check: u.check, "update " + c.update: u.update} {
			var out bytes.Buffer
			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			err := do(cmd)
			_, text, _ := strings.Cut(want, " ")
			if got := fmt.Sprint(out.String(), err); !strings.Contains(got, text) {
				t.Errorf("%s: %s: got %q", c.current, want, got)
			}
		}
	}
}

func TestUpdateIsOffInTheContainerImage(t *testing.T) {
	t.Setenv(disableUpdateEnv, "1")
	if _, _, err := run(t, "", "update"); err == nil || !strings.Contains(err.Error(), "container image") {
		t.Errorf("err = %v", err)
	}
}
