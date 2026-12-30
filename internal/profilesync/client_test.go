package profilesync

import (
	"strings"
	"testing"
)

func TestErrorCode(t *testing.T) {
	long := strings.Repeat("é", 2000)
	for text, want := range map[string]string{
		`{"code": "PROFILE_RUNNING"}`:            "PROFILE_RUNNING",
		`{"error": {"code": "PROXY_NOT_FOUND"}}`: "PROXY_NOT_FOUND",
		`{"error": "plain"}`:                     `{"error": "plain"}`,
		" already exists\n":                      "already exists",
		"":                                       "no reason given",
		long:                                     long[:2*maxReasonLen] + "...",
	} {
		if got := ErrorCode(text); got != want {
			t.Errorf("ErrorCode(%.40q) = %.60q", text, got)
		}
	}
}
