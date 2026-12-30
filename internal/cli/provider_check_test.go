package cli

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func startUpstream(t *testing.T, status string) string {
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
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
					io.WriteString(conn, "HTTP/1.1 "+status+"\r\n\r\n")
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func TestProviderTest(t *testing.T) {
	testStore(t)
	if _, _, err := run(t, "", "provider", "test"); err == nil || !strings.Contains(err.Error(), "no providers configured") {
		t.Fatalf("no providers: err = %v", err)
	}
	for name, status := range map[string]string{"good": "200 OK", "denied": "407 Denied", "broken": "503 Down"} {
		mustRun(t, "added", "provider", "add", name, "--endpoint", startUpstream(t, status), "--account", "a", "--password", "b")
	}
	mustRun(t, "default provider: good", "provider", "use", "good")
	mustRun(t, `provider "good" works: reached example.test:443`, "provider", "test", "--target", "example.test:443")

	for want, args := range map[string][]string{
		"rejected the login":          {"denied"},
		"gateway returned 503":        {"broken"},
		`provider "missing" not foun`: {"missing"},
		"invalid --target":            {"good", "--target", "nope"},
	} {
		if _, _, err := run(t, "", append([]string{"provider", "test"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want %q", args, err, want)
		}
	}
}
