package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

type memorySessions struct {
	mu   sync.Mutex
	sids map[sessionID]string
}

func (m *memorySessions) UpstreamSID(_ context.Context, provider, sid string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if upstream, ok := m.sids[sessionID{provider, sid}]; ok {
		return upstream, nil
	}
	return sid, nil
}

func (m *memorySessions) RotateSession(_ context.Context, provider, sid, upstreamSID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sids[sessionID{provider, sid}] = upstreamSID
	return nil
}

type sidDialer struct{ sids chan string }

func (d sidDialer) Dial(_ context.Context, _ string, spec grammar.Spec, _ string) (net.Conn, error) {
	d.sids <- spec.SID
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		io.Copy(server, server)
	}()
	return client, nil
}

func startSessionProxy(t *testing.T, d Dialer) (addr string, entries <-chan Access) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accesses := make(chan Access, 32)
	srv := New(Config{
		Salt:            []byte("salt"),
		Password:        "secret",
		Providers:       map[string]Dialer{"main": d, "other": d},
		DefaultProvider: "main",
		Sessions:        &memorySessions{sids: map[sessionID]string{}},
		OnAccess:        func(a Access) { accesses <- a },
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return ln.Addr().String(), accesses
}

func askSession(t *testing.T, method, url, user, password string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(body))
}

func openSOCKS5(t *testing.T, addr, user string) net.Conn {
	t.Helper()
	conn, err := dialSOCKS5(addr, user, "secret", "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}

func echoes(conn net.Conn) bool {
	if _, err := io.WriteString(conn, "ping"); err != nil {
		return false
	}
	buf := make([]byte, 4)
	_, err := io.ReadFull(conn, buf)
	return err == nil
}

func TestRotateSession(t *testing.T) {
	d := sidDialer{make(chan string, 16)}
	addr, _ := startSessionProxy(t, d)
	base := "http://" + addr

	status, path := askSession(t, http.MethodGet, base+SessionLinkPath, "country-us-sid-shop1-ttl-600", "secret")
	if status != http.StatusOK || strings.Contains(path, "secret") {
		t.Fatalf("link = %d %q", status, path)
	}

	rotated := openSOCKS5(t, addr, "country-us-sid-shop1")
	named := openSOCKS5(t, addr, "provider-main-country-de-sid-shop1")
	others := []net.Conn{
		openSOCKS5(t, addr, "country-us-sid-shop2"),
		openSOCKS5(t, addr, "provider-other-country-us-sid-shop1"),
		openSOCKS5(t, addr, "country-us"),
	}
	for range 5 {
		<-d.sids
	}

	previous := "shop1"
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if status, body := askSession(t, method, base+path, "", ""); status != http.StatusOK {
			t.Fatalf("rotate = %d %q", status, body)
		}
		openSOCKS5(t, addr, "country-us-sid-shop1")
		sid := <-d.sids
		if _, err := grammar.Parse("sid-" + sid); err != nil || sid == previous {
			t.Fatalf("sid after rotating %q = %q, %v", previous, sid, err)
		}
		previous = sid
	}

	for _, conn := range []net.Conn{rotated, named} {
		if n, err := conn.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("a connection of the rotated session is still open: read %d, %v", n, err)
		}
	}
	for i, conn := range others {
		if !echoes(conn) {
			t.Errorf("connection %d of another session was closed", i)
		}
	}
	openSOCKS5(t, addr, "country-us-sid-shop2")
	if sid := <-d.sids; sid != "shop2" {
		t.Errorf("another session got sid %q", sid)
	}
}

func TestSessionRequestsAreChecked(t *testing.T) {
	d := sidDialer{make(chan string, 16)}
	addr, entries := startSessionProxy(t, d)
	base := "http://" + addr
	_, link := askSession(t, http.MethodGet, base+SessionLinkPath, "sid-shop1", "secret")
	nextAccess(t, entries)

	for _, c := range []struct {
		name, method, path, user, password string
		want                               int
	}{
		{"link without login", "GET", SessionLinkPath, "", "", 401},
		{"link with a wrong password", "GET", SessionLinkPath, "sid-shop1", "wrong", 401},
		{"link without sid", "GET", SessionLinkPath, "country-us", "secret", 400},
		{"link for an unknown provider", "GET", SessionLinkPath, "provider-nope-sid-a", "secret", 400},
		{"rotate without key", "GET", sessionRotatePath + "?session=sid-shop1", "", "", 403},
		{"rotate with a wrong key", "GET", strings.Replace(link, "key=", "key=x", 1), "", "", 403},
		{"rotate without sid", "GET", strings.Replace(link, "sid-shop1", "country-us", 1), "", "", 400},
		{"rotate a bare name", "GET", strings.Replace(link, "sid-shop1", "shop1", 1), "", "", 400},
		{"rotate with HEAD", "HEAD", link, "", "", 405},
		{"other paths", "GET", "/session", "", "", 407},
	} {
		if status, body := askSession(t, c.method, base+c.path, c.user, c.password); status != c.want {
			t.Errorf("%s: %d %q, want %d", c.name, status, body, c.want)
		}
		if a := nextAccess(t, entries); a.Status != c.want {
			t.Errorf("%s: logged %d, want %d", c.name, a.Status, c.want)
		}
	}
	askSession(t, http.MethodGet, base+link, "", "")
	if a := nextAccess(t, entries); a.Method != "ROTATE" || a.Target != "sid-shop1" || a.Provider != "main" || a.Status != 200 {
		t.Errorf("logged %+v", a)
	}
}

func TestEditedLinkRotatesAnotherSession(t *testing.T) {
	d := sidDialer{make(chan string, 16)}
	addr, _ := startSessionProxy(t, d)
	base := "http://" + addr
	_, link := askSession(t, http.MethodGet, base+SessionLinkPath, "sid-shop1", "secret")
	for _, session := range []string{"sid-shop2", "country-us_de-sid-shop3-ttl-600"} {
		if status, body := askSession(t, http.MethodGet, base+strings.Replace(link, "sid-shop1", session, 1), "", ""); status != http.StatusOK {
			t.Fatalf("%s: %d %q", session, status, body)
		}
	}
	for _, sid := range []string{"shop1", "shop2", "shop3"} {
		openSOCKS5(t, addr, "sid-"+sid)
		if got := <-d.sids; (got != sid) != (sid != "shop1") {
			t.Errorf("%s got sid %q", sid, got)
		}
	}
}

type specDialer struct{ specs chan grammar.Spec }

func (d specDialer) Dial(_ context.Context, _ string, spec grammar.Spec, _ string) (net.Conn, error) {
	d.specs <- spec
	client, server := net.Pipe()
	server.Close()
	return client, nil
}

func TestRotatingPicksTheCountryAgain(t *testing.T) {
	d := specDialer{make(chan grammar.Spec, 1)}
	addr, entries := startSessionProxy(t, d)
	go func() {
		for range entries {
		}
	}()
	base := "http://" + addr
	_, link := askSession(t, http.MethodGet, base+SessionLinkPath, "sid-shop1", "secret")
	country := func(user string) string {
		openSOCKS5(t, addr, user)
		return (<-d.specs).Country
	}
	seen := map[string]bool{}
	for range 40 {
		first := country("country-us_de_jp-sid-shop1")
		if again := country("country-us_de_jp-sid-shop1"); again != first {
			t.Fatalf("the session moved from %q to %q without a rotation", first, again)
		}
		seen[first] = true
		askSession(t, http.MethodGet, base+link, "", "")
	}
	if len(seen) != 3 || !seen["us"] || !seen["de"] || !seen["jp"] {
		t.Errorf("rotating reached %v, want us, de and jp", seen)
	}
	if c := country("country-us_de"); c != "us" && c != "de" {
		t.Errorf("without a sid the dialer got country %q", c)
	}
}

func TestRotateCancelsAPendingDial(t *testing.T) {
	dialing := make(chan struct{}, 1)
	addr, _ := startSessionProxy(t, ctxDialer(func(ctx context.Context) (net.Conn, error) {
		dialing <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	base := "http://" + addr
	_, link := askSession(t, http.MethodGet, base+SessionLinkPath, "sid-shop1", "secret")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	req, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.SetBasicAuth("sid-shop1", "secret")
	req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
	if err := req.WriteProxy(conn); err != nil {
		t.Fatal(err)
	}
	<-dialing
	askSession(t, http.MethodGet, base+link, "", "")
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("response = %v, %v; want 502", resp, err)
	}
}

type ctxDialer func(context.Context) (net.Conn, error)

func (f ctxDialer) Dial(ctx context.Context, _ string, _ grammar.Spec, _ string) (net.Conn, error) {
	return f(ctx)
}
