package exitdns

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// fakeExit answers DNS over HTTPS for one server address and records every
// other target.
type fakeExit struct {
	dns *httptest.Server

	mu      sync.Mutex
	records map[string][]dnsmessage.ResourceBody
	rcode   dnsmessage.RCode
	refused map[string]bool
	down    map[string]bool
	delay   time.Duration
	queries []string
	lookups []string
	targets []string
}

const (
	firstServer  = "127.0.0.1:1"
	secondServer = "127.0.0.1:2"
)

func startExit(t *testing.T) (*fakeExit, *Dialer) {
	t.Helper()
	f := &fakeExit{records: map[string][]dnsmessage.ResourceBody{}, refused: map[string]bool{}, down: map[string]bool{}}
	f.dns = httptest.NewUnstartedServer(http.HandlerFunc(f.answer))
	f.dns.EnableHTTP2 = true
	f.dns.StartTLS()
	t.Cleanup(f.dns.Close)

	d := New(f)
	d.servers = []string{"https://" + firstServer + "/dns-query", "https://" + secondServer + "/dns-query"}
	d.rootCAs = x509.NewCertPool()
	d.rootCAs.AddCert(f.dns.Certificate())
	t.Cleanup(func() {
		for _, s := range d.sessions {
			s.client.CloseIdleConnections()
		}
	})
	return f, d
}

func (f *fakeExit) answer(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var m dnsmessage.Message
	if err := m.Unpack(body); err != nil || r.Header.Get("Content-Type") != "application/dns-message" {
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	q := m.Questions[0]
	name := strings.TrimSuffix(q.Name.String(), ".")
	f.queries = append(f.queries, name+" "+strings.TrimPrefix(q.Type.String(), "Type"))
	m.Response, m.RCode = true, f.rcode
	for _, r := range f.records[name] {
		h := dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 60}
		switch r.(type) {
		case *dnsmessage.AResource:
			if q.Type != dnsmessage.TypeA {
				continue
			}
		case *dnsmessage.AAAAResource:
			if q.Type != dnsmessage.TypeAAAA {
				continue
			}
		}
		m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: r})
	}
	delay := f.delay
	f.mu.Unlock()
	time.Sleep(delay)
	packed, err := m.Pack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Write(packed)
}

func (f *fakeExit) Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down[target] {
		return nil, errors.New("exit is gone")
	}
	if spec.OS == "bad" {
		return nil, upstream.ErrInvalidSpec
	}
	if target == firstServer || target == secondServer {
		f.lookups = append(f.lookups, target+" "+spec.String()+" "+label)
		return net.Dial("tcp", f.dns.Listener.Addr().String())
	}
	f.targets = append(f.targets, target)
	if f.refused[target] {
		return nil, upstream.ErrTargetRefused
	}
	c, _ := net.Pipe()
	return c, nil
}

func (f *fakeExit) set(host string, bodies ...dnsmessage.ResourceBody) { f.records[host] = bodies }

func a(last byte) *dnsmessage.AResource {
	return &dnsmessage.AResource{A: [4]byte{192, 0, 2, last}}
}

func dial(t *testing.T, d *Dialer, target string, spec grammar.Spec) error {
	t.Helper()
	conn, err := d.Dial(context.Background(), target, spec, "laptop")
	if err == nil {
		conn.Close()
	}
	return err
}

func (f *fakeExit) check(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func TestDialSendsAnAddressFoundThroughTheSameExit(t *testing.T) {
	f, d := startExit(t)
	cname := &dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("cdn.example.net.")}
	f.set("example.com", cname, a(1))
	spec := grammar.Spec{Country: "us", SID: "s1"}

	for _, target := range []string{"example.com:443", "Example.com.:80"} {
		if err := dial(t, d, target, spec); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, "targets", f.targets, "192.0.2.1:443", "192.0.2.1:80")
	f.check(t, "queries", f.queries, "example.com A")
	f.check(t, "lookups", f.lookups, firstServer+" country-us-sid-s1 laptop")

	if err := dial(t, d, "example.com:443", grammar.Spec{Country: "de"}); err != nil {
		t.Fatal(err)
	}
	f.check(t, "queries", f.queries, "example.com A", "example.com A")
}

func TestDialPassesAddressesThrough(t *testing.T) {
	f, d := startExit(t)
	for _, target := range []string{"198.51.100.7:443", "[2001:db8::1]:443"} {
		if err := dial(t, d, target, grammar.Spec{}); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, "targets", f.targets, "198.51.100.7:443", "[2001:db8::1]:443")
	f.check(t, "queries", f.queries)
}

func TestDialUsesIPv6OnlyWithoutIPv4(t *testing.T) {
	f, d := startExit(t)
	v6 := &dnsmessage.AAAAResource{AAAA: [16]byte{0x20, 0x01, 0x0d, 0xb8, 15: 1}}
	f.set("v6.example.com", v6)
	f.set("both.example.com", v6, a(2))
	for _, target := range []string{"v6.example.com:443", "both.example.com:443"} {
		if err := dial(t, d, target, grammar.Spec{}); err != nil {
			t.Fatal(err)
		}
	}
	f.check(t, "targets", f.targets, "[2001:db8::1]:443", "192.0.2.2:443")
}

func TestDialTriesAnotherAddressWhenRefused(t *testing.T) {
	f, d := startExit(t)
	f.set("example.com", a(1), a(2), a(3))
	f.refused["192.0.2.1:443"] = true
	if err := dial(t, d, "example.com:443", grammar.Spec{}); err != nil {
		t.Fatal(err)
	}
	f.refused["192.0.2.2:443"] = true
	if err := dial(t, d, "example.com:443", grammar.Spec{}); !errors.Is(err, upstream.ErrTargetRefused) {
		t.Errorf("err = %v, want ErrTargetRefused", err)
	}
	f.check(t, "targets", f.targets, "192.0.2.1:443", "192.0.2.2:443", "192.0.2.1:443", "192.0.2.2:443")
}

func TestLookupFallsBackToTheSecondServer(t *testing.T) {
	f, d := startExit(t)
	f.set("example.com", a(1))
	f.down[firstServer] = true
	if err := dial(t, d, "example.com:443", grammar.Spec{}); err != nil {
		t.Fatal(err)
	}
	f.check(t, "targets", f.targets, "192.0.2.1:443")
}

func TestFailedLookupNeverSendsTheName(t *testing.T) {
	f, d := startExit(t)
	f.set("example.com", a(1))
	f.down[firstServer], f.down[secondServer] = true, true
	if err := dial(t, d, "example.com:443", grammar.Spec{}); err == nil || !strings.Contains(err.Error(), "example.com through the exit") {
		t.Errorf("err = %v", err)
	}

	f.down = map[string]bool{}
	f.rcode = dnsmessage.RCodeServerFailure
	if err := dial(t, d, "example.com:443", grammar.Spec{}); err == nil {
		t.Error("want an error after SERVFAIL")
	}

	f.rcode = dnsmessage.RCodeNameError
	var notFound *net.DNSError
	for _, host := range []string{"missing.example.com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 130) + "com"} {
		if err := dial(t, d, host+":443", grammar.Spec{}); !errors.As(err, &notFound) || !notFound.IsNotFound {
			t.Errorf("%.20s: err = %v, want not found", host, err)
		}
	}
	f.check(t, "targets", f.targets)

	f.rcode = dnsmessage.RCodeSuccess
	if err := dial(t, d, "example.com:443", grammar.Spec{}); err != nil {
		t.Errorf("a failure was remembered: %v", err)
	}
}

func TestLookupKeepsTheReasonOfABadSpec(t *testing.T) {
	_, d := startExit(t)
	if err := dial(t, d, "example.com:443", grammar.Spec{OS: "bad"}); !errors.Is(err, upstream.ErrInvalidSpec) {
		t.Errorf("err = %v, want ErrInvalidSpec", err)
	}
}

func TestConcurrentDialsShareOneLookup(t *testing.T) {
	f, d := startExit(t)
	f.set("example.com", a(1))
	f.delay = 200 * time.Millisecond

	leaving, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := d.Dial(leaving, "example.com:443", grammar.Spec{}, "laptop")
		first <- err
	}()
	for {
		f.mu.Lock()
		started := len(f.queries) > 0
		f.mu.Unlock()
		if started {
			break
		}
		time.Sleep(time.Millisecond)
	}
	var others sync.WaitGroup
	for range 10 {
		others.Go(func() {
			if err := dial(t, d, "example.com:443", grammar.Spec{}); err != nil {
				t.Error(err)
			}
		})
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("first dial: err = %v, want Canceled", err)
	}
	others.Wait()
	f.check(t, "queries", f.queries, "example.com A")
}

func TestMemoryStaysBounded(t *testing.T) {
	d := New(nil)
	now := time.Now()
	for i := range 3 * maxSessions {
		d.session(sessionKey{spec: grammar.Spec{ASN: uint32(i)}}, now)
	}
	if n := len(d.sessions); n > maxSessions {
		t.Errorf("%d sessions, want at most %d", n, maxSessions)
	}
}
