// Package donut gives each profile of Donut Browser its own proxy through
// Donut's local API.
package donut

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultURL = "http://127.0.0.1:10108"

	requestTimeout  = 30 * time.Second
	maxResponseSize = 32 << 20
	maxErrorSize    = 300
)

var (
	ErrUnreachable   = errors.New("can't reach Donut")
	ErrTokenRejected = errors.New("Donut rejected the token")
)

type Client struct {
	URL   string
	Token string
}

type Profile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ProxyID   string `json:"proxy_id"`
	VPNID     string `json:"vpn_id"`
	Running   bool   `json:"is_running"`
	Temporary bool   `json:"temporary"`
}

type Proxy struct {
	ID          string        `json:"id,omitempty"`
	Name        string        `json:"name,omitempty"`
	Settings    ProxySettings `json:"proxy_settings"`
	RotationURL string        `json:"rotation_url"`
}

// Values of ProxySettings.Type. Donut's own "https" does not encrypt the
// connection to the proxy.
const (
	TypeHTTP        = "http"
	TypeHTTPOverTLS = "httpstls"
)

type ProxySettings struct {
	Type     string `json:"proxy_type"`
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (c *Client) Profiles(ctx context.Context) ([]Profile, error) {
	var out struct {
		Profiles []Profile `json:"profiles"`
	}
	err := c.call(ctx, http.MethodGet, "/v1/profiles", nil, &out)
	return out.Profiles, err
}

func (c *Client) Proxies(ctx context.Context) ([]Proxy, error) {
	var out []Proxy
	err := c.call(ctx, http.MethodGet, "/v1/proxies", nil, &out)
	return out, err
}

func (c *Client) CreateProxy(ctx context.Context, p Proxy) (id string, err error) {
	var out Proxy
	err = c.call(ctx, http.MethodPost, "/v1/proxies", p, &out)
	if err == nil && out.ID == "" {
		err = errors.New("Donut returned a proxy without an id")
	}
	return out.ID, err
}

// UpdateProxy leaves the name alone if p has none.
func (c *Client) UpdateProxy(ctx context.Context, p Proxy) error {
	id := p.ID
	p.ID = ""
	return c.call(ctx, http.MethodPut, "/v1/proxies/"+url.PathEscape(id), p, nil)
}

func (c *Client) AssignProxy(ctx context.Context, profileID, proxyID string) error {
	type pair struct {
		ProfileID string `json:"profile_id"`
		ProxyID   string `json:"proxy_id"`
	}
	in := struct {
		Pairs []pair `json:"pairs"`
	}{[]pair{{profileID, proxyID}}}
	var out struct {
		Results []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := c.call(ctx, http.MethodPost, "/v1/profiles/distribute-proxies", in, &out); err != nil {
		return err
	}
	if len(out.Results) != 1 {
		return errors.New("Donut did not say whether it assigned the proxy")
	}
	if !out.Results[0].OK {
		return errors.New(errorCode(out.Results[0].Error))
	}
	return nil
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A proxy from the environment must not see the token.
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrTokenRejected
	}
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorSize))
		return fmt.Errorf("Donut answered %d: %s", resp.StatusCode, errorCode(string(text)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(out); err != nil {
		return fmt.Errorf("can't read Donut's answer: %w", err)
	}
	return nil
}

// errorCode shortens errors that Donut sends as {"code": "PROFILE_RUNNING"}.
func errorCode(text string) string {
	var coded struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(text), &coded) == nil && coded.Code != "" {
		return coded.Code
	}
	if text = strings.TrimSpace(text); text == "" {
		return "no reason given"
	}
	return text
}
