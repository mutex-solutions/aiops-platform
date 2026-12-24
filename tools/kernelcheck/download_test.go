// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A download that is cut off begins again: a job of an hour is not lost with a connection.
func TestDownloadsBeginAgainAfterACut(t *testing.T) {
	expectfail.Run(t, "curl has no retry", downloadsBeginAgain)
}

func downloadsBeginAgain(t testing.TB) {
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
