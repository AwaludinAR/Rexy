package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"

	"github.com/AwaludinAR/rexy/internal/proxy"
)

type accessLog struct {
	mu                 sync.Mutex
	w                  io.Writer
	ok, client, server lipgloss.Style
}

func newAccessLog(w io.Writer) *accessLog {
	r := lipgloss.NewRenderer(w)
	color := func(c string) lipgloss.Style { return r.NewStyle().Foreground(lipgloss.Color(c)) }
	return &accessLog{w: w, ok: color("2"), client: color("3"), server: color("1")}
}

func (l *accessLog) write(a proxy.Access) {
	style := l.ok
	switch {
	case a.Status >= 500 || a.Status == 0:
		style = l.server
	case a.Status >= 400:
		style = l.client
	}
	outcome := "↑" + formatBytes(a.BytesUp) + " ↓" + formatBytes(a.BytesDown)
	if a.Err != nil {
		outcome = describeError(a.Err)
	}
	line := fmt.Sprintf("%s  %s  %-7s  %-32s  %-10s  %6s  %s\n",
		a.StartedAt.Format(time.TimeOnly),
		style.Render(fmt.Sprintf("%3s", dash(statusText(a.Status)))),
		printable(a.Method),
		printable(dash(a.Target)),
		printable(dash(a.Provider)),
		formatDuration(a.Duration),
		printable(outcome),
	)
	l.print(line)
}

func (l *accessLog) print(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	io.WriteString(l.w, s)
}

// note adds a line that is not about a request.
func (l *accessLog) note(message string, warning bool) {
	style := l.ok
	if warning {
		style = l.client
	}
	line := fmt.Sprintf("%s  %s  %s\n", time.Now().Format(time.TimeOnly), style.Render("  -"), printable(message))
	l.print(line)
}

func statusText(code int) string {
	if code == 0 {
		return ""
	}
	return strconv.Itoa(code)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// printable stops text from a client or upstream from sending escape codes to
// the terminal or faking extra log lines.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

func describeError(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &dnsErr):
		return "cannot resolve " + dnsErr.Name
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout: " + trimPackage(err)
	default:
		return trimPackage(err)
	}
}

func trimPackage(err error) string {
	return strings.TrimPrefix(strings.TrimPrefix(err.Error(), "upstream: "), "grammar: ")
}

func formatDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	case d < time.Minute:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	default:
		return d.Round(time.Second).String()
	}
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + "B"
	}
	value, suffix := float64(n)/unit, 0
	for value >= unit && suffix < 3 {
		value /= unit
		suffix++
	}
	return strconv.FormatFloat(value, 'f', 1, 64) + []string{"KB", "MB", "GB", "TB"}[suffix]
}
