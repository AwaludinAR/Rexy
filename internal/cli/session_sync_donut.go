package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/donut"
	"github.com/AwaludinAR/rexy/internal/profilesync"
)

const donutTokenEnv = "REXY_DONUT_TOKEN"

func newSessionSyncDonutCmd() *cobra.Command {
	var (
		flags    syncFlags
		donutURL string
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
			spec, err := parseSyncUsername(args)
			if err != nil {
				return err
			}
			token := os.Getenv(donutTokenEnv)
			if token == "" {
				if !isTerminal() {
					return fmt.Errorf("set %s to the token from Donut's local API settings", donutTokenEnv)
				}
				if token, err = promptSecret("Donut API token"); err != nil {
					return err
				}
			}

			app := &donut.Client{Client: profilesync.Client{URL: donutURL, Token: strings.TrimSpace(token)}}
			report, err := profilesync.Sync(cmd.Context(), app, profilesync.Options{
				Profiles:  flags.profiles,
				SIDPrefix: donut.SIDPrefix,
				Settings: func(ctx context.Context, sid string) (profilesync.ProxySettings, error) {
					spec := spec
					spec.SID = sid
					return flags.gateway.proxySettings(ctx, spec)
				},
			})
			switch {
			case errors.Is(err, profilesync.ErrUnreachable):
				return fmt.Errorf("can't reach Donut at %s; open it and turn on the local API in its settings", donutURL)
			case errors.Is(err, profilesync.ErrTokenRejected):
				return errors.New("Donut rejected the token; copy it again from its local API settings")
			case err != nil:
				return errors.New(printable(err.Error()))
			}
			return printSyncReport(cmd, "Donut", report)
		},
	}
	flags.add(cmd)
	cmd.Flags().StringVar(&donutURL, "donut-url", donut.DefaultURL, "URL of Donut's local API")
	return cmd
}
