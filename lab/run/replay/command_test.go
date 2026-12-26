// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/lab/eval"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// TestTheCommandMakesTheReading: aiopsctl eval, of the shipped profile cli, builds the runner and the
// grader of this checkout, and prints and keeps the reading. The records make it again.
func TestTheCommandMakesTheReading(t *testing.T) {
	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	home, here := t.TempDir(), t.TempDir()
	trusted.Write(t, home, d.Signed)
	at, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	ctl := func(argv ...string) (int, string, string) {
		t.Helper()
		var out, said bytes.Buffer
		code := aiopsctl.Run(t.Context(), argv, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: here, Files: os.DirFS("/"), Environ: []string{"AIOPS_HOME=" + home, "PWD=" + here}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped})
		return code, out.String(), said.String()
	}
	code, table, said := ctl("eval", at, "v0")
	if code != 0 || !strings.HasPrefix(table, "Smoke baseline, reading v0.") || !strings.Contains(table, "| replay | 6 of 9 (67 %) |") {
		t.Fatalf("eval: exit %d, stdout %q, stderr %q", code, table, said)
	}
	f, err := os.Open(filepath.Join(here, "v0", "results.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := eval.Read[eval.Result](f)
	if err != nil || len(rows) != 9 || slices.ContainsFunc(rows, func(r eval.Result) bool { return r.Harness.ID != "aiops/harness-native" || r.Product == sample }) {
		t.Errorf("the reading has the rows %+v, %v; want nine of the loop of this checkout", rows, err)
	}
	if code, again, said := ctl("eval", at, "v0", "--again"); code != 0 || again != table {
		t.Errorf("eval --again: exit %d, stdout %q, stderr %q; want the same table", code, again, said)
	}
}
