package cli

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/grammar"
)

func TestSessionCommands(t *testing.T) {
	st := testStore(t)
	if err := st.UpsertProvider(t.Context(), store.Provider{Name: "main", Adapter: "shifter"}); err != nil {
		t.Fatal(err)
	}
	unused := dialerFunc(func(grammar.Spec, string) (net.Conn, error) { return nil, net.ErrClosed })
	url := serveGateway(t, proxy.Config{
		Salt:            []byte("salt"),
		Password:        "secret",
		DefaultProvider: "main",
		Providers:       map[string]proxy.Dialer{"main": unused},
		Sessions:        st,
	})
	t.Setenv(gatewayPasswordEnv, "secret")
	// The commands must not go through a proxy from the environment.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	mustRun(t, url+"/session/rotate?key=", "session", "link", "country-us-sid-shop1", "--gateway", url+"/")
	mustRun(t, "rotated sid-shop1", "session", "rotate", "country-us-sid-shop1", "--gateway", url)
	if sid, err := st.UpstreamSID(t.Context(), "main", "shop1"); err != nil || sid == "shop1" {
		t.Errorf("sid = %q, %v; want a new one", sid, err)
	}

	web := httptest.NewServer(http.NotFoundHandler())
	defer web.Close()
	old := serveGateway(t, proxy.Config{Providers: map[string]proxy.Dialer{"main": unused}, DefaultProvider: "main"})
	for _, c := range []struct {
		want string
		args []string
	}{
		{"country-us-sid-shop1", []string{"country-us"}},
		{"unknown key", []string{"foo-bar-sid-a"}},
		{"rejected the password", []string{"sid-a", "--gateway", url, "--password", "wrong"}},
		{"unknown provider", []string{"provider-nope-sid-a", "--gateway", url}},
		{"older rexy", []string{"sid-a", "--gateway", old}},
		{"does not answer like a rexy", []string{"sid-a", "--gateway", web.URL}},
		{"can't reach the gateway", []string{"sid-a", "--gateway", "http://127.0.0.1:1"}},
		{"invalid --gateway", []string{"sid-a", "--gateway", "proxy.example.com"}},
	} {
		_, _, err := run(t, "", append([]string{"session", "rotate"}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want %q", c.args, err, c.want)
		}
	}
}
