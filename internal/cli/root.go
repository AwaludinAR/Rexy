package cli

import (
	"errors"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

// buildVersion reads the version that Go takes from the git tag.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func Execute() error {
	return NewRoot().Execute()
}

// newParentCmd makes an unknown subcommand an error. Cobra would print the help
// and exit 0.
func newParentCmd(use, short string, children ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  requireSubcommand,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },

		SuggestionsMinimumDistance: 2,
	}
	cmd.AddCommand(children...)
	return cmd
}

func requireSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
		msg += "; did you mean: " + strings.Join(s, ", ") + "?"
	}
	return errors.New(msg)
}

func NewRoot() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rexy",
		Short: "Self-hosted proxy router: one local endpoint for all your proxies",
		Example: `  rexy provider add    # save a provider, step by step
  rexy serve           # start the gateway
  rexy connect         # or point this computer's browsers at a provider`,
		Version:       buildVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(newServeCmd(), newConnectCmd(), newDisconnectCmd(), newSystemProxyHelperCmd(), newServiceCmd(), newProviderCmd(), newPoolCmd(), newSessionCmd(), newFlowsCmd(), newUpdateCmd())
	return cmd
}
