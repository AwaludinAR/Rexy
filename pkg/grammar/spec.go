package grammar

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// OS is the operating system wanted at the exit, in lowercase.
type OS string

// Network is the type of network wanted at the exit, in lowercase.
type Network string

// Spec is a parsed proxy username. Parsing checks only the syntax; each adapter
// decides what the values mean.
type Spec struct {
	Provider string
	// Country is one code, or several joined by underscores to pick from.
	// Adapters only get one.
	Country string
	Region  string
	City    string
	ASN     uint32
	OS      OS
	Network Network
	Strict  bool
	SID     string
	TTL     time.Duration
	Label   string
}

// IsZero reports whether the username asked for nothing in particular.
func (s Spec) IsZero() bool {
	return s == (Spec{})
}

// Error says which part of a username was rejected and why.
type Error struct {
	Field   string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("grammar: %s: %s", e.Field, e.Message)
}

func invalid(field, format string, args ...any) error {
	return &Error{Field: field, Message: fmt.Sprintf(format, args...)}
}

func isLowerAlpha(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

func isSlug(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func isAlphaNumUnderscore(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func digits(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 32)
	return n, err == nil
}

const (
	maxProviderLen = 32
	maxSIDLen      = 64
	maxLabelLen    = 64
	maxTTLSeconds  = 86400
)

// Parse reads a proxy username. If a key appears twice, the last one wins.
func Parse(username string) (Spec, error) {
	var s Spec
	if username == "" {
		return s, nil
	}
	parts := strings.Split(username, "-")
	if len(parts)%2 != 0 {
		return s, invalid("username", "expected key-value pairs, but one key has no value")
	}
	for i := 0; i < len(parts); i += 2 {
		key, val := strings.ToLower(parts[i]), parts[i+1]
		switch key {
		case "provider":
			v := strings.ToLower(val)
			if !isSlug(v) || len(v) > maxProviderLen {
				return s, invalid("provider", "expected slug up to %d chars, got %q", maxProviderLen, val)
			}
			s.Provider = v
		case "country":
			c := strings.ToLower(val)
			if !isCountryList(c) {
				return s, invalid("country", "expected 2-letter codes such as us or us_de, got %q", val)
			}
			s.Country = c
		case "region":
			r := strings.ToLower(val)
			if !isSlug(r) {
				return s, invalid("region", "expected slug, got %q", val)
			}
			s.Region = r
		case "city":
			c := strings.ToLower(val)
			if !isSlug(c) {
				return s, invalid("city", "expected slug, got %q", val)
			}
			s.City = c
		case "asn":
			n, ok := digits(val)
			if !ok || n == 0 {
				return s, invalid("asn", "expected ASN number, got %q", val)
			}
			s.ASN = uint32(n)
		case "os":
			v := strings.ToLower(val)
			if !isSlug(v) {
				return s, invalid("os", "expected slug, got %q", val)
			}
			s.OS = OS(v)
		case "type":
			v := strings.ToLower(val)
			if !isSlug(v) {
				return s, invalid("type", "expected slug, got %q", val)
			}
			s.Network = Network(v)
		case "strict":
			if val != "true" {
				return s, invalid("strict", "expected true, got %q", val)
			}
			s.Strict = true
		case "sid":
			if !isAlphaNumUnderscore(val, maxSIDLen) {
				return s, invalid("sid", "expected [A-Za-z0-9_]{1,%d}, got %q", maxSIDLen, val)
			}
			s.SID = val
		case "ttl":
			n, ok := digits(val)
			if !ok || n < 1 || n > maxTTLSeconds {
				return s, invalid("ttl", "expected 1..%d seconds, got %q", maxTTLSeconds, val)
			}
			s.TTL = time.Duration(n) * time.Second
		case "label":
			if !isAlphaNumUnderscore(val, maxLabelLen) {
				return s, invalid("label", "expected [A-Za-z0-9_]{1,%d}, got %q", maxLabelLen, val)
			}
			s.Label = val
		default:
			return s, invalid("username", "unknown key %q", parts[i])
		}
	}
	if s.hasCountryList() && (s.Region != "" || s.City != "") {
		return s, invalid("country", "region and city need a single country")
	}
	return s, nil
}

// Tokens returns the keys and values in a fixed order, without provider and label.
func (s Spec) Tokens() []string {
	var out []string
	add := func(k, v string) {
		out = append(out, k, v)
	}
	if s.Country != "" {
		add("country", s.Country)
	}
	if s.Region != "" {
		add("region", s.Region)
	}
	if s.City != "" {
		add("city", s.City)
	}
	if s.ASN != 0 {
		add("asn", strconv.FormatUint(uint64(s.ASN), 10))
	}
	if s.OS != "" {
		add("os", string(s.OS))
	}
	if s.Network != "" {
		add("type", string(s.Network))
	}
	if s.Strict {
		add("strict", "true")
	}
	if s.SID != "" {
		add("sid", s.SID)
	}
	if s.TTL > 0 {
		add("ttl", strconv.Itoa(int(s.TTL/time.Second)))
	}
	return out
}

// String returns a username that Parse turns back into the same Spec.
func (s Spec) String() string {
	flags := s.Tokens()
	tokens := make([]string, 0, len(flags)+4)
	if s.Provider != "" {
		tokens = append(tokens, "provider", s.Provider)
	}
	tokens = append(tokens, flags...)
	if s.Label != "" {
		tokens = append(tokens, "label", s.Label)
	}
	return strings.Join(tokens, "-")
}
