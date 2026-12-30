// Package moltskin talks to the local API of Moltskin.
package moltskin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/AwaludinAR/rexy/internal/profilesync"
)

const (
	SIDPrefix = "moltskin_"

	pageSize   = 500
	maxNameLen = 80
)

// Client implements profilesync.App.
type Client struct {
	profilesync.Client
}

type proxy struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Protocol   string `json:"protocol"`
	Host       string `json:"host"`
	Port       uint16 `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	RefreshURL string `json:"refresh_url"`
}

func (c *Client) Profiles(ctx context.Context) ([]profilesync.Profile, error) {
	var out []profilesync.Profile
	for page := 1; ; page++ {
		var in struct {
			Data struct {
				Items []struct {
					ID     string `json:"id"`
					Name   string `json:"name"`
					Status string `json:"status"`
					Proxy  struct {
						ID string `json:"id"`
					} `json:"proxy"`
				} `json:"items"`
				Total int `json:"total"`
			} `json:"data"`
		}
		path := fmt.Sprintf("/api/v1/profiles?sort=created_at&order=asc&page=%d&page_size=%d", page, pageSize)
		if err := c.Call(ctx, http.MethodGet, path, nil, &in); err != nil {
			return nil, err
		}
		for _, p := range in.Data.Items {
			// The ids of the profiles that come with Moltskin differ only at the end.
			out = append(out, profilesync.Profile{ID: p.ID, Name: p.Name, Key: p.ID, ProxyID: p.Proxy.ID, Running: p.Status == "running"})
		}
		if len(in.Data.Items) == 0 || len(out) >= in.Data.Total {
			return out, nil
		}
	}
}

func (c *Client) Proxies(ctx context.Context) ([]profilesync.Proxy, error) {
	var in struct {
		Data []proxy `json:"data"`
	}
	if err := c.Call(ctx, http.MethodGet, "/api/v1/proxies", nil, &in); err != nil {
		return nil, err
	}
	out := make([]profilesync.Proxy, len(in.Data))
	for i, p := range in.Data {
		out[i] = profilesync.Proxy{ID: p.ID, Name: p.Name, PasswordHidden: true, Settings: profilesync.ProxySettings{
			Protocol:    p.Protocol,
			Host:        p.Host,
			Port:        p.Port,
			Username:    p.Username,
			RotationURL: p.RefreshURL,
		}}
	}
	return out, nil
}

func (c *Client) CreateProxy(ctx context.Context, p profilesync.Proxy) (id string, err error) {
	name := []rune(p.Name)
	var out struct {
		Data proxy `json:"data"`
	}
	err = c.Call(ctx, http.MethodPost, "/api/v1/proxies", fromSettings(string(name[:min(len(name), maxNameLen)]), p.Settings), &out)
	if err == nil && out.Data.ID == "" {
		err = errors.New("Moltskin returned a proxy without an id")
	}
	return out.Data.ID, err
}

func (c *Client) UpdateProxy(ctx context.Context, p profilesync.Proxy) error {
	return c.Call(ctx, http.MethodPatch, "/api/v1/proxies/"+url.PathEscape(p.ID), fromSettings("", p.Settings), nil)
}

func fromSettings(name string, s profilesync.ProxySettings) proxy {
	return proxy{Name: name, Protocol: s.Protocol, Host: s.Host, Port: s.Port, Username: s.Username, Password: s.Password, RefreshURL: s.RotationURL}
}

// AssignProxy edits the profile, because /profiles/{id}/proxy would leave WebRTC
// outside the proxy.
func (c *Client) AssignProxy(ctx context.Context, profileID, proxyID string) error {
	in := map[string]string{"proxy_id": proxyID}
	return c.Call(ctx, http.MethodPatch, "/api/v1/profiles/"+url.PathEscape(profileID), in, nil)
}
