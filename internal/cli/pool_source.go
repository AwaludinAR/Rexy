package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func newPoolSourceCmd() *cobra.Command {
	return newParentCmd("source", "Fill a pool from lists on the web",
		newPoolSourceAddCmd(),
		newPoolSourceListCmd(),
		newPoolSourceRemoveCmd(),
	)
}

func newPoolSourceAddCmd() *cobra.Command {
	protocol := upstream.HTTP
	cmd := &cobra.Command{
		Use:   "add <provider> <url>",
		Short: "Import a list from a URL and keep it up to date",
		Long: `Import a proxy list from a URL and remember it. While rexy serve runs, it fetches
the list again every 3 hours. Proxies that left the list are removed, unless they
still work. Add the same URL again to fetch it now.

The list has the same format as a file for rexy pool import. Addresses on local
networks are always skipped.`,
		Example: `  rexy pool source add free https://example.com/http.txt
  rexy pool source add free https://example.com/socks5.txt --protocol socks5`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := normalizeProtocol(&protocol); err != nil {
				return err
			}
			if !isListURL(args[1]) {
				return errors.New("invalid URL: expected http:// or https://")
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
			list, err := pool.FetchList(ctx, args[1], protocol)
			if err != nil {
				return fmt.Errorf("can't import from %s: %s", printable(pool.SourceHost(args[1])), printable(describeError(err)))
			}
			id, err := st.UpsertSource(ctx, p.Name, args[1], protocol)
			if err != nil {
				return err
			}
			res, err := pool.ImportSource(ctx, st, p.Name, id, list)
			if err != nil {
				return err
			}
			return reportImport(cmd, st, p.Name, list, res)
		},
	}
	cmd.Flags().StringVar(&protocol, "protocol", protocol, protocolFlagHelp)
	return cmd
}

func isListURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func newPoolSourceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list <provider>",
		Short: "List the URLs a pool is filled from",
		Long: `List the URLs a pool is filled from. Only the host is shown, because the rest of
a URL may contain a token.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			sources, err := st.ProviderSources(ctx, p.Name)
			if err != nil {
				return err
			}
			if len(sources) == 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "no sources yet; add one with: rexy pool source add %s <url>\n", p.Name)
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tHOST\tPROTOCOL\tPROXIES\tFETCHED\tLAST ERROR")
			for _, s := range sources {
				fetched := "-"
				if !s.FetchedAt.IsZero() {
					fetched = s.FetchedAt.Format(time.DateTime)
				}
				fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\n", s.ID, printable(pool.SourceHost(s.URL)), s.Protocol, s.Endpoints, fetched, printable(dash(s.FetchError)))
			}
			return w.Flush()
		},
	}
}

func newPoolSourceRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <provider> <id>",
		Aliases: []string{"rm"},
		Short:   "Forget a URL and remove its proxies",
		Example: `  rexy pool source remove free 2`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid source id %q; see: rexy pool source list %s", args[1], args[0])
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
			removed, err := st.RemoveSource(ctx, p.Name, id)
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("source %d not found; see: rexy pool source list %s", id, p.Name)
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "source %d removed with %d proxies\n", id, removed)
			return nil
		},
	}
}
