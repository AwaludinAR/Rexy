package static

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// ErrNoMatch means no live proxy in the pool fits the request.
var ErrNoMatch = errors.New("static: no live proxy in the pool matches the request")

// Endpoint is a live proxy and where it exits.
type Endpoint struct {
	upstream.Endpoint
	Account string
	Country string
	Region  string
	City    string
	ASN     uint32
}

const (
	maxAttempts    = 4
	attemptTimeout = 10 * time.Second
	restTime       = 5 * time.Minute
)

// Adapter picks a proxy from a fixed list for each connection. If it fails,
// the adapter tries others that match the request too.
type Adapter struct {
	// Endpoints returns the live proxies. It runs on every Dial, so a new check
	// takes effect without a restart.
	Endpoints func(context.Context) ([]Endpoint, error)

	mu sync.Mutex
	// restingUntil holds proxies that failed recently, which are tried last.
	restingUntil map[string]time.Time
}

// Validate rejects what a proxy check can't tell. It accepts ttl, because a sid
// keeps its proxy for as long as that proxy lives.
func Validate(spec grammar.Spec) error {
	switch {
	case spec.OS != "":
		return fmt.Errorf("%w: static: os is not supported", upstream.ErrInvalidSpec)
	case spec.Network != "":
		return fmt.Errorf("%w: static: type is not supported", upstream.ErrInvalidSpec)
	}
	return nil
}

func (a *Adapter) Dial(ctx context.Context, target string, spec grammar.Spec, _ string) (net.Conn, error) {
	if err := Validate(spec); err != nil {
		return nil, err
	}
	all, err := a.Endpoints(ctx)
	if err != nil {
		return nil, fmt.Errorf("static: read the pool: %w", err)
	}
	var matches []Endpoint
	for _, e := range all {
		if e.matches(spec) {
			matches = append(matches, e)
		}
	}
	if len(matches) == 0 {
		return nil, ErrNoMatch
	}
	rank(matches, spec.SID)
	if spec.Strict {
		matches = matches[:1]
	} else {
		a.moveRestingLast(matches)
		matches = matches[:min(maxAttempts, len(matches))]
	}
	for _, e := range matches {
		var conn net.Conn
		if conn, err = a.try(ctx, e, target); err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("static: tried %d of the pool's proxies, last error: %w", len(matches), err)
}

func (a *Adapter) try(ctx context.Context, e Endpoint, target string) (net.Conn, error) {
	attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	conn, err := e.Dial(attempt, target, e.Account)
	if err == nil {
		return conn, nil
	}
	// A bad target or a client that left says nothing about the proxy.
	if ctx.Err() == nil && !errors.Is(err, upstream.ErrTargetRefused) {
		a.rest(e)
	}
	return nil, fmt.Errorf("%s: %w", e.Addr, err)
}

func (a *Adapter) rest(e Endpoint) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(a.restingUntil, func(_ string, until time.Time) bool { return until.Before(now) })
	if a.restingUntil == nil {
		a.restingUntil = map[string]time.Time{}
	}
	a.restingUntil[e.key()] = now.Add(restTime)
}

func (a *Adapter) moveRestingLast(endpoints []Endpoint) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	resting := func(e Endpoint) int {
		if a.restingUntil[e.key()].After(now) {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(endpoints, func(x, y Endpoint) int { return resting(x) - resting(y) })
}

func (e Endpoint) key() string { return e.Protocol + " " + e.Addr + " " + e.Account }

func (e Endpoint) matches(spec grammar.Spec) bool {
	return (spec.Country == "" || slug(e.Country) == spec.Country) &&
		(spec.Region == "" || slug(e.Region) == spec.Region) &&
		(spec.City == "" || slug(e.City) == spec.City) &&
		(spec.ASN == 0 || e.ASN == spec.ASN)
}

// rank sorts proxies by preference. A sid uses rendezvous hashing, so losing one
// proxy moves only the sessions that were on it.
func rank(endpoints []Endpoint, sid string) {
	if sid == "" {
		rand.Shuffle(len(endpoints), func(i, j int) { endpoints[i], endpoints[j] = endpoints[j], endpoints[i] })
		return
	}
	scores := make(map[string]uint64, len(endpoints))
	for _, e := range endpoints {
		h := fnv.New64a()
		io.WriteString(h, e.key()+" "+sid)
		scores[e.key()] = mix(h.Sum64())
	}
	slices.SortFunc(endpoints, func(x, y Endpoint) int { return cmp.Compare(scores[y.key()], scores[x.key()]) })
}

// mix spreads FNV's weak high bits, which would otherwise favor some proxies.
func mix(x uint64) uint64 {
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	return x ^ x>>33
}
