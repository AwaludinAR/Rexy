package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/adapter/shifter"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type dialGateway struct {
	ln    net.Listener
	mu    sync.Mutex
	users []string
}

func startDialGateway(t *testing.T) *dialGateway {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := &dialGateway{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go g.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return g
}

func (g *dialGateway) serve(c net.Conn) {
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		c.Close()
		return
	}
	user, _, _ := strings.Cut(decodeBasic(req.Header.Get("Proxy-Authorization")), ":")
	g.mu.Lock()
	g.users = append(g.users, user)
	g.mu.Unlock()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		c.Close()
		return
	}
	origin, err := net.Dial("tcp", req.RequestURI)
	if err != nil {
		c.Close()
		return
	}
	go func() {
		io.Copy(origin, br)
		origin.Close()
	}()
	io.Copy(c, origin)
	origin.Close()
	c.Close()
}

func (g *dialGateway) lastUser() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.users) == 0 {
		return ""
	}
	return g.users[len(g.users)-1]
}

type recordingObserver struct {
	mu      sync.Mutex
	ex      []Exchange
	tunnels []Tunnel
}

func (o *recordingObserver) Plain(e Exchange) {
	o.mu.Lock()
	o.ex = append(o.ex, e)
	o.mu.Unlock()
}

func (o *recordingObserver) Tunnel(t Tunnel) {
	o.mu.Lock()
	o.tunnels = append(o.tunnels, t)
	o.mu.Unlock()
}

func (o *recordingObserver) snapshot() []Exchange {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]Exchange(nil), o.ex...)
}

func (o *recordingObserver) tunnelSnapshot() []Tunnel {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]Tunnel(nil), o.tunnels...)
}

func startProxyWith(t *testing.T, gwAddr string, obs Observer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Salt:            []byte("salt"),
		Providers:       map[string]Dialer{"main": &shifter.Adapter{Endpoint: &upstream.Endpoint{Addr: gwAddr, Password: "pw"}, Account: "acme"}},
		DefaultProvider: "main",
		Observer:        obs,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return ln.Addr().String()
}

func waitExchanges(t *testing.T, obs *recordingObserver, n int) []Exchange {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ex := obs.snapshot(); len(ex) >= n {
			return ex
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("got %d exchanges, want %d", len(obs.snapshot()), n)
	return nil
}

func TestPlainHTTPForwardingAndCapture(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Origin", "yes")
		if r.URL.Path == "/echo" {
			fmt.Fprintf(w, "%s %s", r.Method, body)
			return
		}
		io.WriteString(w, "hello")
	}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "http://")

	fg := startDialGateway(t)
	obs := &recordingObserver{}
	addr := startProxyWith(t, fg.ln.Addr().String(), obs)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte("country-us-label-laptop:x"))

	fmt.Fprintf(conn, "GET http://%s/one HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", originAddr, originAddr, creds)
	br := bufio.NewReader(conn)
	resp1, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatalf("response 1: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != 200 || string(body1) != "hello" {
		t.Fatalf("response 1: status=%d body=%q", resp1.StatusCode, body1)
	}
	if resp1.Header.Get("X-Origin") != "yes" {
		t.Fatalf("response 1 missing origin header: %v", resp1.Header)
	}

	fmt.Fprintf(conn, "POST http://%s/echo HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\nContent-Type: text/plain\r\nContent-Length: 7\r\n\r\npayload",
		originAddr, originAddr, creds)
	resp2, err := http.ReadResponse(br, &http.Request{Method: "POST"})
	if err != nil {
		t.Fatalf("response 2: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || string(body2) != "POST payload" {
		t.Fatalf("response 2: status=%d body=%q", resp2.StatusCode, body2)
	}

	ex := waitExchanges(t, obs, 2)
	if ex[0].Method != "GET" || ex[0].Status != 200 || string(ex[0].ResBody) != "hello" {
		t.Fatalf("exchange 0: %+v", ex[0])
	}
	if !strings.HasPrefix(ex[0].URL, "http://"+originAddr+"/one") {
		t.Fatalf("exchange 0 URL = %q", ex[0].URL)
	}
	if ex[0].ReqHeaders.Get("Proxy-Authorization") != "" {
		t.Fatalf("exchange 0 leaked Proxy-Authorization header")
	}
	if ex[0].Label != "laptop" || ex[0].Provider != "main" {
		t.Fatalf("exchange 0 label/provider = %q/%q", ex[0].Label, ex[0].Provider)
	}
	if ex[0].ClientIP != "127.0.0.1" {
		t.Fatalf("exchange 0 client ip = %q", ex[0].ClientIP)
	}
	if ex[1].ReqBytes != int64(len("payload")) || ex[1].ResBytes != int64(len("POST payload")) {
		t.Fatalf("exchange 1 bytes = %d/%d", ex[1].ReqBytes, ex[1].ResBytes)
	}
	if ex[1].Method != "POST" || string(ex[1].ReqBody) != "payload" || string(ex[1].ResBody) != "POST payload" {
		t.Fatalf("exchange 1: %+v", ex[1])
	}
	if ex[1].ResHeaders.Get("X-Origin") != "yes" {
		t.Fatalf("exchange 1 response headers = %v", ex[1].ResHeaders)
	}
	if !strings.HasPrefix(fg.lastUser(), "customer-acme-subaccount-laptop-country-us") {
		t.Fatalf("gateway user = %q", fg.lastUser())
	}
}

func TestPlainHTTPWithoutObserver(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s", r.Method, body)
	}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "http://")
	fg := startDialGateway(t)
	addr := startProxyWith(t, fg.ln.Addr().String(), nil)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte("country-us:x"))
	fmt.Fprintf(conn, "POST http://%s/echo HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\nContent-Length: 7\r\n\r\npayload",
		originAddr, originAddr, creds)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "POST"})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "POST payload" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
}

func TestPlainHTTPRequiresProxyAuth(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "http://")
	fg := startDialGateway(t)
	addr := startProxyWith(t, fg.ln.Addr().String(), nil)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET http://%s/ HTTP/1.1\r\nHost: %s\r\n\r\n", originAddr, originAddr)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("status = %d, want 407", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Proxy-Authenticate"), "Basic ") {
		t.Fatalf("missing Proxy-Authenticate header: %v", resp.Header)
	}
}

func TestPlainHTTPRejectsHTTPSAbsoluteURI(t *testing.T) {
	fg := startDialGateway(t)
	addr := startProxyWith(t, fg.ln.Addr().String(), nil)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte("country-us:x"))
	fmt.Fprintf(conn, "GET https://example.com/ HTTP/1.1\r\nHost: example.com\r\nProxy-Authorization: Basic %s\r\n\r\n", creds)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	if fg.lastUser() != "" {
		t.Fatalf("gateway should not be dialed, got %q", fg.lastUser())
	}
}

func TestPlainHTTPRejectsBadGrammar(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "http://")
	fg := startDialGateway(t)
	addr := startProxyWith(t, fg.ln.Addr().String(), nil)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte("country-usa:x"))
	fmt.Fprintf(conn, "GET http://%s/ HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", originAddr, originAddr, creds)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	if fg.lastUser() != "" {
		t.Fatalf("gateway should not be dialed, got %q", fg.lastUser())
	}
}
