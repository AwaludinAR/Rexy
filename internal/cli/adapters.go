package cli

import (
	"fmt"
	"strings"

	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/decodo"
	"github.com/AwaludinAR/rexy/pkg/adapter/rexy"
	"github.com/AwaludinAR/rexy/pkg/adapter/shifter"
	"github.com/AwaludinAR/rexy/pkg/adapter/static"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type adapterKind struct {
	name            string
	defaultEndpoint string
	// pooled adapters take imported proxies in place of an endpoint and account.
	pooled bool
	// remote adapters connect to another rexy. The endpoint is a URL, the account
	// is a provider over there, and both the account and password are optional.
	remote    bool
	newDialer func(*store.Store, store.Provider) (proxy.Dialer, error)
}

// The first adapter is used when a new provider does not name one.
var adapterKinds = []adapterKind{
	{name: "shifter", defaultEndpoint: shifter.DefaultEndpoint, newDialer: func(_ *store.Store, p store.Provider) (proxy.Dialer, error) {
		return &shifter.Adapter{Endpoint: endpointOf(p), Account: p.Account}, nil
	}},
	{name: "decodo", defaultEndpoint: decodo.DefaultEndpoint, newDialer: func(_ *store.Store, p store.Provider) (proxy.Dialer, error) {
		return &decodo.Adapter{Endpoint: endpointOf(p), Account: p.Account}, nil
	}},
	{name: "static", pooled: true, newDialer: func(st *store.Store, p store.Provider) (proxy.Dialer, error) {
		return &static.Adapter{Endpoints: pool.AliveEndpoints(st, p.Name)}, nil
	}},
	{name: "rexy", remote: true, newDialer: func(_ *store.Store, p store.Provider) (proxy.Dialer, error) {
		endpoint, err := rexy.ParseEndpoint(p.Endpoint)
		if err != nil {
			return nil, err
		}
		endpoint.Password = p.Password
		return &rexy.Adapter{Endpoint: endpoint, Provider: p.Account}, nil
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
	dialer, err := kind.newDialer(st, p)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", p.Name, err)
	}
	return dialer, nil
}
