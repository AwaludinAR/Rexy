package proxy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

// Paths that the gateway answers itself. SessionLinkPath takes the proxy login
// as basic auth and returns the path of a link that rotates the session.
const (
	SessionLinkPath   = "/session/link"
	sessionRotatePath = "/session/rotate"
)

// Sessions maps the sid of a client to the one its provider gets. They differ
// once a session was rotated.
type Sessions interface {
	UpstreamSID(ctx context.Context, provider, sid string) (string, error)
	RotateSession(ctx context.Context, provider, sid, upstreamSID string) error
}

type sessionID struct{ provider, sid string }

// sessionConns has a cancel func for each open connection of a session.
type sessionConns struct {
	mu   sync.Mutex
	open map[sessionID]map[*context.CancelFunc]struct{}
}

func (c *sessionConns) join(ctx context.Context, id sessionID) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = make(map[sessionID]map[*context.CancelFunc]struct{})
	}
	if c.open[id] == nil {
		c.open[id] = make(map[*context.CancelFunc]struct{})
	}
	c.open[id][&cancel] = struct{}{}
	return ctx, func() {
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.open[id], &cancel)
		if len(c.open[id]) == 0 {
			delete(c.open, id)
		}
	}
}

func (c *sessionConns) closeAll(id sessionID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for cancel := range c.open[id] {
		(*cancel)()
	}
}

// sessionConn leaves its session when it is closed.
type sessionConn struct {
	net.Conn
	leave func()
}

func (c *sessionConn) Close() error {
	c.leave()
	return c.Conn.Close()
}

// CloseWrite passes on a half-close, which embedding net.Conn would hide.
func (c *sessionConn) CloseWrite() error {
	closeWrite(c.Conn)
	return nil
}

func (s *Server) dial(ctx context.Context, dialer Dialer, provider, target string, spec grammar.Spec, label string) (net.Conn, error) {
	if s.cfg.Sessions == nil || spec.SID == "" {
		return dialer.Dial(ctx, target, spec.PickCountry(), label)
	}
	// Joining before the lookup means that a rotation in between closes this
	// connection instead of missing it.
	ctx, leave := s.sessionConns.join(ctx, sessionID{provider, spec.SID})
	var err error
	if spec.SID, err = s.cfg.Sessions.UpstreamSID(ctx, provider, spec.SID); err != nil {
		leave()
		return nil, err
	}
	conn, err := dialer.Dial(ctx, target, spec.PickCountry(), label)
	if err != nil {
		leave()
		return nil, err
	}
	closeOnDone(ctx, conn)
	return &sessionConn{Conn: conn, leave: leave}, nil
}

// isSessionRequest tells a request to the gateway itself from a proxy request,
// which has an absolute URI.
func (s *Server) isSessionRequest(req *http.Request) bool {
	return s.cfg.Sessions != nil && req.URL.Host == "" &&
		(req.URL.Path == SessionLinkPath || req.URL.Path == sessionRotatePath)
}

func (s *Server) handleSession(ctx context.Context, client net.Conn, req *http.Request) {
	access := &Access{StartedAt: time.Now(), Method: "LINK"}
	defer s.reportAccess(access)
	answer := s.linkSession
	if req.URL.Path == sessionRotatePath {
		access.Method = "ROTATE"
		answer = s.rotateSession
	}
	body, err := answer(ctx, client, req, access)
	if err != nil {
		access.fail(err)
		writeError(client, err)
		return
	}
	access.Status = http.StatusOK
	writeStatus(client, http.StatusOK, body)
}

func (s *Server) linkSession(_ context.Context, client net.Conn, req *http.Request, access *Access) (string, error) {
	if req.Method != http.MethodGet {
		return "", errSessionMethod
	}
	user, password, ok := basicAuth(req.Header.Get("Authorization"))
	if !ok {
		return "", &statusError{code: http.StatusUnauthorized, msg: "login required"}
	}
	spec, _, provider, _, err := s.resolve(client, user, password)
	access.Provider = provider
	if err != nil {
		var se *statusError
		if errors.As(err, &se) && se.code == http.StatusProxyAuthRequired {
			return "", &statusError{code: http.StatusUnauthorized, msg: "wrong password"}
		}
		return "", err
	}
	if spec.SID == "" {
		return "", errNoSID
	}
	session := sessionName(spec)
	access.Target = session
	query := url.Values{"session": {session}, "key": {s.rotateKey()}}
	return sessionRotatePath + "?" + query.Encode(), nil
}

// rotateSession also accepts GET, because that is how the apps that take such a
// link open it.
func (s *Server) rotateSession(ctx context.Context, client net.Conn, req *http.Request, access *Access) (string, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodPost {
		return "", errSessionMethod
	}
	query := req.URL.Query()
	if !hmac.Equal([]byte(query.Get("key")), []byte(s.rotateKey())) {
		return "", &statusError{code: http.StatusForbidden, msg: "wrong key; the link may be incomplete or from another gateway"}
	}
	spec, err := grammar.Parse(query.Get("session"))
	if err != nil {
		return "", &statusError{code: http.StatusBadRequest, msg: err.Error()}
	}
	if spec.SID == "" {
		return "", errNoSID
	}
	session := sessionName(spec)
	access.Target = session
	spec, _, provider, _, err := s.route(client, spec)
	access.Provider = provider
	if err != nil {
		return "", err
	}
	if err := s.cfg.Sessions.RotateSession(ctx, provider, spec.SID, strings.ToLower(rand.Text())); err != nil {
		return "", &statusError{code: http.StatusInternalServerError, msg: "can't save the new session", cause: err}
	}
	s.sessionConns.closeAll(sessionID{provider, spec.SID})
	return "rotated " + session, nil
}

func sessionName(spec grammar.Spec) string {
	return grammar.Spec{Provider: spec.Provider, SID: spec.SID}.String()
}

// rotateKey is the same for all sessions, so that people can copy a link and
// change its sid. It does not depend on the gateway password, so a leaked link
// can't be used to guess it.
func (s *Server) rotateKey() string {
	mac := hmac.New(sha256.New, s.cfg.Salt)
	io.WriteString(mac, "rotate sessions")
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

var (
	errNoSID         = &statusError{code: http.StatusBadRequest, msg: "no sid; expected one, as in sid-shop1"}
	errSessionMethod = &statusError{code: http.StatusMethodNotAllowed, msg: "method not allowed"}
)
