package cli

import (
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/AwaludinAR/rexy/internal/config"
	"github.com/AwaludinAR/rexy/internal/service"
)

// fakeService listens where the settings say, as the real gateway would.
type fakeService struct {
	home     string
	state    service.State
	ln       net.Listener
	restarts int
}

func useFakeService(t *testing.T) *fakeService {
	t.Helper()
	f := &fakeService{state: service.NotInstalled}
	newService = func(home string) (service.Service, error) {
		f.home = home
		return f, nil
	}
	thisProgram = func() (string, error) { return "/usr/local/bin/rexy", nil }
	t.Cleanup(func() {
		newService, thisProgram = service.New, os.Executable
		f.stop()
	})
	return f
}

func (f *fakeService) stop() {
	if f.ln != nil {
		f.ln.Close()
	}
}

func (f *fakeService) start() error {
	f.stop()
	settings, err := loadServiceSettings(f.home)
	if err != nil {
		return err
	}
	f.ln, err = net.Listen("tcp", settings.Listen)
	f.state = service.Running
	return err
}

func (f *fakeService) Install(context.Context, service.Command) (string, error) { return "", f.start() }

func (f *fakeService) Uninstall(context.Context) error {
	if f.state == service.NotInstalled {
		return service.ErrNotInstalled
	}
	f.stop()
	f.state = service.NotInstalled
	return nil
}

func (f *fakeService) Restart(context.Context) error {
	if f.state == service.NotInstalled {
		return service.ErrNotInstalled
	}
	f.restarts++
	return f.start()
}

func (f *fakeService) State(context.Context) (service.State, error) { return f.state, nil }
func (f *fakeService) LogCommand() string                           { return "show the log" }
func (f *fakeService) LimitsLog() bool                              { return true }

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestService(t *testing.T) {
	testStore(t)
	t.Setenv(gatewayPasswordEnv, "")
	f := useFakeService(t)
	addr := freeAddr(t)

	if _, _, err := run(t, "", "service", "install", "--listen", addr); err == nil || !strings.Contains(err.Error(), "no providers") {
		t.Fatalf("install without a provider: %v", err)
	}
	if _, _, err := run(t, "", "service", "restart"); err == nil || !strings.Contains(err.Error(), "rexy service install") {
		t.Errorf("restart without a service: %v", err)
	}
	mustRun(t, "not installed", "service", "status")
	mustRun(t, "added", "provider", "add", "main", "--endpoint", "h:1", "--account", "acme", "--password", "pw")

	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if _, _, err := run(t, "", "service", "install", "--listen", busy.Addr().String()); err == nil || !strings.Contains(err.Error(), "can't listen") {
		t.Errorf("install on a busy port: %v", err)
	}
	if _, err := os.Stat(config.ServicePath(f.home)); !os.IsNotExist(err) {
		t.Errorf("a failed install saved its settings: %v", err)
	}

	t.Setenv(gatewayPasswordEnv, "secret")
	mustRun(t, "listens on "+addr, "service", "install", "--listen", addr)
	info, err := os.Stat(config.ServicePath(f.home))
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("settings: %v, %v", info, err)
	}

	t.Setenv(gatewayPasswordEnv, "")
	mustRun(t, "listens on "+addr, "service", "install", "--dns", "exit")
	if s, _ := loadServiceSettings(f.home); s != (serviceSettings{Listen: addr, DNS: dnsExit, Password: "secret"}) {
		t.Errorf("settings after a change = %+v", s)
	}
	out, _, err := run(t, "", "service", "status")
	if err != nil || !strings.Contains(out, addr) || !strings.Contains(out, "running") || strings.Contains(out, "secret") {
		t.Errorf("status = %q, %v", out, err)
	}

	_, port, _ := net.SplitHostPort(addr)
	for _, bad := range []string{"192.0.2.1:" + port, "127.0.0.1:0"} {
		if _, _, err := run(t, "", "service", "install", "--listen", bad); err == nil || !strings.Contains(err.Error(), "listen on") {
			t.Errorf("install on %s: %v", bad, err)
		}
		if s, _ := loadServiceSettings(f.home); s.Listen != addr {
			t.Fatalf("a failed install replaced the address with %s", s.Listen)
		}
	}

	for _, step := range []struct {
		flag   string
		days   days
		status string
	}{
		{"--capture", 7, "kept for 7 days"},
		{"--capture=30d", 30, "kept for 30 days"},
		{"--dns=exit", 30, "kept for 30 days"},
		{"--capture=off", 0, "capture:   off"},
	} {
		_, note, err := run(t, "", "service", "install", step.flag)
		if s, _ := loadServiceSettings(f.home); err != nil || s.CaptureDays != step.days {
			t.Errorf("install %s = %d days, %v", step.flag, s.CaptureDays, err)
		}
		if strings.Contains(note, "rexy flows clear") != (step.days == 0) {
			t.Errorf("install %s printed %q", step.flag, note)
		}
		mustRun(t, step.status, "service", "status")
	}
	for want, args := range map[string][]string{
		"--capture=30d":   {"--capture", "30d"},
		"number of days":  {"--capture=12h"},
		"such as 7d, or":  {"--capture=0d"},
		"unknown command": {"30d"},
	} {
		if _, _, err := run(t, "", append([]string{"service", "install"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("install %v: %v, want %q", args, err, want)
		}
	}

	mustRun(t, "restarted", "service", "restart")
	if restarted, err := restartRunningService(t.Context()); !restarted || err != nil || f.restarts != 2 {
		t.Errorf("restart after an update = %v, %v (%d restarts)", restarted, err, f.restarts)
	}

	f.state = service.Stopped
	if _, _, err := run(t, "", "service", "restart"); err == nil || !strings.Contains(err.Error(), "can't listen") {
		t.Errorf("restart while another program has the address: %v", err)
	}
	f.state = service.Running
	// Windows has no service, and another error for an address in use.
	if _, _, err := run(t, "", "serve", "--listen", addr); runtime.GOOS != "windows" && (err == nil || !strings.Contains(err.Error(), "rexy service")) {
		t.Errorf("serve on the address of the service: %v", err)
	}

	home := f.home
	t.Setenv("REXY_HOME", t.TempDir())
	for _, command := range []string{"status", "restart"} {
		if _, _, err := run(t, "", "service", command); err == nil || !strings.Contains(err.Error(), "REXY_HOME") {
			t.Errorf("%s from another data directory: %v", command, err)
		}
	}
	if f.restarts != 2 {
		t.Error("restarted the service of another data directory")
	}
	t.Setenv("REXY_HOME", home)

	mustRun(t, "removed", "service", "uninstall")
	if _, err := os.Stat(config.ServicePath(f.home)); !os.IsNotExist(err) {
		t.Errorf("the password is still on disk: %v", err)
	}
	if restarted, err := restartRunningService(t.Context()); restarted || err != nil {
		t.Errorf("restart without a service = %v, %v", restarted, err)
	}
}

func TestSessionFindsTheService(t *testing.T) {
	testStore(t)
	t.Setenv(gatewayPasswordEnv, "")
	home := os.Getenv("REXY_HOME")
	for name, tt := range map[string]struct {
		settings      *serviceSettings
		flags, env    string
		url, password string
	}{
		"no service":            {url: defaultGateway},
		"service":               {settings: &serviceSettings{Listen: "0.0.0.0:9000", Password: "pw"}, url: "http://127.0.0.1:9000", password: "pw"},
		"service by its URL":    {settings: &serviceSettings{Listen: "127.0.0.1:9000", Password: "pw"}, flags: "http://127.0.0.1:9000/", url: "http://127.0.0.1:9000/", password: "pw"},
		"another gateway":       {settings: &serviceSettings{Listen: "127.0.0.1:9000", Password: "pw"}, flags: "http://127.0.0.1:9001", url: "http://127.0.0.1:9001"},
		"password from outside": {settings: &serviceSettings{Listen: "127.0.0.1:9000", Password: "pw"}, env: "other", url: "http://127.0.0.1:9000", password: "other"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(gatewayPasswordEnv, tt.env)
			os.Remove(config.ServicePath(home))
			if tt.settings != nil {
				if err := saveServiceSettings(home, *tt.settings); err != nil {
					t.Fatal(err)
				}
			}
			g := gatewayFlags{url: tt.flags}
			if err := g.fill(); err != nil || g.url != tt.url || g.password != tt.password {
				t.Errorf("got %q with password %q, %v", g.url, g.password, err)
			}
		})
	}
}
