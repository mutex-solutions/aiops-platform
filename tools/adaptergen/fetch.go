// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// fetchCompiler fetches the archive of r with c, or with http.DefaultClient for nil,
// checks its SHA-256 and that of bin/protoc in it, and writes that binary alone into dir,
// executable, returning its path; nothing else of the archive is extracted, the include
// directory among it (ADR-054 decision 39). It refuses any platform but linux/amd64
// before it fetches, since the archive of no other platform was read (ADR-063 decision
// 37, note of 2026-11-30).
func fetchCompiler(ctx context.Context, c *http.Client, r release, goos, goarch, dir string) (string, error) {
	if goos != "linux" || goarch != "amd64" {
		return "", fmt.Errorf("the compiler release was read for linux/amd64 only, and this is %s/%s (ADR-063 decisions 37 and 45)", goos, goarch)
	}
	if c == nil {
		c = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", r.url, resp.Status)
	}
	// ponytail: the archive is read whole into memory, 4 MB at v36.2; the bound refuses a
	// body that cannot be the release.
	archive, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return "", err
	}
	if got := sha(archive); got != r.archive {
		return "", fmt.Errorf("%s: the archive has SHA-256 %s, and the release that was read has %s (ADR-063 decision 45)", r.url, got, r.archive)
	}
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return "", err
	}
	for _, f := range z.File {
		if f.Name != "bin/protoc" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		bin, err := io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		if err != nil {
			return "", err
		}
		if got := sha(bin); got != r.binary {
			return "", fmt.Errorf("%s: bin/protoc has SHA-256 %s, and the release that was read has %s (ADR-063 decision 45)", r.url, got, r.binary)
		}
		p := filepath.Join(dir, "protoc")
		return p, os.WriteFile(p, bin, 0o700)
	}
	return "", fmt.Errorf("%s: the archive holds no bin/protoc", r.url)
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
