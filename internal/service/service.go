// Package service keeps the gateway running in the background as a service of
// the current user.
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	ErrUnsupported  = errors.New("a service needs macOS, or Linux with systemd; use rexy serve here")
	ErrNotInstalled = errors.New("the service is not installed")
)

type State string

const (
	NotInstalled State = "not installed"
	Stopped      State = "not running"
	Running      State = "running"
)

// Command is what the service runs. All its settings are in the data directory.
type Command struct {
	Binary string
	Args   []string
	// Home is the data directory.
	Home string
}

type Service interface {
	// Install also replaces and restarts an installed service. The note tells
	// the user what is left to do, if anything.
	Install(ctx context.Context, c Command) (note string, err error)
	Uninstall(ctx context.Context) error
	Restart(ctx context.Context) error
	State(ctx context.Context) (State, error)
	// LogCommand is a shell command that follows the log.
	LogCommand() string
	// LimitsLog reports whether old log lines are removed at some point.
	LimitsLog() bool
}

// New finds the service manager of this computer. home is the data directory.
func New(home string) (Service, error) {
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch runtime.GOOS {
	case "darwin":
		if os.Geteuid() == 0 {
			return nil, errors.New("run this without sudo; the service belongs to your own user")
		}
		return &launchd{plist: filepath.Join(user, "Library", "LaunchAgents", launchdLabel+".plist"), log: filepath.Join(home, "service.log")}, nil
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			return nil, ErrUnsupported
		}
		dir := os.Getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(user, ".config")
		}
		return &systemd{unit: filepath.Join(dir, "systemd", "user", systemdUnit)}, nil
	}
	return nil, ErrUnsupported
}

func command(ctx context.Context, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("%s %s: %s", name, args[0], text)
	}
	return text, nil
}

func writeFile(path string, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
