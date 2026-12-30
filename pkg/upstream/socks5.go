package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"golang.org/x/net/proxy"
)

// dialSOCKS5 sends the target's host name to the proxy, which resolves it.
func (g *Endpoint) dialSOCKS5(ctx context.Context, target, username string) (net.Conn, error) {
	var auth *proxy.Auth
	if username != "" || g.Password != "" {
		auth = &proxy.Auth{User: username, Password: g.Password}
	}
	d, err := proxy.SOCKS5("tcp", g.Addr, auth, &net.Dialer{Timeout: g.dialTimeout()})
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, g.dialTimeout()+g.responseTimeout())
	defer cancel()
	conn, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
	if isSOCKS5Reply(err) {
		return nil, fmt.Errorf("%w: %w", ErrTargetRefused, err)
	}
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}
	return conn, nil
}

// isSOCKS5Reply reports whether the proxy answered with a failure code. x/net has
// no error type for that, only this prefix.
func isSOCKS5Reply(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && strings.HasPrefix(op.Err.Error(), "unknown error ")
}
