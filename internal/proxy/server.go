package proxy

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// Dialer opens tunnels through one provider. It rejects a spec the provider
// does not support.
type Dialer interface {
	Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error)
}

type Config struct {
	Salt            []byte
	Providers       map[string]Dialer
	DefaultProvider string
	// Password is what clients must send. If empty, any password is accepted.
	Password string
	// Spec, if set, applies to every client. They need no login, and one they
	// send is ignored.
	Spec *grammar.Spec
	// Sessions, if set, lets clients rotate the exit of a session.
	Sessions Sessions
	Observer Observer
	// OnAccess is called from many goroutines at once.
	OnAccess func(Access)
	// OnAcceptError hears at most once a minute that new clients can't connect.
	OnAcceptError func(error)
}

const (
	clientReadTimeout = 60 * time.Second
	halfOpenTimeout   = 5 * time.Minute
	maxHeaderBytes    = 1 << 20
	acceptWarnEvery   = time.Minute
	maxHops           = 8
)

type Server struct {
	cfg Config
	// halfOpenTimeout is how long a tunnel may stay silent after one side is done.
	halfOpenTimeout time.Duration
	sessionConns    sessionConns
}

func New(cfg Config) *Server { return &Server{cfg: cfg, halfOpenTimeout: halfOpenTimeout} }

// Serve returns once ctx ends and every open connection has been reported.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	var clients sync.WaitGroup
	defer clients.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closeOnDone(ctx, ln)

	var delay time.Duration
	var warnedAt time.Time
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			// net/http retries on the same errors, such as too many open files.
			if ne, ok := err.(net.Error); !ok || !ne.Temporary() {
				return err
			}
			if s.cfg.OnAcceptError != nil && time.Since(warnedAt) >= acceptWarnEvery {
				warnedAt = time.Now()
				s.cfg.OnAcceptError(err)
			}
			delay = min(max(2*delay, 5*time.Millisecond), time.Second)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
			continue
		}
		delay = 0
		clients.Go(func() { s.handle(ctx, conn) })
	}
}

// closeOnDone interrupts reads and writes when ctx ends.
func closeOnDone(ctx context.Context, c io.Closer) (stop func() bool) {
	return context.AfterFunc(ctx, func() { c.Close() })
}

func (s *Server) handle(ctx context.Context, client net.Conn) {
	defer client.Close()
	defer closeOnDone(ctx, client)()
	header := &headerLimit{r: client}
	br := bufio.NewReaderSize(header, 32*1024)
	client.SetReadDeadline(time.Now().Add(clientReadTimeout))
	header.start()
	if first, err := br.Peek(1); err != nil {
		return
	} else if first[0] == socks5Version {
		header.stop()
		s.handleSOCKS5(ctx, client, br)
		return
	}
	for {
		client.SetReadDeadline(time.Now().Add(clientReadTimeout))
		header.start()
		req, err := http.ReadRequest(br)
		if err != nil {
			if errors.Is(err, errHeaderTooLarge) {
				writeStatus(client, http.StatusRequestHeaderFieldsTooLarge, "request header too large")
				closeGently(client)
			}
			return
		}
		header.stop()
		client.SetReadDeadline(time.Time{})

		if req.Method == http.MethodConnect {
			s.handleConnect(ctx, client, req, br)
			return
		}
		if s.isSessionRequest(req) {
			s.handleSession(ctx, client, req)
			closeGently(client)
			return
		}
		if !s.handlePlain(ctx, client, req) {
			closeGently(client)
			return
		}
	}
}

var errHeaderTooLarge = errors.New("header too large")

// headerLimit caps how much a header may take, because net/http reads one of
// any size. Between stop and start it does not limit anything.
type headerLimit struct {
	r        io.Reader
	limiting bool
	left     int
}

func (h *headerLimit) start() { h.limiting, h.left = true, maxHeaderBytes }

func (h *headerLimit) stop() { h.limiting = false }

func (h *headerLimit) Read(p []byte) (int, error) {
	if !h.limiting {
		return h.r.Read(p)
	}
	if h.left == 0 {
		return 0, errHeaderTooLarge
	}
	n, err := h.r.Read(p[:min(len(p), h.left)])
	h.left -= n
	return n, err
}

// closeGently waits for the client to hang up. Closing with unread data resets
// the connection, and the client can lose a response it has not read yet.
func closeGently(client net.Conn) {
	closeWrite(client)
	client.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	io.Copy(io.Discard, client)
}

func closeWrite(c net.Conn) {
	if hc, ok := c.(interface{ CloseWrite() error }); ok {
		hc.CloseWrite()
	}
}

type statusError struct {
	code int
	msg  string
	// cause goes to the access log. The client only sees msg.
	cause error
}

func (e *statusError) Error() string { return e.msg }

var errNoCredentials = &statusError{code: http.StatusProxyAuthRequired, msg: "proxy authentication required"}

func (s *Server) resolveRequest(client net.Conn, req *http.Request) (grammar.Spec, string, string, Dialer, error) {
	user, password, ok := basicAuth(req.Header.Get("Proxy-Authorization"))
	if !ok && s.cfg.Spec == nil {
		return grammar.Spec{}, "", "", nil, errNoCredentials
	}
	return s.resolve(client, user, password)
}

func (s *Server) resolve(client net.Conn, user, password string) (grammar.Spec, string, string, Dialer, error) {
	if s.cfg.Spec != nil {
		return s.route(client, *s.cfg.Spec)
	}
	if s.cfg.Password != "" && subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.Password)) != 1 {
		return grammar.Spec{}, "", "", nil, &statusError{code: http.StatusProxyAuthRequired, msg: "wrong proxy password"}
	}
	spec, err := grammar.Parse(user)
	if err != nil {
		return grammar.Spec{}, "", "", nil, &statusError{code: http.StatusBadRequest, msg: err.Error()}
	}
	return s.route(client, spec)
}

func (s *Server) route(client net.Conn, spec grammar.Spec) (grammar.Spec, string, string, Dialer, error) {
	providerName := spec.Provider
	if providerName == "" {
		providerName = s.cfg.DefaultProvider
	}
	dialer, ok := s.cfg.Providers[providerName]
	if !ok {
		return grammar.Spec{}, "", providerName, nil, &statusError{code: http.StatusBadRequest, msg: fmt.Sprintf("unknown provider %q", providerName)}
	}
	label := spec.Label
	if label == "" {
		label = grammar.DeriveLabel(s.cfg.Salt, clientIdentity(client))
	}
	return spec, label, providerName, dialer, nil
}

func dialError(err error) *statusError {
	switch {
	case errors.Is(err, upstream.ErrInvalidSpec):
		return &statusError{code: http.StatusBadRequest, msg: err.Error()}
	case errors.Is(err, upstream.ErrAuthRejected):
		return &statusError{code: http.StatusBadGateway, msg: "upstream rejected proxy login"}
	default:
		return &statusError{code: http.StatusBadGateway, msg: "upstream unreachable", cause: err}
	}
}

func (s *Server) handleConnect(ctx context.Context, client net.Conn, req *http.Request, br *bufio.Reader) {
	access := &Access{StartedAt: time.Now(), Method: req.Method, Target: req.Host}
	defer s.reportAccess(access)
	fail := func(err error) {
		access.fail(err)
		writeError(client, err)
	}
	spec, label, providerName, dialer, err := s.resolveRequest(client, req)
	access.Provider = providerName
	if err != nil {
		fail(err)
		return
	}
	ctx, hops := upstream.WithHops(ctx, req.Header)
	if hops > maxHops {
		fail(&statusError{code: http.StatusLoopDetected, msg: "passed too many rexys; one of them may point back at another"})
		return
	}
	target, err := connectTarget(req)
	if err != nil {
		fail(&statusError{code: http.StatusBadRequest, msg: err.Error()})
		return
	}
	access.Target = target
	up, err := s.dial(ctx, dialer, providerName, target, spec, label)
	if err != nil {
		fail(dialError(err))
		return
	}
	defer up.Close()

	access.Status = http.StatusOK
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		access.Err = err
		return
	}
	s.relay(ctx, client, br, up, access, label)
}

func basicAuth(header string) (user, password string, ok bool) {
	if !strings.HasPrefix(header, "Basic ") {
		return "", "", false
	}
	dec, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, "Basic "))
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(dec), ":")
}

func connectTarget(req *http.Request) (string, error) {
	target := req.RequestURI
	if target == "" {
		target = req.Host
	}
	if target == "" {
		return "", errors.New("missing CONNECT target")
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		return "", fmt.Errorf("malformed CONNECT target %q", target)
	}
	return target, nil
}

func clientIdentity(conn net.Conn) string {
	host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return conn.RemoteAddr().String()
	}
	return host
}

func writeError(w io.Writer, err error) {
	var se *statusError
	if errors.As(err, &se) {
		writeStatus(w, se.code, se.msg)
		return
	}
	writeStatus(w, http.StatusBadGateway, "upstream error")
}

func writeStatus(w io.Writer, code int, msg string) {
	auth := ""
	switch code {
	case http.StatusProxyAuthRequired:
		auth = "Proxy-Authenticate: Basic realm=\"rexy\"\r\n"
	case http.StatusUnauthorized:
		auth = "WWW-Authenticate: Basic realm=\"rexy\"\r\n"
	}
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\n%sContent-Type: text/plain; charset=utf-8\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n%s\n", code, http.StatusText(code), auth, msg)
}
