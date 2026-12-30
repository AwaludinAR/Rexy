package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"
)

// relay copies bytes both ways until the tunnel closes, then reports it.
func (s *Server) relay(ctx context.Context, client net.Conn, br *bufio.Reader, up net.Conn, access *Access, label string) {
	defer closeOnDone(ctx, up)()
	observer := s.cfg.Observer
	if observer == nil {
		access.BytesUp, access.BytesDown = s.pipe(client, br, up, nil, nil)
		return
	}
	upSniff, downSniff := newClientSniffer(), newServerSniffer()
	access.BytesUp, access.BytesDown = s.pipe(client, br, up, upSniff, downSniff)

	host, port := splitTarget(access.Target)
	alpn := downSniff.server.ALPN
	if alpn == "" {
		alpn = upSniff.client.ALPN
	}
	observer.Tunnel(Tunnel{
		StartedAt:  access.StartedAt,
		Duration:   time.Since(access.StartedAt),
		Provider:   access.Provider,
		Label:      label,
		ClientIP:   clientIdentity(client),
		Target:     access.Target,
		Host:       host,
		Port:       port,
		SNI:        upSniff.client.SNI,
		ALPN:       alpn,
		TLSVersion: tlsVersionName(downSniff.server.Version),
		Cipher:     cipherName(downSniff.server.Cipher),
		JA3:        upSniff.client.JA3,
		JA3Hash:    upSniff.client.JA3Hash,
		BytesUp:    access.BytesUp,
		BytesDown:  access.BytesDown,
	})
}

func splitTarget(target string) (string, int) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return target, 0
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

// pipe returns when both directions are done. Once one is, the other may only
// stay silent for halfOpenTimeout, because the far side may never close.
func (s *Server) pipe(client net.Conn, br *bufio.Reader, up net.Conn, upSniff, downSniff *tlsSniffer) (upBytes, downBytes int64) {
	var halfOpen atomic.Bool
	expire := func(c net.Conn) {
		halfOpen.Store(true)
		c.SetReadDeadline(time.Now().Add(s.halfOpenTimeout))
	}
	extend := func(c net.Conn) func() {
		return func() {
			if halfOpen.Load() {
				c.SetReadDeadline(time.Now().Add(s.halfOpenTimeout))
			}
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var readErr error
		upBytes, readErr, _ = copySniff(up, br, upSniff, extend(client))
		if readErr != nil {
			up.Close()
			return
		}
		closeWrite(up)
		expire(up)
	}()
	var writeErr error
	downBytes, _, writeErr = copySniff(client, up, downSniff, extend(up))
	if writeErr != nil {
		client.Close()
		up.Close()
	} else {
		closeWrite(client)
		expire(client)
	}
	<-done
	return upBytes, downBytes
}

// copySniff calls beforeRead each time, so that a slow write does not count as
// silence. The end of src is not an error.
func copySniff(dst io.Writer, src io.Reader, snif *tlsSniffer, beforeRead func()) (total int64, readErr, writeErr error) {
	buf := make([]byte, 32*1024)
	for {
		beforeRead()
		n, err := src.Read(buf)
		if n > 0 {
			if snif != nil {
				snif.feed(buf[:n])
			}
			w, werr := dst.Write(buf[:n])
			total += int64(w)
			if werr != nil {
				return total, nil, werr
			}
		}
		if errors.Is(err, io.EOF) {
			return total, nil, nil
		}
		if err != nil {
			return total, err, nil
		}
	}
}
