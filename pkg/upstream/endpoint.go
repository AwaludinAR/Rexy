package upstream

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

var ErrAuthRejected = errors.New("upstream: proxy authentication rejected")

// ErrTargetRefused means the proxy works but would not connect to the target.
var ErrTargetRefused = errors.New("upstream: proxy refused the target")

// ErrInvalidSpec means the adapter rejected the request before connecting.
var ErrInvalidSpec = errors.New("upstream: invalid spec")

const (
	HTTP   = "http"
	HTTPS  = "https"
	SOCKS5 = "socks5"
)

type Endpoint struct {
	// Protocol is HTTP, HTTPS or SOCKS5. Empty means HTTP.
	Protocol string
	Addr     string
	Password string
	// CountHops tells the proxy how many rexys came before it. Only another rexy
	// understands that.
	CountHops bool

	DialTimeout     time.Duration
	ResponseTimeout time.Duration

	// rootCAs lets tests trust their own server. Nil means the system's.
	rootCAs *x509.CertPool
}

func (g *Endpoint) dialTimeout() time.Duration {
	if g.DialTimeout > 0 {
		return g.DialTimeout
	}
	return 10 * time.Second
}

func (g *Endpoint) responseTimeout() time.Duration {
	if g.ResponseTimeout > 0 {
		return g.ResponseTimeout
	}
	return 20 * time.Second
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite passes on a half-close, which embedding net.Conn would hide.
func (c *bufferedConn) CloseWrite() error {
	if hc, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return hc.CloseWrite()
	}
	return nil
}

// Dial logs in to the proxy as username and opens a tunnel to target. With no
// username and no password it connects without a login.
func (g *Endpoint) Dial(ctx context.Context, target, username string) (net.Conn, error) {
	switch g.Protocol {
	case "", HTTP, HTTPS:
		return g.dialHTTP(ctx, target, username)
	case SOCKS5:
		return g.dialSOCKS5(ctx, target, username)
	default:
		return nil, fmt.Errorf("upstream: unknown protocol %q", g.Protocol)
	}
}

func (g *Endpoint) dialHTTP(ctx context.Context, target, username string) (net.Conn, error) {
	d := net.Dialer{Timeout: g.dialTimeout()}
	conn, err := d.DialContext(ctx, "tcp", g.Addr)
	if err != nil {
		return nil, fmt.Errorf("upstream: dial gateway: %w", err)
	}
	if g.Protocol == HTTPS {
		host, _, err := net.SplitHostPort(g.Addr)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("upstream: gateway address: %w", err)
		}
		// The handshake runs on the first write, within the deadline below.
		conn = tls.Client(conn, &tls.Config{ServerName: host, RootCAs: g.rootCAs})
	}
	conn.SetDeadline(time.Now().Add(g.responseTimeout()))
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	r, err := g.connect(ctx, conn, target, username)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: conn, r: r}, nil
}

// connect returns the reader it used, which may already hold tunnel data.
func (g *Endpoint) connect(ctx context.Context, conn net.Conn, target, username string) (*bufio.Reader, error) {
	head := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if username != "" || g.Password != "" {
		creds := base64.StdEncoding.EncodeToString([]byte(username + ":" + g.Password))
		head += "Proxy-Authorization: Basic " + creds + "\r\n"
	}
	if g.CountHops {
		head += hopsHeader + ": " + strconv.Itoa(hopsFrom(ctx)+1) + "\r\n"
	}
	if _, err := io.WriteString(conn, head+"\r\n"); err != nil {
		return nil, fmt.Errorf("upstream: write CONNECT: %w", err)
	}
	br := bufio.NewReaderSize(conn, 4096)
	status, err := readStatusLine(br)
	if err != nil {
		return nil, fmt.Errorf("upstream: read CONNECT response: %w", err)
	}
	if err := readHeaders(br); err != nil {
		return nil, fmt.Errorf("upstream: read CONNECT headers: %w", err)
	}
	switch status {
	case 200:
		return br, nil
	case 407:
		return nil, ErrAuthRejected
	case 400:
		if g.CountHops {
			return nil, fmt.Errorf("%w: the other rexy rejected the username or has no such provider", ErrInvalidSpec)
		}
		fallthrough
	default:
		return nil, fmt.Errorf("%w: gateway returned %d", ErrTargetRefused, status)
	}
}

func readStatusLine(br *bufio.Reader) (int, error) {
	line, err := readLine(br)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/1.") {
		return 0, fmt.Errorf("malformed status line %q", line)
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, fmt.Errorf("malformed status code %q", fields[1])
	}
	return code, nil
}

func readHeaders(br *bufio.Reader) error {
	for i := 0; i <= 100; i++ {
		line, err := readLine(br)
		if err != nil {
			return err
		}
		if line == "" {
			return nil
		}
	}
	return errors.New("too many response headers")
}

func readLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(line), "\r\n"), nil
}
