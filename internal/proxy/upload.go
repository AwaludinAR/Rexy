package proxy

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"time"
)

const (
	uploadGrace     = 50 * time.Millisecond
	responseGrace   = time.Second
	upstreamBufSize = 32 * 1024
)

// upload sends a request in the background, because the upstream may answer
// before it has read the whole body.
type upload struct {
	client, up net.Conn
	req        *http.Request
	result     chan error
	// done means the request was sent in full, or that sending failed with err.
	done bool
	err  error
}

func startUpload(client, up net.Conn, req *http.Request) *upload {
	u := &upload{client: client, up: up, req: req, result: make(chan error, 1)}
	go func() { u.result <- req.Write(up) }()
	return u
}

// response returns the final response and passes interim ones to the client.
func (u *upload) response() (*http.Response, error) {
	type result struct {
		resp *http.Response
		err  error
	}
	answered := make(chan result, 1)
	go func() {
		resp, err := u.readResponse()
		answered <- result{resp, err}
	}()

	var r result
	select {
	case r = <-answered:
		// The answer often beats the news that the upload is done.
		select {
		case u.err = <-u.result:
			u.done = true
		case <-time.After(uploadGrace):
		}
	case u.err = <-u.result:
		u.done = true
		if u.err != nil {
			// The upstream may have refused the body and said why.
			u.up.SetReadDeadline(time.Now().Add(responseGrace))
		}
		r = <-answered
		u.up.SetReadDeadline(time.Time{})
	}
	switch {
	case r.err == nil:
		return r.resp, nil
	case u.err != nil:
		return nil, &statusError{code: http.StatusBadGateway, msg: "failed to send request upstream", cause: u.err}
	default:
		return nil, &statusError{code: http.StatusBadGateway, msg: "upstream did not return a valid response", cause: r.err}
	}
}

func (u *upload) readResponse() (*http.Response, error) {
	header := &headerLimit{r: u.up}
	br := bufio.NewReaderSize(header, upstreamBufSize)
	header.start()
	for {
		resp, err := http.ReadResponse(br, u.req)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode == http.StatusSwitchingProtocols:
			return nil, errors.New("upstream switched protocols without being asked")
		case resp.StatusCode >= 200:
			header.stop()
			return resp, nil
		case resp.StatusCode != http.StatusContinue && u.req.ProtoAtLeast(1, 1):
			if err := resp.Write(u.client); err != nil {
				return nil, err
			}
		}
	}
}

// stop ends an upload that is still running, so nothing else reads from the
// client or changes the byte counts.
func (u *upload) stop() {
	if u.done {
		return
	}
	u.up.Close()
	u.client.SetReadDeadline(time.Unix(1, 0))
	u.err = <-u.result
	u.done = true
}
