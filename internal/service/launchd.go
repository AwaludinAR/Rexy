package service

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	launchdLabel     = "io.github.awaludinar.rexy"
	launchdStopDelay = 30 * time.Second
)

type launchd struct {
	plist string
	log   string
}

func (l *launchd) Install(ctx context.Context, c Command) (note string, err error) {
	if err := l.unload(ctx); err != nil {
		return "", err
	}
	if err := writeFile(l.plist, l.plistFile(c)); err != nil {
		return "", err
	}
	// It stays disabled if the user ever turned it off with launchctl.
	if _, err := command(ctx, nil, "launchctl", "enable", target()); err != nil {
		return "", err
	}
	if _, err := command(ctx, nil, "launchctl", "bootstrap", domain(), l.plist); err != nil {
		return "", fmt.Errorf("can't start the service; it needs a user who is logged in on the screen: %w", err)
	}
	return "", nil
}

func (l *launchd) plistFile(c Command) string {
	var args strings.Builder
	for _, a := range append([]string{c.Binary}, c.Args...) {
		args.WriteString("\t\t<string>" + xmlText(a) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
` + args.String() + `	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>REXY_HOME</key>
		<string>` + xmlText(c.Home) + `</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardOutPath</key>
	<string>` + xmlText(l.log) + `</string>
	<key>StandardErrorPath</key>
	<string>` + xmlText(l.log) + `</string>
</dict>
</plist>
`
}

func xmlText(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (l *launchd) Uninstall(ctx context.Context) error {
	if !exists(l.plist) {
		return ErrNotInstalled
	}
	if err := l.unload(ctx); err != nil {
		return err
	}
	return os.Remove(l.plist)
}

// unload waits for the end, because launchctl returns before that and refuses to
// load the service again until then.
func (l *launchd) unload(ctx context.Context) error {
	if !loaded(ctx) {
		return nil
	}
	_, err := command(ctx, nil, "launchctl", "bootout", target())
	for deadline := time.Now().Add(launchdStopDelay); loaded(ctx); time.Sleep(100 * time.Millisecond) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return errors.Join(errors.New("the old service does not stop"), err)
		}
	}
	return nil
}

func loaded(ctx context.Context) bool {
	_, err := command(ctx, nil, "launchctl", "print", target())
	return err == nil
}

func (l *launchd) Restart(ctx context.Context) error {
	if !exists(l.plist) {
		return ErrNotInstalled
	}
	if !loaded(ctx) {
		_, err := command(ctx, nil, "launchctl", "bootstrap", domain(), l.plist)
		return err
	}
	_, err := command(ctx, nil, "launchctl", "kickstart", "-k", target())
	return err
}

func (l *launchd) State(ctx context.Context) (State, error) {
	if !exists(l.plist) {
		return NotInstalled, nil
	}
	out, err := command(ctx, nil, "launchctl", "print", target())
	if err == nil && strings.Contains(out, "\tstate = running\n") {
		return Running, nil
	}
	return Stopped, nil
}

func (l *launchd) LogCommand() string {
	return "tail -f '" + strings.ReplaceAll(l.log, "'", `'\''`) + "'"
}

func (l *launchd) LimitsLog() bool { return false }

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func target() string { return domain() + "/" + launchdLabel }
