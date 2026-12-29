// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A download that is cut off goes on where it was cut, and from the start at a server that knows no part of a
// file: a job of an hour is not lost with a connection, and a slow one does not load the same bytes again.
func TestDownloadsGoOnAfterACut(t *testing.T) {
	const body = "the whole file"
	for name, c := range map[string]struct {
		parts, busy bool
		want        []string // the Range of each request
	}{"parts": {parts: true, want: []string{"", "bytes=7-"}}, "no parts": {want: []string{"", "bytes=7-", ""}},
		"busy after the cut": {parts: true, busy: true, want: []string{"", "bytes=7-", "bytes=7-"}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				got = append(got, r.Header.Get("Range"))
				n := len(got)
				mu.Unlock()
				switch {
				case n == 1:
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					_, _ = w.Write([]byte(body[:7])) // and the server closes the connection
				case n == 2 && c.busy:
					w.WriteHeader(http.StatusServiceUnavailable)
				case c.parts:
					http.ServeContent(w, r, "", time.Time{}, strings.NewReader(body))
				default:
					_, _ = w.Write([]byte(body))
				}
			}))
			defer srv.Close()
			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, []byte("of another version"), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("make", "-s", "-C", "../..", "--eval", "download-test: ; $(DOWNLOAD) "+file+" "+srv.URL, "download-test")
			cmd.Env = append(os.Environ(), "no_proxy=127.0.0.1")
			out, err := cmd.CombinedOutput()
			if b, _ := os.ReadFile(file); err != nil || string(b) != body || !slices.Equal(got, c.want) {
				t.Errorf("the download made %q by requests for %q, want %q: %v\n%s", b, got, c.want, err, out)
			}
			if !strings.Contains(string(out), "download: "+srv.URL+"\n") {
				t.Errorf("the log does not say what is loaded:\n%s", out)
			}
		})
	}
	for _, name := range []string{"../../Makefile", "../../.github/workflows/ci.yml"} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(text), "\n") {
			if strings.Contains(line, "curl -") {
				t.Errorf("%s:%d downloads past scripts/ci/download.sh, which tries again after a cut", name, i+1)
			}
		}
	}
}

// A recipe ends at the step that fails, with what that step said, and one that copies the module
// cache fills it first: a job that takes a release that is made has no build that did (run
// 51736858251, systemd-units).
func TestARecipeStopsWhereItFails(t *testing.T) {
	text, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	goesOn, copies := regexp.MustCompile(`go mod download[^;&|]*;`), regexp.MustCompile(`GOPROXY=file://\S*/cache/download`)
	boots, filled := 0, false
	lines := strings.Split(string(text), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "\t") {
			filled = false // another recipe
			continue
		}
		filled = filled || line == "\tgo mod download"
		if goesOn.MatchString(line) {
			t.Errorf("Makefile:%d goes on after a download that failed", i+1)
		}
		if copies.MatchString(line) && !filled {
			t.Errorf("Makefile:%d copies the module cache, and no line of the recipe before it is go mod download", i+1)
		}
		if strings.HasPrefix(line, "\t$(call BOOT_MACHINE,") {
			boots++
			if !strings.HasSuffix(lines[i-1], "exit 1; }; \\") {
				t.Errorf("Makefile:%d comes to the machine after a step that failed", i+1)
			}
		}
	}
	if boots != 2 {
		t.Errorf("the Makefile boots the machine in %d recipes, and this test knows two", boots)
	}
}
