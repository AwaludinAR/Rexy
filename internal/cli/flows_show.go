package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/store"
)

func newFlowsShowCmd() *cobra.Command {
	var body string
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show one captured flow in full",
		Long: `Show one captured flow in full, including credentials in its URL, headers and
bodies. Binary bodies are left out; --body writes one exactly as captured.`,
		Example: `  rexy flows show 42
  rexy flows show 42 --body response > response.bin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid flow id %q; see: rexy flows list", args[0])
			}
			if body != "" && body != "request" && body != "response" {
				return fmt.Errorf("invalid --body %q: use request or response", body)
			}
			f, err := findFlow(id)
			if err != nil {
				return err
			}
			switch body {
			case "request":
				_, err = cmd.OutOrStdout().Write(f.ReqBody)
			case "response":
				_, err = cmd.OutOrStdout().Write(f.ResBody)
			default:
				err = printFlow(cmd.OutOrStdout(), f)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "write only the raw request or response body")
	return cmd
}

func printFlow(w io.Writer, f store.Flow) error {
	var b strings.Builder
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%-11s %s\n", name, printable(value))
		}
	}
	field("id", strconv.FormatInt(f.ID, 10))
	field("time", f.StartedAt.Format(time.DateTime))
	field("duration", formatDuration(time.Duration(f.DurationMs)*time.Millisecond))
	field("source", f.SourceIP)
	field("label", f.Label)
	field("provider", f.Provider)
	field("target", f.Host+":"+strconv.Itoa(f.Port))
	field("request", strings.TrimSpace(flowMethod(f.Mode, f.Method)+" "+f.URL))
	field("status", statusText(f.Status))
	field("sent", formatBytes(f.ReqBytes))
	field("received", formatBytes(f.ResBytes))
	field("sni", f.SNI)
	field("alpn", f.ALPN)
	field("tls", f.TLSVersion)
	field("cipher", f.Cipher)
	field("ja3", f.JA3)
	field("ja3 hash", f.JA3Hash)
	if f.Mode != "tunnel" {
		if err := printMessage(&b, "request", f.ReqHeaders, f.ReqBody, f.ReqTruncated); err != nil {
			return err
		}
		if err := printMessage(&b, "response", f.ResHeaders, f.ResBody, f.ResTruncated); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func printMessage(b *strings.Builder, name, headersJSON string, body []byte, truncated bool) error {
	fmt.Fprintf(b, "\n--- %s ---\n", name)
	if headersJSON != "" {
		var headers http.Header
		if err := json.Unmarshal([]byte(headersJSON), &headers); err != nil {
			return fmt.Errorf("read %s headers: %w", name, err)
		}
		for _, key := range slices.Sorted(maps.Keys(headers)) {
			for _, value := range headers[key] {
				fmt.Fprintf(b, "%s: %s\n", printable(key), printable(value))
			}
		}
	}
	if len(body) == 0 {
		return nil
	}
	b.WriteString("\n")
	if isText(body, truncated) {
		b.WriteString(strings.TrimRight(printableLines(string(body)), "\n") + "\n")
	} else {
		fmt.Fprintf(b, "[binary body, %s; write it with --body %s]\n", formatBytes(int64(len(body))), name)
	}
	if truncated {
		fmt.Fprintf(b, "[cut at %s when captured]\n", formatBytes(int64(len(body))))
	}
	return nil
}

// isText accepts a truncated body that ends in the middle of a character.
func isText(body []byte, truncated bool) bool {
	if truncated {
		for i := 1; i < utf8.UTFMax && i < len(body); i++ {
			if utf8.RuneStart(body[len(body)-i]) {
				if !utf8.FullRune(body[len(body)-i:]) {
					body = body[:len(body)-i]
				}
				break
			}
		}
	}
	return utf8.Valid(body) && !slices.Contains(body, 0)
}

func printableLines(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		if r == '\r' {
			return -1
		}
		return '?'
	}, s)
}
