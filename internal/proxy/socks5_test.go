package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/AwaludinAR/rexy/pkg/adapter/shifter"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func dialSOCKS5(addr, user, password, target string) (net.Conn, error) {
	d, err := proxy.SOCKS5("tcp", addr, &proxy.Auth{User: user, Password: password}, proxy.Direct)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
}

func echoDialer(t *testing.T, targets chan<- string) Dialer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				io.Copy(conn, conn)
				conn.Close()
			}()
		}
	}()
	return dialerFunc(func(target string) (net.Conn, error) {
		targets <- target
		return net.Dial("tcp", ln.Addr().String())
	})
}

func TestSOCKS5UsesTheSameUsernameAsHTTP(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	conn, err := dialSOCKS5(addr, "country-us-label-laptop", "x", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	if want := "customer-acme-subaccount-laptop-country-us"; fg.lastUser() != want {
		t.Fatalf("gateway user = %q, want %q", fg.lastUser(), want)
	}
}

func TestSOCKS5Targets(t *testing.T) {
	targets := make(chan string, 1)
	addr, entries := startAccessProxy(t, echoDialer(t, targets))
	for _, target := range []string{"example.com:443", "203.0.113.7:80", "[2001:db8::1]:8443"} {
		conn, err := dialSOCKS5(addr, "country-us", "x", target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if got := <-targets; got != target {
			t.Errorf("dialed %q, want %q", got, target)
		}
		io.WriteString(conn, "ping")
		io.ReadFull(conn, make([]byte, 4))
		conn.Close()
		a := nextAccess(t, entries)
		if a.Method != "SOCKS5" || a.Target != target || a.Status != http.StatusOK || a.Provider != "main" || a.BytesUp != 4 || a.BytesDown != 4 {
			t.Errorf("access = %+v", a)
		}
	}
}

func TestSOCKS5Refusals(t *testing.T) {
	fail := func(err error) Dialer {
		return dialerFunc(func(string) (net.Conn, error) { return nil, err })
	}
	for name, c := range map[string]struct {
		dialer         Dialer
		user, password string
		status         int
		clientErr      string
	}{
		"wrong password": {fail(nil), "country-us", "nope", http.StatusProxyAuthRequired, "authentication failed"},
		"bad username":   {fail(nil), "bogus-x", "secret", http.StatusBadRequest, "authentication failed"},
		"invalid spec":   {fail(upstream.ErrInvalidSpec), "country-us", "secret", http.StatusBadRequest, "not allowed"},
		"upstream down":  {fail(errors.New("down")), "country-us", "secret", http.StatusBadGateway, "general SOCKS server failure"},
	} {
		t.Run(name, func(t *testing.T) {
			addr, entries := startAccessProxyWithPassword(t, c.dialer, "secret")
			conn, err := dialSOCKS5(addr, c.user, c.password, "example.com:443")
			if err == nil {
				conn.Close()
				t.Fatal("dial succeeded")
			}
			if !strings.Contains(err.Error(), c.clientErr) {
				t.Errorf("client error = %v, want %q", err, c.clientErr)
			}
			if a := nextAccess(t, entries); a.Status != c.status || a.Err == nil {
				t.Errorf("access = %+v, want status %d", a, c.status)
			}
		})
	}
}

func TestSOCKS5RawRequests(t *testing.T) {
	const login = "\x05\x01\x02" + "\x01\x0acountry-us\x01x"
	const loggedIn = "\x05\x02\x01\x00"
	refused := func(reply string) string { return loggedIn + "\x05" + reply + "\x00\x01\x00\x00\x00\x00\x00\x00" }
	for name, c := range map[string]struct {
		send, want string
		status     int
	}{
		"no login offered":     {"\x05\x01\x00", "\x05\xff", http.StatusProxyAuthRequired},
		"udp associate":        {login + "\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00", refused("\x07"), http.StatusBadRequest},
		"unknown address type": {login + "\x05\x01\x00\x09", refused("\x08"), http.StatusBadRequest},
		"line break in host":   {login + "\x05\x01\x00\x03\x05a\r\nb:\x01\xbb", refused("\x01"), http.StatusBadRequest},
		"empty host":           {login + "\x05\x01\x00\x03\x00\x01\xbb", refused("\x01"), http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			addr, entries := startAccessProxy(t, dialerFunc(func(target string) (net.Conn, error) {
				t.Errorf("dialed %q", target)
				return nil, errors.New("unexpected")
			}))
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			io.WriteString(conn, c.send)
			got, err := io.ReadAll(conn)
			if err != nil || !bytes.Equal(got, []byte(c.want)) {
				t.Fatalf("got %x, %v; want %x", got, err, c.want)
			}
			if a := nextAccess(t, entries); a.Status != c.status {
				t.Errorf("status = %d, want %d", a.Status, c.status)
			}
		})
	}
}

func TestSOCKS5TunnelIsObserved(t *testing.T) {
	fg := startFakeGateway(t)
	obs := &recordingObserver{}
	addr := startProxyWith(t, fg.ln.Addr().String(), obs)
	conn, err := dialSOCKS5(addr, "country-us-label-laptop", "x", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "ping")
	io.ReadFull(conn, make([]byte, 4))
	conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for len(obs.tunnelSnapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	tunnels := obs.tunnelSnapshot()
	if len(tunnels) != 1 {
		t.Fatalf("got %d tunnels, want 1", len(tunnels))
	}
	if tun := tunnels[0]; tun.Host != "example.com" || tun.Port != 443 || tun.Label != "laptop" || tun.Provider != "main" {
		t.Fatalf("tunnel = %+v", tun)
	}
}

func TestSpecAppliesToEveryClient(t *testing.T) {
	fg := startFakeGateway(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Salt:            []byte("salt"),
		Providers:       map[string]Dialer{"main": &shifter.Adapter{Endpoint: &upstream.Endpoint{Addr: fg.ln.Addr().String()}, Account: "acme"}},
		DefaultProvider: "main",
		Password:        "secret",
		Spec:            &grammar.Spec{Country: "us", Label: "laptop"},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)

	want := "customer-acme-subaccount-laptop-country-us"
	noLogin, err := proxy.SOCKS5("tcp", ln.Addr().String(), nil, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	for name, dial := range map[string]func() (net.Conn, error){
		"SOCKS5 without a login": func() (net.Conn, error) { return noLogin.Dial("tcp", "example.com:443") },
		"SOCKS5 with a login": func() (net.Conn, error) {
			return dialSOCKS5(ln.Addr().String(), "country-de", "x", "example.com:443")
		},
		"HTTP without a login": func() (net.Conn, error) {
			e := &upstream.Endpoint{Addr: ln.Addr().String()}
			return e.Dial(context.Background(), "example.com:443", "")
		},
	} {
		conn, err := dial()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		conn.Close()
		if fg.lastUser() != want {
			t.Errorf("%s: gateway user = %q, want %q", name, fg.lastUser(), want)
		}
	}
}
