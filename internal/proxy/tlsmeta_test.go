package proxy

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

func TestClientSnifferChunked(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	go func() {
		c := tls.Client(clientConn, &tls.Config{
			ServerName: "chunk.test",
			NextProtos: []string{"h2", "http/1.1"},
		})
		_ = c.Handshake()
	}()

	sn := newClientSniffer()
	buf := make([]byte, 3)
	serverConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for !sn.done {
		n, err := serverConn.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			sn.feed(chunk)
		}
		if err != nil && !sn.done {
			break
		}
	}
	serverConn.Close()

	if !sn.done {
		t.Fatal("sniffer did not finish")
	}
	if sn.client.SNI != "chunk.test" {
		t.Fatalf("SNI = %q", sn.client.SNI)
	}
	if sn.client.ALPN != "h2" {
		t.Fatalf("ALPN = %q", sn.client.ALPN)
	}
	if len(sn.client.JA3Hash) != 32 || sn.client.JA3 == "" {
		t.Fatalf("JA3 = %q hash = %q", sn.client.JA3, sn.client.JA3Hash)
	}
	if strings.Contains(sn.client.JA3, ",,") {
		t.Fatalf("JA3 has empty section: %q", sn.client.JA3)
	}
}

func TestSnifferIgnoresNonTLS(t *testing.T) {
	sn := newClientSniffer()
	sn.feed([]byte("SSH-2.0-OpenSSH_9.0\r\n"))
	if !sn.done {
		t.Fatal("sniffer should give up on non-TLS data")
	}
	if sn.client.SNI != "" || sn.client.JA3Hash != "" {
		t.Fatalf("unexpected info: %+v", sn.client)
	}
}

func TestSnifferStopsAtCap(t *testing.T) {
	sn := newClientSniffer()
	// The record header claims 65535 bytes, but only zeros follow.
	chunk := append([]byte{0x16, 0x03, 0x01, 0xff, 0xff}, make([]byte, 1024-5)...)
	for i := 0; i < 40 && !sn.done; i++ {
		sn.feed(chunk)
	}
	if !sn.done {
		t.Fatal("sniffer did not stop at the sniff cap")
	}
	if len(sn.buf) != 0 {
		t.Fatalf("buffer not released: %d bytes", len(sn.buf))
	}
}
