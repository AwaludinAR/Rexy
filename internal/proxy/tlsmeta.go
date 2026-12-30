package proxy

import (
	"crypto/md5"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
)

func cipherName(id uint16) string {
	if id == 0 {
		return ""
	}
	return tls.CipherSuiteName(id)
}

const maxSniffBytes = 16 * 1024

var errNotHandshake = errors.New("not a TLS handshake record")

type clientHelloInfo struct {
	SNI     string
	ALPN    string
	JA3     string
	JA3Hash string
}

type serverHelloInfo struct {
	Version uint16
	Cipher  uint16
	ALPN    string
}

// readHandshake returns the first TLS handshake message, which can span several
// records. complete is false until enough bytes have arrived.
func readHandshake(b []byte) (msgType byte, body []byte, complete bool, err error) {
	var hs []byte
	off := 0
	for {
		if len(b) < off+5 {
			return 0, nil, false, nil
		}
		if b[off] != 0x16 {
			return 0, nil, false, errNotHandshake
		}
		l := int(binary.BigEndian.Uint16(b[off+3 : off+5]))
		start := off + 5
		if len(b) < start+l {
			return 0, nil, false, nil
		}
		hs = append(hs, b[start:start+l]...)
		off = start + l
		if len(hs) >= 4 {
			mlen := int(hs[1])<<16 | int(hs[2])<<8 | int(hs[3])
			if mlen > maxSniffBytes {
				return 0, nil, false, errNotHandshake
			}
			if len(hs) >= 4+mlen {
				return hs[0], hs[4 : 4+mlen], true, nil
			}
		}
		if off >= maxSniffBytes {
			return 0, nil, false, errNotHandshake
		}
	}
}

func isGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a }

func parseClientHello(b []byte) (clientHelloInfo, bool, error) {
	typ, body, complete, err := readHandshake(b)
	if err != nil || !complete {
		return clientHelloInfo{}, false, err
	}
	if typ != 1 {
		return clientHelloInfo{}, true, nil
	}
	info, ok := parseClientHelloBody(body)
	return info, ok, nil
}

func parseClientHelloBody(body []byte) (clientHelloInfo, bool) {
	var info clientHelloInfo
	if len(body) < 34 {
		return info, false
	}
	legacyVersion := binary.BigEndian.Uint16(body[0:2])
	off := 34
	if len(body) < off+1 {
		return info, false
	}
	off += 1 + int(body[off])
	if len(body) < off+2 {
		return info, false
	}
	csLen := int(binary.BigEndian.Uint16(body[off : off+2]))
	off += 2
	if len(body) < off+csLen {
		return info, false
	}
	var ciphers []uint16
	for i := 0; i+2 <= csLen; i += 2 {
		ciphers = append(ciphers, binary.BigEndian.Uint16(body[off+i:off+i+2]))
	}
	off += csLen
	if len(body) < off+1 {
		return info, false
	}
	off += 1 + int(body[off])

	var exts, curves []uint16
	var formats []byte
	var versions []uint16

	if len(body) >= off+2 {
		extLen := int(binary.BigEndian.Uint16(body[off : off+2]))
		off += 2
		end := off + extLen
		if end > len(body) {
			end = len(body)
		}
		for off+4 <= end {
			etype := binary.BigEndian.Uint16(body[off : off+2])
			elen := int(binary.BigEndian.Uint16(body[off+2 : off+4]))
			off += 4
			if off+elen > end {
				break
			}
			edata := body[off : off+elen]
			off += elen
			exts = append(exts, etype)
			switch etype {
			case 0x0000:
				if len(edata) >= 5 {
					ntype := edata[2]
					nlen := int(binary.BigEndian.Uint16(edata[3:5]))
					if ntype == 0 && 5+nlen <= len(edata) {
						info.SNI = string(edata[5 : 5+nlen])
					}
				}
			case 0x0010:
				if len(edata) >= 2 {
					l := int(binary.BigEndian.Uint16(edata[0:2]))
					for p, lim := 2, min(len(edata), 2+l); p < lim; {
						n := int(edata[p])
						p++
						if p+n > lim {
							break
						}
						if info.ALPN == "" {
							info.ALPN = string(edata[p : p+n])
						}
						p += n
					}
				}
			case 0x002b:
				if len(edata) >= 1 {
					l := int(edata[0])
					for i, lim := 1, min(len(edata), 1+l); i+2 <= lim; i += 2 {
						versions = append(versions, binary.BigEndian.Uint16(edata[i:i+2]))
					}
				}
			case 0x000a:
				if len(edata) >= 2 {
					l := int(binary.BigEndian.Uint16(edata[0:2]))
					for i, lim := 2, min(len(edata), 2+l); i+2 <= lim; i += 2 {
						curves = append(curves, binary.BigEndian.Uint16(edata[i:i+2]))
					}
				}
			case 0x000b:
				if len(edata) >= 1 {
					l := int(edata[0])
					if 1+l <= len(edata) {
						formats = append(formats, edata[1:1+l]...)
					}
				}
			}
		}
	}
	info.JA3 = ja3String(legacyVersion, ciphers, exts, curves, formats)
	sum := md5.Sum([]byte(info.JA3))
	info.JA3Hash = hex.EncodeToString(sum[:])
	return info, true
}

func ja3String(version uint16, ciphers, exts, curves []uint16, formats []byte) string {
	joinU16 := func(vs []uint16) string {
		parts := make([]string, 0, len(vs))
		for _, v := range vs {
			if isGREASE(v) {
				continue
			}
			parts = append(parts, strconv.Itoa(int(v)))
		}
		return strings.Join(parts, "-")
	}
	fmtParts := make([]string, 0, len(formats))
	for _, f := range formats {
		fmtParts = append(fmtParts, strconv.Itoa(int(f)))
	}
	return strings.Join([]string{
		strconv.Itoa(int(version)),
		joinU16(ciphers),
		joinU16(exts),
		joinU16(curves),
		strings.Join(fmtParts, "-"),
	}, ",")
}

func parseServerHello(b []byte) (serverHelloInfo, bool, error) {
	typ, body, complete, err := readHandshake(b)
	if err != nil || !complete {
		return serverHelloInfo{}, false, err
	}
	if typ != 2 {
		return serverHelloInfo{}, true, nil
	}
	info, ok := parseServerHelloBody(body)
	return info, ok, nil
}

func parseServerHelloBody(body []byte) (serverHelloInfo, bool) {
	var info serverHelloInfo
	if len(body) < 38 {
		return info, false
	}
	info.Version = binary.BigEndian.Uint16(body[0:2])
	off := 34
	off += 1 + int(body[off])
	if len(body) < off+3 {
		return info, false
	}
	info.Cipher = binary.BigEndian.Uint16(body[off : off+2])
	off += 2
	off++
	if len(body) >= off+2 {
		extLen := int(binary.BigEndian.Uint16(body[off : off+2]))
		off += 2
		end := off + extLen
		if end > len(body) {
			end = len(body)
		}
		for off+4 <= end {
			etype := binary.BigEndian.Uint16(body[off : off+2])
			elen := int(binary.BigEndian.Uint16(body[off+2 : off+4]))
			off += 4
			if off+elen > end {
				break
			}
			edata := body[off : off+elen]
			off += elen
			switch etype {
			case 0x002b:
				if len(edata) >= 2 {
					info.Version = binary.BigEndian.Uint16(edata[0:2])
				}
			case 0x0010:
				if len(edata) >= 3 {
					l := int(binary.BigEndian.Uint16(edata[0:2]))
					if l > 0 && 3 <= len(edata) {
						n := int(edata[2])
						if 3+n <= len(edata) {
							info.ALPN = string(edata[3 : 3+n])
						}
					}
				}
			}
		}
	}
	return info, true
}

func tlsVersionName(v uint16) string {
	switch v {
	case 0:
		return ""
	case 0x0304:
		return "TLS 1.3"
	case 0x0303:
		return "TLS 1.2"
	case 0x0302:
		return "TLS 1.1"
	case 0x0301:
		return "TLS 1.0"
	}
	return "0x" + strconv.FormatUint(uint64(v), 16)
}

type tlsSniffer struct {
	buf    []byte
	done   bool
	next   func([]byte) (bool, error)
	client clientHelloInfo
	server serverHelloInfo
}

func newClientSniffer() *tlsSniffer {
	s := &tlsSniffer{}
	s.next = func(b []byte) (bool, error) {
		info, complete, err := parseClientHello(b)
		if err != nil {
			return true, nil
		}
		if complete {
			s.client = info
			return true, nil
		}
		return false, nil
	}
	return s
}

func newServerSniffer() *tlsSniffer {
	s := &tlsSniffer{}
	s.next = func(b []byte) (bool, error) {
		info, complete, err := parseServerHello(b)
		if err != nil {
			return true, nil
		}
		if complete {
			s.server = info
			return true, nil
		}
		return false, nil
	}
	return s
}

func (s *tlsSniffer) feed(p []byte) {
	if s.done {
		return
	}
	if room := maxSniffBytes - len(s.buf); room > 0 {
		if len(p) > room {
			p = p[:room]
		}
		s.buf = append(s.buf, p...)
	}
	done, _ := s.next(s.buf)
	if done || len(s.buf) >= maxSniffBytes {
		s.done = true
		s.buf = nil
	}
}
