package shifter

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// Adapter connects through Shifter, or a service that uses its username format.
type Adapter struct {
	Endpoint *upstream.Endpoint
	Account  string
}

const DefaultEndpoint = "p.shifter.io:443"

const maxSubaccountLen = 16

var supportedOS = map[grammar.OS]bool{
	"windows": true,
	"apple":   true,
	"linux":   true,
	"android": true,
}

var supportedNetwork = map[grammar.Network]bool{
	"residential": true,
	"business":    true,
}

func (p *Adapter) Validate(spec grammar.Spec, label string) error {
	if spec.Label != "" && len(spec.Label) > maxSubaccountLen {
		return fmt.Errorf("%w: label %q is longer than %d chars", upstream.ErrInvalidSpec, spec.Label, maxSubaccountLen)
	}
	if len(label) > maxSubaccountLen {
		return fmt.Errorf("%w: label %q is longer than %d chars", upstream.ErrInvalidSpec, label, maxSubaccountLen)
	}
	if spec.OS != "" && !supportedOS[spec.OS] {
		return fmt.Errorf("%w: os %q is not supported by shifter", upstream.ErrInvalidSpec, spec.OS)
	}
	if spec.Network != "" && !supportedNetwork[spec.Network] {
		return fmt.Errorf("%w: type %q is not supported by shifter", upstream.ErrInvalidSpec, spec.Network)
	}
	if spec.TTL > time.Hour {
		return fmt.Errorf("%w: ttl %s exceeds the shifter limit of 1h", upstream.ErrInvalidSpec, spec.TTL)
	}
	return nil
}

// Dial fails with upstream.ErrInvalidSpec if the spec is outside the limits.
func (p *Adapter) Dial(ctx context.Context, target string, spec grammar.Spec, label string) (net.Conn, error) {
	if err := p.Validate(spec, label); err != nil {
		return nil, err
	}
	return p.Endpoint.Dial(ctx, target, Username(p.Account, spec, label))
}
