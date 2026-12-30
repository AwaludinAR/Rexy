package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func pack(t *testing.T, content string) (name string, archive []byte) {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		w := zip.NewWriter(&buf)
		f, err := w.Create("rexy.exe")
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(content))
		w.Close()
		return fmt.Sprintf("rexy_0.3.0_windows_%s.zip", runtime.GOARCH), buf.Bytes()
	}
	z := gzip.NewWriter(&buf)
	w := tar.NewWriter(z)
	for _, file := range []struct{ name, content string }{{"README.md", "readme"}, {"rexy", content}} {
		w.WriteHeader(&tar.Header{Name: file.name, Mode: 0o755, Size: int64(len(file.content))})
		w.Write([]byte(file.content))
	}
	w.Close()
	z.Close()
	return fmt.Sprintf("rexy_0.3.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH), buf.Bytes()
}

func serveRelease(t *testing.T, checksums, name string, archive []byte) Source {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /latest/download/checksums.txt", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(checksums)) })
	mux.HandleFunc("GET /download/v0.3.0/"+name, func(w http.ResponseWriter, _ *http.Request) { w.Write(archive) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return Source{URL: srv.URL}
}

func TestInstall(t *testing.T) {
	name, archive := pack(t, "new")
	other := strings.Repeat("0", 64) + "  rexy_0.3.0_plan9_arm.tar.gz\n"
	source := serveRelease(t, other+fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), name), name, archive)
	binary := filepath.Join(t.TempDir(), "rexy")
	if err := os.WriteFile(binary, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	latest, err := source.Latest(t.Context())
	if err != nil || latest.Version != "v0.3.0" {
		t.Fatalf("latest = %+v, %v", latest, err)
	}
	if err := CanReplace(binary); err != nil {
		t.Fatal(err)
	}
	if err := source.Install(t.Context(), latest, binary); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "new" {
		t.Errorf("binary = %q", got)
	}
	if info, _ := os.Stat(binary); runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v", info.Mode())
	}
	if files, _ := os.ReadDir(filepath.Dir(binary)); len(files) != 1 {
		t.Errorf("left behind: %v", files)
	}
}

func TestInstallKeepsTheBinaryWhenTheChecksumIsWrong(t *testing.T) {
	name, archive := pack(t, "tampered")
	source := serveRelease(t, strings.Repeat("0", 64)+"  "+name+"\n", name, archive)
	binary := filepath.Join(t.TempDir(), "rexy")
	if err := os.WriteFile(binary, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	latest, err := source.Latest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Install(t.Context(), latest, binary); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v", err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "old" {
		t.Errorf("binary = %q", got)
	}
}

func TestLatestWithoutABuildForThisSystem(t *testing.T) {
	source := serveRelease(t, strings.Repeat("0", 64)+"  rexy_0.3.0_plan9_arm.tar.gz\n", "x", nil)
	if _, err := source.Latest(t.Context()); err == nil || !strings.Contains(err.Error(), "no build") {
		t.Errorf("err = %v", err)
	}
}
