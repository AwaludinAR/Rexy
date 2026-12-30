package profilesync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	requestTimeout  = 30 * time.Second
	maxResponseSize = 32 << 20
	maxErrorSize    = 4 << 10
	maxReasonLen    = 200
)

var (
	ErrUnreachable   = errors.New("can't reach the app")
	ErrTokenRejected = errors.New("the app rejected the token")
)

// Client calls the local JSON API of an app.
type Client struct {
	URL   string
	Token string
}

// Call decodes the answer into out unless out is nil.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A proxy from the environment must not see the token.
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrTokenRejected
	}
	if resp.StatusCode/100 != 2 {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorSize))
		return fmt.Errorf("the app answered %d: %s", resp.StatusCode, ErrorCode(string(text)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(out); err != nil {
		return fmt.Errorf("can't read the app's answer: %w", err)
	}
	return nil
}

// ErrorCode shortens an error to its code, as in {"code": "PROFILE_RUNNING"},
// which some apps put inside "error".
func ErrorCode(text string) string {
	type coded struct {
		Code string `json:"code"`
	}
	var plain coded
	if json.Unmarshal([]byte(text), &plain) == nil && plain.Code != "" {
		return plain.Code
	}
	var nested struct {
		Error coded `json:"error"`
	}
	if json.Unmarshal([]byte(text), &nested) == nil && nested.Error.Code != "" {
		return nested.Error.Code
	}
	if text = strings.TrimSpace(text); text == "" {
		return "no reason given"
	}
	if r := []rune(text); len(r) > maxReasonLen {
		return string(r[:maxReasonLen]) + "..."
	}
	return text
}
