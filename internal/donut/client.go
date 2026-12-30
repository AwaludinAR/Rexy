// Package donut talks to the local API of Donut Browser.
package donut

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/AwaludinAR/rexy/internal/profilesync"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

const (
	DefaultURL = "http://127.0.0.1:10108"
	SIDPrefix  = "donut_"

	keyLen = 12
)

// Client implements profilesync.App.
type Client struct {
	profilesync.Client
}

// Donut's "https" does not encrypt the connection to the proxy.
const (
	typeHTTP        = "http"
	typeHTTPLabel   = "https"
	typeHTTPOverTLS = "httpstls"
)

type proxy struct {
	ID          string        `json:"id,omitempty"`
	Name        string        `json:"name,omitempty"`
	Settings    proxySettings `json:"proxy_settings"`
	RotationURL string        `json:"rotation_url"`
}

type proxySettings struct {
	Type     string `json:"proxy_type"`
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (c *Client) Profiles(ctx context.Context) ([]profilesync.Profile, error) {
	var in struct {
		Profiles []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			ProxyID   string `json:"proxy_id"`
			VPNID     string `json:"vpn_id"`
			Running   bool   `json:"is_running"`
			Temporary bool   `json:"temporary"`
		} `json:"profiles"`
	}
	if err := c.Call(ctx, http.MethodGet, "/v1/profiles", nil, &in); err != nil {
		return nil, err
	}
	out := make([]profilesync.Profile, len(in.Profiles))
	for i, p := range in.Profiles {
		// The ids are random UUIDs, so their start is unique enough.
		key := strings.ReplaceAll(p.ID, "-", "")
		out[i] = profilesync.Profile{ID: p.ID, Name: p.Name, Key: key[:min(len(key), keyLen)], ProxyID: p.ProxyID, Running: p.Running}
		switch {
		case p.Temporary:
			out[i].SkipReason = "temporary"
		case p.VPNID != "":
			out[i].SkipReason = "uses a VPN"
		}
	}
	return out, nil
}

func (c *Client) Proxies(ctx context.Context) ([]profilesync.Proxy, error) {
	var in []proxy
	if err := c.Call(ctx, http.MethodGet, "/v1/proxies", nil, &in); err != nil {
		return nil, err
	}
	out := make([]profilesync.Proxy, len(in))
	for i, p := range in {
		protocol := p.Settings.Type
		switch protocol {
		case typeHTTPOverTLS:
			protocol = upstream.HTTPS
		case typeHTTPLabel:
			protocol = upstream.HTTP
		}
		out[i] = profilesync.Proxy{ID: p.ID, Name: p.Name, Settings: profilesync.ProxySettings{
			Protocol:    protocol,
			Host:        p.Settings.Host,
			Port:        p.Settings.Port,
			Username:    p.Settings.Username,
			Password:    p.Settings.Password,
			RotationURL: p.RotationURL,
		}}
	}
	return out, nil
}

func (c *Client) CreateProxy(ctx context.Context, p profilesync.Proxy) (id string, err error) {
	var out proxy
	err = c.Call(ctx, http.MethodPost, "/v1/proxies", fromSettings(p.Name, p.Settings), &out)
	if err == nil && out.ID == "" {
		err = errors.New("Donut returned a proxy without an id")
	}
	return out.ID, err
}

func (c *Client) UpdateProxy(ctx context.Context, p profilesync.Proxy) error {
	return c.Call(ctx, http.MethodPut, "/v1/proxies/"+url.PathEscape(p.ID), fromSettings("", p.Settings), nil)
}

func fromSettings(name string, s profilesync.ProxySettings) proxy {
	kind := typeHTTP
	if s.Protocol == upstream.HTTPS {
		kind = typeHTTPOverTLS
	}
	return proxy{
		Name:        name,
		Settings:    proxySettings{Type: kind, Host: s.Host, Port: s.Port, Username: s.Username, Password: s.Password},
		RotationURL: s.RotationURL,
	}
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
	if err := c.Call(ctx, http.MethodPost, "/v1/profiles/distribute-proxies", in, &out); err != nil {
		return err
	}
	if len(out.Results) != 1 {
		return errors.New("Donut did not say whether it assigned the proxy")
	}
	if !out.Results[0].OK {
		return errors.New(profilesync.ErrorCode(out.Results[0].Error))
	}
	return nil
}
