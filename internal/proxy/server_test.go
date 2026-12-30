package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AwaludinAR/rexy/pkg/adapter/shifter"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type fakeGateway struct {
	ln    net.Listener
	mu    sync.Mutex
	users []string
}

func startFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fg := &fakeGateway{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go fg.serve(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return fg
}

func (fg *fakeGateway) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	user, _, _ := strings.Cut(decodeBasic(req.Header.Get("Proxy-Authorization")), ":")
	fg.mu.Lock()
	fg.users = append(fg.users, user)
	fg.mu.Unlock()
	io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
	io.Copy(c, br)
}

func (fg *fakeGateway) lastUser() string {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	if len(fg.users) == 0 {
		return ""
	}
	return fg.users[len(fg.users)-1]
}

func decodeBasic(header string) string {
	if !strings.HasPrefix(header, "Basic ") {
		return ""
	}
	dec, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, "Basic "))
	return string(dec)
}

func startProxy(t *testing.T, fg *fakeGateway, salt string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Salt:            []byte(salt),
		Providers:       map[string]Dialer{"main": &shifter.Adapter{Endpoint: &upstream.Endpoint{Addr: fg.ln.Addr().String(), Password: "pw"}, Account: "acme"}},
		DefaultProvider: "main",
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return ln.Addr().String()
}

func roundTrip(t *testing.T, proxyAddr, authUser string) (status int, echo string) {
	t.Helper()
	conn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte(authUser + ":x"))
	io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: Basic "+creds+"\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, ""
	}
	io.WriteString(conn, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(buf)
}

func TestServeConnectWithOverride(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	status, echo := roundTrip(t, addr, "country-us-label-laptop")
	if status != 200 || echo != "ping" {
		t.Fatalf("status=%d echo=%q", status, echo)
	}
	if want := "customer-acme-subaccount-laptop-country-us"; fg.lastUser() != want {
		t.Fatalf("gateway user = %q, want %q", fg.lastUser(), want)
	}
}

func TestServeConnectDerivesStableLabel(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	if status, _ := roundTrip(t, addr, "country-de"); status != 200 {
		t.Fatalf("status=%d", status)
	}
	first := fg.lastUser()
	if status, _ := roundTrip(t, addr, "country-de"); status != 200 {
		t.Fatalf("status=%d", status)
	}
	second := fg.lastUser()
	if first != second {
		t.Fatalf("label not stable: %q != %q", first, second)
	}
	if !strings.HasPrefix(first, "customer-acme-subaccount-") || !strings.HasSuffix(first, "-country-de") {
		t.Fatalf("unexpected gateway user %q", first)
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(first, "customer-acme-subaccount-"), "-country-de")
	if len(mid) != 16 {
		t.Fatalf("derived label = %q (len %d), want 16", mid, len(mid))
	}
}

func TestServeRejectsUnknownPool(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	status, _ := roundTrip(t, addr, "provider-nope-country-us")
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", status)
	}
	if fg.lastUser() != "" {
		t.Fatalf("gateway should not be dialed, got %q", fg.lastUser())
	}
}

func TestServeRejectsAdapterInvalidSpec(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	status, _ := roundTrip(t, addr, "country-us-os-freebsd")
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", status)
	}
	if fg.lastUser() != "" {
		t.Fatalf("gateway should not be dialed, got %q", fg.lastUser())
	}
}

func TestServeRejectsBadGrammar(t *testing.T) {
	fg := startFakeGateway(t)
	addr := startProxy(t, fg, "salt")
	status, _ := roundTrip(t, addr, "country-usa")
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", status)
	}
	if fg.lastUser() != "" {
		t.Fatalf("gateway should not be dialed, got %q", fg.lastUser())
	}
}
