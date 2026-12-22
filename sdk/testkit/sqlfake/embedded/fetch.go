// SPDX-License-Identifier: Apache-2.0

package embedded

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"time"
)

// archive is a pinned archive of PostgreSQL binaries.
type archive struct {
	url, sha256 string
	size        int64  // in bytes
	unpacked    int64  // the most that its files and headers may take
	dir         string // the one directory that it holds
}

// archives is the archive of each platform on which the suite of sql has run on it. The
// register entry postgresql-binaries names them, and a bump reads their notices again.
var archives = map[string]archive{"linux/amd64": {
	url:    "https://github.com/theseus-rs/postgresql-binaries/releases/download/16.15.1/postgresql-16.15.1-x86_64-unknown-linux-gnu.tar.gz",
	sha256: "0c42e7c05f0cb596b82ac07990c96fc261ec2e8106055d557c76442d712dbf74",
	size:   39375696, unpacked: 128 << 20,
	dir: "postgresql-16.15.1-x86_64-unknown-linux-gnu",
}}

func pinned(platform string) (archive, error) {
	a, ok := archives[platform]
	if !ok {
		return archive{}, fmt.Errorf("no PostgreSQL archive is pinned for %s: set AIOPS_TEST_DSN", platform)
	}
	return a, nil
}

// fetch returns the directory of the unpacked archive a under cache, and fetches it when
// it is not there. The directory gets its name once it is complete, so two callers at
// once each fetch it and one of them removes its own.
func fetch(ctx context.Context, cache string, a archive) (string, error) {
	dir := filepath.Join(cache, a.sha256)
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(cache, "fetch-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	f, err := os.Create(filepath.Join(tmp, "archive"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := download(ctx, f, a); err != nil {
		return "", fmt.Errorf("fetch the PostgreSQL archive %s: %w", a.url, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	files := filepath.Join(tmp, "files")
	if err := unpack(f, files, a.unpacked); err != nil {
		return "", fmt.Errorf("unpack the PostgreSQL archive %s: %w", a.url, err)
	}
	if err := os.Rename(files, dir); err != nil {
		if _, serr := os.Stat(dir); serr != nil {
			return "", err
		}
	}
	return dir, nil
}

// download writes the archive a to w, and refuses any other content by its digest.
func download(ctx context.Context, w io.Writer, a archive) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute) // less than the deadline of go test
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, sum), io.LimitReader(resp.Body, a.size+1)); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != a.sha256 {
		return fmt.Errorf("the content has the SHA-256 %s, and the pin is %s", got, a.sha256)
	}
	return nil
}

// unpack writes the files, directories and links of the tar.gz r under the new directory
// dir, limit bytes at most, headers included. Whatever would lie or lead outside dir is
// refused: the root refuses each name, and at the end each link that leads out of it.
func unpack(r io.Reader, dir string, limit int64) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	var links []string
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Size > limit-512 {
			return fmt.Errorf("%s: the archive holds more than its limit", h.Name)
		}
		limit -= 512 + h.Size
		if err := entry(root, h, tr); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
		if h.Typeflag == tar.TypeSymlink || h.Typeflag == tar.TypeLink {
			links = append(links, h.Name)
		}
	}
	for _, name := range links {
		if _, err := root.Stat(name); err != nil {
			return fmt.Errorf("the link %s: %w", name, err)
		}
	}
	return nil
}

// entry writes one entry of the archive. A file takes no bit but those of 0755.
func entry(root *os.Root, h *tar.Header, content io.Reader) error {
	if err := root.MkdirAll(path.Dir(h.Name), 0o755); err != nil {
		return err
	}
	switch h.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(path.Clean(h.Name), 0o755)
	case tar.TypeSymlink:
		return root.Symlink(h.Linkname, h.Name)
	case tar.TypeLink:
		return root.Link(h.Linkname, h.Name)
	case tar.TypeReg:
		f, err := root.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, content)
		return errors.Join(err, f.Close())
	}
	return fmt.Errorf("an entry of the type %q", h.Typeflag)
}
