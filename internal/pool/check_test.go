package pool

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/ipinfo"
)

// startProxy runs an HTTP proxy that sends every tunnel to backend.
func startProxy(t *testing.T, backend string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := net.Dial("tcp", backend)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer up.Close()
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		go io.Copy(up, conn)
		io.Copy(conn, up)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

func startLookup(t *testing.T, status int) *httptest.Server {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if r.URL.Path == "/myip" {
			io.WriteString(w, "203.0.113.9\n")
			return
		}
		io.WriteString(w, `{"ip":"203.0.113.9","country":"US","region":null,"city":"Mountain View","asn":15169}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckerRun(t *testing.T) {
	good, busy := startLookup(t, 200), startLookup(t, 503)
	lookup := &ipinfo.Client{BaseURL: "https://example.com", Transport: good.Client().Transport.(*http.Transport)}

	endpoints := []store.ProviderEndpoint{
		{ID: 1, Addr: startProxy(t, good.Listener.Addr().String())},
		{ID: 2, Addr: startProxy(t, busy.Listener.Addr().String()), EndpointCheck: store.EndpointCheck{Exit: store.Exit{Country: "DE"}}},
		{ID: 3, Addr: "127.0.0.1:1"},
	}
	got := map[int64]store.ProviderEndpoint{}
	c := &Checker{Lookup: lookup, Concurrency: 10, Timeout: 5 * time.Second}
	err := c.Run(context.Background(), endpoints, func(batch []store.ProviderEndpoint) error {
		for _, e := range batch {
			got[e.ID] = e
		}
		return nil
	})
	if err != nil || len(got) != 3 {
		t.Fatalf("saved %d results, err = %v", len(got), err)
	}
	if e := got[1]; !e.Alive || e.Error != "" || e.Exit != (store.Exit{IP: "203.0.113.9", Country: "US", City: "Mountain View", ASN: 15169}) {
		t.Errorf("working proxy = %+v", e.EndpointCheck)
	}
	if e := got[2]; !e.Alive || e.Exit.Country != "DE" || !strings.Contains(e.Error, "503") {
		t.Errorf("proxy with a failed lookup = %+v, want alive with its old exit", e.EndpointCheck)
	}
	if e := got[3]; e.Alive || e.Error == "" || e.CheckedAt.IsZero() {
		t.Errorf("closed port = %+v, want dead with an error", e.EndpointCheck)
	}
}

func TestCheckRejectsUntrustedCertificate(t *testing.T) {
	// Without the test server's transport, its certificate is untrusted.
	c := &Checker{Lookup: &ipinfo.Client{BaseURL: "https://example.com"}, Timeout: 5 * time.Second}
	proxy := startProxy(t, startLookup(t, 200).Listener.Addr().String())
	e := c.check(context.Background(), store.ProviderEndpoint{Addr: proxy})
	if e.Alive || !strings.Contains(e.Error, "certificate") {
		t.Fatalf("check = %+v, want dead with a certificate error", e.EndpointCheck)
	}
}

func TestCheckerRunStops(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	endpoints := make([]store.ProviderEndpoint, 50)
	for i := range endpoints {
		endpoints[i].Addr = silent.Addr().String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	c := &Checker{Lookup: &ipinfo.Client{}, Concurrency: 5, Timeout: time.Minute}
	err = c.Run(ctx, endpoints, func(batch []store.ProviderEndpoint) error {
		t.Errorf("saved %d interrupted checks", len(batch))
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(started))
	}
}
