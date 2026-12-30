package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/store"
)

func newProviderAddCmd() *cobra.Command {
	var (
		in            providerInput
		passwordStdin bool
	)
	cmd := &cobra.Command{
		Use:   "add [name]",
		Short: "Add or update an upstream provider",
		Long: `Add a provider, or change one you already have.

In a terminal, rexy asks for anything you leave out. When you change a provider,
the values you leave out stay as they are, but a new account needs its password.
The first provider you add becomes the default.

With the rexy adapter, the endpoint is the URL of another rexy and the password is
the one its clients must send. The account is a provider over there; without one,
that rexy uses its default.`,
		Example: `  rexy provider add
  rexy provider add main
  rexy provider add main --endpoint proxy.example.net:443
  printf %s "$SECRET" | rexy provider add main --adapter decodo \
    --account acme --password-stdin
  rexy provider add free --adapter static
  rexy provider add home --adapter rexy --endpoint https://proxy.example.com`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				in.Name = strings.ToLower(strings.TrimSpace(args[0]))
				if !isProviderName(in.Name) {
					return normalizeProviderInput(&in)
				}
			}
			if passwordStdin {
				password, err := readPassword(cmd.InOrStdin())
				if err != nil {
					return err
				}
				in.Password = password
			}
			if in.Password == "" {
				in.Password = os.Getenv(providerPasswordEnv)
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			return addProvider(context.Background(), cmd.OutOrStdout(), st, in)
		},
	}
	cmd.Flags().StringVar(&in.Adapter, "adapter", "", "provider adapter: "+strings.Join(adapterNames(), ", ")+" (default "+adapterKinds[0].name+")")
	cmd.Flags().StringVar(&in.Account, "account", "", "provider account name, or a provider on the other rexy")
	cmd.Flags().StringVar(&in.Endpoint, "endpoint", "", "provider host:port, or a URL for the rexy adapter (default depends on the adapter)")
	cmd.Flags().StringVar(&in.Password, "password", "", "provider password; other processes can see it, so prefer --password-stdin or "+providerPasswordEnv)
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read the provider password from stdin")
	cmd.MarkFlagsMutuallyExclusive("password", "password-stdin")
	return cmd
}

func readPassword(r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	password := strings.TrimRight(string(b), "\r\n")
	if password == "" {
		return "", errors.New("no password on stdin")
	}
	return password, nil
}

func addProvider(ctx context.Context, out io.Writer, st *store.Store, in providerInput) error {
	stored, err := findProvider(ctx, st, in.Name)
	if err != nil {
		return err
	}
	nothingGiven := in == providerInput{Name: in.Name}
	in.inherit(stored)
	if !nothingGiven {
		in.inheritPassword(stored)
	}

	missing := in.missing()
	// Without a password a gateway may refuse everyone, so ask when someone can answer.
	askPassword := in.remote() && stored == nil && in.Password == "" && isTerminal()
	if len(missing) > 0 || askPassword {
		if !isTerminal() {
			if stored != nil && nothingGiven {
				return fmt.Errorf("provider %q already exists; pass the values you want to change", in.Name)
			}
			return errors.New("missing " + strings.Join(missing, ", ") + "; add what is missing, or run this in a terminal")
		}
		nameTaken := func(name string) (bool, error) {
			p, err := findProvider(ctx, st, name)
			return p != nil, err
		}
		if err := runProviderForm(&in, stored, nameTaken); err != nil {
			return err
		}
	}
	if err := normalizeProviderInput(&in); err != nil {
		return err
	}

	if err := st.UpsertProvider(ctx, in.provider()); err != nil {
		return err
	}
	if stored != nil {
		fmt.Fprintf(out, "provider %q %s\n", in.Name, describeUpdate(*stored, in))
		return nil
	}
	if in.pooled() {
		defer fmt.Fprintf(out, "next, add proxies with: rexy pool import %s <file>, or rexy pool source add %s <url>\n", in.Name, in.Name)
	}
	becameDefault, err := setFirstDefault(ctx, st, in.Name)
	if err != nil {
		return err
	}
	if becameDefault {
		fmt.Fprintf(out, "provider %q added and set as default\n", in.Name)
		return nil
	}
	fmt.Fprintf(out, "provider %q added\n", in.Name)
	return nil
}

// setFirstDefault makes name the default only if none is saved yet.
func setFirstDefault(ctx context.Context, st *store.Store, name string) (bool, error) {
	saved, err := st.DefaultProvider(ctx)
	if err != nil || saved != "" {
		return false, err
	}
	return true, st.SetDefaultProvider(ctx, name)
}

// findProvider returns nil if the name is not taken.
func findProvider(ctx context.Context, st *store.Store, name string) (*store.Provider, error) {
	p, err := st.Provider(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

const providerUnchanged = "unchanged"

func describeUpdate(old store.Provider, in providerInput) string {
	var changed []string
	for _, f := range []struct{ name, before, after string }{
		{"adapter", old.Adapter, in.Adapter},
		{"endpoint", old.Endpoint, in.Endpoint},
		{"account", old.Account, in.Account},
		{"password", old.Password, in.Password},
	} {
		if f.before != f.after {
			changed = append(changed, f.name)
		}
	}
	if len(changed) == 0 {
		return providerUnchanged
	}
	return "updated: " + strings.Join(changed, ", ")
}
