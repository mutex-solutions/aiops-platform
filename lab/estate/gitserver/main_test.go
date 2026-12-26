// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// backend stands for git http-backend: it says what it is asked, in the form of a CGI program.
const backend = "#!/bin/sh\nprintf 'Content-Type: text/plain\\r\\n\\r\\n'\necho \"$REQUEST_METHOD $PATH_INFO $QUERY_STRING $GIT_PROJECT_ROOT $GIT_HTTP_EXPORT_ALL\"\ncat\n"

func TestOnlyAFetchIsServed(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "backend")
	if err := os.WriteFile(program, []byte(backend), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler(dir, program))
	defer srv.Close()
	for _, c := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", "/shop.git/info/refs?service=git-upload-pack", "", 200, "GET /shop.git/info/refs service=git-upload-pack " + dir + " 1\n"},
		{"POST", "/shop.git/git-upload-pack", "want", 200, "POST /shop.git/git-upload-pack  " + dir + " 1\nwant"},
		{"GET", "/shop.git/info/refs?service=git-receive-pack", "", 403, ""},
		{"GET", "/shop.git/info/refs?service=git-upload-pack&service=git-receive-pack", "", 403, ""},
		{"POST", "/shop.git/git-receive-pack", "", 403, ""},
		{"GET", "/shop.git/config", "", 403, ""},
	} {
		r, err := http.NewRequestWithContext(t.Context(), c.method, srv.URL+c.path, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != c.code || c.want != "" && string(b) != c.want {
			t.Errorf("%s %s = %d %q, want %d %q", c.method, c.path, res.StatusCode, b, c.code, c.want)
		}
	}
}

// With the Git of the machine: a clone gets the tree. The machine of this test may have none.
func TestACloneByTheGitOfTheMachine(t *testing.T) {
	if err := exec.Command("git", "init", "-q", "--bare", filepath.Join(t.TempDir(), "x.git")).Run(); err != nil {
		t.Skipf("no Git that makes a repository: %v", err)
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@shop.example", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@shop.example")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main", dir+"/work")
	git("-C", dir+"/work", "commit", "-q", "--allow-empty", "-m", "first")
	git("clone", "-q", "--bare", dir+"/work", dir+"/shop.git")
	path, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler(dir, filepath.Join(strings.TrimSpace(string(path)), "git-http-backend")))
	defer srv.Close()
	git("clone", "-q", srv.URL+"/shop.git", dir+"/copy")
	git("-C", dir+"/copy", "log", "--oneline")
	if err := exec.Command("git", "-C", dir+"/copy", "push", "-q", "origin", "main:other").Run(); err == nil {
		t.Error("a push is taken")
	}
}

func TestItRefusesARootThatIsNoPath(t *testing.T) {
	if err := run(context.Background(), "x", ":0"); err == nil {
		t.Error("a relative root is taken")
	}
}
