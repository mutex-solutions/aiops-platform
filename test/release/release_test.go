// SPDX-License-Identifier: Apache-2.0

package release

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

func write(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

// served is the module source of a repository of the six modules, whose sdk has the file text.
func served(t *testing.T, text string) string {
	t.Helper()
	repo, src := t.TempDir(), t.TempDir()
	for _, m := range []string{"", "/sdk", "/sdk/kernel", "/sdk/remote", "/sdk/remotehost", "/sdk/testkit"} {
		write(t, filepath.Join(repo, m, "go.mod"), "module "+dist.ModulePath+m+"\n\ngo 1.26.0\n", 0o644)
	}
	write(t, filepath.Join(repo, "sdk", "file.go"), text, 0o644)
	if err := builder.Serve(repo, Version, src); err != nil {
		t.Fatal(err)
	}
	return src
}

// manifest is the manifest of the shipped distribution with the pins of a release that was built
// of the modules own of src.
func manifest(t *testing.T, src string, own ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := strings.Cut(string(b), "\npins:\n")
	_, tail, _ := strings.Cut(rest, "\nbindings:")
	var pins strings.Builder
	for _, m := range own {
		sum, err := modsrc.Sum(src, dist.ModulePath+m, Version)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&pins, "  - path: %s\n    version: %s\n    sum: %s\n", dist.ModulePath+m, Version, sum)
	}
	return head + "\npins:\n" + pins.String() + "bindings:" + tail
}

// A job takes the release that another one built only as what that job gave it, with the
// signatures of a release and of the modules of its own checkout (ADR-064, 2026-12-25). The
// aiopsctl is a stand-in, which verifies what it is told: that of a release does it in the exits.
func TestOnlyTheReleaseOfThisCommitIsTaken(t *testing.T) {
	six := []string{"", "/sdk", "/sdk/kernel", "/sdk/remote", "/sdk/remotehost", "/sdk/testkit"}
	commit := served(t, "package sdk\n")
	signed := manifest(t, commit, six...)
	const uses = "#!/bin/sh\n[ \"$1 $2\" = 'dist use' ] && [ -f \"$3/index.json\" ] || exit 2\nmkdir -p \"$AIOPS_HOME/verified\" && echo sha256:%x > \"$AIOPS_HOME/verified/current\"\n"
	for name, c := range map[string]struct {
		source, manifest, ctl string // where they are not those of the release of this commit
		change                func(file string) (digest string)
		want                  string
	}{
		"that of this commit": {},
		"other bytes": {want: "its SHA-256 is ", change: func(file string) string {
			b, _ := os.ReadFile(file)
			digest := fmt.Sprintf("%x", sha256.Sum256(b))
			write(t, file, string(append(b, 0)), 0o644)
			return digest
		}},
		"no digest given":                       {want: DigestVar + ` gives ""`, change: func(string) string { return "" }},
		"a signature that fails":                {want: "dist use: exit status 1\nno key verifies", ctl: "#!/bin/sh\necho no key verifies; exit 1\n"},
		"another manifest than the signed one":  {want: "dist use verified sha256:0000", ctl: fmt.Sprintf(uses, make([]byte, 32))},
		"one of another commit":                 {want: "it is not of this commit: it was built of " + dist.ModulePath + "/sdk " + Version, source: served(t, "package sdk // changed\n")},
		"one that does not say all its modules": {want: "pins 5 of the six", manifest: manifest(t, commit, six[:5]...)},
	} {
		t.Run(name, func(t *testing.T) {
			dir, file := t.TempDir(), filepath.Join(t.TempDir(), "release.tar")
			m := cmp.Or(c.manifest, signed)
			if c.ctl == "" {
				c.ctl = fmt.Sprintf(uses, sha256.Sum256([]byte(m)))
			}
			write(t, filepath.Join(dir, "aiopsctl", "aiopsctl"), c.ctl, 0o755)
			write(t, filepath.Join(dir, "image", "index.json"), "{}", 0o644)
			write(t, filepath.Join(dir, "distribution.yaml"), m, 0o644)
			if out, err := exec.Command("tar", "-C", dir, "-cf", file, ".").CombinedOutput(); err != nil {
				t.Fatalf("tar: %v\n%s", err, out)
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256(b))
			if c.change != nil {
				digest = c.change(file)
			}
			err = take(file, digest, cmp.Or(c.source, commit), filepath.Join(t.TempDir(), "release"))
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("the release is taken with %v, want %q", err, c.want)
			}
		})
	}
}

// Build lets no file out that holds the release key, however its lines are cut.
func TestNoFileOfTheReleaseHoldsItsKey(t *testing.T) {
	key := bytes.Repeat([]byte("not a key, but as long "), 8)
	body := []byte(base64.StdEncoding.EncodeToString(key))
	holds := func(b []byte) bool { return bytes.Contains(b, body) || bytes.Contains(b, key) }
	block := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	for name, c := range map[string]struct {
		text string
		ok   bool
	}{
		"other text": {"of a release\n", true},
		"the bytes":  {"\x00" + string(key) + "\x00", false},
		"one line":   {string(body), false},
		"PEM":        {block, false},
		"a string":   {strings.ReplaceAll(block, "\n", `\n`), false},
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "image", "blob"), c.text, 0o644)
		if err := without(dir, holds); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
