package cli

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/huh"
	"golang.org/x/term"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/rexy"
)

type providerInput struct {
	Name     string
	Adapter  string
	Endpoint string
	Account  string
	Password string
}

func (v *providerInput) provider() store.Provider {
	return store.Provider{
		Name:     v.Name,
		Adapter:  v.Adapter,
		Account:  v.Account,
		Endpoint: v.Endpoint,
		Password: v.Password,
	}
}

// inherit fills the gaps from the stored provider, unless the adapter changes:
// the old values belong to a different kind of provider.
func (v *providerInput) inherit(stored *store.Provider) {
	if stored == nil {
		return
	}
	if v.Adapter == "" {
		v.Adapter = stored.Adapter
	}
	if v.Adapter != stored.Adapter {
		return
	}
	if v.Endpoint == "" {
		v.Endpoint = stored.Endpoint
	}
	if strings.TrimSpace(v.Account) == "" {
		v.Account = stored.Account
	}
}

func (v *providerInput) canKeepPassword(stored *store.Provider) bool {
	return stored != nil && v.Adapter == stored.Adapter && (v.remote() || strings.TrimSpace(v.Account) == stored.Account)
}

func (v *providerInput) inheritPassword(stored *store.Provider) {
	if v.Password == "" && v.canKeepPassword(stored) {
		v.Password = stored.Password
	}
}

func (v *providerInput) pooled() bool {
	kind, err := findAdapter(v.Adapter)
	return err == nil && kind.pooled
}

func (v *providerInput) remote() bool {
	kind, err := findAdapter(v.Adapter)
	return err == nil && kind.remote
}

func (v *providerInput) missing() []string {
	var out []string
	if strings.TrimSpace(v.Name) == "" {
		out = append(out, "<name>")
	}
	if v.pooled() {
		return out
	}
	if v.remote() {
		if strings.TrimSpace(v.Endpoint) == "" {
			out = append(out, "--endpoint")
		}
		return out
	}
	if strings.TrimSpace(v.Account) == "" {
		out = append(out, "--account")
	}
	if v.Password == "" {
		out = append(out, "--password-stdin or "+providerPasswordEnv)
	}
	return out
}

func normalizeProviderInput(v *providerInput) error {
	v.Name = strings.ToLower(strings.TrimSpace(v.Name))
	if !isProviderName(v.Name) {
		return fmt.Errorf("invalid provider name %q: use 1-32 of a-z, 0-9 and _", v.Name)
	}
	if v.Adapter == "" {
		v.Adapter = adapterKinds[0].name
	}
	kind, err := findAdapter(v.Adapter)
	if err != nil {
		return err
	}
	if kind.pooled {
		if v.Endpoint != "" || v.Account != "" {
			return fmt.Errorf("the %s adapter takes no endpoint or account; add proxies with: rexy pool import %s <file>", kind.name, v.Name)
		}
		// It may come from the environment, where it belongs to another provider.
		v.Password = ""
		return nil
	}
	v.Endpoint = strings.TrimSpace(v.Endpoint)
	if v.Endpoint == "" {
		v.Endpoint = kind.defaultEndpoint
	}
	if v.Endpoint, err = kind.normalizeEndpoint(v.Endpoint); err != nil {
		return fmt.Errorf("invalid endpoint: %w", err)
	}
	v.Account = strings.TrimSpace(v.Account)
	if kind.remote {
		if v.Account = strings.ToLower(v.Account); v.Account != "" && !isProviderName(v.Account) {
			return fmt.Errorf("invalid account %q: expected the name of a provider on the other rexy", v.Account)
		}
		return nil
	}
	if v.Account == "" {
		return errors.New("account is required")
	}
	if v.Password == "" {
		return fmt.Errorf("password is required (or set %s)", providerPasswordEnv)
	}
	return nil
}

func (k adapterKind) normalizeEndpoint(s string) (string, error) {
	s = strings.TrimSpace(s)
	if k.remote {
		endpoint, err := rexy.ParseEndpoint(s)
		if err != nil {
			return "", err
		}
		return endpoint.Protocol + "://" + endpoint.Addr, nil
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" || strings.Contains(host, "/") {
		return "", errors.New("expected host:port")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", errors.New("expected host:port with a port number")
	}
	return s, nil
}

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func promptSecret(title string) (string, error) {
	var secret string
	err := huh.NewForm(huh.NewGroup(
		huh.NewInput().Title(title).EchoMode(huh.EchoModePassword).Value(&secret).Validate(huh.ValidateNotEmpty()),
	)).Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return "", errors.New("cancelled")
	}
	return secret, err
}

func maskSecret(s string) string {
	if s == "" {
		return "(empty)"
	}
	return strings.Repeat("•", 8)
}

// runProviderForm does not save anything. stored is the provider being edited,
// or nil for a new one.
func runProviderForm(v *providerInput, stored *store.Provider, nameTaken func(string) (bool, error)) error {
	if _, err := findAdapter(v.Adapter); err != nil {
		v.Adapter = adapterKinds[0].name
	}

	var groups []*huh.Group
	if stored == nil {
		groups = append(groups, huh.NewGroup(
			huh.NewInput().
				Title("Provider name").
				Description("used as provider-<name> in the proxy username").
				Value(&v.Name).
				Validate(func(s string) error {
					s = strings.ToLower(strings.TrimSpace(s))
					if s == "" {
						return errors.New("name is required")
					}
					if !isProviderName(s) {
						return errors.New("use 1-32 of a-z, 0-9 and _")
					}
					taken, err := nameTaken(s)
					if err != nil {
						return err
					}
					if taken {
						return fmt.Errorf("already exists; to edit it run: rexy provider add %s", s)
					}
					return nil
				}),
		))
		groups = append(groups, huh.NewGroup(
			huh.NewSelect[string]().
				Title("Adapter").
				Description("the service this provider belongs to").
				Options(huh.NewOptions(adapterNames()...)...).
				Value(&v.Adapter),
		))
	}

	passwordDesc := "saved in the rexy database as plain text"
	if stored != nil {
		passwordDesc = "leave empty to keep the current one"
	}
	groups = append(groups,
		huh.NewGroup(
			huh.NewInput().
				Title("Endpoint").
				DescriptionFunc(func() string {
					kind, _ := findAdapter(v.Adapter)
					if kind.remote {
						return "URL of the other rexy, such as https://proxy.example.com"
					}
					return "host:port, or leave empty for " + kind.defaultEndpoint
				}, &v.Adapter).
				Value(&v.Endpoint).
				Validate(func(s string) error {
					kind, err := findAdapter(v.Adapter)
					if err != nil || (strings.TrimSpace(s) == "" && !kind.remote) {
						return err
					}
					_, err = kind.normalizeEndpoint(s)
					return err
				}),
		).WithHideFunc(v.pooled),
		huh.NewGroup(
			huh.NewInput().
				Title("Account").
				DescriptionFunc(func() string {
					if v.remote() {
						return "a provider on the other rexy, or leave empty for its default"
					}
					return "your account name at the provider"
				}, &v.Adapter).
				Value(&v.Account).
				Validate(func(s string) error {
					if v.remote() {
						return nil
					}
					return huh.ValidateNotEmpty()(s)
				}),
		).WithHideFunc(v.pooled),
		huh.NewGroup(
			huh.NewInput().
				Title("Password").
				DescriptionFunc(func() string {
					if v.remote() && stored == nil {
						return passwordDesc + "; leave empty if the other rexy has none"
					}
					return passwordDesc
				}, &v.Adapter).
				EchoMode(huh.EchoModePassword).
				Value(&v.Password).
				Validate(func(s string) error {
					if s != "" || v.remote() || v.canKeepPassword(stored) {
						return nil
					}
					return errors.New("password is required")
				}),
		).WithHideFunc(v.pooled),
	)

	if err := huh.NewForm(groups...).WithShowHelp(true).Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return errors.New("provider add cancelled")
		}
		return err
	}
	v.inheritPassword(stored)
	if err := normalizeProviderInput(v); err != nil {
		return err
	}

	confirmed := true
	summary := fmt.Sprintf("name: %s\nadapter: %s\nendpoint: %s\naccount: %s\npassword: %s",
		v.Name, v.Adapter, v.Endpoint, v.Account, maskSecret(v.Password))
	if v.pooled() {
		summary = fmt.Sprintf("name: %s\nadapter: %s", v.Name, v.Adapter)
	}
	err := huh.NewForm(huh.NewGroup(
		huh.NewConfirm().
			Title("Save provider?").
			Description(summary).
			Affirmative("Save").
			Negative("Cancel").
			Value(&confirmed),
	)).Run()
	if err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return errors.New("provider add cancelled")
		}
		return err
	}
	if !confirmed {
		return errors.New("provider add cancelled")
	}
	return nil
}
