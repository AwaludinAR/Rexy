// Package ipinfo looks up a connection's own exit address at ip-info.com.
package ipinfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const defaultBaseURL = "https://ip-info.com"

const maxResponseBytes = 64 << 10

type Info struct {
	IP      string `json:"ip"`
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
	ASN     uint32 `json:"asn"`
}

type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// StatusError means the service answered but gave no lookup. The answer came
// over verified TLS, so the connection itself works.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("ip-info.com returned %d", e.Code) }

// Client looks up addresses. The zero value uses ip-info.com.
type Client struct {
	BaseURL   string
	Transport *http.Transport
}

// Self describes the address that dial connects from. A nil dial connects directly.
func (c *Client) Self(ctx context.Context, dial DialFunc) (Info, error) {
	body, err := c.get(ctx, "/json", dial)
	if err != nil {
		return Info{}, err
	}
	var info Info
	if err := json.Unmarshal(body, &info); err != nil {
		return Info{}, fmt.Errorf("read ip-info.com response: %w", err)
	}
	return info, nil
}

// SelfIP returns only the address, which costs the service no lookup.
func (c *Client) SelfIP(ctx context.Context, dial DialFunc) (string, error) {
	body, err := c.get(ctx, "/myip", dial)
	if err != nil {
		return "", err
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil {
		return "", errors.New("read ip-info.com response: not an IP address")
	}
	return addr.String(), nil
}

func (c *Client) get(ctx context.Context, path string, dial DialFunc) ([]byte, error) {
	transport := &http.Transport{}
	if c.Transport != nil {
		transport = c.Transport.Clone()
	}
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	transport.DialContext = dial

	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Do(req)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &StatusError{Code: res.StatusCode}
	}
	return io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
}
