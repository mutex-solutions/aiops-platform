// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

// A download that is cut off begins again: a job of an hour is not lost with a connection.
func TestDownloadsBeginAgainAfterACut(t *testing.T) {
	const body = "the whole file"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			_, _ = w.Write([]byte(body))
			return
		}
		w.Header().Set("Content-Length", "14")
		_, _ = w.Write([]byte(body[:7])) // and the server closes the connection
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "file")
	out, err := exec.Command("make", "-s", "-C", "../..", "--eval", "download-test: ; $(DOWNLOAD) "+file+" "+srv.URL, "download-test").CombinedOutput()
	if got, _ := os.ReadFile(file); err != nil || string(got) != body || calls.Load() != 2 {
		t.Errorf("the download made %q of %d calls: %v\n%s", got, calls.Load(), err, out)
	}
	for _, name := range []string{"../../Makefile", "../../.github/workflows/ci.yml"} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(text), "\n") {
			if strings.Contains(line, "curl -") && !strings.Contains(line, " --retry 5 --retry-all-errors ") {
				t.Errorf("%s:%d downloads with no other try after a cut", name, i+1)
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
