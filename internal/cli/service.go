package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/service"
)

// A new version may first back up and migrate a large database.
const serviceStartTimeout = time.Minute

// These are variables so that tests leave this computer alone.
var (
	newService  = service.New
	thisProgram = os.Executable
)

// serviceSettings are in a file, because other users can see the arguments of a
// process.
type serviceSettings struct {
	Listen   string  `json:"listen"`
	DNS      dnsMode `json:"dns"`
	Password string  `json:"password,omitempty"`
	// CaptureDays is how long captured traffic is kept, or 0 without capture.
	CaptureDays days `json:"capture_days,omitempty"`
}

const (
	captureOff     = "off"
	captureDefault = "7d"
)

// captureFlag needs an end, since nobody watches the database of a service grow.
type captureFlag struct{ days days }

func (f *captureFlag) Type() string { return "days" }

func (f *captureFlag) String() string {
	if f.days == 0 {
		return captureOff
	}
	return fmt.Sprintf("%dd", f.days)
}

func (f *captureFlag) Set(s string) (err error) {
	if s == captureOff {
		f.days = 0
		return nil
	}
	if f.days, err = parseDays(s); err != nil {
		return fmt.Errorf("%w, or %s", err, captureOff)
	}
	return nil
}

func newServiceCmd() *cobra.Command {
	return newParentCmd("service", "Keep the gateway running in the background",
		newServiceInstallCmd(), newServiceStatusCmd(), newServiceRestartCmd(), newServiceUninstallCmd(), newServiceRunCmd())
}

func newServiceInstallCmd() *cobra.Command {
	var (
		listen   string
		password string
		dns      *dnsMode
		capture  captureFlag
	)
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Start the gateway now and after every boot",
		Long: `Run the gateway as a service of your own user, without root. It works on Linux with
systemd, and on macOS.

On Linux it starts at boot and keeps running after you log out. On macOS it starts
when you log in.

With --capture it saves plain HTTP traffic and HTTPS connection details, and
deletes what is older than 7 days, or than the days you give. That includes what
"rexy serve --capture" saved.

Run it again to change the settings. Those you leave out stay as they are.`,
		Example: `  rexy service install
  rexy service install --listen 0.0.0.0:8080 --dns exit
  rexy service install --capture=30d
  rexy service install --capture=off`,
		Args: func(cmd *cobra.Command, args []string) error {
			// A flag with an optional value can't take it after a space.
			if len(args) == 1 && cmd.Flags().Changed("capture") && new(captureFlag).Set(args[0]) == nil {
				return fmt.Errorf("write it with an equals sign: --capture=%s", args[0])
			}
			return cobra.NoArgs(cmd, args)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			home, svc, err := findService()
			if err != nil {
				return err
			}
			binary, err := thisProgram()
			if err != nil {
				return err
			}
			if strings.Contains(binary, "go-build") {
				return errors.New("go run builds a temporary rexy; install rexy first and use that one")
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			_, _, err = gatewayProviders(ctx, st)
			st.Close()
			if err != nil {
				return err
			}

			old, err := loadServiceSettings(home)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			settings := old
			if settings.Listen == "" || cmd.Flags().Changed("listen") {
				settings.Listen = listen
			}
			if settings.DNS == "" || cmd.Flags().Changed("dns") {
				settings.DNS = *dns
			}
			if cmd.Flags().Changed("password") {
				settings.Password = password
			} else if env := os.Getenv(gatewayPasswordEnv); env != "" {
				settings.Password = env
			}

			if cmd.Flags().Changed("capture") {
				settings.CaptureDays = capture.days
			}

			state, err := svc.State(ctx)
			if err != nil {
				return err
			}
			var ownPort int
			if state == service.Running && old.Listen != "" {
				if addr, err := net.ResolveTCPAddr("tcp", old.Listen); err == nil {
					ownPort = addr.Port
				}
			}
			if err := checkListen(settings.Listen, ownPort); err != nil {
				return fmt.Errorf("can't listen on %s: %s", settings.Listen, describeError(err))
			}
			if err := saveServiceSettings(home, settings); err != nil {
				return err
			}
			note, err := svc.Install(ctx, service.Command{Binary: binary, Args: []string{"service", "run"}, Home: home})
			if err != nil {
				return err
			}
			if err := waitForService(ctx, svc, settings.Listen); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "service installed, the gateway listens on %s\n", settings.Listen)
			if note != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "note: "+note)
			}
			if addr, err := net.ResolveTCPAddr("tcp", settings.Listen); err == nil && settings.Password == "" && !addr.IP.IsLoopback() {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: other devices can use this gateway; set %s and install again to require a password\n", gatewayPasswordEnv)
			}
			if old.CaptureDays > 0 && settings.CaptureDays == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "note: captured traffic stays until you run: rexy flows clear")
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "after you change providers, run: rexy service restart")
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", defaultListen, "listen address")
	cmd.Flags().StringVar(&password, "password", "", "password clients must send; other users can see it while this runs, so prefer "+gatewayPasswordEnv)
	dns = addDNSFlag(cmd)
	cmd.Flags().Var(&capture, "capture", "save traffic to the database and delete it after this many days")
	cmd.Flags().Lookup("capture").NoOptDefVal = captureDefault
	return cmd
}

func newServiceStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the service runs, and how to read its log",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, svc, err := findService()
			if err != nil {
				return err
			}
			state, err := svc.State(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "service:   %s\n", state)
			if state == service.NotInstalled {
				return nil
			}
			settings, err := installedSettings(home)
			if err != nil {
				return err
			}
			password := "not set"
			if settings.Password != "" {
				password = "set"
			}
			capture := captureOff
			if settings.CaptureDays > 0 {
				capture = fmt.Sprintf("kept for %d days, %s database", settings.CaptureDays, formatBytes(databaseSize(config.DBPath(home))))
			}
			fmt.Fprintf(out, "address:   %s\npassword:  %s\ndns:       %s\ncapture:   %s\nlog:       %s\n", settings.Listen, password, settings.DNS, capture, svc.LogCommand())
			return nil
		},
	}
}

func newServiceRestartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart the service, for example after you change providers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, svc, err := findService()
			if err != nil {
				return err
			}
			if err := restartService(cmd.Context(), home, svc); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "service restarted")
			return nil
		},
	}
}

func newServiceUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the service and remove it",
		Long: `Stop the service and remove it with its settings. Providers and captured traffic
stay. On Linux, your user keeps the right to run services without being logged in.
"loginctl disable-linger" takes it away.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, svc, err := findService()
			if err != nil {
				return err
			}
			if err := svc.Uninstall(cmd.Context()); err != nil {
				return err
			}
			if err := os.Remove(config.ServicePath(home)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "service removed")
			return nil
		},
	}
}

func newServiceRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "run",
		Short:  "Run the gateway with the settings of the service",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, svc, err := findService()
			if err != nil {
				return err
			}
			settings, err := loadServiceSettings(home)
			if err != nil {
				return err
			}
			return serve(cmd, serveOptions{
				listen:     settings.Listen,
				password:   settings.Password,
				dns:        settings.DNS,
				capture:    settings.CaptureDays > 0,
				captureFor: settings.CaptureDays.duration(),
				quiet:      !svc.LimitsLog(),
			})
		},
	}
}

func findService() (home string, svc service.Service, err error) {
	if home, err = config.Home(); err != nil {
		return "", nil, err
	}
	svc, err = newService(home)
	return home, svc, err
}

// restartRunningService does nothing if no service runs.
func restartRunningService(ctx context.Context) (restarted bool, err error) {
	home, svc, err := findService()
	if err != nil {
		return false, nil
	}
	if state, err := svc.State(ctx); err != nil || state != service.Running {
		return false, nil
	}
	return true, restartService(ctx, home, svc)
}

func restartService(ctx context.Context, home string, svc service.Service) error {
	state, err := svc.State(ctx)
	if err != nil {
		return err
	}
	if state == service.NotInstalled {
		return fmt.Errorf("%w; run: rexy service install", service.ErrNotInstalled)
	}
	settings, err := installedSettings(home)
	if err != nil {
		return err
	}
	// Otherwise the program that has the address would answer for the service.
	if state != service.Running {
		if err := checkListen(settings.Listen, 0); err != nil {
			return fmt.Errorf("can't listen on %s: %s", settings.Listen, describeError(err))
		}
	}
	if err := svc.Restart(ctx); err != nil {
		return err
	}
	return waitForService(ctx, svc, settings.Listen)
}

// waitForService fails if the gateway does not answer, since a service manager
// only knows that it was started.
func waitForService(ctx context.Context, svc service.Service, listen string) error {
	addr, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, serviceStartTimeout)
	defer cancel()
	for {
		if conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", clientAddr(addr)); err == nil {
			conn.Close()
			if state, err := svc.State(ctx); err == nil && state == service.Running {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the service does not answer on %s; see its log: %s", listen, svc.LogCommand())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// checkListen tries the address. ownPort is the one that the running service
// holds, so there it only tries the host.
func checkListen(listen string, ownPort int) error {
	addr, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil {
		return err
	}
	if addr.Port == 0 {
		return errors.New("choose a port, so that clients can find it")
	}
	if addr.Port == ownPort {
		addr.Port = 0
	}
	ln, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return err
	}
	return ln.Close()
}

func serviceListensOn(listen string) bool {
	home, err := config.Home()
	if err != nil {
		return false
	}
	settings, err := loadServiceSettings(home)
	if err != nil {
		return false
	}
	_, port, _ := net.SplitHostPort(listen)
	_, servicePort, _ := net.SplitHostPort(settings.Listen)
	return port == servicePort
}

// installedSettings is for a service that exists, so its settings must too.
func installedSettings(home string) (serviceSettings, error) {
	s, err := loadServiceSettings(home)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("the service has no settings in %s; set REXY_HOME to its data directory, or install it again", home)
	}
	return s, err
}

func loadServiceSettings(home string) (serviceSettings, error) {
	var s serviceSettings
	data, err := os.ReadFile(config.ServicePath(home))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("can't read %s: %w", config.ServicePath(home), err)
	}
	return s, nil
}

func saveServiceSettings(home string, s serviceSettings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(config.ServicePath(home), data, 0o600)
}
