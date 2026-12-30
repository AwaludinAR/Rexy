package decodo

import (
	"strconv"
	"strings"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

// Username builds the username Decodo expects from a spec that passed Validate.
func Username(account string, spec grammar.Spec) string {
	tokens := []string{"user", account}
	add := func(key, value string) { tokens = append(tokens, key, value) }
	if spec.Country != "" {
		add("country", spec.Country)
	}
	if spec.Region != "" {
		add("state", spec.Country+"_"+spec.Region)
	}
	if spec.City != "" {
		add("city", spec.City)
	}
	if spec.ASN != 0 {
		add("asn", strconv.FormatUint(uint64(spec.ASN), 10))
	}
	if spec.SID != "" {
		add(sessionKey(spec), spec.SID)
	}
	if spec.TTL > 0 {
		add("sessionduration", strconv.Itoa(minutes(spec.TTL)))
	}
	return strings.Join(tokens, "-")
}

// sessionKey uses the lookalike session for strict: if the exit goes offline,
// Decodo replaces it with a matching one or fails.
func sessionKey(spec grammar.Spec) string {
	if spec.Strict {
		return "session_lookalike"
	}
	return "session"
}

// minutes rounds up so a session never ends before its ttl.
func minutes(ttl time.Duration) int {
	return int((ttl + time.Minute - 1) / time.Minute)
}
