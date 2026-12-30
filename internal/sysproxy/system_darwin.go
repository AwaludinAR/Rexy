package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
)

var localNetworks = []string{"localhost", "*.local", "127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}

type macOS struct {
	run runFunc
	// elevate starts a helper when macOS insists on an administrator password.
	elevate func() (*helper, error)
	helper  *helper
}

var errNeedsAdmin = errors.New("macOS only lets an administrator change the system proxy")

func Host() System {
	m := &macOS{run: runCommand}
	if os.Geteuid() != 0 {
		m.elevate = startHelper
	}
	return m
}

type macProxy struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    string `json:"port"`
}

type macService struct {
	Name        string   `json:"name"`
	HTTP        macProxy `json:"http"`
	HTTPS       macProxy `json:"https"`
	AutoURL     bool     `json:"auto_url"`
	AutoDetect  bool     `json:"auto_detect"`
	BypassHosts []string `json:"bypass_hosts"`
}

func (m *macOS) Read() (json.RawMessage, error) {
	services, err := m.services()
	if err != nil {
		return nil, err
	}
	return json.Marshal(services)
}

func (m *macOS) Use(addr string, bypass []string) error {
	if m.helper == nil {
		if err := m.use(addr, bypass); !errors.Is(err, errNeedsAdmin) {
			return err
		}
	}
	return m.ask(helperRequest{Addr: addr, Bypass: bypass})
}

func (m *macOS) Restore(settings json.RawMessage) error {
	if m.helper == nil {
		if err := m.restore(settings); !errors.Is(err, errNeedsAdmin) {
			return err
		}
	}
	if err := m.ask(helperRequest{Settings: settings}); err != nil {
		return err
	}
	m.helper.close()
	m.helper = nil
	return nil
}

// ask starts a new helper if the last one is gone.
func (m *macOS) ask(req helperRequest) error {
	if m.helper != nil {
		err := m.helper.do(req)
		if !errors.Is(err, errHelperGone) {
			return err
		}
		m.helper.close()
		m.helper = nil
	}
	if m.elevate == nil {
		return errNeedsAdmin
	}
	h, err := m.elevate()
	if err != nil {
		return err
	}
	err = h.do(req)
	if errors.Is(err, errHelperGone) {
		h.close()
		return errNeedsAdmin
	}
	m.helper = h
	return err
}

// Matches ignores an address that is turned off and was empty before, because
// restore can't clear it.
func (m *macOS) Matches(settings json.RawMessage) (bool, error) {
	var old []macService
	if err := json.Unmarshal(settings, &old); err != nil {
		return false, err
	}
	now, err := m.services()
	if err != nil || len(now) != len(old) {
		return false, err
	}
	for i := range now {
		for _, p := range []struct{ now, old *macProxy }{{&now[i].HTTP, &old[i].HTTP}, {&now[i].HTTPS, &old[i].HTTPS}} {
			if !p.now.Enabled && !p.old.Enabled && p.old.Server == "" {
				*p.now = *p.old
			}
		}
	}
	return reflect.DeepEqual(now, old), nil
}

// use changes every network service, so that switching from Wi-Fi to a cable
// does not leave the proxy.
func (m *macOS) use(addr string, bypass []string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	services, err := m.services()
	if err != nil {
		return err
	}
	for _, s := range services {
		hosts := slices.Concat(localNetworks, bypass)
		for _, h := range s.BypassHosts {
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
		steps := [][]string{append([]string{"-setproxybypassdomains", s.Name}, hosts...)}
		// Automatic settings win over the ones set here.
		if s.AutoDetect {
			steps = append(steps, []string{"-setproxyautodiscovery", s.Name, "off"})
		}
		if s.AutoURL {
			steps = append(steps, []string{"-setautoproxystate", s.Name, "off"})
		}
		steps = append(steps,
			[]string{"-setwebproxy", s.Name, host, port},
			[]string{"-setsecurewebproxy", s.Name, host, port})
		if err := m.set(steps); err != nil {
			return err
		}
	}
	return nil
}

// restore goes on after a failure, so one service can't hold up the others.
func (m *macOS) restore(settings json.RawMessage) error {
	var services []macService
	if err := json.Unmarshal(settings, &services); err != nil {
		return err
	}
	enabled, disabled, err := m.serviceNames()
	if err != nil {
		return err
	}
	var failed []error
	for _, s := range services {
		if !slices.Contains(enabled, s.Name) && !slices.Contains(disabled, s.Name) {
			continue
		}
		hosts := s.BypassHosts
		if len(hosts) == 0 {
			hosts = []string{"Empty"}
		}
		steps := [][]string{append([]string{"-setproxybypassdomains", s.Name}, hosts...)}
		steps = append(steps, restoreMacProxy("web", s.Name, s.HTTP)...)
		steps = append(steps, restoreMacProxy("secureweb", s.Name, s.HTTPS)...)
		if s.AutoURL {
			steps = append(steps, []string{"-setautoproxystate", s.Name, "on"})
		}
		if s.AutoDetect {
			steps = append(steps, []string{"-setproxyautodiscovery", s.Name, "on"})
		}
		failed = append(failed, m.set(steps))
	}
	return errors.Join(failed...)
}

// restoreMacProxy turns the proxy off last, because setting an address turns it
// on. networksetup can't clear an address, so an empty one is only turned off.
func restoreMacProxy(kind, service string, p macProxy) [][]string {
	var steps [][]string
	if p.Server != "" {
		steps = append(steps, []string{"-set" + kind + "proxy", service, p.Server, p.Port})
	}
	if !p.Enabled {
		steps = append(steps, []string{"-set" + kind + "proxystate", service, "off"})
	}
	return steps
}

func (m *macOS) set(steps [][]string) error {
	for _, args := range steps {
		if _, err := m.networksetup(args...); err != nil {
			return err
		}
	}
	return nil
}

func (m *macOS) services() ([]macService, error) {
	names, _, err := m.serviceNames()
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("macOS has no enabled network service")
	}
	services := make([]macService, 0, len(names))
	for _, name := range names {
		s := macService{Name: name}
		if s.HTTP, err = m.proxy("-getwebproxy", name); err != nil {
			return nil, err
		}
		if s.HTTPS, err = m.proxy("-getsecurewebproxy", name); err != nil {
			return nil, err
		}
		out, err := m.networksetup("-getautoproxyurl", name)
		if err != nil {
			return nil, err
		}
		s.AutoURL = strings.Contains(out, "Enabled: Yes")
		out, err = m.networksetup("-getproxyautodiscovery", name)
		if err != nil {
			return nil, err
		}
		s.AutoDetect = strings.HasSuffix(out, ": On")
		if out, err = m.networksetup("-getproxybypassdomains", name); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(out, "There aren't any") {
			s.BypassHosts = strings.Fields(out)
		}
		services = append(services, s)
	}
	return services, nil
}

// serviceNames skips the first line, which explains that an asterisk marks a
// disabled service.
func (m *macOS) serviceNames() (enabled, disabled []string, err error) {
	out, err := m.networksetup("-listallnetworkservices")
	if err != nil {
		return nil, nil, err
	}
	for _, line := range strings.Split(out, "\n")[1:] {
		if name, ok := strings.CutPrefix(line, "*"); ok {
			disabled = append(disabled, name)
		} else if line != "" {
			enabled = append(enabled, line)
		}
	}
	return enabled, disabled, nil
}

func (m *macOS) proxy(flag, service string) (macProxy, error) {
	var p macProxy
	out, err := m.networksetup(flag, service)
	if err != nil {
		return p, err
	}
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, ": ")
		switch key {
		case "Enabled":
			p.Enabled = value == "Yes"
		case "Server":
			p.Server = value
		case "Port":
			p.Port = value
		case "Authenticated Proxy Enabled":
			if value == "1" {
				return p, fmt.Errorf("the proxy of %q has a login, which rexy could not put back; remove it in System Settings first", service)
			}
		}
	}
	return p, nil
}

// networksetup also reports some errors with exit code 0.
func (m *macOS) networksetup(args ...string) (string, error) {
	out, err := m.run("/usr/sbin/networksetup", args...)
	if err != nil {
		if strings.Contains(err.Error(), "requires admin privileges") {
			return "", errNeedsAdmin
		}
		return "", err
	}
	if strings.Contains(out, "** Error") {
		return "", fmt.Errorf("networksetup %s: %s", strings.Join(args, " "), out)
	}
	return out, nil
}
