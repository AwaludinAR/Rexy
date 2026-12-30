package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"

	"github.com/AwaludinAR/rexy/internal/update"
)

// disableUpdateEnv is set in the container image, where an update would be lost
// with the container.
const disableUpdateEnv = "REXY_DISABLE_UPDATE"

func newUpdateCmd() *cobra.Command {
	var checkOnly bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update rexy to the latest release",
		Long: `Replace this rexy with the latest release from GitHub. The download is checked
against the checksum of the release.

The gateway of "rexy service" is restarted, which closes its open connections. One
that runs in a terminal keeps the old version until you restart it. Rexy only looks
for updates when you run this command.`,
		Example: `  rexy update
  rexy update --check`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			binary, err := os.Executable()
			if err != nil {
				return err
			}
			// Replacing a link would leave the real file as it is.
			if binary, err = filepath.EvalSymlinks(binary); err != nil {
				return err
			}
			u := updater{source: update.GitHub, current: buildVersion(), binary: binary}
			if checkOnly {
				return u.check(cmd)
			}
			return u.update(cmd)
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "only say whether there is a newer version")
	return cmd
}

type updater struct {
	source  update.Source
	current string
	binary  string
}

func (u updater) check(cmd *cobra.Command) error {
	latest, err := u.latest(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	switch {
	case !isRelease(u.current):
		fmt.Fprintf(out, "the latest release is %s; this rexy was built from source (%s)\n", latest.Version, u.current)
	case semver.Compare(latest.Version, u.current) > 0:
		fmt.Fprintf(out, "rexy %s is available, you have %s\n", latest.Version, u.current)
	default:
		fmt.Fprintf(out, "rexy %s is up to date\n", u.current)
	}
	return nil
}

func (u updater) update(cmd *cobra.Command) error {
	if os.Getenv(disableUpdateEnv) != "" {
		return errors.New("this rexy can't update itself; pull a newer container image instead")
	}
	if !isRelease(u.current) {
		return fmt.Errorf("this rexy was built from source (%s); update it the way you built it, or install a release", u.current)
	}
	latest, err := u.latest(cmd)
	if err != nil {
		return err
	}
	if semver.Compare(latest.Version, u.current) <= 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "rexy %s is up to date\n", u.current)
		return nil
	}
	if err := update.CanReplace(u.binary); err != nil {
		return u.describe(err)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "downloading rexy %s\n", latest.Version)
	if err := u.source.Install(cmd.Context(), latest, u.binary); err != nil {
		return u.describe(err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "updated rexy from %s to %s\n", u.current, latest.Version)
	restarted, err := restartRunningService(cmd.Context())
	if err != nil {
		return fmt.Errorf("rexy was updated, but the service was not restarted: %w", err)
	}
	if restarted {
		fmt.Fprintln(cmd.OutOrStdout(), "restarted the service")
	} else {
		fmt.Fprintln(cmd.ErrOrStderr(), "if a gateway is running, restart it to use the new version")
	}
	return nil
}

func (u updater) latest(cmd *cobra.Command) (update.Release, error) {
	latest, err := u.source.Latest(cmd.Context())
	if err != nil {
		return latest, fmt.Errorf("can't look up the latest release: %w", err)
	}
	return latest, nil
}

func (u updater) describe(err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if runtime.GOOS == "windows" {
		return fmt.Errorf("can't replace %s; stop every running rexy, or use an administrator terminal", u.binary)
	}
	return fmt.Errorf("can't replace %s; try again with sudo", u.binary)
}

// isRelease is false for a build between two tags, which Go gives a version such
// as v0.3.1-0.20260102150405-abcdef123456.
func isRelease(version string) bool {
	return semver.IsValid(version) && semver.Prerelease(version) == "" && semver.Build(version) == ""
}
