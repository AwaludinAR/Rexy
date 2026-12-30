package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/adapter/static"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

const defaultCheckTarget = "example.com:443"

func newProviderTestCmd() *cobra.Command {
	var target string
	cmd := &cobra.Command{
		Use:   "test [name]",
		Short: "Check that a provider accepts connections",
		Long: `Open one tunnel through a provider, then close it. This checks the endpoint and
the login, and that the provider agrees to connect to the target. No data is
sent to the target. If you give no name, rexy tests the default provider.`,
		Example: `  rexy provider test
  rexy provider test main --target example.org:443`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if host, port, err := net.SplitHostPort(target); err != nil || host == "" || port == "" {
				return fmt.Errorf("invalid --target %q: expected host:port", target)
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := context.Background()
			name := ""
			if len(args) == 1 {
				name = strings.ToLower(args[0])
			}
			p, err := namedOrDefaultProvider(ctx, st, name)
			if err != nil {
				return err
			}
			elapsed, err := checkProvider(ctx, st, p, grammar.Spec{}, target)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "provider %q works: reached %s in %s\n", p.Name, target, formatDuration(elapsed))
			return nil
		},
	}
	cmd.Flags().StringVar(&target, "target", defaultCheckTarget, "host:port to reach through the provider")
	return cmd
}

func namedOrDefaultProvider(ctx context.Context, st *store.Store, name string) (store.Provider, error) {
	if name == "" {
		providers, err := st.Providers(ctx)
		if err != nil {
			return store.Provider{}, err
		}
		if len(providers) == 0 {
			return store.Provider{}, errNoProviders
		}
		saved, err := st.DefaultProvider(ctx)
		if err != nil {
			return store.Provider{}, err
		}
		if name = effectiveDefault(providers, saved); name == "" {
			return store.Provider{}, errNoDefaultProvider
		}
	}
	p, err := st.Provider(ctx, name)
	return p, providerError(name, err)
}

// localLabel is the label of a client on this machine.
func localLabel(spec grammar.Spec, salt []byte) string {
	if spec.Label != "" {
		return spec.Label
	}
	return grammar.DeriveLabel(salt, "127.0.0.1")
}

func checkProvider(ctx context.Context, st *store.Store, p store.Provider, spec grammar.Spec, target string) (time.Duration, error) {
	dialer, err := newDialer(st, p)
	if err != nil {
		return 0, err
	}
	home, err := config.Home()
	if err != nil {
		return 0, err
	}
	salt, err := config.LoadOrCreateSalt(config.SaltPath(home))
	if err != nil {
		return 0, err
	}
	started := time.Now()
	conn, err := dialer.Dial(ctx, target, spec.PickCountry(), localLabel(spec, salt))
	if errors.Is(err, upstream.ErrAuthRejected) {
		return 0, fmt.Errorf("provider %q rejected the login; fix the account or password with: rexy provider add %s", p.Name, p.Name)
	}
	if errors.Is(err, static.ErrNoMatch) {
		return 0, fmt.Errorf("provider %q has no live proxies; run: rexy pool check %s", p.Name, p.Name)
	}
	if err != nil {
		return 0, fmt.Errorf("provider %q failed: %s", p.Name, printable(describeError(err)))
	}
	elapsed := time.Since(started)
	return elapsed, conn.Close()
}
