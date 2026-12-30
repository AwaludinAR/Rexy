package moltskin

import "testing"

func TestAcceptsRotationURL(t *testing.T) {
	for rawURL, want := range map[string]bool{
		"https://proxy.example.com":      true,
		"http://8.8.8.8:8080":            true,
		"http://127.0.0.1:8080":          false,
		"http://localhost:8080":          false,
		"http://192.168.1.2:8080":        false,
		"http://100.64.0.1:8080":         false,
		"http://[::1]:8080":              false,
		"http://[::ffff:10.0.0.1]:8080":  false,
		"http://home.local:8080":         false,
		"http://rexy.internal.:8080":     false,
		"http://internal.example.com:80": true,
	} {
		if got := AcceptsRotationURL(rawURL); got != want {
			t.Errorf("AcceptsRotationURL(%q) = %v", rawURL, got)
		}
	}
}
