package proxy

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type brConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *brConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func TestConnectTunnelMetadata(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "secure")
	}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "https://")
	_, wantPort, _ := net.SplitHostPort(originAddr)

	fg := startDialGateway(t)
	obs := &recordingObserver{}
	addr := startProxyWith(t, fg.ln.Addr().String(), obs)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	creds := base64.StdEncoding.EncodeToString([]byte("country-us-label-laptop:x"))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", originAddr, originAddr, creds)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("connect response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("connect status = %d", resp.StatusCode)
	}

	tlsConn := tls.Client(&brConn{Conn: conn, r: br}, &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         "example.test",
		NextProtos:         []string{"http/1.1"},
	})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatalf("tls handshake: %v", err)
	}
	if _, err := io.WriteString(tlsConn, "GET / HTTP/1.1\r\nHost: example.test\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	hresp, err := http.ReadResponse(bufio.NewReader(tlsConn), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	body, _ := io.ReadAll(hresp.Body)
	hresp.Body.Close()
	if string(body) != "secure" {
		t.Fatalf("body = %q", body)
	}
	tlsConn.Close()
	conn.Close()

	var tunnels []Tunnel
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tunnels = obs.tunnelSnapshot()
		if len(tunnels) >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(tunnels) != 1 {
		t.Fatalf("got %d tunnels, want 1", len(tunnels))
	}
	tun := tunnels[0]
	if tun.SNI != "example.test" {
		t.Fatalf("SNI = %q", tun.SNI)
	}
	if !strings.HasPrefix(tun.TLSVersion, "TLS ") {
		t.Fatalf("TLSVersion = %q", tun.TLSVersion)
	}
	if tun.Cipher == "" {
		t.Fatalf("Cipher empty")
	}
	if len(tun.JA3Hash) != 32 || tun.JA3 == "" {
		t.Fatalf("JA3 = %q hash = %q", tun.JA3, tun.JA3Hash)
	}
	if tun.ALPN != "http/1.1" {
		t.Fatalf("ALPN = %q", tun.ALPN)
	}
	if tun.BytesUp <= 0 || tun.BytesDown <= 0 {
		t.Fatalf("bytes up=%d down=%d", tun.BytesUp, tun.BytesDown)
	}
	if tun.Host != "127.0.0.1" || fmt.Sprint(tun.Port) != wantPort {
		t.Fatalf("target = %s:%d, want 127.0.0.1:%s", tun.Host, tun.Port, wantPort)
	}
	if tun.Provider != "main" || tun.Label != "laptop" || tun.ClientIP != "127.0.0.1" {
		t.Fatalf("provider/label/client = %q/%q/%q", tun.Provider, tun.Label, tun.ClientIP)
	}
}
