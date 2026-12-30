package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/store"
)

func newPoolCheckCmd() *cobra.Command {
	checker := pool.NewChecker()
	cmd := &cobra.Command{
		Use:   "check <provider>",
		Short: "Find out which proxies in a pool work",
		Long: `Connect through every proxy in the pool to ip-info.com over HTTPS. A proxy passes
if the answer arrives and the certificate is valid. The answer also tells rexy
where the proxy exits, which is what country, region, city and asn match.

Rexy checks the proxies it hasn't looked at for longest first. Press ctrl+c to
stop; what was checked so far is saved, and the next check continues from there.
A running rexy serve uses the new results right away.`,
		Example: `  rexy pool check free
  rexy pool check free --concurrency 300 --timeout 5s`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if checker.Concurrency < 1 {
				return errors.New("--concurrency must be at least 1")
			}
			if checker.Timeout <= 0 {
				return errors.New("--timeout must be more than 0")
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			p, err := pooledProvider(ctx, st, args[0])
			if err != nil {
				return err
			}
			endpoints, err := st.ProviderEndpoints(ctx, p.Name)
			if err != nil {
				return err
			}
			if len(endpoints) == 0 {
				return fmt.Errorf("the pool is empty; fill it with: rexy pool import %s <file>", p.Name)
			}
			// Without this, being offline would mark the whole pool dead.
			if err := checker.Reachable(ctx); err != nil {
				return fmt.Errorf("can't reach ip-info.com without a proxy, so nothing was checked: %s", printable(describeError(err)))
			}

			var done, alive int
			progress := term.IsTerminal(int(os.Stderr.Fd()))
			err = checker.Run(ctx, endpoints, func(checked []store.ProviderEndpoint) error {
				// ctx may already be cancelled, and these results still count.
				if err := st.SaveEndpointChecks(context.Background(), checked); err != nil {
					return err
				}
				done += len(checked)
				for _, e := range checked {
					if e.Alive {
						alive++
					}
				}
				if progress {
					fmt.Fprintf(cmd.ErrOrStderr(), "\rchecked %d of %d, %d alive", done, len(endpoints), alive)
				}
				return nil
			})
			if progress && done > 0 {
				fmt.Fprintln(cmd.ErrOrStderr())
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			counts, countErr := st.CountEndpoints(context.Background(), p.Name)
			if countErr != nil {
				return countErr
			}
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "stopped after %d of %d; run the same command to continue\n", done, len(endpoints))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pool %q: %s\n", p.Name, describeCounts(counts))
			return nil
		},
	}
	cmd.Flags().IntVar(&checker.Concurrency, "concurrency", checker.Concurrency, "how many proxies to check at once")
	cmd.Flags().DurationVar(&checker.Timeout, "timeout", checker.Timeout, "how long one proxy may take")
	return cmd
}
