package capture

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRecorderWritesFlow(t *testing.T) {
	st := openStore(t)
	r := NewRecorder(st, func(err error) { t.Error(err) })
	started := time.Now().Add(-2 * time.Second)
	h := http.Header{"X-Test": []string{"1"}}
	r.Plain(proxy.Exchange{
		StartedAt:    started,
		Duration:     150 * time.Millisecond,
		Provider:     "main",
		Label:        "laptop",
		ClientIP:     "203.0.113.9",
		Target:       "example.com:80",
		Method:       "POST",
		URL:          "http://example.com/x",
		ReqHeaders:   h,
		ReqBody:      []byte("req-body"),
		ReqBytes:     8,
		Status:       201,
		ResHeaders:   h,
		ResBody:      []byte("res-body"),
		ResBytes:     8,
		ResTruncated: true,
	})
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	flows, err := st.Flows(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 1 {
		t.Fatalf("got %d flows, want 1", len(flows))
	}
	f := flows[0]
	if f.Mode != "plain" || f.Host != "example.com" || f.Port != 80 ||
		f.Method != "POST" || f.URL != "http://example.com/x" || f.Status != 201 ||
		f.SourceIP != "203.0.113.9" || f.Provider != "main" || f.Label != "laptop" ||
		string(f.ReqBody) != "req-body" || string(f.ResBody) != "res-body" ||
		f.ReqBytes != 8 || f.ResBytes != 8 ||
		!f.ResTruncated || f.ReqTruncated || f.DurationMs != 150 {
		t.Fatalf("unexpected flow: %+v", f)
	}
	if !strings.Contains(f.ReqHeaders, `"X-Test"`) {
		t.Fatalf("req headers = %q", f.ReqHeaders)
	}
	var resHeaders map[string][]string
	if err := json.Unmarshal([]byte(f.ResHeaders), &resHeaders); err != nil {
		t.Fatalf("res headers json: %v", err)
	}
	if got := resHeaders["X-Test"]; len(got) != 1 || got[0] != "1" {
		t.Fatalf("res headers = %v", resHeaders)
	}
}

func TestRecorderTunnelFlow(t *testing.T) {
	st := openStore(t)
	r := NewRecorder(st, func(err error) { t.Error(err) })
	started := time.Unix(1700000000, 0)
	r.Tunnel(proxy.Tunnel{
		StartedAt:  started,
		Duration:   2 * time.Second,
		Provider:   "main",
		Label:      "laptop",
		ClientIP:   "203.0.113.9",
		Target:     "example.com:443",
		Host:       "example.com",
		Port:       443,
		SNI:        "example.com",
		ALPN:       "h2",
		TLSVersion: "TLS 1.3",
		Cipher:     "TLS_AES_128_GCM_SHA256",
		JA3:        "771,4865-4866,0-10,29,0",
		JA3Hash:    "0123456789abcdef0123456789abcdef",
		BytesUp:    100,
		BytesDown:  2000,
	})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	flows, err := st.Flows(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 1 {
		t.Fatalf("got %d flows, want 1", len(flows))
	}
	f := flows[0]
	if f.Mode != "tunnel" || f.Host != "example.com" || f.Port != 443 ||
		f.SNI != "example.com" || f.ALPN != "h2" || f.TLSVersion != "TLS 1.3" ||
		f.Cipher != "TLS_AES_128_GCM_SHA256" || f.JA3Hash != "0123456789abcdef0123456789abcdef" ||
		f.ReqBytes != 100 || f.ResBytes != 2000 || f.Status != 0 || f.Method != "" {
		t.Fatalf("unexpected tunnel flow: %+v", f)
	}
}

func TestRecorderCloseIsSafe(t *testing.T) {
	st := openStore(t)
	r := NewRecorder(st, func(err error) { t.Error(err) })
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r.Plain(proxy.Exchange{Target: "example.com:80"})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	flows, err := st.Flows(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 0 {
		t.Fatalf("got %d flows after close, want 0", len(flows))
	}
}

func TestRecorderReportsFailedWrites(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "rexy.db"))
	if err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 2)
	r := NewRecorder(st, func(err error) { failed <- err })
	st.Close()
	for range 3 {
		r.Tunnel(proxy.Tunnel{})
	}
	select {
	case <-failed:
	case <-time.After(5 * time.Second):
		t.Fatal("the failed write was not reported")
	}
	if err := r.Close(); err == nil {
		t.Error("Close returned no error")
	}
	if r.Dropped() != 3 {
		t.Errorf("Dropped = %d, want 3", r.Dropped())
	}
}
