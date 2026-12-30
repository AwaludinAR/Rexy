// Package pool imports and checks the proxies of a static provider.
package pool

import (
	"context"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/static"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// AliveEndpoints reads a provider's live proxies for the static adapter.
func AliveEndpoints(st *store.Store, provider string) func(context.Context) ([]static.Endpoint, error) {
	return func(ctx context.Context) ([]static.Endpoint, error) {
		alive, err := st.AliveEndpoints(ctx, provider)
		if err != nil {
			return nil, err
		}
		out := make([]static.Endpoint, len(alive))
		for i, e := range alive {
			out[i] = static.Endpoint{
				Endpoint: upstreamOf(e),
				Account:  e.Account,
				Country:  e.Exit.Country,
				Region:   e.Exit.Region,
				City:     e.Exit.City,
				ASN:      e.Exit.ASN,
			}
		}
		return out, nil
	}
}

func upstreamOf(e store.ProviderEndpoint) upstream.Endpoint {
	return upstream.Endpoint{Protocol: e.Protocol, Addr: e.Addr, Password: e.Password}
}
