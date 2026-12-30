package decodo

import (
	"context"
	"fmt"
	"net"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

const DefaultEndpoint = "gate.decodo.com:7000"

// Adapter connects through Decodo's residential proxies.
type Adapter struct {
	Endpoint *upstream.Endpoint
	// Account is the proxy username without the "user-" prefix.
	Account string
}

// Validate rejects what Decodo can't do. Decodo itself ignores options it does
// not understand and returns a random exit.
func Validate(spec grammar.Spec) error {
	reject := func(format string, args ...any) error {
		return fmt.Errorf("%w: decodo: %s", upstream.ErrInvalidSpec, fmt.Sprintf(format, args...))
	}
	switch {
	case spec.OS != "":
		return reject("os is not supported")
	case spec.Network != "" && spec.Network != "residential":
		return reject("type %q is not supported", spec.Network)
	case spec.ASN != 0 && (spec.Country != "" || spec.Region != "" || spec.City != ""):
		return reject("asn can't be combined with country, region or city")
	case spec.Region != "" && spec.Country != "us":
		return reject("region needs country-us")
	case spec.City != "" && spec.Country == "":
		return reject("city needs a country")
	case spec.TTL > 0 && spec.SID == "":
		return reject("ttl needs a sid")
	case spec.Strict && spec.SID == "":
		return reject("strict needs a sid")
	}
	return nil
}

// Dial ignores the label, which Decodo has no field for.
func (a *Adapter) Dial(ctx context.Context, target string, spec grammar.Spec, _ string) (net.Conn, error) {
	if err := Validate(spec); err != nil {
		return nil, err
	}
	return a.Endpoint.Dial(ctx, target, Username(a.Account, spec))
}
