// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A private, read-only registry fixture for the changed copies of ADR-061
// decision 54. No runtime, external registry or system port is needed.
func TestExitnetServesTheCopyUnderItsOriginalDigest(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := NewExit(t, repo, "").Exitnet()
	dir := t.TempDir()
	expectfail.Run(t, "exitenv: exitnet cannot serve the changed copies of a signed artifact", func(t testing.TB) {
		checkCopy(t, bin, dir)
	})
}

func checkCopy(t testing.TB, bin, dir string) {
	const original, changed = "original", "modified"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(original)))
	path := "/v2/acme/echo/blobs/" + digest
	file := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "copies", dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("no loopback listener for the changed copy: %q, %v", addr, err)
	}
	for _, method := range []string{"HEAD", "GET"} {
		req, err := http.NewRequestWithContext(ctx, method, "http://"+strings.TrimSpace(addr)+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.StatusCode != 200 || r.Header.Get("Docker-Content-Digest") != digest || r.ContentLength != int64(len(original)) ||
			method == "GET" && string(b) != changed || method == "HEAD" && len(b) != 0 {
			t.Fatalf("%s: status %d, headers %v, body %q, %v", method, r.StatusCode, r.Header, b, err)
		}
	}
}
