// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	expectfail "github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// fakePython is the interpreter and the pip of a python-env run: it logs every call, makes
// the venv, answers each pip command as a success, writes the aiops-sdk of an install and
// fails the calls that name FAIL_SUB. It reads no argument beyond the path of the venv and
// never uses the network.
const fakePython = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
last=
for a in "$@"; do last="$a"; done
case "$*" in
*" -m venv "*)
	mkdir -p "$last/bin"
	cp "$0" "$last/bin/python"
	chmod 0755 "$last/bin/python"
	;;
esac
if [ -n "$FAIL_SUB" ]; then
	case "$*" in
	*"$FAIL_SUB"*) exit 1 ;;
	esac
fi
case "$*" in
*"pip install "*) touch "$(dirname "$0")/aiops-sdk" ;;
esac
exit 0
`

// envRun is one checkout of the test: the shared cache PYDIR, the checkout's PYLOCAL, the
// log of the interpreter's calls and the pinned fake values that the recipe reads.
type envRun struct {
	tb    testing.TB
	root  string
	dir   string
	local string
	log   string
}

// newEnv writes the fake interpreter, the archive and the grpcio sdist that a current cache
// holds, so that the recipe runs no network step, and returns the checkout.
func newEnv(tb testing.TB) *envRun {
	tb.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		tb.Fatal(err)
	}
	e := &envRun{tb: tb, root: root, dir: tb.TempDir(), local: tb.TempDir()}
	bin := filepath.Join(e.dir, "python", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		tb.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(bin, "python3"):                  fakePython,
		filepath.Join(e.dir, "fetched-fake-0"):         "",
		filepath.Join(e.dir, "py.tar.gz"):              "the archive\n",
		filepath.Join(e.dir, "sdist", "grpcio.tar.gz"): "the sdist\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			tb.Fatal(err)
		}
	}
	e.log = filepath.Join(tb.TempDir(), "calls")
	return e
}

// hash is the SHA-256 of the file at path, as the pin of a recipe names it.
func hash(tb testing.TB, path string) string {
	tb.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// run runs make python-env with the fake interpreter and returns what it wrote. fail names
// the substring of a call that the interpreter fails, or "" for none.
func (e *envRun) run(fail string) (string, error) {
	e.tb.Helper()
	cmd := exec.Command("make", "-s", "-C", e.root, "python-env",
		"PYDIR="+e.dir, "PYLOCAL="+e.local, "PY_VERSION=fake", "PY_RELEASE=0",
		"PY_ARCHIVE=py.tar.gz", "PY_SHA256="+hash(e.tb, filepath.Join(e.dir, "py.tar.gz")),
		"GRPCIO_SDIST=grpcio.tar.gz", "GRPCIO_SDIST_SHA256="+hash(e.tb, filepath.Join(e.dir, "sdist", "grpcio.tar.gz")))
	cmd.Env = append(os.Environ(), "FAKE_LOG="+e.log, "FAIL_SUB="+fail)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// pinsHash is the name of the wheelhouse that the pins of this tree name: the first sixteen
// characters of the SHA-256 of python/constraints.txt.
func pinsHash(tb testing.TB, root string) string {
	tb.Helper()
	return hash(tb, filepath.Join(root, "python", "constraints.txt"))[:16]
}

// The wheelhouse under the shared PYDIR is keyed by the pins alone, so a pin bump reuses the
// wheels of the pins before it: the emptiness gate skips pip download and the install meets
// a file whose hash the pins refuse. The case leaves the wheels of no pin in the old
// wheelhouse and wants the download into the wheelhouse of the pins.
func TestPythonEnvKeysTheWheelhouseOnThePins(t *testing.T) {
	expectfail.Run(t, "the shared wheelhouse is keyed by the interpreter, so stale wheels of another pin set pass the gate", func(tb testing.TB) {
		e := newEnv(tb)
		stale := filepath.Join(e.dir, "wheelhouse")
		if err := os.MkdirAll(stale, 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stale, "grpcio-0.0.0.whl"), []byte("not a pin\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		if out, err := e.run(""); err != nil {
			tb.Fatalf("make python-env with stale wheels: %v\n%s", err, out)
		}
		calls, err := os.ReadFile(e.log)
		if err != nil {
			tb.Fatal(err)
		}
		want := "-d " + filepath.Join(e.dir, "wheelhouse-"+pinsHash(tb, e.root))
		if !strings.Contains(string(calls), "-m pip download") || !strings.Contains(string(calls), want) {
			tb.Errorf("the interpreter's calls with stale wheels: %q; want a pip download into %s", calls, want)
		}
	})
}

// A failed python-env leaves no stamp behind: the stamp is removed before the venv and
// written last, and the current test names the checkout's aiops-sdk, so a venv that holds
// none is made again and no run reports it current.
func TestPythonEnvKeepsNoStampOfAFailedRun(t *testing.T) {
	expectfail.Run(t, "a failed python-env leaves the old stamp beside an emptied venv, so the next run reports it current", func(tb testing.TB) {
		e := newEnv(tb)
		stamp, sdk := filepath.Join(e.local, "stamp"), filepath.Join(e.local, "venv", "bin", "aiops-sdk")
		if out, err := e.run(""); err != nil {
			tb.Fatalf("make python-env: %v\n%s", err, out)
		}
		if _, err := os.Stat(stamp); err != nil {
			tb.Fatalf("a run that passed wrote no stamp: %v", err)
		}
		if _, err := os.Stat(sdk); err != nil {
			tb.Fatalf("a run that passed installed no aiops-sdk: %v", err)
		}
		archive := filepath.Join(e.dir, "py.tar.gz")
		if err := os.WriteFile(archive, []byte("the archive of another pin set\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		if out, err := e.run("pip install"); err == nil {
			tb.Fatalf("a run whose install fails: %v; want an error\n%s", err, out)
		}
		if _, err := os.Stat(stamp); !os.IsNotExist(err) {
			tb.Errorf("a failed run left the stamp %s beside the venv it removed: %v", stamp, err)
		}
		if err := os.WriteFile(archive, []byte("the archive\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
		if out, err := e.run(""); err != nil || !strings.Contains(out, "absent or stale") || strings.Contains(out, "is current") {
			tb.Fatalf("the run after a failed one: %v; want it to make the environment again\n%s", err, out)
		}
		if _, err := os.Stat(sdk); err != nil {
			tb.Errorf("the run after a failed one installed no aiops-sdk: %v", err)
		}
		if err := os.Remove(sdk); err != nil {
			tb.Fatal(err)
		}
		if out, err := e.run(""); err != nil || !strings.Contains(out, "absent or stale") || strings.Contains(out, "is current") {
			tb.Errorf("a matching stamp beside a venv with no aiops-sdk: %v; want it to make the environment again\n%s", err, out)
		}
	})
}
