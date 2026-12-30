package shifter

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

func TestAdapterValidate(t *testing.T) {
	ok := []grammar.Spec{
		{},
		{Country: "us", OS: "windows", Network: "business", TTL: time.Hour},
		{Label: "sixteen_chars_01"},
	}
	for _, s := range ok {
		if err := (&Adapter{}).Validate(s, "derived"); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", s, err)
		}
	}
	bad := []struct {
		spec  grammar.Spec
		label string
	}{
		{spec: grammar.Spec{OS: "freebsd"}},
		{spec: grammar.Spec{Network: "mobile"}},
		{spec: grammar.Spec{TTL: time.Hour + time.Second}},
		{spec: grammar.Spec{Label: "seventeen_chars_1"}},
		{spec: grammar.Spec{}, label: "seventeen_chars_1"},
	}
	for _, c := range bad {
		err := (&Adapter{}).Validate(c.spec, c.label)
		if !errors.Is(err, upstream.ErrInvalidSpec) {
			t.Errorf("Validate(%+v, %q) = %v, want ErrInvalidSpec", c.spec, c.label, err)
		}
	}
}

func TestAdapterDialRejectsBeforeDialing(t *testing.T) {
	p := &Adapter{Endpoint: &upstream.Endpoint{Addr: "127.0.0.1:1", Password: "x"}, Account: "acme"}
	_, err := p.Dial(context.Background(), "example.com:443", grammar.Spec{OS: "freebsd"}, "sub")
	if !errors.Is(err, upstream.ErrInvalidSpec) {
		t.Fatalf("err = %v, want ErrInvalidSpec", err)
	}
}
