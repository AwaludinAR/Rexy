package cli

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/store"
)

const maxListedTarget = 60

func newFlowsCmd() *cobra.Command {
	return newParentCmd("flows", "Inspect and clear captured traffic",
		newFlowsListCmd(),
		newFlowsShowCmd(),
		newFlowsClearCmd(),
	)
}

func newFlowsListCmd() *cobra.Command {
	var (
		filter store.FlowFilter
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List captured flows, newest first",
		Long: `List captured flows, newest first. A flow has to match every filter you pass.

SOURCE is the client's IP address. If several clients share one, give each a
label-<name> in its proxy username and tell them apart by LABEL.`,
		Example: `  rexy flows list --source 192.168.1.20
  rexy flows list --label laptop --host example.com --limit 50`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 {
				return errors.New("--limit must be at least 1")
			}
			if err := normalizeSource(&filter); err != nil {
				return err
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			flows, err := st.FlowSummaries(context.Background(), filter, limit)
			if err != nil {
				return err
			}
			if len(flows) == 0 {
				msg := "no captured flows yet; record some with: rexy serve --capture"
				if filter != (store.FlowFilter{}) {
					msg = "no captured flows match"
				}
				fmt.Fprintln(cmd.ErrOrStderr(), msg)
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tTIME\tSOURCE\tLABEL\tSTATUS\tMETHOD\tTARGET\tPROVIDER\tDURATION\tSENT\tRECEIVED")
			for _, f := range flows {
				fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					f.ID, f.StartedAt.Format(time.DateTime), f.SourceIP, printable(dash(f.Label)),
					dash(statusText(f.Status)), printable(flowMethod(f.Mode, f.Method)),
					printable(shorten(flowTarget(f), maxListedTarget)), f.Provider,
					formatDuration(time.Duration(f.DurationMs)*time.Millisecond),
					formatBytes(f.ReqBytes), formatBytes(f.ResBytes))
			}
			return w.Flush()
		},
	}
	addFlowFilterFlags(cmd, &filter)
	cmd.Flags().IntVar(&limit, "limit", 20, "how many flows to show")
	return cmd
}

func addFlowFilterFlags(cmd *cobra.Command, filter *store.FlowFilter) {
	cmd.Flags().StringVar(&filter.SourceIP, "source", "", "only flows from this client IP")
	cmd.Flags().StringVar(&filter.Label, "label", "", "only flows with this label")
	cmd.Flags().StringVar(&filter.Host, "host", "", "only flows to this host")
}

func normalizeSource(filter *store.FlowFilter) error {
	if filter.SourceIP == "" {
		return nil
	}
	addr, err := netip.ParseAddr(filter.SourceIP)
	if err != nil {
		return fmt.Errorf("invalid --source %q: expected an IP address", filter.SourceIP)
	}
	filter.SourceIP = addr.Unmap().String()
	return nil
}

func flowMethod(mode, method string) string {
	if mode == "tunnel" {
		return "CONNECT"
	}
	return method
}

// flowTarget drops the query, which often contains tokens.
func flowTarget(f store.FlowSummary) string {
	if u, err := url.Parse(f.URL); err == nil && u.Host != "" {
		return u.Host + u.EscapedPath()
	}
	return f.Host + ":" + strconv.Itoa(f.Port)
}

func shorten(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}

func newFlowsClearCmd() *cobra.Command {
	var (
		filter    store.FlowFilter
		olderThan string
		yes       bool
	)
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "Delete captured flows for good",
		Long: `Delete captured flows for good and shrink the database file. With no filters
this deletes all of them. With filters, only flows that match every one are
deleted. Your providers are not affected.`,
		Example: `  rexy flows clear --older-than 7d
  rexy flows clear --source 192.168.1.20 --older-than 12h
  rexy flows clear --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := normalizeSource(&filter); err != nil {
				return err
			}
			if olderThan != "" {
				age, err := parseAge(olderThan)
				if err != nil {
					return err
				}
				filter.StartedBefore = time.Now().Add(-age)
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := context.Background()
			n, err := st.CountFlows(ctx, filter)
			if err != nil {
				return err
			}
			if n == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "nothing to clear")
				return nil
			}
			if !yes {
				if !isTerminal() {
					return fmt.Errorf("this deletes %s; pass --yes to confirm", flowCount(n))
				}
				if err := confirmClear(n); err != nil {
					return err
				}
			}
			deleted, err := st.DeleteFlows(ctx, filter)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s deleted\n", flowCount(deleted))
			if err := st.Compact(ctx); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "the database file did not shrink (%v); stop the gateway and clear again\n", err)
			}
			return nil
		},
	}
	addFlowFilterFlags(cmd, &filter)
	cmd.Flags().StringVar(&olderThan, "older-than", "", "only flows older than this, such as 12h or 7d")
	cmd.Flags().BoolVar(&yes, "yes", false, "delete without asking")
	return cmd
}

func flowCount(n int64) string {
	if n == 1 {
		return "1 captured flow"
	}
	return fmt.Sprintf("%d captured flows", n)
}

func confirmClear(n int64) error {
	confirmed := false
	err := huh.NewConfirm().
		Title(fmt.Sprintf("Delete %s?", flowCount(n))).
		Description("This cannot be undone.").
		Affirmative("Delete").
		Negative("Cancel").
		Value(&confirmed).
		Run()
	if errors.Is(err, huh.ErrUserAborted) || (err == nil && !confirmed) {
		return errors.New("flows clear cancelled")
	}
	return err
}

// parseAge adds whole days to what time.ParseDuration accepts.
func parseAge(s string) (time.Duration, error) {
	age, err := time.ParseDuration(s)
	if strings.HasSuffix(s, "d") {
		var n days
		n, err = parseDays(s)
		age = n.duration()
	}
	if err != nil || age <= 0 {
		return 0, fmt.Errorf("invalid --older-than %q: use a value such as 12h or 7d", s)
	}
	return age, nil
}

type days uint16

func parseDays(s string) (days, error) {
	digits, ok := strings.CutSuffix(s, "d")
	n, err := strconv.ParseUint(digits, 10, 16)
	if !ok || err != nil || n == 0 {
		return 0, errors.New("use a number of days, such as 7d")
	}
	return days(n), nil
}

func (d days) duration() time.Duration { return time.Duration(d) * 24 * time.Hour }

func databaseSize(path string) int64 {
	var total int64
	for _, p := range []string{path, path + "-wal"} {
		if info, err := os.Stat(p); err == nil {
			total += info.Size()
		}
	}
	return total
}

func findFlow(id int64) (store.Flow, error) {
	st, err := openStore()
	if err != nil {
		return store.Flow{}, err
	}
	defer st.Close()
	f, err := st.Flow(context.Background(), id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Flow{}, fmt.Errorf("flow %d not found; see: rexy flows list", id)
	}
	return f, err
}
