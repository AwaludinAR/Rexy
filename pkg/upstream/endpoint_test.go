package upstream

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeGateway(t *testing.T, status string, onRequest func(user, pass string)) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64*1024)
				n, err := c.Read(buf)
				if err != nil {
					return
				}
				lines := strings.Split(string(buf[:n]), "\r\n")
				var auth string
				for _, l := range lines {
					if strings.HasPrefix(strings.ToLower(l), "proxy-authorization:") {
						auth = strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
					}
				}
				if onRequest != nil {
					user, pass := "", ""
					if strings.HasPrefix(auth, "Basic ") {
						dec, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
						parts := strings.SplitN(string(dec), ":", 2)
						user = parts[0]
						if len(parts) == 2 {
							pass = parts[1]
						}
					}
					onRequest(user, pass)
				}
				io.WriteString(c, "HTTP/1.1 "+status+"\r\n\r\n")
				if status == "200 Connection Established" {
					b := make([]byte, 16)
					m, _ := c.Read(b)
					if m > 0 {
						c.Write(b[:m])
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

func TestDialSuccess(t *testing.T) {
	var gotUser, gotPass string
	addr, closeFn := fakeGateway(t, "200 Connection Established", func(user, pass string) {
		gotUser, gotPass = user, pass
	})
	defer closeFn()
	g := &Endpoint{Addr: addr, Password: "s3cret"}
	conn, err := g.Dial(context.Background(), "example.com:443", "customer-acme-subaccount-x-country-us")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	if gotUser != "customer-acme-subaccount-x-country-us" || gotPass != "s3cret" {
		t.Fatalf("gateway saw user=%q pass=%q", gotUser, gotPass)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestDialAuthRejected(t *testing.T) {
	addr, closeFn := fakeGateway(t, "407 Proxy Authentication Required", nil)
	defer closeFn()
	g := &Endpoint{Addr: addr, Password: "wrong"}
	_, err := g.Dial(context.Background(), "example.com:443", "u")
	if !errors.Is(err, ErrAuthRejected) {
		t.Fatalf("err = %v, want ErrAuthRejected", err)
	}
}

func TestDialHTTPS(t *testing.T) {
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := (&http.Request{Header: http.Header{"Authorization": r.Header["Proxy-Authorization"]}}).BasicAuth(); r.Method != http.MethodConnect || user != "country-us" || password != "s3cret" {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		w.WriteHeader(http.StatusOK)
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.Copy(conn, rw)
	}))
	defer gateway.Close()
	roots := x509.NewCertPool()
	roots.AddCert(gateway.Certificate())
	g := &Endpoint{Protocol: HTTPS, Addr: gateway.Listener.Addr().String(), Password: "s3cret", rootCAs: roots}
	conn, err := g.Dial(context.Background(), "example.com:443", "country-us")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "ping")
	if err := conn.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if echo, err := io.ReadAll(conn); err != nil || string(echo) != "ping" {
		t.Fatalf("echo = %q, %v", echo, err)
	}

	g.rootCAs = nil
	if conn, err := g.Dial(context.Background(), "example.com:443", "country-us"); err == nil {
		conn.Close()
		t.Fatal("accepted a certificate nobody trusts")
	}
}
