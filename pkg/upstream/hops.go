package upstream

import (
	"context"
	"net/http"
	"strconv"
)

// hopsHeader counts the rexys a CONNECT request has passed, so that two that
// point at each other don't open connections forever.
const hopsHeader = "Rexy-Hops"

type hopsKey struct{}

// WithHops stores the count that a client sent, for an Endpoint that passes it on.
func WithHops(ctx context.Context, header http.Header) (_ context.Context, hops int) {
	hops, err := strconv.Atoi(header.Get(hopsHeader))
	if err != nil || hops < 0 {
		return ctx, 0
	}
	return context.WithValue(ctx, hopsKey{}, hops), hops
}

func hopsFrom(ctx context.Context) int {
	hops, _ := ctx.Value(hopsKey{}).(int)
	return hops
}
