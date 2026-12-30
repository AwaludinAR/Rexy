// Package rexy connects through another rexy.
package rexy

import (
	"context"
	"errors"
	"net"
	"net/url"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

type Adapter struct {
	Endpoint *upstream.Endpoint
	// Provider is a provider of the other rexy. Empty means its default.
	Provider string
}

// Dial validates nothing, because only the other rexy knows its provider's limits.
func (a *Adapter) Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
	spec.Provider = a.Provider
	spec.Label = label
	return a.Endpoint.Dial(ctx, target, spec.String())
}

// ParseEndpoint requires a scheme, so that nobody sends the password
// unencrypted without noticing.
func ParseEndpoint(rawURL string) (*upstream.Endpoint, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != upstream.HTTP && u.Scheme != upstream.HTTPS) ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("expected a URL such as https://proxy.example.com or http://192.0.2.10:8080")
	}
	if u.User != nil {
		return nil, errors.New("the URL takes no login")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{upstream.HTTP: "80", upstream.HTTPS: "443"}[u.Scheme]
	}
	return &upstream.Endpoint{Protocol: u.Scheme, Addr: net.JoinHostPort(u.Hostname(), port), CountHops: true}, nil
}
