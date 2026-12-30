package proxy

import (
	"errors"
	"io"
	"net/http"
	"time"
)

// Access describes how one request or tunnel ended.
type Access struct {
	StartedAt time.Time
	Duration  time.Duration
	// Method is "SOCKS5" for a SOCKS5 tunnel, and "LINK" or "ROTATE" for a
	// request about a session, which is then the target.
	Method string
	// Target comes straight from the client, so treat it as untrusted.
	Target   string
	Provider string
	// Status is the code the client got back. SOCKS5 has its own codes, so there
	// it is the status an HTTP client would have got.
	Status    int
	BytesUp   int64
	BytesDown int64
	Err       error
}

func (a *Access) fail(err error) {
	a.Err = err
	var se *statusError
	if errors.As(err, &se) {
		a.Status = se.code
		if se.cause != nil {
			a.Err = se.cause
		}
	}
}

func (s *Server) reportAccess(a *Access) {
	if s.cfg.OnAccess == nil {
		return
	}
	a.Duration = time.Since(a.StartedAt)
	s.cfg.OnAccess(*a)
}

type countingReadCloser struct {
	io.ReadCloser
	total *int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	*c.total += int64(n)
	return n, err
}

func countBody(body io.ReadCloser, total *int64) io.ReadCloser {
	if body == nil || body == http.NoBody {
		return body
	}
	return &countingReadCloser{ReadCloser: body, total: total}
}
