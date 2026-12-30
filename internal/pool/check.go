package pool

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/ipinfo"
)

const (
	saveBatch    = 100
	saveInterval = time.Second
)

// Checker asks ip-info.com for each proxy's exit address, over HTTPS and through
// the proxy. That proves the proxy is up and leaves TLS alone.
type Checker struct {
	Lookup      *ipinfo.Client
	Concurrency int
	Timeout     time.Duration
}

func NewChecker() *Checker {
	return &Checker{Lookup: &ipinfo.Client{}, Concurrency: 100, Timeout: 8 * time.Second}
}

// Run checks the endpoints and passes finished ones to save in batches. When ctx
// ends it saves what it has and returns ctx.Err().
func (c *Checker) Run(ctx context.Context, endpoints []store.ProviderEndpoint, save func([]store.ProviderEndpoint) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan store.ProviderEndpoint)
	results := make(chan store.ProviderEndpoint)
	go func() {
		defer close(jobs)
		for _, e := range endpoints {
			select {
			case jobs <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	var workers sync.WaitGroup
	for range min(c.Concurrency, len(endpoints)) {
		workers.Go(func() {
			for e := range jobs {
				checked := c.check(ctx, e)
				// A cancelled check says nothing about the proxy.
				if ctx.Err() != nil {
					return
				}
				results <- checked
			}
		})
	}
	go func() {
		workers.Wait()
		close(results)
	}()

	var batch []store.ProviderEndpoint
	var saveErr error
	flush := func() {
		if len(batch) > 0 && saveErr == nil {
			if saveErr = save(batch); saveErr != nil {
				cancel()
			}
		}
		batch = nil
	}
	tick := time.NewTicker(saveInterval)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-results:
			if !ok {
				flush()
				if saveErr != nil {
					return saveErr
				}
				return ctx.Err()
			}
			if batch = append(batch, e); len(batch) >= saveBatch {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func (c *Checker) check(ctx context.Context, e store.ProviderEndpoint) store.ProviderEndpoint {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	proxy := upstreamOf(e)
	started := time.Now()
	exit, err := c.exit(ctx, e.Exit, func(ctx context.Context, _, addr string) (net.Conn, error) {
		return proxy.Dial(ctx, addr, e.Account)
	})
	e.CheckedAt = time.Now()
	e.LatencyMs = e.CheckedAt.Sub(started).Milliseconds()
	e.Error = ""
	var status *ipinfo.StatusError
	switch {
	case err == nil:
		e.Alive = true
		e.Exit = exit
	case errors.As(err, &status):
		e.Alive = true
		e.Error = err.Error()
	default:
		e.Alive = false
		e.LatencyMs = 0
		e.Error = err.Error()
	}
	return e
}

// exit skips the location lookup while a proxy keeps the address it had.
func (c *Checker) exit(ctx context.Context, known store.Exit, dial ipinfo.DialFunc) (store.Exit, error) {
	if known.IP != "" {
		if ip, err := c.Lookup.SelfIP(ctx, dial); err != nil || ip == known.IP {
			return known, err
		}
	}
	info, err := c.Lookup.Self(ctx, dial)
	if err != nil {
		return known, err
	}
	return store.Exit{IP: info.IP, Country: info.Country, Region: info.Region, City: info.City, ASN: info.ASN}, nil
}

// Reachable checks that ip-info.com answers without a proxy.
func (c *Checker) Reachable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, reachableTimeout)
	defer cancel()
	_, err := c.Lookup.SelfIP(ctx, nil)
	return err
}
