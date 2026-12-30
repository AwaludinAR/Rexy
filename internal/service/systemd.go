package service

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	systemdUnit      = "rexy.service"
	userManagerDelay = 10 * time.Second
)

type systemd struct {
	unit string
}

func (s *systemd) Install(ctx context.Context, c Command) (note string, err error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	// Without lingering, systemd stops the services of a user who logs out and
	// starts none at boot.
	if _, err := command(ctx, nil, "loginctl", "--no-ask-password", "enable-linger", u.Username); err != nil && !exists("/var/lib/systemd/linger/"+u.Username) {
		note = "the gateway stops when you log out; to keep it running, an administrator can run: loginctl enable-linger " + u.Username
	}
	if err := writeFile(s.unit, unitFile(c)); err != nil {
		return "", err
	}
	waitForUserManager(ctx)
	// With the full path it also works if XDG_CONFIG_HOME is set in the shell
	// and unknown to systemd.
	for _, args := range [][]string{{"enable", s.unit}, {"daemon-reload"}, {"restart", systemdUnit}} {
		if _, err := systemctl(ctx, args...); err != nil {
			return "", err
		}
	}
	return note, nil
}

func unitFile(c Command) string {
	exec := []string{systemdQuote(c.Binary)}
	for _, a := range c.Args {
		exec = append(exec, systemdQuote(a))
	}
	return `[Unit]
Description=Rexy proxy gateway
StartLimitIntervalSec=0

[Service]
Environment=` + systemdQuote("REXY_HOME="+c.Home) + `
ExecStart=` + strings.Join(exec, " ") + `
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`
}

// systemdQuote also escapes %, which starts a specifier in unit files.
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s) + `"`
}

func (s *systemd) Uninstall(ctx context.Context) error {
	if !exists(s.unit) {
		return ErrNotInstalled
	}
	if _, err := systemctl(ctx, "disable", "--now", systemdUnit); err != nil {
		return err
	}
	if err := os.Remove(s.unit); err != nil {
		return err
	}
	_, err := systemctl(ctx, "daemon-reload")
	return err
}

func (s *systemd) Restart(ctx context.Context) error {
	if !exists(s.unit) {
		return ErrNotInstalled
	}
	_, err := systemctl(ctx, "restart", systemdUnit)
	return err
}

func (s *systemd) State(ctx context.Context) (State, error) {
	if !exists(s.unit) {
		return NotInstalled, nil
	}
	// It fails for every state other than active, and still prints the state.
	switch out, err := systemctl(ctx, "is-active", systemdUnit); out {
	case "active":
		return Running, nil
	case "inactive", "failed", "activating", "deactivating", "reloading":
		return Stopped, nil
	default:
		return "", err
	}
}

func (s *systemd) LogCommand() string { return "journalctl --user -u rexy -f" }

func (s *systemd) LimitsLog() bool { return true }

func systemctl(ctx context.Context, args ...string) (string, error) {
	// A shell from su has no such variable, although the directory is there.
	out, err := command(ctx, []string{"XDG_RUNTIME_DIR=" + runtimeDir()}, "systemctl", append([]string{"--user"}, args...)...)
	if err != nil && strings.Contains(out, "connect to") {
		return out, fmt.Errorf("can't reach the systemd of this user; log in as the user directly: %s", out)
	}
	return out, err
}

func runtimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// waitForUserManager gives systemd time to start the manager of a user who has
// just started to linger.
func waitForUserManager(ctx context.Context) {
	deadline := time.Now().Add(userManagerDelay)
	for !exists(filepath.Join(runtimeDir(), "systemd", "private")) && time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
	}
}
