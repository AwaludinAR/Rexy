package proxy

import (
	"io"
	"net/http"
	"time"
)

// Exchange is one plain HTTP request and its response.
type Exchange struct {
	StartedAt    time.Time
	Duration     time.Duration
	Provider     string
	Label        string
	ClientIP     string
	Target       string
	Method       string
	URL          string
	ReqHeaders   http.Header
	ReqBody      []byte
	ReqTruncated bool
	ReqBytes     int64
	Status       int
	ResHeaders   http.Header
	ResBody      []byte
	ResTruncated bool
	ResBytes     int64
}

// Tunnel is one CONNECT or SOCKS5 tunnel. Its TLS details come from the unencrypted part
// of the handshake; the payload is never read.
type Tunnel struct {
	StartedAt  time.Time
	Duration   time.Duration
	Provider   string
	Label      string
	ClientIP   string
	Target     string
	Host       string
	Port       int
	SNI        string
	ALPN       string
	TLSVersion string
	Cipher     string
	JA3        string
	JA3Hash    string
	BytesUp    int64
	BytesDown  int64
}

// Observer is called when an exchange or tunnel ends. Connections that failed to
// reach the upstream are not reported.
type Observer interface {
	Plain(Exchange)
	Tunnel(Tunnel)
}

const maxBodyCapture = 1 << 20

type bodyCapture struct {
	buf       []byte
	truncated bool
	total     int64
}

func (c *bodyCapture) add(p []byte) {
	if len(p) == 0 {
		return
	}
	c.total += int64(len(p))
	room := maxBodyCapture - len(c.buf)
	if room <= 0 {
		c.truncated = true
		return
	}
	if len(p) > room {
		c.buf = append(c.buf, p[:room]...)
		c.truncated = true
		return
	}
	c.buf = append(c.buf, p...)
}

type capturingReadCloser struct {
	rc  io.ReadCloser
	cap *bodyCapture
}

func (c *capturingReadCloser) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	if n > 0 {
		c.cap.add(p[:n])
	}
	return n, err
}

func (c *capturingReadCloser) Close() error { return c.rc.Close() }
