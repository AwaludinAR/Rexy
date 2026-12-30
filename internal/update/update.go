// Package update replaces rexy with a newer release from GitHub.
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"runtime"
	"time"

	"github.com/fynelabs/selfupdate"
)

const (
	checksumsTimeout = 30 * time.Second
	archiveTimeout   = 10 * time.Minute
	maxChecksumsSize = 64 << 10
	maxArchiveSize   = 200 << 20
	maxBinarySize    = 500 << 20
)

// GitHub finds the releases of the project.
var GitHub = Source{URL: "https://github.com/AwaludinAR/Rexy/releases"}

type Source struct {
	URL string
}

type Release struct {
	// Version looks like v0.3.0.
	Version  string
	archive  string
	checksum string
}

var checksumLine = regexp.MustCompile(`^([0-9a-f]{64})  (rexy_([0-9]+\.[0-9]+\.[0-9]+)_([a-z0-9]+)_([a-z0-9]+)\.(?:tar\.gz|zip))$`)

// Latest finds the newest release for this system. The names in checksums.txt
// carry the version, so this needs no GitHub API and has no rate limit.
func (s Source) Latest(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, checksumsTimeout)
	defer cancel()
	text, err := download(ctx, s.URL+"/latest/download/checksums.txt", maxChecksumsSize)
	if err != nil {
		return Release{}, err
	}
	lines := bufio.NewScanner(bytes.NewReader(text))
	for lines.Scan() {
		m := checksumLine.FindStringSubmatch(lines.Text())
		if m != nil && m[4] == runtime.GOOS && m[5] == runtime.GOARCH {
			return Release{Version: "v" + m[3], archive: m[2], checksum: m[1]}, nil
		}
	}
	return Release{}, fmt.Errorf("the latest release has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
}

// CanReplace fails if this user may not replace the binary.
func CanReplace(binary string) error {
	return (&selfupdate.Options{TargetPath: binary}).CheckPermissions()
}

// Install replaces the binary with the one from the release.
func (s Source) Install(ctx context.Context, r Release, binary string) error {
	ctx, cancel := context.WithTimeout(ctx, archiveTimeout)
	defer cancel()
	archive, err := download(ctx, s.URL+"/download/"+r.Version+"/"+r.archive, maxArchiveSize)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != r.checksum {
		return errors.New("the download does not match its checksum; try again")
	}
	content, err := extract(r.archive, archive)
	if err != nil {
		return fmt.Errorf("can't unpack the release: %w", err)
	}
	err = selfupdate.Apply(bytes.NewReader(content), selfupdate.Options{TargetPath: binary})
	if selfupdate.RollbackError(err) != nil {
		return fmt.Errorf("the update failed and left no rexy at %s; install it again: %w", binary, err)
	}
	return err
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("can't download %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("can't download %s: %w", url, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s is larger than expected", url)
	}
	return body, nil
}

func extract(name string, archive []byte) ([]byte, error) {
	if path.Ext(name) == ".zip" {
		r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		f, err := r.Open("rexy.exe")
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return readBinary(f)
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	r := tar.NewReader(unzipped)
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("there is no rexy in it")
		}
		if err != nil {
			return nil, err
		}
		if h.Name == "rexy" {
			return readBinary(r)
		}
	}
}

func readBinary(r io.Reader) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(r, maxBinarySize+1))
	if err == nil && len(content) > maxBinarySize {
		err = errors.New("the binary is larger than expected")
	}
	return content, err
}
