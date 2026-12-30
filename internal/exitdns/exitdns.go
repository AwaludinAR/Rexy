// Package exitdns looks up host names through the exit that will carry the
// connection, so that a site sees DNS queries from the same place.
package exitdns

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// The servers are addressed by IP, because a name would need a lookup itself.
// Both are anycast, so the one nearest to the exit answers.
var publicServers = []string{"https://8.8.8.8/dns-query", "https://1.1.1.1/dns-query"}

const (
	serverTimeout    = 8 * time.Second
	idleTimeout      = 30 * time.Second
	minTTL           = 30 * time.Second
	maxTTL           = 5 * time.Minute
	maxSessions      = 1024
	maxAnswers       = 1024
	maxResponseBytes = 64 << 10
	// maxAttempts is how many addresses of one host are tried.
	maxAttempts = 2
)

// Dialer gives the next dialer addresses in place of host names.
type Dialer struct {
	next    proxy.Dialer
	servers []string
	rootCAs *x509.CertPool

	mu       sync.Mutex
	sessions map[sessionKey]*session
}

// sessionKey separates what may leave through different exits.
type sessionKey struct {
	spec  grammar.Spec
	label string
}

type session struct {
	client   *http.Client
	answers  map[string]*answer
	lastUsed time.Time
}

// answer may be read once done is closed.
type answer struct {
	done    chan struct{}
	addrs   []netip.Addr
	expires time.Time
	err     error
}

func (a *answer) expired(now time.Time) bool {
	select {
	case <-a.done:
		return a.err != nil || now.After(a.expires)
	default:
		return false
	}
}

func New(next proxy.Dialer) *Dialer {
	return &Dialer{next: next, servers: publicServers, sessions: map[sessionKey]*session{}}
}

// Dial never falls back to sending the name, because that would reveal it to
// the DNS servers this is meant to avoid.
func (d *Dialer) Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return d.next.Dial(ctx, target, spec, label)
	}
	addrs, err := d.lookup(ctx, host, sessionKey{spec, label})
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs[:min(len(addrs), maxAttempts)] {
		var conn net.Conn
		conn, err = d.next.Dial(ctx, net.JoinHostPort(addr.String(), port), spec, label)
		if !errors.Is(err, upstream.ErrTargetRefused) {
			return conn, err
		}
	}
	return nil, err
}

func (d *Dialer) lookup(ctx context.Context, host string, key sessionKey) ([]netip.Addr, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	now := time.Now()

	d.mu.Lock()
	s := d.session(key, now)
	a := s.answers[host]
	if a == nil || a.expired(now) {
		if len(s.answers) >= maxAnswers {
			dropAnswers(s.answers, now)
		}
		a = &answer{done: make(chan struct{})}
		s.answers[host] = a
		// Others may wait for this answer, so it outlives the client that asked first.
		go d.resolve(context.WithoutCancel(ctx), s.client, host, a)
	}
	d.mu.Unlock()

	select {
	case <-a.done:
		return a.addrs, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (d *Dialer) session(key sessionKey, now time.Time) *session {
	s := d.sessions[key]
	if s == nil {
		if len(d.sessions) >= maxSessions {
			d.dropSessions(now)
		}
		s = &session{client: d.newClient(key), answers: map[string]*answer{}}
		d.sessions[key] = s
	}
	s.lastUsed = now
	return s
}

// dropSessions makes room, because clients may send a new sid each time.
func (d *Dialer) dropSessions(now time.Time) {
	for key, s := range d.sessions {
		if now.Sub(s.lastUsed) > maxTTL {
			delete(d.sessions, key)
		}
	}
	for key := range d.sessions {
		if len(d.sessions) <= maxSessions/2 {
			return
		}
		delete(d.sessions, key)
	}
}

func dropAnswers(answers map[string]*answer, now time.Time) {
	for host, a := range answers {
		if a.expired(now) {
			delete(answers, host)
		}
	}
	for host := range answers {
		if len(answers) <= maxAnswers/2 {
			return
		}
		delete(answers, host)
	}
}

func (d *Dialer) newClient(key sessionKey) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return d.next.Dial(ctx, addr, key.spec, key.label)
		},
		TLSClientConfig: &tls.Config{RootCAs: d.rootCAs},
		// A custom DialContext turns HTTP/2 off unless this is set.
		ForceAttemptHTTP2: true,
		IdleConnTimeout:   idleTimeout,
	}}
}

func (d *Dialer) resolve(ctx context.Context, client *http.Client, host string, a *answer) {
	defer close(a.done)
	for _, server := range d.servers {
		var ttl time.Duration
		a.addrs, ttl, a.err = resolveAt(ctx, client, server, host)
		if a.err == nil {
			a.expires = time.Now().Add(min(max(ttl, minTTL), maxTTL))
			return
		}
		var notFound *net.DNSError
		if errors.As(a.err, &notFound) || errors.Is(a.err, upstream.ErrAuthRejected) || errors.Is(a.err, upstream.ErrInvalidSpec) {
			return
		}
		// The exit behind an open connection may be gone.
		client.CloseIdleConnections()
	}
	a.err = fmt.Errorf("look up %s through the exit: %w", host, a.err)
}

func resolveAt(ctx context.Context, client *http.Client, server, host string) ([]netip.Addr, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, serverTimeout)
	defer cancel()
	// Few exits have IPv6, so it is only for hosts without an IPv4 address.
	for _, kind := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		addrs, ttl, err := query(ctx, client, server, host, kind)
		if err != nil || len(addrs) > 0 {
			return addrs, ttl, err
		}
	}
	return nil, 0, notFoundError(host)
}

func notFoundError(host string) error {
	return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// query follows RFC 8484.
func query(ctx context.Context, client *http.Client, server, host string, kind dnsmessage.Type) ([]netip.Addr, time.Duration, error) {
	name, err := dnsmessage.NewName(host + ".")
	if err != nil {
		return nil, 0, notFoundError(host)
	}
	question := dnsmessage.Message{
		Header:    dnsmessage.Header{RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: name, Type: kind, Class: dnsmessage.ClassINET}},
	}
	packed, err := question.Pack()
	if err != nil {
		return nil, 0, notFoundError(host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server, bytes.NewReader(packed))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	res, err := client.Do(req)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("DNS server returned %d", res.StatusCode)
	}
	var reply dnsmessage.Message
	if err := reply.Unpack(body); err != nil {
		return nil, 0, fmt.Errorf("read DNS response: %w", err)
	}
	switch reply.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		return nil, 0, notFoundError(host)
	default:
		return nil, 0, fmt.Errorf("DNS server answered %s", strings.TrimPrefix(reply.RCode.String(), "RCode"))
	}
	addrs, ttl := addresses(reply.Answers)
	return addrs, ttl, nil
}

// addresses also returns the shortest TTL, counting the CNAMEs on the way.
func addresses(answers []dnsmessage.Resource) ([]netip.Addr, time.Duration) {
	var addrs []netip.Addr
	ttl := maxTTL
	for _, r := range answers {
		ttl = min(ttl, time.Duration(r.Header.TTL)*time.Second)
		switch body := r.Body.(type) {
		case *dnsmessage.AResource:
			addrs = append(addrs, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			addrs = append(addrs, netip.AddrFrom16(body.AAAA))
		}
	}
	return addrs, ttl
}
