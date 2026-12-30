package sysproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strings"
)

var localNetworks = []string{"localhost", "*.local", "127.0.0.0/8", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}

const gnomeSchema = "org.gnome.system.proxy"

var gnomeKeys = []gnomeKey{
	{gnomeSchema, "ignore-hosts"},
	{gnomeSchema + ".http", "host"},
	{gnomeSchema + ".http", "port"},
	{gnomeSchema + ".http", "use-authentication"},
	{gnomeSchema + ".https", "host"},
	{gnomeSchema + ".https", "port"},
	{gnomeSchema + ".ftp", "host"},
	{gnomeSchema + ".socks", "host"},
	// The mode turns the others on, so it comes last.
	{gnomeSchema, "mode"},
}

type gnomeKey struct{ schema, name string }

func (k gnomeKey) String() string { return k.schema + " " + k.name }

type gnome struct{ run runFunc }

func Host() System { return gnome{run: runCommand} }

// Read keeps the values in the text form of gsettings, which it also accepts.
func (g gnome) Read() (json.RawMessage, error) {
	values := make(map[string]string, len(gnomeKeys))
	for _, k := range gnomeKeys {
		v, err := g.run("gsettings", "get", k.schema, k.name)
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("no system proxy found: on Linux, rexy can only change the one in GNOME settings")
		}
		if err != nil {
			return nil, err
		}
		values[k.String()] = v
	}
	return json.Marshal(values)
}

func (g gnome) Use(addr string, bypass []string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	hosts := slices.Concat(localNetworks, bypass)
	for i, h := range hosts {
		hosts[i] = "'" + h + "'"
	}
	// An old FTP or SOCKS host would come back to life with the manual mode.
	err = g.set(map[string]string{
		gnomeSchema + ".ftp host":                "''",
		gnomeSchema + ".socks host":              "''",
		gnomeSchema + " ignore-hosts":            "[" + strings.Join(hosts, ", ") + "]",
		gnomeSchema + ".http host":               "'" + host + "'",
		gnomeSchema + ".http port":               port,
		gnomeSchema + ".http use-authentication": "false",
		gnomeSchema + ".https host":              "'" + host + "'",
		gnomeSchema + ".https port":              port,
		gnomeSchema + " mode":                    "'manual'",
	})
	if err != nil {
		return err
	}
	// Without a desktop session gsettings accepts a value and forgets it.
	mode, err := g.run("gsettings", "get", gnomeSchema, "mode")
	if err != nil {
		return err
	}
	if mode != "'manual'" {
		return errors.New("GNOME did not keep the proxy settings; run this inside a desktop session")
	}
	return nil
}

func (g gnome) Matches(settings json.RawMessage) (bool, error) {
	now, err := g.Read()
	return bytes.Equal(now, settings), err
}

func (g gnome) Restore(settings json.RawMessage) error {
	var values map[string]string
	if err := json.Unmarshal(settings, &values); err != nil {
		return err
	}
	return g.set(values)
}

func (g gnome) set(values map[string]string) error {
	for _, k := range gnomeKeys {
		v, ok := values[k.String()]
		if !ok {
			return fmt.Errorf("no value for %s", k)
		}
		if _, err := g.run("gsettings", "set", k.schema, k.name, v); err != nil {
			return err
		}
	}
	return nil
}
