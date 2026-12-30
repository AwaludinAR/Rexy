package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/donut"
	"github.com/AwaludinAR/rexy/pkg/adapter/rexy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

const (
	donutTokenEnv = "REXY_DONUT_TOKEN"
	syncTTL       = time.Hour
)

func newSessionSyncCmd() *cobra.Command {
	return newParentCmd("sync", "Give each profile in another app its own session", newSessionSyncDonutCmd())
}

func newSessionSyncDonutCmd() *cobra.Command {
	var (
		gateway  gatewayFlags
		donutURL string
		profiles []string
	)
	cmd := &cobra.Command{
		Use:   "donut [username]",
		Short: "Give each Donut Browser profile its own session",
		Long: `Give each profile in Donut Browser its own proxy, session and change IP link.
The username picks the exits, as in "country-us". Rexy adds the sid, and a ttl of
one hour if there is none.

Run it again after you add profiles, or with another username to change the
proxies it made. Profiles that use a VPN or a proxy from elsewhere are skipped,
and so are running ones that need a change. Nothing is deleted.

Turn on the local API in Donut's settings first. Rexy asks for its token, or
takes it from ` + donutTokenEnv + `. Donut stores the gateway password in each proxy.`,
		Example: `  rexy session sync donut country-us
  rexy session sync donut country-us_de_jp
  rexy session sync donut country-de --profile "Shop 1"
  rexy session sync donut country-us --gateway https://proxy.example.com`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var spec grammar.Spec
			if len(args) == 1 {
				var err error
				if spec, err = grammar.Parse(args[0]); err != nil {
					return errors.New(describeError(err))
				}
			}
			if spec.SID != "" {
				return errors.New("leave out the sid; each profile gets its own")
			}
			if spec.TTL == 0 {
				spec.TTL = syncTTL
			}
			token := os.Getenv(donutTokenEnv)
			if token == "" {
				if !isTerminal() {
					return fmt.Errorf("set %s to the token from Donut's local API settings", donutTokenEnv)
				}
				var err error
				if token, err = promptSecret("Donut API token"); err != nil {
					return err
				}
			}

			report, err := donut.Sync(cmd.Context(), &donut.Client{URL: donutURL, Token: strings.TrimSpace(token)}, donut.Options{
				Profiles: profiles,
				Proxy: func(ctx context.Context, sid string) (donut.Proxy, error) {
					spec := spec
					spec.SID = sid
					return gateway.donutProxy(ctx, spec)
				},
			})
			switch {
			case errors.Is(err, donut.ErrUnreachable):
				return fmt.Errorf("can't reach Donut at %s; open it and turn on the local API in its settings", donutURL)
			case errors.Is(err, donut.ErrTokenRejected):
				return errors.New("Donut rejected the token; copy it again from its local API settings")
			case err != nil:
				return errors.New(printable(err.Error()))
			}
			return printSyncReport(cmd, report)
		},
	}
	gateway.add(cmd)
	cmd.Flags().StringVar(&donutURL, "donut-url", donut.DefaultURL, "URL of Donut's local API")
	cmd.Flags().StringArrayVar(&profiles, "profile", nil, "name or id of a profile to sync instead of all; can be repeated")
	return cmd
}

func (g *gatewayFlags) donutProxy(ctx context.Context, spec grammar.Spec) (donut.Proxy, error) {
	link, err := g.sessionLink(ctx, spec.String())
	if err != nil {
		return donut.Proxy{}, err
	}
	endpoint, err := rexy.ParseEndpoint(g.url)
	if err != nil {
		return donut.Proxy{}, err
	}
	host, portText, err := net.SplitHostPort(endpoint.Addr)
	if err != nil {
		return donut.Proxy{}, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return donut.Proxy{}, fmt.Errorf("invalid --gateway port %q", portText)
	}
	settings := donut.ProxySettings{
		Type:     donut.TypeHTTP,
		Host:     host,
		Port:     uint16(port),
		Username: spec.String(),
		Password: g.password,
	}
	if endpoint.Protocol == upstream.HTTPS {
		settings.Type = donut.TypeHTTPOverTLS
	}
	if settings.Password == "" {
		// Some clients drop a login that has no password.
		settings.Password = "x"
	}
	return donut.Proxy{Settings: settings, RotationURL: link}, nil
}

func printSyncReport(cmd *cobra.Command, report donut.Report) error {
	if len(report.Results) == 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "Donut has no profiles yet")
	} else {
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "PROFILE\tSTATUS\tDETAIL")
		for _, r := range report.Results {
			detail := r.Reason
			if detail == "" {
				detail = "sid-" + r.SID
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", printable(r.Profile), r.Status, printable(detail))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(report.Unused) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "proxies whose profile is gone: %s; delete them in Donut if you no longer need them\n",
			printable(strings.Join(report.Unused, ", ")))
	}
	failed := 0
	for _, r := range report.Results {
		if r.Status == donut.Failed {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d profiles failed", failed, len(report.Results))
	}
	return nil
}
