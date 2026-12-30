package decodo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func TestUsername(t *testing.T) {
	for username, want := range map[string]string{
		"":                                 "user-acme",
		"country-us-region-california":     "user-acme-country-us-state-us_california",
		"country-us-city-new_york-sid-a1":  "user-acme-country-us-city-new_york-session-a1",
		"asn-20057":                        "user-acme-asn-20057",
		"sid-a1-ttl-1800":                  "user-acme-session-a1-sessionduration-30",
		"sid-a1-ttl-61":                    "user-acme-session-a1-sessionduration-2",
		"sid-a1-ttl-86400":                 "user-acme-session-a1-sessionduration-1440",
		"country-de-sid-a1-strict-true":    "user-acme-country-de-session_lookalike-a1",
		"country-de-type-residential":      "user-acme-country-de",
		"provider-main-label-x-country-de": "user-acme-country-de",
	} {
		spec, err := grammar.Parse(username)
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(spec); err != nil {
			t.Errorf("Validate(%q) = %v", username, err)
		}
		if got := Username("acme", spec); got != want {
			t.Errorf("Username(%q) = %q, want %q", username, got, want)
		}
	}
}

func TestDialRejectsBeforeConnecting(t *testing.T) {
	a := &Adapter{Endpoint: &upstream.Endpoint{Addr: "127.0.0.1:1"}, Account: "acme"}
	for name, spec := range map[string]grammar.Spec{
		"os":                 {OS: "windows"},
		"type":               {Network: "business"},
		"asn with country":   {ASN: 1, Country: "us"},
		"region outside us":  {Region: "bavaria", Country: "de"},
		"city alone":         {City: "berlin"},
		"ttl without sid":    {TTL: time.Minute},
		"strict without sid": {Strict: true},
	} {
		if _, err := a.Dial(context.Background(), "example.com:443", spec, "sub"); !errors.Is(err, upstream.ErrInvalidSpec) {
			t.Errorf("%s: err = %v, want ErrInvalidSpec", name, err)
		}
	}
}
