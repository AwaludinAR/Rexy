package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/moltskin"
	"github.com/AwaludinAR/rexy/internal/profilesync"
)

const moltskinTokenEnv = "REXY_MOLTSKIN_TOKEN"

func newSessionSyncMoltskinCmd() *cobra.Command {
	var (
		flags       syncFlags
		moltskinURL string
	)
	cmd := &cobra.Command{
		Use:   "moltskin [username]",
		Short: "Give each Moltskin profile its own session",
		Long: `Give each profile in Moltskin its own proxy, session and refresh URL. The
username picks the exits, as in "country-us". Rexy adds the sid, and a ttl of one
hour if there is none.

Run it again after you add profiles, or with another username to change the
proxies it made. Profiles that use a proxy from elsewhere are skipped, and so are
running ones that need a change. Nothing is deleted.

Moltskin must be open. Rexy reads its API token from Moltskin's data folder on
this computer. With --moltskin-url or another data folder, it takes the token
from ` + moltskinTokenEnv + ` or asks for it. Moltskin stores the gateway password
in each proxy.

Moltskin refuses refresh URLs on local and private addresses. With such a
gateway the proxies have none, and "rexy session rotate" changes the exit.`,
		Example: `  rexy session sync moltskin country-us --gateway https://proxy.example.com
  rexy session sync moltskin country-us_de_jp
  rexy session sync moltskin country-de --profile "Shop 1"`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec, err := parseSyncUsername(args)
			if err != nil {
				return err
			}
			token := os.Getenv(moltskinTokenEnv)
			// The local token must not go to another address.
			if !cmd.Flags().Changed("moltskin-url") {
				var localToken string
				if moltskinURL, localToken = moltskin.FindLocal(); token == "" {
					token = localToken
				}
			}
			if token == "" {
				if !isTerminal() {
					return fmt.Errorf("no Moltskin API token found; set %s to the content of api.token in its data folder", moltskinTokenEnv)
				}
				if token, err = promptSecret("Moltskin API token"); err != nil {
					return err
				}
			}

			withLink := moltskin.AcceptsRotationURL(flags.gateway.url)
			app := &moltskin.Client{Client: profilesync.Client{URL: moltskinURL, Token: strings.TrimSpace(token)}}
			report, err := profilesync.Sync(cmd.Context(), app, profilesync.Options{
				Profiles:  flags.profiles,
				SIDPrefix: moltskin.SIDPrefix,
				Settings: func(ctx context.Context, sid string) (profilesync.ProxySettings, error) {
					spec := spec
					spec.SID = sid
					settings, err := flags.gateway.proxySettings(ctx, spec)
					if !withLink {
						settings.RotationURL = ""
					}
					return settings, err
				},
			})
			switch {
			case errors.Is(err, profilesync.ErrUnreachable):
				return fmt.Errorf("can't reach Moltskin at %s; open it first", moltskinURL)
			case errors.Is(err, profilesync.ErrTokenRejected):
				return fmt.Errorf("Moltskin rejected the token; set %s to the content of api.token in its data folder", moltskinTokenEnv)
			case err != nil:
				return errors.New(printable(err.Error()))
			}
			if !withLink {
				fmt.Fprintln(cmd.ErrOrStderr(), "no refresh URLs: Moltskin refuses them for a gateway on a local or private address")
			}
			return printSyncReport(cmd, "Moltskin", report)
		},
	}
	flags.add(cmd)
	cmd.Flags().StringVar(&moltskinURL, "moltskin-url", moltskin.DefaultURL, "URL of Moltskin's API")
	return cmd
}
