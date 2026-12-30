package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/store"
)

func TestFlowsCommands(t *testing.T) {
	st := testStore(t)
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	if err := st.InsertFlows(context.Background(), []store.Flow{
		{StartedAt: old, EndedAt: old, SourceIP: "10.0.0.1", Label: "laptop", Provider: "main", Mode: "plain",
			Host: "a.test", Port: 80, Method: "GET", URL: "http://a.test/path?token=secret", Status: 200,
			ReqHeaders: `{"X-Test":["yes"]}`, ResBody: []byte("line\x1b[2J\n")},
		{StartedAt: now, EndedAt: now, SourceIP: "10.0.0.1", Provider: "main", Mode: "tunnel", Host: "b.test", Port: 443},
		{StartedAt: old, EndedAt: old, SourceIP: "10.0.0.2", Provider: "main", Mode: "plain", Host: "c.test", Port: 80,
			ResBody: []byte{0xff, 0x00}},
	}); err != nil {
		t.Fatal(err)
	}

	out, _, err := run(t, "", "flows", "list", "--source", "::ffff:10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.test/path") || !strings.Contains(out, "b.test:443") || strings.Contains(out, "c.test") || strings.Contains(out, "secret") {
		t.Fatalf("list = %s", out)
	}

	out, _, err = run(t, "", "flows", "show", "1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "token=secret") || !strings.Contains(out, "X-Test: yes") || strings.Contains(out, "\x1b") {
		t.Fatalf("show = %q", out)
	}
	mustRun(t, "[binary body, 2B", "flows", "show", "3")
	mustRun(t, "\xff\x00", "flows", "show", "3", "--body", "response")

	if _, _, err := run(t, "", "flows", "clear", "--source", "nope"); err == nil {
		t.Fatal("clear accepted an invalid source")
	}
	mustRun(t, "1 captured flow deleted", "flows", "clear", "--source", "10.0.0.1", "--older-than", "1d", "--yes")
	mustRun(t, "b.test", "flows", "list")
	mustRun(t, "c.test", "flows", "list")
	mustRun(t, "2 captured flows deleted", "flows", "clear", "--yes")
	mustRun(t, "nothing to clear", "flows", "clear")
}

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 168 * time.Hour, "12h": 12 * time.Hour, "0d": 0, "-1h": 0, "d": 0, "x": 0} {
		got, err := parseAge(in)
		if got != want || (err == nil) != (want > 0) {
			t.Errorf("parseAge(%q) = %v, %v", in, got, err)
		}
	}
}

func TestIsTextToleratesCutRune(t *testing.T) {
	cut := []byte("abc\xe2\x82")
	if !isText(cut, true) || isText(cut, false) {
		t.Fatal("a rune cut by truncation must be tolerated only when truncated")
	}
}
