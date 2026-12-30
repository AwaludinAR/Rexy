package cli

import "testing"

func TestProviderInputValid(t *testing.T) {
	in := providerInput{Name: " Main ", Endpoint: "proxy.example.com:443", Account: "acme", Password: "pw"}
	if err := normalizeProviderInput(&in); err != nil {
		t.Fatalf("normalizeProviderInput: %v", err)
	}
	if in.Name != "main" {
		t.Fatalf("name = %q, want main", in.Name)
	}
	if in.Adapter != "shifter" {
		t.Fatalf("adapter = %q, want shifter", in.Adapter)
	}
	if in.Endpoint != "proxy.example.com:443" {
		t.Fatalf("endpoint = %q, want it unchanged", in.Endpoint)
	}
}

func TestProviderInputDefaultEndpoint(t *testing.T) {
	for adapter, want := range map[string]string{"": "p.shifter.io:443", "decodo": "gate.decodo.com:7000"} {
		in := providerInput{Name: "main", Adapter: adapter, Account: "acme", Password: "pw"}
		if err := normalizeProviderInput(&in); err != nil || in.Endpoint != want {
			t.Errorf("adapter %q: endpoint = %q, err = %v, want %q", adapter, in.Endpoint, err, want)
		}
	}
}

func TestProviderInputAccepted(t *testing.T) {
	in := providerInput{
		Name:     "main",
		Adapter:  "shifter",
		Endpoint: "proxy.example.net:443",
		Account:  "acme",
		Password: "pw",
	}
	if err := normalizeProviderInput(&in); err != nil {
		t.Fatalf("normalizeProviderInput: %v", err)
	}
	if in.Endpoint != "proxy.example.net:443" {
		t.Fatalf("endpoint = %q", in.Endpoint)
	}
}

func TestProviderInputRejects(t *testing.T) {
	cases := map[string]providerInput{
		"empty name":       {Name: "", Endpoint: "h:1", Account: "acme", Password: "pw"},
		"bad name":         {Name: "Bad-Name", Endpoint: "h:1", Account: "acme", Password: "pw"},
		"long name":        {Name: "a234567890123456789012345678901234", Endpoint: "h:1", Account: "acme", Password: "pw"},
		"unknown adapter":  {Name: "main", Adapter: "other", Endpoint: "h:1", Account: "acme", Password: "pw"},
		"bad endpoint":     {Name: "main", Endpoint: "no-port", Account: "acme", Password: "pw"},
		"missing account":  {Name: "main", Endpoint: "h:1", Account: " ", Password: "pw"},
		"missing password": {Name: "main", Endpoint: "h:1", Account: "acme"},
		"url endpoint":     {Name: "main", Endpoint: "https://proxy.example.com", Account: "acme", Password: "pw"},
		"no endpoint host": {Name: "main", Endpoint: ":443", Account: "acme", Password: "pw"},
		"bad port":         {Name: "main", Endpoint: "h:https", Account: "acme", Password: "pw"},
		"rexy no url":      {Name: "main", Adapter: "rexy", Endpoint: "proxy.example.com:443"},
		"rexy no endpoint": {Name: "main", Adapter: "rexy"},
		"rexy bad account": {Name: "main", Adapter: "rexy", Endpoint: "https://proxy.example.com", Account: "a-b"},
	}
	for name, in := range cases {
		if err := normalizeProviderInput(&in); err == nil {
			t.Errorf("%s: normalizeProviderInput accepted %+v", name, in)
		}
	}
}
