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
	"strings"
	"syscall"
	"testing"
	"time"
)

// dialRaw connects to a server that runs handle for each connection.
func dialRaw(t *testing.T, handle func(net.Conn)) Dialer {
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
				defer conn.Close()
				handle(conn)
			}()
		}
	}()
	return dialerFunc(func(string) (net.Conn, error) { return net.Dial("tcp", ln.Addr().String()) })
}

// answer replies with raw after it has read one request.
func answer(raw string) func(net.Conn) {
	return func(c net.Conn) {
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			return
		}
		io.Copy(io.Discard, req.Body)
		io.WriteString(c, raw)
	}
}

func connectClient(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	return conn
}

func requestHead(line string, headers ...string) string {
	login := "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("country-us:x"))
	return strings.Join(append([]string{line, "Host: h", login}, headers...), "\r\n") + "\r\n\r\n"
}

func openTunnel(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn := connectClient(t, addr)
	io.WriteString(conn, requestHead("CONNECT h:1 HTTP/1.1"))
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", resp, err)
	}
	return conn
}

func TestRequestHeaderIsLimited(t *testing.T) {
	addr, _ := startAccessProxyWithPassword(t, dialerFunc(dialDirect), "secret")
	conn := connectClient(t, addr)
	io.WriteString(conn, "GET http://h/ HTTP/1.1\r\nX: ")
	io.WriteString(conn, strings.Repeat("a", 2*maxHeaderBytes))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestResponseHeaderIsLimited(t *testing.T) {
	addr, entries := startAccessProxy(t, dialRaw(t, answer("HTTP/1.1 200 OK\r\nX: "+strings.Repeat("a", maxHeaderBytes))))
	io.WriteString(connectClient(t, addr), requestHead("GET http://h/ HTTP/1.1"))
	if a := nextAccess(t, entries); a.Status != http.StatusBadGateway || !errors.Is(a.Err, errHeaderTooLarge) {
		t.Fatalf("access = %+v", a)
	}
}

func TestKeepAliveAfterLargeBodies(t *testing.T) {
	const size = 3 * maxHeaderBytes
	addr, entries := startAccessProxy(t, dialRaw(t, answer(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", size, strings.Repeat("b", size)))))
	conn := connectClient(t, addr)
	br := bufio.NewReader(conn)
	for range 3 {
		io.WriteString(conn, requestHead("POST http://h/ HTTP/1.1", fmt.Sprintf("Content-Length: %d", size)))
		conn.Write(make([]byte, size))
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := io.Copy(io.Discard, resp.Body); n != size || err != nil || resp.Close {
			t.Fatalf("body = %d bytes, %v, close = %v", n, err, resp.Close)
		}
		if a := nextAccess(t, entries); a.BytesUp != size || a.BytesDown != size || a.Err != nil {
			t.Fatalf("access = %+v", a)
		}
	}
}

func TestUserAgentIsNotAdded(t *testing.T) {
	seen := make(chan []string, 1)
	addr, _ := startAccessProxy(t, dialRaw(t, func(c net.Conn) {
		if req, err := http.ReadRequest(bufio.NewReader(c)); err == nil {
			seen <- req.Header.Values("User-Agent")
		}
	}))
	io.WriteString(connectClient(t, addr), requestHead("GET http://h/ HTTP/1.1"))
	if got := <-seen; len(got) != 0 {
		t.Fatalf("User-Agent = %q", got)
	}
}

func TestInterimResponses(t *testing.T) {
	raw := "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early Hints\r\nLink: </a>\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"
	addr, entries := startAccessProxy(t, dialRaw(t, answer(raw)))
	conn := connectClient(t, addr)
	io.WriteString(conn, requestHead("GET http://h/ HTTP/1.1"))
	br := bufio.NewReader(conn)
	for _, want := range []int{http.StatusEarlyHints, http.StatusOK} {
		resp, err := http.ReadResponse(br, nil)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("response = %v, %v; want %d", resp, err, want)
		}
	}
	if a := nextAccess(t, entries); a.Status != http.StatusOK {
		t.Fatalf("access = %+v", a)
	}
}

func TestResponseBeforeTheUploadEnds(t *testing.T) {
	addr, entries := startAccessProxy(t, dialRaw(t, func(c net.Conn) {
		c.Read(make([]byte, 1000))
		io.WriteString(c, "HTTP/1.1 413 Too Large\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}))
	conn := connectClient(t, addr)
	const size = 50 << 20
	go func() {
		io.WriteString(conn, requestHead("POST http://h/ HTTP/1.1", fmt.Sprintf("Content-Length: %d", size)))
		conn.Write(make([]byte, size))
	}()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
		t.Fatalf("status = %d, close = %v", resp.StatusCode, resp.Close)
	}
	if a := nextAccess(t, entries); a.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("access = %+v", a)
	}
}

func TestHTTP10ClientGetsNoChunks(t *testing.T) {
	addr, _ := startAccessProxy(t, dialRaw(t, answer("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\n\r\n")))
	conn := connectClient(t, addr)
	io.WriteString(conn, requestHead("GET http://h/ HTTP/1.0"))
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(string(got), "\r\n\r\n")
	if body != "ok" || strings.Contains(head, "chunked") {
		t.Fatalf("got %q", got)
	}
}

// failingListener fails once the way a process out of file descriptors does.
type failingListener struct {
	net.Listener
	failed bool
}

func (l *failingListener) Accept() (net.Conn, error) {
	if !l.failed {
		l.failed = true
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestServeSurvivesTooManyOpenFiles(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	warned := make(chan error, 1)
	stopped := make(chan error, 1)
	srv := New(Config{OnAcceptError: func(err error) { warned <- err }})
	go func() { stopped <- srv.Serve(ctx, &failingListener{Listener: ln}) }()

	conn := connectClient(t, ln.Addr().String())
	io.WriteString(conn, "GET http://h/ HTTP/1.1\r\nHost: h\r\n\r\n")
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("response = %v, %v", resp, err)
	}
	if err := <-warned; !errors.Is(err, syscall.EMFILE) {
		t.Fatalf("warning = %v", err)
	}
	cancel()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func TestServeReportsOpenTunnelsBeforeItReturns(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// The upstream never closes, not even after the client is gone.
	release := make(chan struct{})
	defer close(release)
	obs := &recordingObserver{}
	srv := New(Config{
		Providers:       map[string]Dialer{"main": dialRaw(t, func(net.Conn) { <-release })},
		DefaultProvider: "main",
		Observer:        obs,
	})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(ctx, ln) }()
	openTunnel(t, ln.Addr().String())
	halfClosed := openTunnel(t, ln.Addr().String())
	halfClosed.(*net.TCPConn).CloseWrite()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
	if got := len(obs.tunnelSnapshot()); got != 2 {
		t.Fatalf("got %d tunnels, want 2", got)
	}
}

func startTunnelProxy(t *testing.T, d Dialer, halfOpen time.Duration) (string, <-chan Access) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entries := make(chan Access, 1)
	srv := New(Config{Providers: map[string]Dialer{"main": d}, DefaultProvider: "main", OnAccess: func(a Access) { entries <- a }})
	srv.halfOpenTimeout = halfOpen
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return ln.Addr().String(), entries
}

func TestTunnelEndsWhenTheOtherSideStaysSilent(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	for name, upstream := range map[string]func(net.Conn){
		"client left":   func(net.Conn) { <-release },
		"upstream left": func(net.Conn) {},
	} {
		t.Run(name, func(t *testing.T) {
			addr, entries := startTunnelProxy(t, dialRaw(t, upstream), 100*time.Millisecond)
			conn := openTunnel(t, addr)
			if name == "client left" {
				conn.Close()
			}
			nextAccess(t, entries)
		})
	}
}

func TestHalfClosedTunnelStaysWhileDataFlows(t *testing.T) {
	const parts = 8
	addr, entries := startTunnelProxy(t, dialRaw(t, func(c net.Conn) {
		io.Copy(io.Discard, c)
		for range parts {
			time.Sleep(100 * time.Millisecond)
			io.WriteString(c, "x")
		}
	}), 400*time.Millisecond)
	conn := openTunnel(t, addr)
	conn.(*net.TCPConn).CloseWrite()
	if got, err := io.ReadAll(conn); len(got) != parts || err != nil {
		t.Fatalf("got %d bytes, %v; want %d", len(got), err, parts)
	}
	if a := nextAccess(t, entries); a.BytesDown != parts {
		t.Fatalf("access = %+v", a)
	}
}

func TestCancelledDownloadStopsTheUpstream(t *testing.T) {
	const size = 200 << 20
	sent := make(chan int, 1)
	addr, entries := startAccessProxy(t, dialRaw(t, func(c net.Conn) {
		http.ReadRequest(bufio.NewReader(c))
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", size)
		// Windows takes a single write of any size at once, so send small parts.
		total, part := 0, make([]byte, 64<<10)
		for total < size {
			n, err := c.Write(part)
			total += n
			if err != nil {
				break
			}
		}
		sent <- total
	}))
	conn := connectClient(t, addr)
	io.WriteString(conn, requestHead("GET http://h/ HTTP/1.1"))
	conn.Read(make([]byte, 1000))
	conn.Close()
	if n := <-sent; n == size {
		t.Error("the whole body was fetched for a client that had left")
	}
	if a := nextAccess(t, entries); a.Err == nil {
		t.Errorf("access = %+v", a)
	}
}

func TestHalfClosedTunnelSurvivesAPausedClient(t *testing.T) {
	const size = 30 << 20
	addr, _ := startTunnelProxy(t, dialRaw(t, func(c net.Conn) {
		io.Copy(io.Discard, c)
		c.Write(make([]byte, size))
	}), 200*time.Millisecond)
	conn := openTunnel(t, addr)
	conn.(*net.TCPConn).CloseWrite()
	time.Sleep(600 * time.Millisecond)
	if n, err := io.Copy(io.Discard, conn); n != size || err != nil {
		t.Fatalf("got %d bytes, %v; want %d", n, err, size)
	}
}
