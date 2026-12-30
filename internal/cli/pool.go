package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/store"
)

func newPoolCmd() *cobra.Command {
	return newParentCmd("pool", "Import and check the proxies of a static provider",
		newPoolImportCmd(),
		newPoolSourceCmd(),
		newPoolCheckCmd(),
		newPoolListCmd(),
	)
}

// pooledProvider finds a provider that keeps its own list of proxies.
func pooledProvider(ctx context.Context, st *store.Store, name string) (store.Provider, error) {
	name = strings.ToLower(name)
	p, err := st.Provider(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return p, fmt.Errorf("provider %q not found; add it with: rexy provider add %s --adapter static", name, name)
	}
	if err != nil {
		return p, err
	}
	if kind, err := findAdapter(p.Adapter); err != nil {
		return p, err
	} else if !kind.pooled {
		return p, fmt.Errorf("provider %q uses the %s adapter, which has no pool", name, p.Adapter)
	}
	return p, nil
}

func newPoolListCmd() *cobra.Command {
	var (
		all     bool
		country string
		limit   int
	)
	cmd := &cobra.Command{
		Use:   "list <provider>",
		Short: "List the live proxies in a pool, fastest first",
		Example: `  rexy pool list free --country us
  rexy pool list free --all --limit 100`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 {
				return errors.New("--limit must be at least 1")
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
			counts, err := st.CountEndpoints(ctx, p.Name)
			if err != nil {
				return err
			}
			if counts.Total() == 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "the pool is empty; fill it with: rexy pool import %s <file>, or rexy pool source add %s <url>\n", p.Name, p.Name)
				return nil
			}
			query := st.AliveEndpoints
			if all {
				query = st.ProviderEndpoints
			}
			endpoints, err := query(ctx, p.Name)
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			shown := 0
			for _, e := range endpoints {
				if country != "" && !strings.EqualFold(e.Exit.Country, country) {
					continue
				}
				if shown == limit {
					break
				}
				if shown == 0 {
					fmt.Fprintln(w, "PROXY\tSTATUS\tLATENCY\tEXIT IP\tCOUNTRY\tREGION\tCITY\tASN\tCHECKED")
				}
				shown++
				fmt.Fprintln(w, endpointRow(e))
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%d shown; pool: %s\n", shown, describeCounts(counts))
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "include dead and unchecked proxies")
	cmd.Flags().StringVar(&country, "country", "", "only proxies that exit in this country")
	cmd.Flags().IntVar(&limit, "limit", 20, "how many proxies to show")
	return cmd
}

func endpointRow(e store.ProviderEndpoint) string {
	status, latency, checked, asn := "unchecked", "-", "-", "-"
	if !e.CheckedAt.IsZero() {
		status = "dead"
		checked = e.CheckedAt.Format(time.DateTime)
	}
	if e.Alive {
		status = "alive"
		latency = formatDuration(time.Duration(e.LatencyMs) * time.Millisecond)
	}
	if e.Exit.ASN != 0 {
		asn = fmt.Sprint(e.Exit.ASN)
	}
	return strings.Join([]string{
		e.Protocol + "://" + e.Addr, status, latency,
		printable(dash(e.Exit.IP)), printable(dash(e.Exit.Country)),
		printable(dash(e.Exit.Region)), printable(dash(e.Exit.City)), asn, checked,
	}, "\t")
}

func describeCounts(c store.EndpointCounts) string {
	return fmt.Sprintf("%d alive, %d dead, %d unchecked", c.Alive, c.Dead, c.Unchecked)
}
