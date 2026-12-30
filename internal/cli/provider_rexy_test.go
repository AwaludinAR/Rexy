package cli

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type remoteRequest struct {
	provider string
	spec     grammar.Spec
	label    string
}

// startRemote runs a rexy with the providers "main", its default, and "other".
func startRemote(t *testing.T, password string) (url string, requests chan remoteRequest) {
	t.Helper()
	requests = make(chan remoteRequest, 16)
	provider := func(name string) proxy.Dialer {
		return dialerFunc(func(spec grammar.Spec, label string) (net.Conn, error) {
			if spec.OS != "" {
				return nil, upstream.ErrInvalidSpec
			}
			requests <- remoteRequest{name, spec, label}
			client, server := net.Pipe()
			server.Close()
			return client, nil
		})
	}
	return serveGateway(t, proxy.Config{
		Salt:            []byte("remote"),
		Password:        password,
		DefaultProvider: "main",
		Providers:       map[string]proxy.Dialer{"main": provider("main"), "other": provider("other")},
	}), requests
}

func serveGateway(t *testing.T, cfg proxy.Config) (url string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go proxy.New(cfg).Serve(ctx, ln)
	return "http://" + ln.Addr().String()
}

func TestRexyProvider(t *testing.T) {
	st := testStore(t)
	system := useFakeSystem(t)
	url, requests := startRemote(t, "secret")

	mustRun(t, "set as default", "provider", "add", "home", "--adapter", "rexy", "--endpoint", url, "--password", "secret")
	mustRun(t, "works", "provider", "test")
	if r := <-requests; r.provider != "main" || len(r.label) != 16 {
		t.Errorf("remote got %+v", r)
	}

	// A change that leaves out the password keeps it.
	mustRun(t, "updated: account", "provider", "add", "home", "--account", "Other")
	addr, wait := startConnect(t, system, "provider-home-country-de-sid-s1-label-laptop")
	if status := connectStatus(t, addr); status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	for range 2 {
		if r := <-requests; r.provider != "other" || r.spec.Country != "de" || r.spec.SID != "s1" || r.label != "laptop" {
			t.Errorf("remote got %+v", r)
		}
	}
	mustRun(t, "disconnected", "disconnect")
	if _, err := wait(); err != nil {
		t.Error(err)
	}

	mustRun(t, "updated: account", "provider", "add", "home", "--account", "missing")
	if _, _, err := run(t, "", "provider", "test"); err == nil || !strings.Contains(err.Error(), "no such provider") {
		t.Errorf("unknown remote provider: err = %v", err)
	}
	mustRun(t, "updated: password", "provider", "add", "home", "--password", "wrong")
	if _, _, err := run(t, "", "provider", "test"); err == nil || !strings.Contains(err.Error(), "rejected the login") {
		t.Errorf("wrong password: err = %v", err)
	}
	p, err := st.Provider(context.Background(), "home")
	if err != nil || p.Endpoint != url {
		t.Errorf("stored provider = %+v, %v", p, err)
	}
}

func TestRexyProviderWithoutPassword(t *testing.T) {
	testStore(t)
	url, _ := startRemote(t, "")
	mustRun(t, "added", "provider", "add", "home", "--adapter", "rexy", "--endpoint", url)
	mustRun(t, "works", "provider", "test")
}

func TestRexysThatPointAtEachOtherStop(t *testing.T) {
	var first, second atomic.Pointer[proxy.Dialer]
	var dials atomic.Int32
	forward := func(to *atomic.Pointer[proxy.Dialer]) proxy.Dialer {
		return ctxDialer(func(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
			dials.Add(1)
			return (*to.Load()).Dial(ctx, target, spec, label)
		})
	}
	pointAt := func(p *atomic.Pointer[proxy.Dialer], url string) {
		kind, err := findAdapter("rexy")
		if err != nil {
			t.Fatal(err)
		}
		in := providerInput{Endpoint: url}
		d, err := kind.newDialer(nil, in.provider())
		if err != nil {
			t.Fatal(err)
		}
		p.Store(&d)
	}
	a := serveGateway(t, proxy.Config{DefaultProvider: "x", Providers: map[string]proxy.Dialer{"x": forward(&first)}})
	b := serveGateway(t, proxy.Config{DefaultProvider: "x", Providers: map[string]proxy.Dialer{"x": forward(&second)}})
	pointAt(&first, b)
	pointAt(&second, a)

	_, err := (*second.Load()).Dial(context.Background(), "example.test:443", grammar.Spec{}, "laptop")
	if err == nil {
		t.Fatal("a loop connected")
	}
	if n := dials.Load(); n < 2 || n > 10 {
		t.Errorf("%d connections, want a few", n)
	}
}

type ctxDialer func(context.Context, string, grammar.Spec, string) (net.Conn, error)

func (f ctxDialer) Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
	return f(ctx, target, spec, label)
}
