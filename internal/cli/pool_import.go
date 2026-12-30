package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func newPoolImportCmd() *cobra.Command {
	var (
		opts    pool.ListOptions
		replace bool
	)
	cmd := &cobra.Command{
		Use:   "import <provider> <file>",
		Short: "Add proxies from a list",
		Long: `Add the proxies in a text file to a static provider. Use - to read stdin.

Put one proxy on each line, in any of these forms:

  ip:port
  ip:port:user:password
  socks5://user:password@ip:port

HTTP and SOCKS5 proxies work; SOCKS4 does not. Importing a proxy again keeps its
last check. Rexy only uses proxies that passed a check. While rexy serve runs, it
checks enough of them to have some ready; rexy pool check checks them all.`,
		Example: `  rexy pool import free http.txt
  rexy pool import free socks5.txt --protocol socks5
  rexy pool import free http.txt --replace`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := normalizeProtocol(&opts.Protocol); err != nil {
				return err
			}
			if isListURL(args[1]) {
				return fmt.Errorf("to import from a URL, run: rexy pool source add %s <url>", args[0])
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := context.Background()
			p, err := pooledProvider(ctx, st, args[0])
			if err != nil {
				return err
			}
			var in io.Reader = cmd.InOrStdin()
			if args[1] != "-" {
				f, err := os.Open(args[1])
				if err != nil {
					return err
				}
				defer f.Close()
				in = f
			}
			list, err := pool.ReadList(in, opts)
			if err != nil {
				return fmt.Errorf("read the list: %w", err)
			}
			if len(list.Endpoints) == 0 {
				if skipped := describeSkipped(list); skipped != "" {
					return errors.New("no usable proxies in the list; skipped " + skipped)
				}
				return errors.New("the list is empty")
			}
			res, err := st.ImportEndpoints(ctx, p.Name, list.Endpoints, store.ImportOptions{Replace: replace})
			if err != nil {
				return err
			}
			return reportImport(cmd, st, p.Name, list, res)
		},
	}
	cmd.Flags().StringVar(&opts.Protocol, "protocol", upstream.HTTP, protocolFlagHelp)
	cmd.Flags().BoolVar(&replace, "replace", false, "remove proxies you imported before that are not in this list")
	cmd.Flags().BoolVar(&opts.AllowPrivate, "allow-private", false, "accept addresses on local networks; only for lists you trust")
	return cmd
}

const protocolFlagHelp = "protocol of lines that don't name one: http or socks5"

func normalizeProtocol(protocol *string) error {
	*protocol = strings.ToLower(*protocol)
	if *protocol != upstream.HTTP && *protocol != upstream.SOCKS5 {
		return fmt.Errorf("invalid --protocol %q: use %s or %s", *protocol, upstream.HTTP, upstream.SOCKS5)
	}
	return nil
}

func reportImport(cmd *cobra.Command, st *store.Store, provider string, list pool.List, res store.ImportResult) error {
	read := int64(len(list.Endpoints))
	fmt.Fprintf(cmd.OutOrStdout(), "%d proxies read: %d new, %d already there, %d old ones removed\n", read, res.Added, read-res.Added, res.Removed)
	if skipped := describeSkipped(list); skipped != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "skipped "+skipped)
	}
	counts, err := st.CountEndpoints(context.Background(), provider)
	if err != nil {
		return err
	}
	if counts.Unchecked > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "%d not checked yet; rexy serve checks them as needed, or run: rexy pool check %s\n", counts.Unchecked, provider)
	}
	return nil
}

func describeSkipped(l pool.List) string {
	var parts []string
	for _, s := range []struct {
		n    int
		what string
	}{
		{l.Invalid, "invalid lines"},
		{l.Unsupported, "with an unsupported protocol"},
		{l.Private, "on private or reserved addresses"},
	} {
		if s.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", s.n, s.what))
		}
	}
	return strings.Join(parts, ", ")
}
