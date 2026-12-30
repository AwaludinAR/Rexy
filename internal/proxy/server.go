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
	"strconv"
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
	Observer Observer
	// OnAccess is called from many goroutines at once.
	OnAccess func(Access)
}

const clientReadTimeout = 60 * time.Second

type Server struct {
	cfg Config

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func New(cfg Config) *Server { return &Server{cfg: cfg, conns: make(map[net.Conn]struct{})} }

func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			c.Close()
		}
		s.mu.Unlock()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go func() {
			s.handle(ctx, conn)
			s.mu.Lock()
			delete(s.conns, conn)
			s.mu.Unlock()
		}()
	}
}

func (s *Server) handle(ctx context.Context, client net.Conn) {
	defer client.Close()
	br := bufio.NewReaderSize(client, 32*1024)
	client.SetReadDeadline(time.Now().Add(clientReadTimeout))
	if first, err := br.Peek(1); err != nil {
		return
	} else if first[0] == socks5Version {
		s.handleSOCKS5(ctx, client, br)
		return
	}
	for {
		client.SetReadDeadline(time.Now().Add(clientReadTimeout))
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		client.SetReadDeadline(time.Time{})

		if req.Method == http.MethodConnect {
			s.handleConnect(ctx, client, req, br)
			return
		}
		if !s.handlePlain(ctx, client, req, br) {
			return
		}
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
	if !ok {
		return grammar.Spec{}, "", "", nil, errNoCredentials
	}
	return s.resolve(client, user, password)
}

func (s *Server) resolve(client net.Conn, user, password string) (grammar.Spec, string, string, Dialer, error) {
	if s.cfg.Password != "" && subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.Password)) != 1 {
		return grammar.Spec{}, "", "", nil, &statusError{code: http.StatusProxyAuthRequired, msg: "wrong proxy password"}
	}
	spec, err := grammar.Parse(user)
	if err != nil {
		return grammar.Spec{}, "", "", nil, &statusError{code: http.StatusBadRequest, msg: err.Error()}
	}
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
	target, err := connectTarget(req)
	if err != nil {
		fail(&statusError{code: http.StatusBadRequest, msg: err.Error()})
		return
	}
	access.Target = target
	up, err := dialer.Dial(ctx, target, spec, label)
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
	s.relay(client, br, up, access, label)
}

// relay copies bytes both ways until the tunnel closes, then reports it.
func (s *Server) relay(client net.Conn, br *bufio.Reader, up net.Conn, access *Access, label string) {
	observer := s.cfg.Observer
	if observer == nil {
		access.BytesUp, access.BytesDown = pipeSniff(client, br, up, nil, nil)
		return
	}
	upSniff, downSniff := newClientSniffer(), newServerSniffer()
	access.BytesUp, access.BytesDown = pipeSniff(client, br, up, upSniff, downSniff)

	host, port := splitTarget(access.Target)
	alpn := downSniff.server.ALPN
	if alpn == "" {
		alpn = upSniff.client.ALPN
	}
	observer.Tunnel(Tunnel{
		StartedAt:  access.StartedAt,
		Duration:   time.Since(access.StartedAt),
		Provider:   access.Provider,
		Label:      label,
		ClientIP:   clientIdentity(client),
		Target:     access.Target,
		Host:       host,
		Port:       port,
		SNI:        upSniff.client.SNI,
		ALPN:       alpn,
		TLSVersion: tlsVersionName(downSniff.server.Version),
		Cipher:     cipherName(downSniff.server.Cipher),
		JA3:        upSniff.client.JA3,
		JA3Hash:    upSniff.client.JA3Hash,
		BytesUp:    access.BytesUp,
		BytesDown:  access.BytesDown,
	})
}

func splitTarget(target string) (string, int) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return target, 0
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func (s *Server) handlePlain(ctx context.Context, client net.Conn, req *http.Request, br *bufio.Reader) bool {
	started := time.Now()
	access := &Access{StartedAt: started, Method: req.Method, Target: req.Host}
	defer s.reportAccess(access)
	fail := func(err error) {
		access.fail(err)
		writeError(client, err)
	}
	spec, label, providerName, dialer, err := s.resolveRequest(client, req)
	access.Provider = providerName
	if err != nil {
		fail(err)
		return false
	}
	if !req.URL.IsAbs() || req.URL.Host == "" {
		fail(&statusError{code: http.StatusBadRequest, msg: "absolute URI required for plain HTTP requests"})
		return false
	}
	if req.URL.Scheme != "http" {
		fail(&statusError{code: http.StatusBadRequest, msg: "only http absolute URIs are supported for plain requests; use CONNECT for https"})
		return false
	}
	host, port := req.URL.Hostname(), req.URL.Port()
	if port == "" {
		port = "80"
	}
	target := net.JoinHostPort(host, port)
	access.Target = target

	observer := s.cfg.Observer
	var reqHeaders http.Header
	reqCapture := &bodyCapture{}
	if observer != nil {
		reqHeaders = req.Header.Clone()
		reqHeaders.Del("Proxy-Authorization")
		reqHeaders.Set("Host", req.URL.Host)
	}
	clientClose := req.Close

	wantContinue := strings.EqualFold(req.Header.Get("Expect"), "100-continue")
	if wantContinue {
		req.Header.Del("Expect")
	}

	up, err := dialer.Dial(ctx, target, spec, label)
	if err != nil {
		fail(dialError(err))
		return false
	}
	defer up.Close()

	if wantContinue {
		if _, err := io.WriteString(client, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			access.Err = err
			return false
		}
	}

	method, reqURL := req.Method, req.URL.String()
	if observer != nil && req.Body != nil && req.Body != http.NoBody {
		req.Body = &capturingReadCloser{rc: req.Body, cap: reqCapture}
	}
	req.Body = countBody(req.Body, &access.BytesUp)
	stripHopByHop(req.Header)
	req.RequestURI = ""
	req.Close = false
	req.Host = req.URL.Host
	if err := req.Write(up); err != nil {
		fail(&statusError{code: http.StatusBadGateway, msg: "failed to send request upstream", cause: err})
		return false
	}
	if req.Body != nil {
		req.Body.Close()
	}

	resp, err := http.ReadResponse(bufio.NewReaderSize(up, 32*1024), req)
	if err != nil {
		fail(&statusError{code: http.StatusBadGateway, msg: "upstream did not return a valid response", cause: err})
		return false
	}
	respCapture := &bodyCapture{}
	var respHeaders http.Header
	upstreamClose := resp.Close
	if observer != nil {
		respHeaders = resp.Header.Clone()
		if resp.Body != nil {
			resp.Body = &capturingReadCloser{rc: resp.Body, cap: respCapture}
		}
	}
	resp.Body = countBody(resp.Body, &access.BytesDown)
	stripHopByHop(resp.Header)
	resp.Close = false
	access.Status = resp.StatusCode
	writeErr := resp.Write(client)
	access.Err = writeErr
	if resp.Body != nil {
		resp.Body.Close()
	}

	if observer != nil {
		observer.Plain(Exchange{
			StartedAt:    started,
			Duration:     time.Since(started),
			Provider:     providerName,
			Label:        label,
			ClientIP:     clientIdentity(client),
			Target:       target,
			Method:       method,
			URL:          reqURL,
			ReqHeaders:   reqHeaders,
			ReqBody:      reqCapture.buf,
			ReqTruncated: reqCapture.truncated,
			ReqBytes:     reqCapture.total,
			Status:       resp.StatusCode,
			ResHeaders:   respHeaders,
			ResBody:      respCapture.buf,
			ResTruncated: respCapture.truncated,
			ResBytes:     respCapture.total,
		})
	}
	if writeErr != nil || clientClose || upstreamClose {
		return false
	}
	return true
}

func stripHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		h.Del(name)
	}
}

func pipeSniff(client net.Conn, clientReader io.Reader, up net.Conn, upSniff, downSniff *tlsSniffer) (upBytes, downBytes int64) {
	done := make(chan struct{}, 2)
	go func() {
		upBytes = copySniff(up, clientReader, upSniff)
		if tc, ok := up.(interface{ CloseWrite() error }); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		downBytes = copySniff(client, up, downSniff)
		if tc, ok := client.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
	return upBytes, downBytes
}

func copySniff(dst io.Writer, src io.Reader, snif *tlsSniffer) int64 {
	buf := make([]byte, 32*1024)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if snif != nil {
				snif.feed(buf[:n])
			}
			w, werr := dst.Write(buf[:n])
			total += int64(w)
			if werr != nil {
				return total
			}
			if w < n {
				return total
			}
		}
		if rerr != nil {
			return total
		}
	}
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
	if code == http.StatusProxyAuthRequired {
		auth = "Proxy-Authenticate: Basic realm=\"rexy\"\r\n"
	}
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\n%sContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n%s\n", code, http.StatusText(code), auth, msg)
}
