package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/store"
)

const providerPasswordEnv = "REXY_PROVIDER_PASSWORD"

func newProviderCmd() *cobra.Command {
	return newParentCmd("provider", "Manage upstream providers",
		newProviderAddCmd(),
		newProviderListCmd(),
		newProviderRemoveCmd(),
		newProviderUseCmd(),
		newProviderTestCmd(),
	)
}

var (
	errNoProviders       = errors.New("no providers configured; run: rexy provider add")
	errNoDefaultProvider = errors.New("no default provider; run: rexy provider use <name>")
)

// effectiveDefault falls back to the only provider when no default is saved.
func effectiveDefault(providers []store.Provider, saved string) string {
	if saved == "" && len(providers) == 1 {
		return providers[0].Name
	}
	return saved
}

func providerError(name string, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("provider %q not found; see: rexy provider list", name)
	}
	return err
}

func openStore() (*store.Store, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	return store.Open(config.DBPath(home))
}

func isProviderName(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func newProviderListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List upstream providers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := context.Background()
			providers, err := st.Providers(ctx)
			if err != nil {
				return err
			}
			if len(providers) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "no providers yet; add one with: rexy provider add")
				return nil
			}
			saved, err := st.DefaultProvider(ctx)
			if err != nil {
				return err
			}
			def := effectiveDefault(providers, saved)
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tADAPTER\tENDPOINT\tACCOUNT\tDEFAULT")
			for _, p := range providers {
				mark := ""
				if p.Name == def {
					mark = "*"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.Name, p.Adapter, dash(p.Endpoint), dash(p.Account), mark)
			}
			return w.Flush()
		},
	}
}

func newProviderRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <name>",
		Aliases: []string{"rm"},
		Short:   "Remove an upstream provider",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			name := strings.ToLower(args[0])
			ctx := context.Background()
			if err := st.RemoveProvider(ctx, name); err != nil {
				return providerError(name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "provider %q removed\n", name)
			providers, err := st.Providers(ctx)
			if err != nil {
				return err
			}
			saved, err := st.DefaultProvider(ctx)
			if err != nil {
				return err
			}
			if len(providers) > 0 && effectiveDefault(providers, saved) == "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "no default provider now; pick one with: rexy provider use <name>")
			}
			return nil
		},
	}
}

func newProviderUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <name>",
		Short: "Set the default provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			name := strings.ToLower(args[0])
			if err := st.SetDefaultProvider(context.Background(), name); err != nil {
				return providerError(name, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "default provider: %s\n", name)
			return nil
		},
	}
}
