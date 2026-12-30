package static

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func endpoint(addr string) Endpoint {
	return Endpoint{Endpoint: upstream.Endpoint{Addr: addr}}
}

func TestMatches(t *testing.T) {
	e := Endpoint{Country: "BR", Region: "São Paulo", City: "Ribeirão Preto", ASN: 7713}
	for username, want := range map[string]bool{
		"":                             true,
		"country-br":                   true,
		"country-us":                   false,
		"region-sao_paulo":             true,
		"city-ribeirao_preto-asn-7713": true,
		"asn-1":                        false,
		"country-br-city-santos":       false,
	} {
		spec, err := grammar.Parse(username)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.matches(spec); got != want {
			t.Errorf("matches(%q) = %v, want %v", username, got, want)
		}
	}
}

func pick(pool []Endpoint, sid string) Endpoint {
	pool = slices.Clone(pool)
	rank(pool, sid)
	return pool[0]
}

func TestRankKeepsSessions(t *testing.T) {
	var pool []Endpoint
	for i := range 10 {
		pool = append(pool, endpoint(fmt.Sprintf("1.1.1.%d:80", i)))
	}
	used := map[string]int{}
	for i := range 1000 {
		sid := fmt.Sprint("s", i)
		before := pick(pool, sid).Addr
		used[before]++
		after := pick(pool[1:], sid).Addr
		if before != pool[0].Addr && after != before {
			t.Fatalf("sid %s moved from %s to %s although its proxy is still there", sid, before, after)
		}
	}
	for _, e := range pool {
		if n := used[e.Addr]; n < 50 || n > 150 {
			t.Errorf("%s got %d of 1000 sessions", e.Addr, n)
		}
	}
}

func TestDialErrors(t *testing.T) {
	a := &Adapter{Endpoints: func(context.Context) ([]Endpoint, error) {
		return []Endpoint{{Country: "US"}}, nil
	}}
	for username, want := range map[string]error{
		"country-de":       ErrNoMatch,
		"os-windows":       upstream.ErrInvalidSpec,
		"type-residential": upstream.ErrInvalidSpec,
	} {
		spec, _ := grammar.Parse(username)
		if _, err := a.Dial(context.Background(), "example.com:443", spec, ""); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", username, err, want)
		}
	}
}

func TestDialFailover(t *testing.T) {
	serve := func(status int) (Endpoint, *atomic.Int32) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)
		return endpoint(srv.Listener.Addr().String()), &hits
	}
	good, _ := serve(200)
	refusing, refusals := serve(502)
	dead := endpoint("127.0.0.1:1")
	dial := func(a *Adapter, spec grammar.Spec) error {
		conn, err := a.Dial(context.Background(), "example.com:443", spec, "")
		if err == nil {
			conn.Close()
		}
		return err
	}
	pool := func(eps ...Endpoint) *Adapter {
		return &Adapter{Endpoints: func(context.Context) ([]Endpoint, error) { return slices.Clone(eps), nil }}
	}

	a := pool(good, refusing, dead)
	for i := range 40 {
		if err := dial(a, grammar.Spec{SID: fmt.Sprint(i)}); err != nil {
			t.Fatalf("sid %d: %v", i, err)
		}
	}
	if len(a.restingUntil) != 1 || a.restingUntil[dead.key()].IsZero() {
		t.Errorf("resting = %v, want only the dead proxy", a.restingUntil)
	}
	if refusals.Load() == 0 {
		t.Error("no session was placed on the refusing proxy")
	}

	if err := dial(pool(dead), grammar.Spec{}); err == nil {
		t.Error("a pool of dead proxies connected")
	}
	failed := false
	for i := range 40 {
		failed = failed || dial(pool(good, dead), grammar.Spec{SID: fmt.Sprint(i), Strict: true}) != nil
	}
	if !failed {
		t.Error("strict fell back to another proxy")
	}

	many, hits := serve(502)
	var eps []Endpoint
	for i := range 10 {
		many.Account = fmt.Sprint(i)
		eps = append(eps, many)
	}
	if err := dial(pool(eps...), grammar.Spec{}); !errors.Is(err, upstream.ErrTargetRefused) || hits.Load() != maxAttempts {
		t.Errorf("err = %v after %d attempts, want ErrTargetRefused after %d", err, hits.Load(), maxAttempts)
	}
}
