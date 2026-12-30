package pool

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

const (
	wantedAlive      = 50
	roundSize        = 100
	roundInterval    = time.Minute
	aliveRecheck     = 10 * time.Minute
	deadRecheck      = 30 * time.Minute
	sourceRefresh    = 3 * time.Hour
	sourceRetry      = 10 * time.Minute
	reachableTimeout = 15 * time.Second
)

// Keeper keeps a provider's pool usable while the gateway runs. It fetches the
// sources again, rechecks live proxies, and looks for more when there are few.
type Keeper struct {
	Store    *store.Store
	Provider string
	Checker  *Checker
	// Notify gets news for the user. Text from outside is not sanitized.
	Notify func(message string, warning bool)

	retrySourceAt map[int64]time.Time
	hadAlive      bool
	reported      bool
}

// Run returns when ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	for ctx.Err() == nil {
		again, err := k.round(ctx)
		if err != nil && ctx.Err() == nil {
			k.Notify(fmt.Sprintf("pool %s: %v", k.Provider, err), true)
		}
		if again {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(roundInterval):
		}
	}
}

// round reports whether there is more to do right away.
func (k *Keeper) round(ctx context.Context) (again bool, err error) {
	if err := k.refreshSources(ctx); err != nil {
		return false, err
	}
	now := time.Now()
	batch, err := k.Store.StaleAliveEndpoints(ctx, k.Provider, now.Add(-aliveRecheck), roundSize)
	if err != nil {
		return false, err
	}
	alive, err := k.Store.AliveEndpoints(ctx, k.Provider)
	if err != nil {
		return false, err
	}
	if room := roundSize - len(batch); room > 0 && len(alive) < wantedAlive {
		more, err := k.Store.StaleDeadEndpoints(ctx, k.Provider, now.Add(-deadRecheck), room)
		if err != nil {
			return false, err
		}
		batch = append(batch, more...)
	}
	if len(batch) == 0 {
		return false, nil
	}
	saved, err := k.check(ctx, batch)
	if err != nil || !saved {
		return false, err
	}
	if alive, err = k.Store.AliveEndpoints(ctx, k.Provider); err != nil {
		return false, err
	}
	k.reportAlive(len(alive))
	return len(batch) == roundSize, nil
}

// check drops the results if rexy itself is offline, because every proxy looks
// dead then.
func (k *Keeper) check(ctx context.Context, batch []store.ProviderEndpoint) (saved bool, err error) {
	var checked []store.ProviderEndpoint
	dead := false
	err = k.Checker.Run(ctx, batch, func(done []store.ProviderEndpoint) error {
		checked = append(checked, done...)
		for _, e := range done {
			dead = dead || !e.Alive
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if dead && k.Checker.Reachable(ctx) != nil {
		return false, nil
	}
	return true, k.Store.SaveEndpointChecks(ctx, checked)
}

func (k *Keeper) reportAlive(n int) {
	switch {
	case n == 0 && (k.hadAlive || !k.reported):
		k.Notify(fmt.Sprintf("pool %s: no live proxies", k.Provider), true)
	case n > 0 && !k.hadAlive:
		k.Notify(fmt.Sprintf("pool %s: %d live proxies", k.Provider, n), false)
	}
	k.hadAlive, k.reported = n > 0, true
}

func (k *Keeper) refreshSources(ctx context.Context) error {
	sources, err := k.Store.ProviderSources(ctx, k.Provider)
	if err != nil {
		return err
	}
	for _, src := range sources {
		now := time.Now()
		if now.Sub(src.FetchedAt) < sourceRefresh || now.Before(k.retrySourceAt[src.ID]) {
			continue
		}
		list, err := FetchList(ctx, src.URL, src.Protocol)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if k.retrySourceAt == nil {
				k.retrySourceAt = map[int64]time.Time{}
			}
			k.retrySourceAt[src.ID] = now.Add(sourceRetry)
			k.Notify(fmt.Sprintf("pool %s: can't fetch source %d (%s): %v", k.Provider, src.ID, SourceHost(src.URL), err), true)
			if err := k.Store.SaveSourceFetch(ctx, src.ID, err.Error()); err != nil {
				return err
			}
			continue
		}
		res, err := ImportSource(ctx, k.Store, k.Provider, src.ID, list)
		if err != nil {
			return err
		}
		k.Notify(fmt.Sprintf("pool %s: source %d (%s) has %d proxies, %d new", k.Provider, src.ID, SourceHost(src.URL), len(list.Endpoints), res.Added), false)
	}
	return nil
}

// SourceHost is the part of a source's URL that is safe to show. The path and
// query may contain a token.
func SourceHost(sourceURL string) string {
	u, err := url.Parse(sourceURL)
	if err != nil {
		return "?"
	}
	return u.Host
}
