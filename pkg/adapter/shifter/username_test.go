package shifter

import (
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

func TestUsername(t *testing.T) {
	cases := []struct {
		name       string
		spec       grammar.Spec
		subaccount string
		want       string
	}{
		{
			name:       "default profile",
			spec:       grammar.Spec{},
			subaccount: "8fdk3lq9x2m7v1za",
			want:       "customer-acme-subaccount-8fdk3lq9x2m7v1za",
		},
		{
			name: "country and sticky session",
			spec: grammar.Spec{
				Country: "us",
				SID:     "abc_1",
				TTL:     600 * time.Second,
			},
			subaccount: "8fdk3lq9x2m7v1za",
			want:       "customer-acme-subaccount-8fdk3lq9x2m7v1za-country-us-sid-abc_1-ttl-600",
		},
		{
			name: "all flags",
			spec: grammar.Spec{
				Country: "de",
				Region:  "bavaria",
				City:    "munich",
				ASN:     7713,
				OS:      grammar.OS("android"),
				Network: grammar.Network("business"),
				Strict:  true,
				SID:     "s1",
				TTL:     1800 * time.Second,
			},
			subaccount: "laptop",
			want: "customer-acme-subaccount-laptop-country-de-region-bavaria-city-munich" +
				"-asn-7713-os-android-type-business-strict-true-sid-s1-ttl-1800",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Username("acme", tc.spec, tc.subaccount); got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestUsernameIgnoresSpecLabel(t *testing.T) {
	spec := grammar.Spec{Country: "us", Label: "from_spec"}
	got := Username("acme", spec, "from_arg")
	if want := "customer-acme-subaccount-from_arg-country-us"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
