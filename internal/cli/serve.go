package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/capture"
	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/pool"
	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
)

const (
	gatewayPasswordEnv = "REXY_GATEWAY_PASSWORD"
	defaultListen      = "127.0.0.1:8080"
)

type serveOptions struct {
	listen   string
	password string
	dns      dnsMode
	capture  bool
	// captureFor is how long captured flows are kept, or 0 to keep them all.
	captureFor time.Duration
	quiet      bool
}

func newServeCmd() *cobra.Command {
	var (
		opts serveOptions
		dns  *dnsMode
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the local proxy gateway",
		Long: `Run the local proxy gateway until you press ctrl+c.

When a request or tunnel ends, rexy writes one line to stderr: time, status,
method, target, provider and duration, then the bytes sent and received, or the
error if it failed. URL paths and queries are never logged.

For static providers, rexy also fetches their sources again every 3 hours and
keeps checking proxies in the background, so that about 50 live ones are ready.

` + dnsHelp + `

If ` + providerAdapterEnv + ` is set, rexy saves the provider "` + envProviderName + `" from the
environment each time it starts, replacing its old values. The account, password
and endpoint come from ` + providerAccountEnv + `, ` + providerPasswordEnv + `
and ` + providerEndpointEnv + `.`,
		Example: `  rexy serve
  rexy serve --listen 127.0.0.1:8899 --capture`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.dns = *dns
			if opts.password == "" {
				opts.password = os.Getenv(gatewayPasswordEnv)
			}
			err := serve(cmd, opts)
			if errors.Is(err, syscall.EADDRINUSE) && serviceListensOn(opts.listen) {
				return fmt.Errorf("%w; rexy service already runs the gateway there", err)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.listen, "listen", defaultListen, "listen address")
	cmd.Flags().BoolVar(&opts.capture, "capture", false, "save plain HTTP traffic and HTTPS connection details to the database")
	cmd.Flags().StringVar(&opts.password, "password", "", "password clients must send (or "+gatewayPasswordEnv+"; any password works if unset)")
	dns = addDNSFlag(cmd)
	cmd.Flags().BoolVar(&opts.quiet, "quiet", false, "print only the listening line and warnings")
	return cmd
}

func serve(cmd *cobra.Command, opts serveOptions) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	home, err := config.Home()
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	envChange, err := saveEnvProvider(ctx, st)
	if err != nil {
		return err
	}
	if envChange != "" && !opts.quiet {
		fmt.Fprintln(cmd.ErrOrStderr(), envChange)
	}
	providers, def, err := gatewayProviders(ctx, st)
	if errors.Is(err, errNoProviders) {
		return fmt.Errorf("%w, or set %s", err, providerAdapterEnv)
	}
	if err != nil {
		return err
	}
	dialers := make(map[string]proxy.Dialer, len(providers))
	for _, p := range providers {
		d, err := newDialer(st, p)
		if err != nil {
			return err
		}
		dialers[p.Name] = opts.dns.wrap(d)
	}
	salt, err := config.LoadOrCreateSalt(config.SaltPath(home))
	if err != nil {
		return err
	}
	log := newAccessLog(cmd.ErrOrStderr())
	var observer proxy.Observer
	var recorder *capture.Recorder
	if opts.capture {
		recorder = capture.NewRecorder(st, func(err error) {
			log.note("can't save captured traffic: "+err.Error(), true)
		})
		observer = recorder
	}
	var onAccess func(proxy.Access)
	if !opts.quiet {
		onAccess = log.write
	}
	srv := proxy.New(proxy.Config{
		Salt:            salt,
		Providers:       dialers,
		DefaultProvider: def,
		Password:        opts.password,
		Sessions:        st,
		Observer:        observer,
		OnAccess:        onAccess,
		OnAcceptError: func(err error) {
			log.note("can't accept new clients: "+describeError(err), true)
		},
	})
	ln, err := net.Listen("tcp", opts.listen)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "listening on http://%s (capture %s)\n", ln.Addr(), captureLabel(opts.capture))
	if !opts.quiet {
		printServeHints(cmd.ErrOrStderr(), ln.Addr(), def, len(providers), opts.password != "")
		if opts.capture {
			fmt.Fprintf(cmd.ErrOrStderr(), "capturing to a %s database; see: rexy flows list, rexy flows clear\n", formatBytes(databaseSize(config.DBPath(home))))
		}
		if isTerminal() {
			fmt.Fprintln(cmd.ErrOrStderr(), "press ctrl+c to stop")
		}
		fmt.Fprintln(cmd.ErrOrStderr())
	}
	stopKeepers := startKeepers(ctx, st, providers, func(message string, warning bool) {
		if warning || !opts.quiet {
			log.note(message, warning)
		}
	})
	var expiry sync.WaitGroup
	if opts.capture && opts.captureFor > 0 {
		expiry.Go(func() {
			capture.Expire(ctx, st, opts.captureFor, func(err error) {
				log.note("can't delete old captured traffic: "+err.Error(), true)
			})
		})
	}
	serveErr := srv.Serve(ctx, ln)
	stop()
	expiry.Wait()
	stopKeepers()
	if recorder != nil {
		if cerr := recorder.Close(); cerr != nil && serveErr == nil {
			serveErr = cerr
		}
		if n := recorder.Dropped(); n > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %d flows were not captured\n", n)
		}
	}
	return serveErr
}

// gatewayProviders fails if the gateway could not start with what is saved.
func gatewayProviders(ctx context.Context, st *store.Store) (providers []store.Provider, def string, err error) {
	if providers, err = st.Providers(ctx); err != nil {
		return nil, "", err
	}
	if len(providers) == 0 {
		return nil, "", errNoProviders
	}
	saved, err := st.DefaultProvider(ctx)
	if err != nil {
		return nil, "", err
	}
	def = effectiveDefault(providers, saved)
	if def == "" {
		return nil, "", errNoDefaultProvider
	}
	if !slices.ContainsFunc(providers, func(p store.Provider) bool { return p.Name == def }) {
		return nil, "", fmt.Errorf("default provider %q not found; run: rexy provider use <name>", def)
	}
	return providers, def, nil
}

// startKeepers looks after the pool of each static provider. The returned func
// waits until they stop using the store.
func startKeepers(ctx context.Context, st *store.Store, providers []store.Provider, notify func(string, bool)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	for _, p := range providers {
		if kind, err := findAdapter(p.Adapter); err != nil || !kind.pooled {
			continue
		}
		k := &pool.Keeper{Store: st, Provider: p.Name, Checker: pool.NewChecker(), Notify: notify}
		running.Go(func() { k.Run(ctx) })
	}
	return func() {
		cancel()
		running.Wait()
	}
}

func printServeHints(w io.Writer, addr net.Addr, def string, providers int, hasPassword bool) {
	clientPassword := "x"
	if hasPassword {
		clientPassword = "<password>"
	}
	fmt.Fprintf(w, "default provider: %s (%d configured)\n", def, providers)
	fmt.Fprintf(w, "try: curl -x 'http://country-us:%s@%s' https://example.com\n", clientPassword, clientAddr(addr))
	if !hasPassword && !isLoopback(addr) {
		fmt.Fprintf(w, "note: other devices can use this gateway; set %s to require a password\n", gatewayPasswordEnv)
	}
}

func isLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// clientAddr swaps a wildcard address for one that a local client can connect to.
func clientAddr(addr net.Addr) string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.IsUnspecified() {
		return addr.String()
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(tcp.Port))
}

func captureLabel(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
