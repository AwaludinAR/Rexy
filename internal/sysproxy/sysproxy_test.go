package sysproxy

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMain lets sudo run this test binary as the helper, like rexy itself.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == HelperCommand {
		if err := ServeHelper(Host(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type fakeSystem struct {
	current string
	useErr  error
	// onRestore runs in the middle of Restore.
	onRestore func()
}

func (f *fakeSystem) Read() (json.RawMessage, error) { return json.Marshal(f.current) }

func (f *fakeSystem) Use(addr string, _ []string) error {
	f.current = addr
	return f.useErr
}

func (f *fakeSystem) Matches(settings json.RawMessage) (bool, error) {
	now, err := f.Read()
	return string(now) == string(settings), err
}

func (f *fakeSystem) Restore(settings json.RawMessage) error {
	if f.onRestore != nil {
		f.onRestore()
	}
	return json.Unmarshal(settings, &f.current)
}

func newManager(t *testing.T) (*Manager, *fakeSystem) {
	sys := &fakeSystem{current: "original"}
	return &Manager{Path: filepath.Join(t.TempDir(), "home", "system-proxy.json"), System: sys}, sys
}

func TestUseThenRestore(t *testing.T) {
	m, sys := newManager(t)
	if err := m.Restore(); !errors.Is(err, ErrNotInUse) {
		t.Fatalf("Restore before Use = %v", err)
	}
	if err := m.Use("127.0.0.1:1", nil); err != nil {
		t.Fatal(err)
	}
	if sys.current != "127.0.0.1:1" || !m.Uses("127.0.0.1:1") || m.Uses("127.0.0.1:2") {
		t.Fatalf("after Use: current = %q", sys.current)
	}
	if err := m.Restore(); err != nil {
		t.Fatal(err)
	}
	if sys.current != "original" || m.Uses("127.0.0.1:1") {
		t.Fatalf("after Restore: current = %q", sys.current)
	}
	if left, _ := os.ReadDir(filepath.Dir(m.Path)); len(left) != 0 {
		t.Fatalf("files left behind: %v", left)
	}
}

func TestUseKeepsTheOriginalAfterACrash(t *testing.T) {
	m, sys := newManager(t)
	for _, addr := range []string{"127.0.0.1:1", "127.0.0.1:2"} {
		if err := m.Use(addr, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Restore(); err != nil || sys.current != "original" {
		t.Fatalf("current = %q, %v; want the original", sys.current, err)
	}
}

func TestUseRefusesASecondRexy(t *testing.T) {
	m, sys := newManager(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := m.Use(ln.Addr().String(), nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Use("127.0.0.1:2", nil); !errors.Is(err, ErrInUse) {
		t.Fatalf("second Use = %v, want ErrInUse", err)
	}
	if sys.current != ln.Addr().String() {
		t.Fatalf("current = %q", sys.current)
	}
}

func TestUseUndoesAHalfDoneChange(t *testing.T) {
	m, sys := newManager(t)
	sys.useErr = errors.New("denied")
	if err := m.Use("127.0.0.1:1", nil); !errors.Is(err, sys.useErr) {
		t.Fatalf("Use = %v", err)
	}
	if sys.current != "original" || m.Uses("127.0.0.1:1") {
		t.Fatalf("current = %q", sys.current)
	}
}

// TestHost changes the real settings of this computer, so it only runs where
// that is fine.
func TestHost(t *testing.T) {
	if os.Getenv("REXY_TEST_SYSTEM_PROXY") == "" {
		t.Skip("set REXY_TEST_SYSTEM_PROXY=1 to change the settings of this computer")
	}
	sys := Host()
	read := func() string {
		t.Helper()
		settings, err := sys.Read()
		if err != nil {
			t.Fatal(err)
		}
		return string(settings)
	}
	original := read()
	t.Logf("original: %s", original)
	defer func() {
		if err := sys.Restore(json.RawMessage(original)); err != nil {
			t.Error(err)
		}
		t.Logf("restored: %s", read())
	}()

	if err := sys.Use("127.0.0.1:18081", []string{"old.example.com"}); err != nil {
		t.Fatal(err)
	}
	before := read()
	if err := sys.Use("127.0.0.1:18082", []string{"new.example.com"}); err != nil {
		t.Fatal(err)
	}
	during := read()
	t.Logf("in use: %s", during)
	if during == before {
		t.Fatal("Use changed nothing")
	}
	if err := sys.Restore(json.RawMessage(before)); err != nil {
		t.Fatal(err)
	}
	if after := read(); after != before {
		t.Fatalf("after Restore:\n%s\nwant\n%s", after, before)
	}
}

func TestAnUnreadableFileDoesNotMeanDisconnected(t *testing.T) {
	m, _ := newManager(t)
	if err := m.Use("127.0.0.1:1", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(m.Path, m.Path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(m.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if !m.Uses("127.0.0.1:1") {
		t.Fatal("Uses = false, so connect would leave without restoring")
	}
}

func TestRestoreTwiceAtTheSameTime(t *testing.T) {
	m, sys := newManager(t)
	if err := m.Use("127.0.0.1:1", nil); err != nil {
		t.Fatal(err)
	}
	other := &Manager{Path: m.Path, System: sys}
	sys.onRestore = func() {
		sys.onRestore = nil
		if err := other.Restore(); err != nil {
			t.Error(err)
		}
	}
	if err := m.Restore(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreSkipsWhatNobodyChanged(t *testing.T) {
	m, sys := newManager(t)
	if err := m.Use("127.0.0.1:1", nil); err != nil {
		t.Fatal(err)
	}
	sys.current = "original"
	sys.onRestore = func() { t.Error("restored without need") }
	if err := m.Restore(); err != nil || m.Uses("127.0.0.1:1") {
		t.Fatalf("Restore = %v", err)
	}
}

func TestDisconnectAsksTheRunningRexy(t *testing.T) {
	m, sys := newManager(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := m.Use(ln.Addr().String(), nil); err != nil {
		t.Fatal(err)
	}
	restored := make(chan error, 1)
	go func() {
		for !m.StopRequested() {
			time.Sleep(time.Millisecond)
		}
		restored <- m.Restore()
	}()
	other := &Manager{Path: m.Path, System: &fakeSystem{onRestore: func() { t.Error("restored it itself") }}}
	if err := other.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if err := <-restored; err != nil || sys.current != "original" || m.StopRequested() {
		t.Fatalf("current = %q, %v", sys.current, err)
	}
}

// startTestHelper runs a helper without sudo. Its done channel closes when it ends.
func startTestHelper(sys System) (h *helper, done chan struct{}) {
	requestReader, requestWriter := io.Pipe()
	replyReader, replyWriter := io.Pipe()
	done = make(chan struct{})
	go func() {
		defer close(done)
		ServeHelper(sys, requestReader, replyWriter)
		requestReader.Close()
		replyWriter.Close()
	}()
	return &helper{json.NewEncoder(requestWriter), json.NewDecoder(replyReader), requestWriter.Close}, done
}

func TestHelperRestoresWhenRexyIsGone(t *testing.T) {
	sys := &fakeSystem{current: "original"}
	h, done := startTestHelper(sys)
	for _, addr := range []string{"127.0.0.1:1", "127.0.0.1:2"} {
		if err := h.do(helperRequest{Addr: addr}); err != nil || sys.current != addr {
			t.Fatalf("current = %q, %v", sys.current, err)
		}
	}
	h.close()
	<-done
	if sys.current != "original" {
		t.Fatalf("current = %q, want the original", sys.current)
	}
}

func TestHelperLeavesRestoredSettingsAlone(t *testing.T) {
	sys := &fakeSystem{current: "original"}
	h, done := startTestHelper(sys)
	if err := h.do(helperRequest{Addr: "127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if err := h.do(helperRequest{Settings: json.RawMessage(`"original"`)}); err != nil {
		t.Fatal(err)
	}
	sys.current = "changed by the user"
	h.close()
	<-done
	if sys.current != "changed by the user" {
		t.Fatalf("current = %q", sys.current)
	}
}

func TestHelperReportsErrors(t *testing.T) {
	h, _ := startTestHelper(&fakeSystem{current: "original", useErr: errors.New("denied")})
	defer h.close()
	if err := h.do(helperRequest{Addr: "127.0.0.1:1"}); err == nil || err.Error() != "denied" {
		t.Fatalf("err = %v", err)
	}
}
