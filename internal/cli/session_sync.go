package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/profilesync"
	"github.com/AwaludinAR/rexy/pkg/adapter/rexy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
)

const syncTTL = time.Hour

func newSessionSyncCmd() *cobra.Command {
	return newParentCmd("sync", "Give each profile in another app its own session", newSessionSyncDonutCmd(), newSessionSyncMoltskinCmd())
}

type syncFlags struct {
	gateway  gatewayFlags
	profiles []string
}

func (f *syncFlags) add(cmd *cobra.Command) {
	f.gateway.add(cmd)
	cmd.Flags().StringArrayVar(&f.profiles, "profile", nil, "name or id of a profile to sync instead of all; can be repeated")
}

// parseSyncUsername takes the optional username of a sync command.
func parseSyncUsername(args []string) (grammar.Spec, error) {
	var spec grammar.Spec
	if len(args) == 1 {
		var err error
		if spec, err = grammar.Parse(args[0]); err != nil {
			return spec, errors.New(describeError(err))
		}
	}
	if spec.SID != "" {
		return spec, errors.New("leave out the sid; each profile gets its own")
	}
	if spec.TTL == 0 {
		spec.TTL = syncTTL
	}
	return spec, nil
}

func (g *gatewayFlags) proxySettings(ctx context.Context, spec grammar.Spec) (profilesync.ProxySettings, error) {
	link, err := g.sessionLink(ctx, spec.String())
	if err != nil {
		return profilesync.ProxySettings{}, err
	}
	endpoint, err := rexy.ParseEndpoint(g.url)
	if err != nil {
		return profilesync.ProxySettings{}, err
	}
	host, portText, err := net.SplitHostPort(endpoint.Addr)
	if err != nil {
		return profilesync.ProxySettings{}, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return profilesync.ProxySettings{}, fmt.Errorf("invalid --gateway port %q", portText)
	}
	password := g.password
	if password == "" {
		// Some clients drop a login that has no password.
		password = "x"
	}
	return profilesync.ProxySettings{
		Protocol:    endpoint.Protocol,
		Host:        host,
		Port:        uint16(port),
		Username:    spec.String(),
		Password:    password,
		RotationURL: link,
	}, nil
}

func printSyncReport(cmd *cobra.Command, appName string, report profilesync.Report) error {
	if len(report.Results) == 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), appName+" has no profiles yet")
	} else {
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "PROFILE\tSTATUS\tDETAIL")
		for _, r := range report.Results {
			detail := r.Reason
			if detail == "" {
				detail = "sid-" + r.SID
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", printable(r.Profile), r.Status, printable(detail))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(report.Unused) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "proxies whose profile is gone: %s; delete them in %s if you no longer need them\n",
			printable(strings.Join(report.Unused, ", ")), appName)
	}
	failed := 0
	for _, r := range report.Results {
		if r.Status == profilesync.Failed {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d profiles failed", failed, len(report.Results))
	}
	return nil
}
