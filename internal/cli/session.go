package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/pkg/adapter/rexy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
)

const (
	defaultGateway     = "http://" + defaultListen
	gatewayTimeout     = 30 * time.Second
	maxGatewayResponse = 4 << 10
)

func newSessionCmd() *cobra.Command {
	return newParentCmd("session", "Change the exit of a session", newSessionLinkCmd(), newSessionRotateCmd(), newSessionSyncCmd())
}

func newSessionLinkCmd() *cobra.Command {
	var gateway gatewayFlags
	cmd := &cobra.Command{
		Use:   "link <username>",
		Short: "Print a link that gives a session a new exit",
		Long: `Print a link that gives a session a new exit each time it is opened. Apps that
manage proxies often have a field for it, such as "Change IP link".

The username is the one the app logs in with, and needs a sid. For another
session, copy the link and change the sid in it.

The link does not contain the gateway password and gives no access to the proxy,
but anyone who has it can rotate every session of the gateway.`,
		Example: `  rexy session link country-us-sid-shop1
  rexy session link country-us-sid-shop1 --gateway https://proxy.example.com`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			link, err := gateway.sessionLink(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), link)
			return nil
		},
	}
	gateway.add(cmd)
	return cmd
}

func newSessionRotateCmd() *cobra.Command {
	var gateway gatewayFlags
	cmd := &cobra.Command{
		Use:   "rotate <username>",
		Short: "Give a session a new exit now",
		Long: `Give a session a new exit now. The username needs a sid and stays the same, and
open connections of the session are closed.

The provider picks the new exit. If it has few to choose from, it can be the same
one again.`,
		Example: `  rexy session rotate country-us-sid-shop1`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			link, err := gateway.sessionLink(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, link, nil)
			if err != nil {
				return err
			}
			message, err := askGateway(req)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), message)
			return nil
		},
	}
	gateway.add(cmd)
	return cmd
}

// gatewayFlags say which running gateway a command talks to.
type gatewayFlags struct {
	url      string
	password string
}

func (g *gatewayFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&g.url, "gateway", "", "URL of the gateway (default the one of rexy service, or "+defaultGateway+")")
	cmd.Flags().StringVar(&g.password, "password", "", "password of the gateway (or "+gatewayPasswordEnv+"; known for rexy service)")
	cmd.PreRunE = func(*cobra.Command, []string) error { return g.fill() }
}

// fill finds what the flags leave out. The password of the service only goes to
// the service.
func (g *gatewayFlags) fill() error {
	if g.password == "" {
		g.password = os.Getenv(gatewayPasswordEnv)
	}
	home, err := config.Home()
	if err != nil {
		return err
	}
	settings, err := loadServiceSettings(home)
	if errors.Is(err, fs.ErrNotExist) {
		if g.url == "" {
			g.url = defaultGateway
		}
		return nil
	}
	if err != nil {
		return err
	}
	addr, err := net.ResolveTCPAddr("tcp", settings.Listen)
	if err != nil {
		return err
	}
	serviceURL := "http://" + clientAddr(addr)
	if g.url == "" {
		g.url = serviceURL
	}
	if g.password == "" && strings.TrimSuffix(g.url, "/") == serviceURL {
		g.password = settings.Password
	}
	return nil
}

func (g *gatewayFlags) sessionLink(ctx context.Context, username string) (string, error) {
	spec, err := grammar.Parse(username)
	if err != nil {
		return "", errors.New(describeError(err))
	}
	if spec.SID == "" {
		spec.SID = "shop1"
		return "", fmt.Errorf("the username needs a sid, as in %s", spec)
	}
	if _, err := rexy.ParseEndpoint(g.url); err != nil {
		return "", fmt.Errorf("invalid --gateway: %w", err)
	}
	link, err := g.askSessionLink(ctx, spec)
	if errors.Is(err, errGatewayPassword) && g.password == "" && isTerminal() {
		if g.password, err = promptSecret("Gateway password"); err != nil {
			return "", err
		}
		link, err = g.askSessionLink(ctx, spec)
	}
	return link, err
}

func (g *gatewayFlags) askSessionLink(ctx context.Context, spec grammar.Spec) (string, error) {
	base := strings.TrimSuffix(g.url, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+proxy.SessionLinkPath, nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(spec.String(), g.password)
	path, err := askGateway(req)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(path, "/") {
		return "", errNotAGateway
	}
	return base + path, nil
}

var (
	errNotAGateway     = errors.New("this address does not answer like a rexy gateway; check --gateway")
	errGatewayPassword = errors.New("the gateway rejected the password; set " + gatewayPasswordEnv + " or pass --password")
)

func askGateway(req *http.Request) (string, error) {
	client := &http.Client{
		Timeout: gatewayTimeout,
		// HTTP_PROXY may name this very gateway.
		Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("can't reach the gateway: %s", printable(describeError(errors.Unwrap(err))))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGatewayResponse))
	if err != nil {
		return "", fmt.Errorf("can't read the gateway's answer: %w", err)
	}
	message := printable(strings.TrimSpace(string(body)))
	switch resp.StatusCode {
	case http.StatusOK:
		return message, nil
	case http.StatusUnauthorized:
		return "", errGatewayPassword
	case http.StatusProxyAuthRequired:
		return "", errors.New("the gateway runs an older rexy that can't rotate sessions; update it first")
	case http.StatusBadRequest, http.StatusForbidden, http.StatusInternalServerError:
		return "", fmt.Errorf("the gateway refused: %s", message)
	default:
		return "", errNotAGateway
	}
}
