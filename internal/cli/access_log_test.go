package cli

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/proxy"
)

func TestAccessLogLine(t *testing.T) {
	var buf bytes.Buffer
	newAccessLog(&buf).write(proxy.Access{
		StartedAt: time.Date(2026, 1, 2, 12, 4, 31, 0, time.UTC),
		Duration:  1200 * time.Millisecond,
		Method:    "CONNECT",
		Target:    "example.com:443",
		Provider:  "main",
		Status:    200,
		BytesUp:   1126,
		BytesDown: 512,
	})
	got := strings.Join(strings.Fields(buf.String()), " ")
	if want := "12:04:31 200 CONNECT example.com:443 main 1.2s ↑1.1KB ↓512B"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}

func TestAccessLogEscapesUntrustedText(t *testing.T) {
	var buf bytes.Buffer
	newAccessLog(&buf).write(proxy.Access{
		Method: "GET", Target: "a\x1b[2J\nb:80", Err: errors.New("bad\x1b]0;x"),
	})
	if s := buf.String(); strings.Contains(s, "\x1b") || strings.Count(s, "\n") != 1 {
		t.Fatalf("unsafe line %q", s)
	}
}

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0B", 1023: "1023B", 1024: "1.0KB", 5 << 20: "5.0MB", 3 << 40: "3.0TB"} {
		if got := formatBytes(n); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestClientAddr(t *testing.T) {
	for in, want := range map[string]string{"0.0.0.0:80": "127.0.0.1:80", "[::]:80": "127.0.0.1:80", "10.0.0.1:80": "10.0.0.1:80"} {
		addr, err := net.ResolveTCPAddr("tcp", in)
		if err != nil {
			t.Fatal(err)
		}
		if got := clientAddr(addr); got != want {
			t.Errorf("clientAddr(%s) = %s, want %s", in, got, want)
		}
	}
}
