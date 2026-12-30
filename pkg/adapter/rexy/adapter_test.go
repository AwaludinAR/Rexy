package rexy

import "testing"

func TestParseEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"https://proxy.example.com":      "https proxy.example.com:443",
		"http://proxy.example.com":       "http proxy.example.com:80",
		"http://[2001:db8::1]:8080/":     "http [2001:db8::1]:8080",
		"HTTPS://proxy.example.com:8443": "https proxy.example.com:8443",
	} {
		if got, err := ParseEndpoint(in); err != nil || got.Protocol+" "+got.Addr != want {
			t.Errorf("ParseEndpoint(%q) = %+v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "proxy.example.com:443", "socks5://proxy.example.com", "https://", "https://a:b@proxy.example.com", "https://proxy.example.com/path", "https://proxy.example.com?x=1"} {
		if got, err := ParseEndpoint(in); err == nil {
			t.Errorf("ParseEndpoint(%q) = %+v, want an error", in, got)
		}
	}
}
