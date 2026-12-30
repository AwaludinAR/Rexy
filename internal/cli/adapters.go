package cli

import (
	"fmt"
	"strings"

	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/decodo"
	"github.com/AwaludinAR/rexy/pkg/adapter/shifter"
	"github.com/AwaludinAR/rexy/pkg/adapter/static"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type adapterKind struct {
	name            string
	defaultEndpoint string
	// pooled adapters take imported proxies in place of an endpoint and account.
	pooled    bool
	newDialer func(*store.Store, store.Provider) proxy.Dialer
}

// The first adapter is used when a new provider does not name one.
var adapterKinds = []adapterKind{
	{name: "shifter", defaultEndpoint: shifter.DefaultEndpoint, newDialer: func(_ *store.Store, p store.Provider) proxy.Dialer {
		return &shifter.Adapter{Endpoint: endpointOf(p), Account: p.Account}
	}},
	{name: "decodo", defaultEndpoint: decodo.DefaultEndpoint, newDialer: func(_ *store.Store, p store.Provider) proxy.Dialer {
		return &decodo.Adapter{Endpoint: endpointOf(p), Account: p.Account}
	}},
	{name: "static", pooled: true, newDialer: func(st *store.Store, p store.Provider) proxy.Dialer {
		return &static.Adapter{Endpoints: pool.AliveEndpoints(st, p.Name)}
	}},
}

func endpointOf(p store.Provider) *upstream.Endpoint {
	return &upstream.Endpoint{Addr: p.Endpoint, Password: p.Password}
}

func adapterNames() []string {
	names := make([]string, len(adapterKinds))
	for i, k := range adapterKinds {
		names[i] = k.name
	}
	return names
}

func findAdapter(name string) (adapterKind, error) {
	for _, k := range adapterKinds {
		if k.name == name {
			return k, nil
		}
	}
	return adapterKind{}, fmt.Errorf("unknown adapter %q (supported: %s)", name, strings.Join(adapterNames(), ", "))
}

func newDialer(st *store.Store, p store.Provider) (proxy.Dialer, error) {
	kind, err := findAdapter(p.Adapter)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", p.Name, err)
	}
	return kind.newDialer(st, p), nil
}
