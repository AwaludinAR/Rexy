package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/internal/sysproxy"
	"github.com/AwaludinAR/rexy/pkg/grammar"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// hostSystem is a variable so that tests leave this computer alone.
var hostSystem = sysproxy.Host

func newConnectCmd() *cobra.Command {
	var (
		gateway  string
		password string
		bypass   []string
		quiet    bool
		dns      *dnsMode
	)
	cmd := &cobra.Command{
		Use:   "connect [username]",
		Short: "Send this computer's web traffic through a proxy",
		Long: `Set the system proxy to rexy until you press ctrl+c, then put the old settings
back. The username picks the exit, as in "country-us". Without one, rexy uses the
default provider with no preferences.

Browsers and most desktop apps follow the system proxy. Many terminal programs
and games do not, and neither does UDP, so this does not hide your address from
everything. Local networks are always reached directly.

If macOS wants an administrator password for this, sudo asks for it. Only a small
helper that changes the proxy settings then runs as root.

With --gateway, the traffic goes to a rexy that runs elsewhere, and this computer
needs no provider of its own.

` + dnsHelp + `

If rexy could not put the old settings back, for example after a power cut, run
rexy disconnect. On Linux, only the proxy in GNOME settings is supported.`,
		Example: `  rexy connect country-us
  rexy connect country-us --gateway https://proxy.example.com
  rexy connect country-us --dns exit
  rexy connect --bypass '*.example.com'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
			// Asking for a signal turns it back on, which would defeat nohup.
			if !signal.Ignored(syscall.SIGHUP) {
				signals = append(signals, syscall.SIGHUP)
			}
			ctx, stop := signal.NotifyContext(context.Background(), signals...)
			defer stop()
			// Losing the reader of the log must not end rexy before it restores.
			signal.Ignore(syscall.SIGPIPE)

			var username string
			if len(args) == 1 {
				username = args[0]
			}
			spec, err := grammar.Parse(username)
			if err != nil {
				return errors.New(describeError(err))
			}
			for _, host := range bypass {
				if !isBypassHost(host) {
					return fmt.Errorf("invalid --bypass %q: expected a host name such as example.com or *.example.com", host)
				}
			}
			if gateway == "" && password != "" {
				return errors.New("--password is for a gateway; add --gateway")
			}

			log := newAccessLog(cmd.ErrOrStderr())
			cfg := proxy.Config{OnAcceptError: func(err error) {
				log.note("can't accept new clients: "+describeError(err), true)
			}}
			if !quiet {
				cfg.OnAccess = log.write
			}
			if gateway != "" {
				if password == "" {
					password = os.Getenv(gatewayPasswordEnv)
				}
				if err := useGateway(ctx, &cfg, gateway, spec, password, dns); err != nil {
					return err
				}
			} else {
				st, err := openStore()
				if err != nil {
					return err
				}
				defer st.Close()
				p, err := useProvider(ctx, &cfg, st, spec, dns)
				if err != nil {
					return err
				}
				defer startKeepers(ctx, st, []store.Provider{p}, func(message string, warning bool) {
					if warning || !quiet {
						log.note(message, warning)
					}
				})()
			}

			system, err := systemProxy()
			if err != nil {
				return err
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return err
			}
			addr := ln.Addr().String()
			serveCtx, stopServing := context.WithCancel(context.Background())
			served := make(chan error, 1)
			go func() { served <- proxy.New(cfg).Serve(serveCtx, ln) }()
			defer func() {
				stopServing()
				<-served
			}()

			if err := system.Use(addr, bypass); errors.Is(err, sysproxy.ErrInUse) {
				return errors.New("already connected; to stop that connection, run: rexy disconnect")
			} else if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "connected through %s (%s)\n", cfg.DefaultProvider, describeSpec(spec))
			if !quiet {
				log.print("for programs that ignore the system proxy, set HTTP_PROXY and HTTPS_PROXY to http://" + addr +
					"\npress ctrl+c to disconnect\n\n")
			}

			serveErr := waitForDisconnect(ctx, system, addr, served)
			if system.Uses(addr) {
				if err := system.Restore(); err != nil {
					return errors.Join(serveErr, fmt.Errorf("%w; try again with: rexy disconnect", err))
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "disconnected")
			return serveErr
		},
	}
	cmd.Flags().StringVar(&gateway, "gateway", "", "URL of another rexy to connect through")
	cmd.Flags().StringVar(&password, "password", "", "password of that gateway (or "+gatewayPasswordEnv+")")
	cmd.Flags().StringSliceVar(&bypass, "bypass", nil, "hosts to reach directly, separated by commas")
	dns = addDNSFlag(cmd)
	cmd.Flags().BoolVar(&quiet, "quiet", false, "print only the connection state and warnings")
	return cmd
}

func newDisconnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Put the old system proxy settings back",
		Long: `Put back the proxy settings from before rexy connect. This also stops a rexy
connect that is still running.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			system, err := systemProxy()
			if err != nil {
				return err
			}
			if err := system.Disconnect(); errors.Is(err, sysproxy.ErrNotInUse) {
				fmt.Fprintln(cmd.OutOrStdout(), "not connected")
				return nil
			} else if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "disconnected")
			return nil
		},
	}
}

// newSystemProxyHelperCmd is what sudo runs. It outlives ctrl+c and a closed
// terminal, because it has to restore the settings after rexy is gone.
func newSystemProxyHelperCmd() *cobra.Command {
	return &cobra.Command{
		Use:    sysproxy.HelperCommand,
		Short:  "Change the system proxy as root for rexy connect",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Without root it would start a helper of its own, and so on.
			if os.Geteuid() != 0 {
				return errors.New("this command is for rexy connect and needs root")
			}
			signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
			return sysproxy.ServeHelper(hostSystem(), cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}

func systemProxy() (*sysproxy.Manager, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	return &sysproxy.Manager{Path: filepath.Join(home, "system-proxy.json"), System: hostSystem()}, nil
}

// waitForDisconnect also ends when rexy disconnect runs in another terminal.
func waitForDisconnect(ctx context.Context, system *sysproxy.Manager, addr string, served chan error) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-served:
			served <- err
			return err
		case <-tick.C:
			if system.StopRequested() || !system.Uses(addr) {
				return nil
			}
		}
	}
}

// useProvider makes sure that the provider works before anything depends on it.
func useProvider(ctx context.Context, cfg *proxy.Config, st *store.Store, spec grammar.Spec, dns *dnsMode) (store.Provider, error) {
	p, err := namedOrDefaultProvider(ctx, st, spec.Provider)
	if err != nil {
		return p, err
	}
	if _, err := checkProvider(ctx, st, p, spec, defaultCheckTarget); err != nil {
		return p, err
	}
	dialer, err := newDialer(st, p)
	if err != nil {
		return p, err
	}
	home, err := config.Home()
	if err != nil {
		return p, err
	}
	if cfg.Salt, err = config.LoadOrCreateSalt(config.SaltPath(home)); err != nil {
		return p, err
	}
	dialer = dns.wrap(dialer)
	if *dns == dnsExit {
		conn, err := dialer.Dial(ctx, defaultCheckTarget, spec, localLabel(spec, cfg.Salt))
		if err != nil {
			return p, fmt.Errorf("provider %q does not work with --dns exit: %s", p.Name, printable(describeError(err)))
		}
		conn.Close()
	}
	cfg.Spec = &spec
	cfg.DefaultProvider = p.Name
	cfg.Providers = map[string]proxy.Dialer{p.Name: dialer}
	return p, nil
}

// gatewayDialer sends its own username, because the provider and label in it
// belong to the other rexy.
type gatewayDialer struct {
	endpoint *upstream.Endpoint
	username string
}

func (d gatewayDialer) Dial(ctx context.Context, target string, _ grammar.Spec, _ string) (net.Conn, error) {
	return d.endpoint.Dial(ctx, target, d.username)
}

func useGateway(ctx context.Context, cfg *proxy.Config, rawURL string, spec grammar.Spec, password string, dns *dnsMode) error {
	endpoint, err := parseGateway(rawURL)
	if err != nil {
		return err
	}
	if password == "" {
		// A gateway without a password still wants a login.
		password = "x"
	}
	endpoint.Password = password
	dialer := dns.wrap(gatewayDialer{endpoint: endpoint, username: spec.String()})
	conn, err := dialer.Dial(ctx, defaultCheckTarget, grammar.Spec{}, "")
	if errors.Is(err, upstream.ErrAuthRejected) {
		return fmt.Errorf("the gateway rejected the password; set %s or pass --password", gatewayPasswordEnv)
	}
	if err != nil {
		return fmt.Errorf("the gateway failed: %s", printable(describeError(err)))
	}
	conn.Close()
	cfg.Spec = &grammar.Spec{}
	cfg.DefaultProvider = endpoint.Addr
	cfg.Providers = map[string]proxy.Dialer{endpoint.Addr: dialer}
	return nil
}

func parseGateway(rawURL string) (*upstream.Endpoint, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != upstream.HTTP && u.Scheme != upstream.HTTPS) {
		return nil, errors.New("invalid --gateway: expected a URL such as https://proxy.example.com or http://192.0.2.10:8080")
	}
	if u.User != nil {
		return nil, fmt.Errorf("--gateway takes no login; pass the username as the argument and the password in %s", gatewayPasswordEnv)
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{upstream.HTTP: "80", upstream.HTTPS: "443"}[u.Scheme]
	}
	return &upstream.Endpoint{Protocol: u.Scheme, Addr: net.JoinHostPort(u.Hostname(), port)}, nil
}

func describeSpec(spec grammar.Spec) string {
	if spec.IsZero() {
		return "any exit"
	}
	return spec.String()
}

// isBypassHost keeps out the characters that separate hosts in a system's list.
func isBypassHost(s string) bool {
	return s != "" && strings.Trim(strings.ToLower(s), "abcdefghijklmnopqrstuvwxyz0123456789.-_*:/[]") == "" && !strings.HasPrefix(s, "-")
}
