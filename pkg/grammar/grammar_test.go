package grammar

import (
	"testing"
	"time"
)

func TestParseEmpty(t *testing.T) {
	s, err := Parse("")
	if err != nil {
		t.Fatalf("Parse(\"\") = %v", err)
	}
	if !s.IsZero() {
		t.Fatalf("Parse(\"\") = %+v, want zero", s)
	}
}

func TestParseFull(t *testing.T) {
	u := "provider-main-country-us-region-california-city-new_york-asn-7922-os-windows-type-residential-strict-true-sid-abc_123-ttl-600-label-laptop_01"
	s, err := Parse(u)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Spec{
		Provider: "main",
		Country:  "us",
		Region:   "california",
		City:     "new_york",
		ASN:      7922,
		OS:       OS("windows"),
		Network:  Network("residential"),
		Strict:   true,
		SID:      "abc_123",
		TTL:      600 * time.Second,
		Label:    "laptop_01",
	}
	if s != want {
		t.Fatalf("got %+v\nwant %+v", s, want)
	}
	if got := s.String(); got != u {
		t.Fatalf("String() = %q, want %q", got, u)
	}
}

func TestParseOrderFreeAndLastWins(t *testing.T) {
	s, err := Parse("city-new_york-country-gb-country-us-strict-true-sid-x")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if s.Country != "us" {
		t.Fatalf("Country = %q, want us (last wins)", s.Country)
	}
	if s.City != "new_york" || !s.Strict || s.SID != "x" {
		t.Fatalf("unexpected spec: %+v", s)
	}
}

func TestParseNormalizesCase(t *testing.T) {
	s, err := Parse("COUNTRY-US-OS-Windows-TYPE-Business-PROVIDER-MyPool")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if s.Country != "us" || s.OS != OS("windows") || s.Network != Network("business") || s.Provider != "mypool" {
		t.Fatalf("unexpected spec: %+v", s)
	}
}

func TestParseAcceptsProviderSpecificValues(t *testing.T) {
	cases := map[string]Spec{
		"os-freebsd":                {OS: OS("freebsd")},
		"type-mobile":               {Network: Network("mobile")},
		"ttl-86400":                 {TTL: 86400 * time.Second},
		"label-abcdefghijklmnopq":   {Label: "abcdefghijklmnopq"},
		"provider-other_provider_1": {Provider: "other_provider_1"},
	}
	for in, want := range cases {
		s, err := Parse(in)
		if err != nil {
			t.Fatalf("Parse(%q): %v", in, err)
		}
		if s != want {
			t.Fatalf("Parse(%q) = %+v, want %+v", in, s, want)
		}
	}
}

func TestParseRoundTrip(t *testing.T) {
	inputs := []string{
		"country-de",
		"provider-main-country-us-sid-s1-ttl-1800",
		"asn-13335-type-business-strict-true",
		"city-new_york-label-client_a",
	}
	for _, in := range inputs {
		s, err := Parse(in)
		if err != nil {
			t.Fatalf("Parse(%q): %v", in, err)
		}
		again, err := Parse(s.String())
		if err != nil {
			t.Fatalf("Parse(String(%q)): %v", in, err)
		}
		if again != s {
			t.Fatalf("round trip %q: %+v != %+v", in, again, s)
		}
	}
}

func TestParseRejects(t *testing.T) {
	cases := []string{
		"country",
		"country-usa",
		"country-u1",
		"country-us_",
		"country-us__de",
		"country-us_deu",
		"country-us_de-city-berlin",
		"region-texas-country-us_de",
		"region-New-York",
		"city-new.york",
		"asn-0",
		"asn-abc",
		"asn-4294967296",
		"strict-false",
		"strict-yes",
		"sid-",
		"sid-a-b",
		"sid-" + string(make([]byte, 65)),
		"ttl-0",
		"ttl-86401",
		"ttl-10m",
		"label-",
		"provider-bad.provider",
		"provider-" + "a234567890123456789012345678901234",
		"bogus-us",
	}
	for _, in := range cases {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = nil error, want error", in)
		}
	}
}

func TestDeriveLabel(t *testing.T) {
	salt := []byte("test-salt")
	a := DeriveLabel(salt, "203.0.113.7")
	b := DeriveLabel(salt, "203.0.113.7")
	c := DeriveLabel(salt, "203.0.113.8")
	if len(a) != 16 {
		t.Fatalf("len = %d, want 16", len(a))
	}
	if a != b {
		t.Fatalf("not deterministic: %q != %q", a, b)
	}
	if a == c {
		t.Fatalf("different identities got same label %q", a)
	}
	for _, r := range a {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') {
			t.Fatalf("label %q has char outside [0-9a-z]", a)
		}
	}
	other := DeriveLabel([]byte("other-salt"), "203.0.113.7")
	if other == a {
		t.Fatalf("salt does not affect output")
	}
}
