// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// The runner names the cases from its own directory, and a script works in another one.
func TestAScriptIsFoundFromTheDirectoryOfItsWork(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := errors.Join(os.MkdirAll("eval/cases/one", 0o755), os.WriteFile("eval/cases/one/inject.sh", []byte("touch ran\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	w, err := (&estate{cases: "eval/cases", log: io.Discard}).on(t.Context(), eval.Case{ID: "one", Path: "app"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.end() }()
	if err := w.script(t.Context(), eval.Script{Run: "inject.sh", Timeout: time.Minute}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.dir, "ran")); err != nil {
		t.Error(err)
	}
}
