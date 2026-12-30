package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

type dialerFunc func(target string) (net.Conn, error)

func (f dialerFunc) Dial(_ context.Context, target string, _ grammar.Spec, _ string) (net.Conn, error) {
	return f(target)
}

func startAccessProxy(t *testing.T, d Dialer) (string, <-chan Access) {
	t.Helper()
	return startAccessProxyWithPassword(t, d, "")
}

func startAccessProxyWithPassword(t *testing.T, d Dialer, password string) (string, <-chan Access) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entries := make(chan Access, 8)
	srv := New(Config{
		Salt:            []byte("salt"),
		Providers:       map[string]Dialer{"main": d},
		DefaultProvider: "main",
		Password:        password,
		OnAccess:        func(a Access) { entries <- a },
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return ln.Addr().String(), entries
}

func sendRaw(t *testing.T, addr, method, target, user, body string) *http.Response {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	creds := base64.StdEncoding.EncodeToString([]byte(user + ":x"))
	fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: h\r\nProxy-Authorization: Basic %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", method, target, creds, len(body), body)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func nextAccess(t *testing.T, entries <-chan Access) Access {
	t.Helper()
	select {
	case a := <-entries:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("no access entry reported")
		return Access{}
	}
}

func dialDirect(target string) (net.Conn, error) { return net.Dial("tcp", target) }

func TestAccessPlain(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, "hello")
	}))
	defer origin.Close()
	addr, entries := startAccessProxy(t, dialerFunc(dialDirect))

	resp := sendRaw(t, addr, "POST", origin.URL+"/secret?token=1", "", "abc")
	io.Copy(io.Discard, resp.Body)

	a := nextAccess(t, entries)
	if a.Err != nil || a.Status != http.StatusCreated || a.Method != "POST" || a.Provider != "main" {
		t.Fatalf("access = %+v", a)
	}
	if a.Target != strings.TrimPrefix(origin.URL, "http://") {
		t.Fatalf("target = %q", a.Target)
	}
	if a.BytesUp != 3 || a.BytesDown != 5 {
		t.Fatalf("bytes = %d/%d, want 3/5", a.BytesUp, a.BytesDown)
	}
}

func TestAccessHeadHasNoError(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
	}))
	defer origin.Close()
	addr, entries := startAccessProxy(t, dialerFunc(dialDirect))

	if resp := sendRaw(t, addr, "HEAD", origin.URL, "", ""); resp.ContentLength != 100 {
		t.Fatalf("content length = %d", resp.ContentLength)
	}
	if a := nextAccess(t, entries); a.Err != nil || a.Status != http.StatusOK {
		t.Fatalf("access = %+v", a)
	}
}

func TestAccessKeepsDialCauseFromClient(t *testing.T) {
	cause := errors.New("no route to gateway")
	addr, entries := startAccessProxy(t, dialerFunc(func(string) (net.Conn, error) { return nil, cause }))

	resp := sendRaw(t, addr, "CONNECT", "example.com:443", "", "")
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), cause.Error()) {
		t.Fatalf("client received the cause: %q", body)
	}
	a := nextAccess(t, entries)
	if !errors.Is(a.Err, cause) || a.Status != http.StatusBadGateway || a.Target != "example.com:443" {
		t.Fatalf("access = %+v", a)
	}
}

func TestAccessInvalidUsername(t *testing.T) {
	addr, entries := startAccessProxy(t, dialerFunc(dialDirect))
	sendRaw(t, addr, "CONNECT", "example.com:443", "bogus-x", "")
	if a := nextAccess(t, entries); a.Err == nil || a.Status != http.StatusBadRequest {
		t.Fatalf("access = %+v", a)
	}
}

func TestAccessTunnel(t *testing.T) {
	addr, entries := startAccessProxy(t, dialerFunc(func(string) (net.Conn, error) {
		up, far := net.Pipe()
		go func() {
			io.ReadFull(far, make([]byte, 4))
			io.WriteString(far, "pong!")
			far.Close()
		}()
		return up, nil
	}))
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: h\r\nProxy-Authorization: Basic %s\r\n\r\nping", base64.StdEncoding.EncodeToString([]byte(":x")))
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.ReadAll(conn)
	conn.Close()
	a := nextAccess(t, entries)
	if a.Err != nil || a.Status != http.StatusOK || a.BytesUp != 4 || a.BytesDown != 5 {
		t.Fatalf("access = %+v", a)
	}
}

func TestGatewayPassword(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer origin.Close()
	// sendRaw uses "x" as the password.
	for password, want := range map[string]int{"": 200, "x": 200, "other": 407} {
		addr, _ := startAccessProxyWithPassword(t, dialerFunc(dialDirect), password)
		if resp := sendRaw(t, addr, "GET", origin.URL, "", ""); resp.StatusCode != want {
			t.Errorf("gateway password %q: status = %d, want %d", password, resp.StatusCode, want)
		}
	}
}
