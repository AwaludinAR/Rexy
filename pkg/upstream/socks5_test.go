package upstream

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
)

// fakeSOCKS5 serves one connection, sends the login and target it saw, then echoes.
func fakeSOCKS5(t *testing.T, login bool, reply byte) (addr string, seen chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	seen = make(chan string, 2)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		read := func(n int) []byte {
			b := make([]byte, n)
			io.ReadFull(c, b)
			return b
		}
		read(int(read(2)[1]))
		if login {
			c.Write([]byte{5, 2})
			user := string(read(int(read(2)[1])))
			seen <- user + ":" + string(read(int(read(1)[0])))
			c.Write([]byte{1, 0})
		} else {
			c.Write([]byte{5, 0})
		}
		host := string(read(int(read(5)[4])))
		read(2)
		seen <- host
		c.Write([]byte{5, reply, 0, 1, 0, 0, 0, 0, 0, 0})
		io.Copy(c, c)
	}()
	return ln.Addr().String(), seen
}

func TestDialSOCKS5(t *testing.T) {
	for _, login := range []bool{true, false} {
		addr, seen := fakeSOCKS5(t, login, 0)
		g, user := &Endpoint{Protocol: SOCKS5, Addr: addr}, ""
		if login {
			g.Password, user = "pw", "ann"
		}
		conn, err := g.Dial(context.Background(), "example.com:443", user)
		if err != nil {
			t.Fatalf("login %v: %v", login, err)
		}
		defer conn.Close()
		if login {
			if got := <-seen; got != "ann:pw" {
				t.Errorf("login = %q", got)
			}
		}
		if got := <-seen; got != "example.com" {
			t.Errorf("target = %q, want the host name", got)
		}
		io.WriteString(conn, "ping")
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
			t.Errorf("echo = %q, err = %v", buf, err)
		}
	}
}

func TestDialWithoutLoginSendsNoCredentials(t *testing.T) {
	user := "unset"
	addr, closeFn := fakeGateway(t, "200 Connection Established", func(u, _ string) { user = u })
	defer closeFn()
	conn, err := (&Endpoint{Addr: addr}).Dial(context.Background(), "example.com:443", "")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if user != "" {
		t.Fatalf("proxy saw user %q", user)
	}
}

func TestDialStopsWhenCancelled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if c, err := ln.Accept(); err == nil {
			defer c.Close()
			cancel()
			io.Copy(io.Discard, c)
		}
	}()
	if _, err := (&Endpoint{Addr: ln.Addr().String()}).Dial(ctx, "example.com:443", ""); err == nil {
		t.Fatal("Dial succeeded without a response")
	}
}

func TestDialTargetRefused(t *testing.T) {
	socks, _ := fakeSOCKS5(t, false, 5)
	http, closeFn := fakeGateway(t, "502 Bad Gateway", nil)
	defer closeFn()
	for _, g := range []*Endpoint{{Protocol: SOCKS5, Addr: socks}, {Addr: http}} {
		if _, err := g.Dial(context.Background(), "example.com:443", ""); !errors.Is(err, ErrTargetRefused) {
			t.Errorf("%s: err = %v, want ErrTargetRefused", g.Addr, err)
		}
	}
	if _, err := (&Endpoint{Protocol: SOCKS5, Addr: "127.0.0.1:1"}).Dial(context.Background(), "example.com:443", ""); err == nil || errors.Is(err, ErrTargetRefused) {
		t.Errorf("closed port: err = %v, want another error", err)
	}
}

func TestDialPassesOnHalfClose(t *testing.T) {
	socks, _ := fakeSOCKS5(t, false, 0)
	http, closeFn := fakeGateway(t, "200 Connection Established", nil)
	defer closeFn()
	for _, g := range []*Endpoint{{Protocol: SOCKS5, Addr: socks}, {Addr: http}} {
		conn, err := g.Dial(context.Background(), "example.com:443", "")
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		hc, ok := conn.(interface{ CloseWrite() error })
		if !ok {
			t.Errorf("%T has no CloseWrite", conn)
			continue
		}
		if err := hc.CloseWrite(); err != nil {
			t.Errorf("%T: %v", conn, err)
		}
	}
}
