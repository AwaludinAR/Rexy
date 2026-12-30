package sysproxy

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

// fakeNetworksetup holds the output of each -get command, by command and service.
type fakeNetworksetup map[string]string

func (f fakeNetworksetup) run(_ string, args ...string) (string, error) {
	if args[0] == "-listallnetworkservices" {
		return "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\nUSB 10/100/1000 LAN\n*Old VPN", nil
	}
	service, values := args[1], args[2:]
	proxy := func(key, server, port, enabled string) {
		f[key+service] = "Enabled: " + enabled + "\nServer: " + server + "\nPort: " + port + "\nAuthenticated Proxy Enabled: 0"
	}
	switch args[0] {
	case "-setwebproxy", "-setsecurewebproxy":
		proxy("-get"+strings.TrimPrefix(args[0], "-set"), values[0], values[1], "Yes")
	case "-setwebproxystate", "-setsecurewebproxystate":
		key := "-get" + strings.TrimSuffix(strings.TrimPrefix(args[0], "-set"), "state") + service
		f[key] = strings.Replace(f[key], "Enabled: Yes", "Enabled: No", 1)
	case "-setautoproxystate":
		state := map[string]string{"on": "Yes", "off": "No"}[values[0]]
		url, _, _ := strings.Cut(f["-getautoproxyurl"+service], "\n")
		f["-getautoproxyurl"+service] = url + "\nEnabled: " + state
	case "-setproxyautodiscovery":
		f["-getproxyautodiscovery"+service] = "Auto Proxy Discovery: " + strings.ToUpper(values[0][:1]) + values[0][1:]
	case "-setproxybypassdomains":
		f["-getproxybypassdomains"+service] = strings.Join(values, "\n")
		if values[0] == "Empty" {
			f["-getproxybypassdomains"+service] = "There aren't any bypass domains set on " + service + "."
		}
	default:
		out, ok := f[args[0]+service]
		if !ok {
			return "", errors.New("unexpected " + strings.Join(args, " "))
		}
		return out, nil
	}
	return "", nil
}

func newFakeNetworksetup() fakeNetworksetup {
	const off = "Enabled: No\nServer: 192.0.2.3\nPort: 3000\nAuthenticated Proxy Enabled: 0"
	f := fakeNetworksetup{}
	for _, s := range []string{"Wi-Fi", "USB 10/100/1000 LAN"} {
		f["-getwebproxy"+s] = off
		f["-getsecurewebproxy"+s] = strings.Replace(off, "No", "Yes", 1)
		f["-getautoproxyurl"+s] = "URL: http://wpad.example.com/proxy.pac\nEnabled: Yes"
		f["-getproxyautodiscovery"+s] = "Auto Proxy Discovery: On"
		f["-getproxybypassdomains"+s] = "There aren't any bypass domains set on " + s + "."
	}
	return f
}

func TestMacOSRestoresEverything(t *testing.T) {
	f := newFakeNetworksetup()
	before := maps.Clone(f)
	m := &macOS{run: f.run}
	settings, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Use("127.0.0.1:18081", []string{"example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Wi-Fi", "USB 10/100/1000 LAN"} {
		for key, want := range map[string]string{
			"-getwebproxy":           "Enabled: Yes\nServer: 127.0.0.1\nPort: 18081",
			"-getsecurewebproxy":     "Enabled: Yes\nServer: 127.0.0.1\nPort: 18081",
			"-getautoproxyurl":       "Enabled: No",
			"-getproxyautodiscovery": ": Off",
			"-getproxybypassdomains": "\nexample.com",
		} {
			if !strings.Contains(f[key+s], want) {
				t.Errorf("%s %s = %q, want %q", key, s, f[key+s], want)
			}
		}
	}
	if err := m.Restore(settings); err != nil {
		t.Fatal(err)
	}
	for _, key := range slices.Sorted(maps.Keys(before)) {
		if f[key] != before[key] {
			t.Errorf("%s = %q, want %q", key, f[key], before[key])
		}
	}
}

func TestMacOSRefusesAProxyWithALogin(t *testing.T) {
	f := newFakeNetworksetup()
	f["-getwebproxyWi-Fi"] = "Enabled: Yes\nServer: 192.0.2.3\nPort: 3000\nAuthenticated Proxy Enabled: 1"
	if _, err := (&macOS{run: f.run}).Read(); err == nil || !strings.Contains(err.Error(), "has a login") {
		t.Fatalf("Read = %v", err)
	}
}

func TestMacOSRestoresTheOthersWhenOneFails(t *testing.T) {
	f := newFakeNetworksetup()
	m := &macOS{run: f.run}
	settings, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Use("127.0.0.1:18081", nil); err != nil {
		t.Fatal(err)
	}
	m.run = func(name string, args ...string) (string, error) {
		if len(args) > 1 && args[1] == "Wi-Fi" {
			return "", errors.New("denied")
		}
		return f.run(name, args...)
	}
	if err := m.Restore(settings); err == nil {
		t.Error("the failure was not reported")
	}
	if got := f["-getwebproxyUSB 10/100/1000 LAN"]; strings.Contains(got, "127.0.0.1") {
		t.Errorf("the other service was not restored: %q", got)
	}
}

func TestMacOSRestoresAServiceThatWasDisabled(t *testing.T) {
	f := newFakeNetworksetup()
	m := &macOS{run: f.run}
	settings, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Use("127.0.0.1:18081", nil); err != nil {
		t.Fatal(err)
	}
	m.run = func(name string, args ...string) (string, error) {
		out, err := f.run(name, args...)
		return strings.Replace(out, "\nWi-Fi", "\n*Wi-Fi", 1), err
	}
	if err := m.Restore(settings); err != nil {
		t.Fatal(err)
	}
	if got := f["-getwebproxyWi-Fi"]; strings.Contains(got, "127.0.0.1") {
		t.Errorf("Wi-Fi = %q", got)
	}
}

func TestMacOSAsksForAdminOnce(t *testing.T) {
	f := newFakeNetworksetup()
	before := maps.Clone(f)
	started := 0
	m := &macOS{
		run: func(name string, args ...string) (string, error) {
			if strings.HasPrefix(args[0], "-set") {
				return "", errors.New("exit status 14: ** Error: Command requires admin privileges.")
			}
			return f.run(name, args...)
		},
		elevate: func() (*helper, error) {
			started++
			h, _ := startTestHelper(&macOS{run: f.run})
			return h, nil
		},
	}
	settings, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	if done, err := m.Matches(settings); err != nil || !done || started != 0 {
		t.Fatalf("Matches = %v, %v after %d helpers", done, err, started)
	}
	if err := m.Use("127.0.0.1:18081", nil); err != nil {
		t.Fatal(err)
	}
	if done, err := m.Matches(settings); err != nil || done {
		t.Fatalf("Matches while in use = %v, %v", done, err)
	}
	if err := m.Restore(settings); err != nil {
		t.Fatal(err)
	}
	if started != 1 || !maps.Equal(f, before) {
		t.Errorf("%d helpers, settings = %v", started, f)
	}
	m.elevate = nil
	if err := m.Use("127.0.0.1:18081", nil); !errors.Is(err, errNeedsAdmin) {
		t.Errorf("without a helper: err = %v", err)
	}
}

func TestMacOSMatchesALeftoverAddress(t *testing.T) {
	f := newFakeNetworksetup()
	f["-getwebproxyWi-Fi"] = "Enabled: No\nServer: \nPort: 0\nAuthenticated Proxy Enabled: 0"
	m := &macOS{run: f.run}
	settings, err := m.Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(m.Use("127.0.0.1:18081", nil), m.Restore(settings)); err != nil {
		t.Fatal(err)
	}
	if done, err := m.Matches(settings); err != nil || !done {
		t.Fatalf("Matches = %v, %v", done, err)
	}
}
