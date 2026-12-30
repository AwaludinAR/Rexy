package service

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestUnitFileQuotesPaths(t *testing.T) {
	unit := unitFile(Command{Binary: `/home/a b/100%/rexy`, Args: []string{"service", "run"}, Home: `/home/a b/"x"\y`})
	for _, want := range []string{
		`ExecStart="/home/a b/100%%/rexy" "service" "run"` + "\n",
		`Environment="REXY_HOME=/home/a b/\"x\"\\y"` + "\n",
		"WantedBy=default.target\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("no %q in\n%s", want, unit)
		}
	}
}

func TestPlistFileEscapesPaths(t *testing.T) {
	l := &launchd{log: "/tmp/<a>&b/service.log"}
	plist := l.plistFile(Command{Binary: "/tmp/<a>&b/rexy", Args: []string{"service", "run"}, Home: "/tmp/<a>&b"})
	var out struct {
		Dict struct {
			Args []string `xml:"array>string"`
			Env  []string `xml:"dict>string"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal([]byte(plist), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.Dict.Args, "|"); got != "/tmp/<a>&b/rexy|service|run" {
		t.Errorf("arguments = %q", got)
	}
	if got := strings.Join(out.Dict.Env, "|"); got != "/tmp/<a>&b" {
		t.Errorf("environment = %q", got)
	}
}
