//go:build darwin || linux

package sysproxy

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type runFunc func(name string, args ...string) (string, error)

// runCommand uses its own process group, or ctrl+c in the terminal would also
// stop the command that restores the settings.
func runCommand(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(text))
	}
	return text, nil
}
