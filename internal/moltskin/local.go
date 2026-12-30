package moltskin

import (
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const DefaultURL = "http://127.0.0.1:8765"

// FindLocal reads the URL and token of the Moltskin on this computer from its
// data folder, as Moltskin's own tools do. The token is empty if there is none.
func FindLocal() (apiURL, token string) {
	apiURL = DefaultURL
	dir := dataDir()
	if dir == "" {
		return apiURL, ""
	}
	if b, err := os.ReadFile(filepath.Join(dir, "api.token")); err == nil {
		token = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(dir, "manager-port")); err == nil {
		if port, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 16); err == nil && port > 0 {
			apiURL = "http://127.0.0.1:" + strconv.FormatUint(port, 10)
		}
	}
	return apiURL, token
}

func dataDir() string {
	if dir := os.Getenv("MOLTSKIN_DATA_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	base := os.Getenv("XDG_DATA_HOME")
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home, "Library", "Application Support")
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	}
	if base == "" {
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "Moltskin")
}

// AcceptsRotationURL reports whether Moltskin takes a link to this host. It
// refuses local and private addresses.
func AcceptsRotationURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsGlobalUnicast() && !addr.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(addr)
	}
	return host != "localhost" && !slices.ContainsFunc([]string{".localhost", ".local", ".internal"}, func(suffix string) bool {
		return strings.HasSuffix(host, suffix)
	})
}
