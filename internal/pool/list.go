package pool

import (
	"bufio"
	"io"
	"net/netip"
	"net/url"
	"strings"

	"github.com/AwaludinAR/rexy/internal/store"
	"github.com/AwaludinAR/rexy/pkg/upstream"
)

// List is a parsed proxy list and how many lines were left out of it.
type List struct {
	Endpoints   []store.ProviderEndpoint
	Invalid     int
	Private     int
	Unsupported int
}

type ListOptions struct {
	// Protocol applies to lines that don't name one.
	Protocol string
	// AllowPrivate keeps addresses on local networks. A list from someone else
	// could use them to reach the user's own devices.
	AllowPrivate bool
}

// ReadList reads one proxy per line, as ip:port, ip:port:user:password or
// [protocol://][user:password@]ip:port. It skips empty lines and # comments.
func ReadList(r io.Reader, opts ListOptions) (List, error) {
	var list List
	type key struct{ protocol, addr, account string }
	seen := map[key]bool{}
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(lines.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		scheme, rest, hasScheme := strings.Cut(line, "://")
		if !hasScheme {
			scheme, rest = opts.Protocol, line
		}
		protocol, ok := protocolOf(scheme)
		if !ok {
			list.Unsupported++
			continue
		}
		e, addr, ok := parseAddress(strings.TrimSuffix(rest, "/"), hasScheme)
		if !ok {
			list.Invalid++
			continue
		}
		if !opts.AllowPrivate && !isPublic(addr) {
			list.Private++
			continue
		}
		e.Protocol = protocol
		if k := (key{e.Protocol, e.Addr, e.Account}); !seen[k] {
			seen[k] = true
			list.Endpoints = append(list.Endpoints, e)
		}
	}
	return list, lines.Err()
}

func protocolOf(scheme string) (string, bool) {
	switch strings.ToLower(scheme) {
	case "http":
		return upstream.HTTP, true
	case "socks5", "socks5h":
		return upstream.SOCKS5, true
	default:
		return "", false
	}
}

func parseAddress(s string, isURL bool) (store.ProviderEndpoint, netip.Addr, bool) {
	var account, password string
	hostPort := s
	if i := strings.LastIndex(s, "@"); i >= 0 {
		hostPort = s[i+1:]
		account, password, _ = strings.Cut(s[:i], ":")
		if isURL {
			var errAccount, errPassword error
			account, errAccount = url.PathUnescape(account)
			password, errPassword = url.PathUnescape(password)
			if errAccount != nil || errPassword != nil {
				return store.ProviderEndpoint{}, netip.Addr{}, false
			}
		}
	} else if parts := strings.SplitN(s, ":", 4); len(parts) == 4 && !strings.HasPrefix(s, "[") {
		hostPort, account, password = parts[0]+":"+parts[1], parts[2], parts[3]
	}
	addr, err := netip.ParseAddrPort(hostPort)
	if err != nil || addr.Port() == 0 {
		return store.ProviderEndpoint{}, netip.Addr{}, false
	}
	addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
	return store.ProviderEndpoint{Addr: addr.String(), Account: account, Password: password}, addr.Addr(), true
}

// reserved holds ranges that netip counts as global unicast but that never
// belong to a public proxy.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublic(addr netip.Addr) bool {
	if addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}
