package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// HelperCommand is the argument that makes rexy run ServeHelper.
const HelperCommand = "system-proxy-helper"

// helperRequest restores Settings, or uses Addr if there are none.
type helperRequest struct {
	Addr     string          `json:"addr,omitempty"`
	Bypass   []string        `json:"bypass,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

type helperReply struct {
	Error string `json:"error,omitempty"`
}

// ServeHelper changes the system proxy for a rexy without the rights to do so.
// If that rexy goes away, r ends and the helper restores the settings itself.
func ServeHelper(system System, r io.Reader, w io.Writer) error {
	var before json.RawMessage
	requests, replies := json.NewDecoder(r), json.NewEncoder(w)
	for {
		var req helperRequest
		if err := requests.Decode(&req); err != nil {
			if before != nil {
				return system.Restore(before)
			}
			return nil
		}
		var err error
		if req.Settings != nil {
			if err = system.Restore(req.Settings); err == nil {
				before = nil
			}
		} else {
			if before == nil {
				before, err = system.Read()
			}
			if err == nil {
				err = system.Use(req.Addr, req.Bypass)
			}
		}
		var reply helperReply
		if err != nil {
			reply.Error = err.Error()
		}
		// A failed write means that rexy is gone, which the next read notices.
		replies.Encode(reply)
	}
}

type helper struct {
	requests *json.Encoder
	replies  *json.Decoder
	close    func() error
}

var errHelperGone = errors.New("the helper with administrator rights has stopped")

// startHelper runs rexy again through sudo, which asks for the password on the
// terminal, so rexy never sees it.
func startHelper() (*helper, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("sudo", "-p", "Changing the system proxy needs an administrator password: ", "--", self, HelperCommand)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("get administrator rights: %w", err)
	}
	return &helper{
		requests: json.NewEncoder(in),
		replies:  json.NewDecoder(out),
		close:    func() error { return errors.Join(in.Close(), cmd.Wait()) },
	}, nil
}

func (h *helper) do(req helperRequest) error {
	if err := h.requests.Encode(req); err != nil {
		return errHelperGone
	}
	var reply helperReply
	if err := h.replies.Decode(&reply); err != nil {
		return errHelperGone
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}
