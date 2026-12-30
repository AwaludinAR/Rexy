package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Values from RFC 1928 and RFC 1929.
const (
	socks5Version = 0x05

	socks5MethodNoLogin  = 0x00
	socks5MethodPassword = 0x02
	socks5MethodNone     = 0xff

	socks5LoginVersion = 0x01
	socks5LoginOK      = 0x00
	socks5LoginFailed  = 0x01

	socks5CommandConnect = 0x01

	socks5AddrIPv4   = 0x01
	socks5AddrDomain = 0x03
	socks5AddrIPv6   = 0x04

	socks5Succeeded          = 0x00
	socks5GeneralFailure     = 0x01
	socks5NotAllowed         = 0x02
	socks5CommandUnsupported = 0x07
	socks5AddrUnsupported    = 0x08
)

// socks5Error is a request that rexy refuses with its own reply code.
type socks5Error struct {
	reply byte
	msg   string
}

func (e *socks5Error) Error() string { return e.msg }

func (s *Server) handleSOCKS5(ctx context.Context, client net.Conn, br *bufio.Reader) {
	access := &Access{StartedAt: time.Now(), Method: "SOCKS5"}

	methods, err := readSOCKS5Methods(br)
	if err != nil {
		return
	}
	method := byte(socks5MethodPassword)
	if s.cfg.Spec != nil && bytes.IndexByte(methods, socks5MethodNoLogin) >= 0 {
		method = socks5MethodNoLogin
	}
	if bytes.IndexByte(methods, method) < 0 {
		access.fail(errNoCredentials)
		s.reportAccess(access)
		client.Write([]byte{socks5Version, socks5MethodNone})
		return
	}
	if _, err := client.Write([]byte{socks5Version, method}); err != nil {
		return
	}
	var user, password string
	if method == socks5MethodPassword {
		if user, password, err = readSOCKS5Login(br); err != nil {
			return
		}
	}
	defer s.reportAccess(access)

	spec, label, providerName, dialer, err := s.resolve(client, user, password)
	access.Provider = providerName
	if err != nil {
		access.fail(err)
		if method == socks5MethodPassword {
			client.Write([]byte{socks5LoginVersion, socks5LoginFailed})
		}
		return
	}
	if method == socks5MethodPassword {
		if _, err := client.Write([]byte{socks5LoginVersion, socks5LoginOK}); err != nil {
			access.Err = err
			return
		}
	}

	target, err := readSOCKS5Target(br)
	if err != nil {
		var refused *socks5Error
		if errors.As(err, &refused) {
			access.Status = http.StatusBadRequest
			writeSOCKS5Reply(client, refused.reply)
		}
		access.Err = err
		return
	}
	access.Target = target
	client.SetReadDeadline(time.Time{})

	up, err := s.dial(ctx, dialer, providerName, target, spec, label)
	if err != nil {
		access.fail(dialError(err))
		reply := byte(socks5GeneralFailure)
		if access.Status == http.StatusBadRequest {
			reply = socks5NotAllowed
		}
		writeSOCKS5Reply(client, reply)
		return
	}
	defer up.Close()

	access.Status = http.StatusOK
	if err := writeSOCKS5Reply(client, socks5Succeeded); err != nil {
		access.Err = err
		return
	}
	s.relay(ctx, client, br, up, access, label)
}

func readSOCKS5Methods(br *bufio.Reader) ([]byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		return nil, err
	}
	methods := make([]byte, head[1])
	_, err := io.ReadFull(br, methods)
	return methods, err
}

func readSOCKS5Login(br *bufio.Reader) (user, password string, err error) {
	version, err := br.ReadByte()
	if err != nil {
		return "", "", err
	}
	if version != socks5LoginVersion {
		return "", "", fmt.Errorf("unknown SOCKS5 login version %d", version)
	}
	if user, err = readSOCKS5String(br); err != nil {
		return "", "", err
	}
	password, err = readSOCKS5String(br)
	return user, password, err
}

// readSOCKS5Target reads the whole request before it refuses one. Closing with
// unread data can reset the connection before the client sees the reply.
func readSOCKS5Target(br *bufio.Reader) (string, error) {
	var head [4]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		return "", err
	}
	if head[0] != socks5Version {
		return "", fmt.Errorf("unknown SOCKS version %d", head[0])
	}

	var host string
	switch head[3] {
	case socks5AddrIPv4, socks5AddrIPv6:
		ip := make(net.IP, net.IPv4len)
		if head[3] == socks5AddrIPv6 {
			ip = make(net.IP, net.IPv6len)
		}
		if _, err := io.ReadFull(br, ip); err != nil {
			return "", err
		}
		host = ip.String()
	case socks5AddrDomain:
		var err error
		if host, err = readSOCKS5String(br); err != nil {
			return "", err
		}
	default:
		return "", &socks5Error{socks5AddrUnsupported, fmt.Sprintf("unsupported SOCKS5 address type %d", head[3])}
	}
	var port [2]byte
	if _, err := io.ReadFull(br, port[:]); err != nil {
		return "", err
	}

	if head[1] != socks5CommandConnect {
		return "", &socks5Error{socks5CommandUnsupported, "only the SOCKS5 CONNECT command is supported"}
	}
	if !isHost(host) {
		return "", &socks5Error{socks5GeneralFailure, fmt.Sprintf("malformed SOCKS5 host %q", host)}
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), nil
}

// readSOCKS5String reads a string that starts with its length in one byte.
func readSOCKS5String(br *bufio.Reader) (string, error) {
	n, err := br.ReadByte()
	if err != nil {
		return "", err
	}
	buf := make([]byte, n)
	_, err = io.ReadFull(br, buf)
	return string(buf), err
}

// isHost keeps line breaks and spaces out of the CONNECT line sent upstream.
func isHost(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '.', c == '_':
		default:
			return false
		}
	}
	return s != ""
}

// writeSOCKS5Reply leaves the bound address zero, because the upstream does not
// say which one it used.
func writeSOCKS5Reply(w io.Writer, reply byte) error {
	_, err := w.Write([]byte{socks5Version, reply, 0, socks5AddrIPv4, 0, 0, 0, 0, 0, 0})
	return err
}
