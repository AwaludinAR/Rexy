package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/exitdns"
	"github.com/AwaludinAR/rexy/internal/proxy"
)

const (
	dnsProvider = "provider"
	dnsExit     = "exit"
)

const dnsHelp = `Host names normally go to the provider, which may look them up far from the exit.
With --dns exit, rexy looks them up at a public DNS server through the exit
itself. The first visit to each site then takes longer. Without a country or a
session, the lookup and the connection can leave from different places.`

// dnsMode says who looks up the host names that clients ask for.
type dnsMode string

func (m *dnsMode) String() string { return string(*m) }

func (m *dnsMode) Type() string { return "string" }

func (m *dnsMode) Set(s string) error {
	if s != dnsProvider && s != dnsExit {
		return fmt.Errorf("must be %s or %s", dnsProvider, dnsExit)
	}
	*m = dnsMode(s)
	return nil
}

func (m *dnsMode) wrap(d proxy.Dialer) proxy.Dialer {
	if *m == dnsExit {
		return exitdns.New(d)
	}
	return d
}

func addDNSFlag(cmd *cobra.Command) *dnsMode {
	mode := dnsMode(dnsProvider)
	cmd.Flags().Var(&mode, "dns", "where host names are looked up: provider or exit")
	return &mode
}
