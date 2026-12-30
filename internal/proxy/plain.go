package proxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handlePlain(ctx context.Context, client net.Conn, req *http.Request) bool {
	started := time.Now()
	access := &Access{StartedAt: started, Method: req.Method, Target: req.Host}
	defer s.reportAccess(access)
	fail := func(err error) {
		access.fail(err)
		writeError(client, err)
	}
	spec, label, providerName, dialer, err := s.resolveRequest(client, req)
	access.Provider = providerName
	if err != nil {
		fail(err)
		return false
	}
	if !req.URL.IsAbs() || req.URL.Host == "" {
		fail(&statusError{code: http.StatusBadRequest, msg: "absolute URI required for plain HTTP requests"})
		return false
	}
	if req.URL.Scheme != "http" {
		fail(&statusError{code: http.StatusBadRequest, msg: "only http absolute URIs are supported for plain requests; use CONNECT for https"})
		return false
	}
	host, port := req.URL.Hostname(), req.URL.Port()
	if port == "" {
		port = "80"
	}
	target := net.JoinHostPort(host, port)
	access.Target = target

	observer := s.cfg.Observer
	var reqHeaders http.Header
	reqCapture := &bodyCapture{}
	if observer != nil {
		reqHeaders = req.Header.Clone()
		reqHeaders.Del("Proxy-Authorization")
		reqHeaders.Set("Host", req.URL.Host)
	}
	clientClose := req.Close || !req.ProtoAtLeast(1, 1)

	wantContinue := strings.EqualFold(req.Header.Get("Expect"), "100-continue")
	if wantContinue {
		req.Header.Del("Expect")
	}

	up, err := s.dial(ctx, dialer, providerName, target, spec, label)
	if err != nil {
		fail(dialError(err))
		return false
	}
	defer up.Close()
	defer closeOnDone(ctx, up)()

	if wantContinue {
		if _, err := io.WriteString(client, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			access.Err = err
			return false
		}
	}

	method, reqURL := req.Method, req.URL.String()
	if observer != nil && req.Body != nil && req.Body != http.NoBody {
		req.Body = &capturingReadCloser{rc: req.Body, cap: reqCapture}
	}
	req.Body = countBody(req.Body, &access.BytesUp)
	stripHopByHop(req.Header)
	req.RequestURI = ""
	req.Close = false
	req.Host = req.URL.Host
	if _, ok := req.Header["User-Agent"]; !ok {
		// Without an entry, net/http sends its own name.
		req.Header["User-Agent"] = nil
	}
	upload := startUpload(client, up, req)
	defer upload.stop()
	resp, err := upload.response()
	if err != nil {
		fail(err)
		return false
	}
	respCapture := &bodyCapture{}
	var respHeaders http.Header
	closing := clientClose || resp.Close || !upload.done || upload.err != nil
	if observer != nil {
		respHeaders = resp.Header.Clone()
		if resp.Body != nil {
			resp.Body = &capturingReadCloser{rc: resp.Body, cap: respCapture}
		}
	}
	if resp.Body = countBody(resp.Body, &access.BytesDown); resp.Body != http.NoBody {
		// Closing the body would first fetch the rest of it, even for a client
		// that left. Closing the connection is enough.
		resp.Body = io.NopCloser(resp.Body)
	}
	stripHopByHop(resp.Header)
	resp.Close = closing
	if !req.ProtoAtLeast(1, 1) && resp.ContentLength < 0 {
		// HTTP/1.0 has no chunked encoding, so closing marks the end.
		resp.TransferEncoding = nil
		resp.Trailer = nil
	}
	access.Status = resp.StatusCode
	writeErr := resp.Write(client)
	access.Err = writeErr
	upload.stop()

	if observer != nil {
		observer.Plain(Exchange{
			StartedAt:    started,
			Duration:     time.Since(started),
			Provider:     providerName,
			Label:        label,
			ClientIP:     clientIdentity(client),
			Target:       target,
			Method:       method,
			URL:          reqURL,
			ReqHeaders:   reqHeaders,
			ReqBody:      reqCapture.buf,
			ReqTruncated: reqCapture.truncated,
			ReqBytes:     reqCapture.total,
			Status:       resp.StatusCode,
			ResHeaders:   respHeaders,
			ResBody:      respCapture.buf,
			ResTruncated: respCapture.truncated,
			ResBytes:     respCapture.total,
		})
	}
	return writeErr == nil && !closing
}

func stripHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		h.Del(name)
	}
}
