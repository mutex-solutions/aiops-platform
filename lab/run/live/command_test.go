// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// TestTheCommandStartsAReading: aiopsctl eval, of the shipped profile cli, takes the eval.yaml of this
// directory, has the grader lint the 24 cases, and starts the runner, which ends here for want of a site.
func TestTheCommandStartsAReading(t *testing.T) {
	if _, err := os.Stat("site.yaml"); err == nil {
		t.Skip("this checkout has a site.yaml: the test would make a reading")
	}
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
	var out, said bytes.Buffer
	code := aiopsctl.Run(t.Context(), []string{"eval", at, "r1"}, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &said, Dir: here, Files: os.DirFS("/"), Environ: []string{"AIOPS_HOME=" + home, "PWD=" + here}},
		aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped})
	if code != 1 || out.Len() > 0 || !strings.Contains(said.String(), "24 cases, case set ") || !strings.Contains(said.String(), "live: open site.yaml: no such file") {
		t.Errorf("eval: exit %d, stdout %q, stderr %q", code, &out, &said)
	}
	if b, err := os.ReadFile(filepath.Join(here, "r1", "records.jsonl")); err != nil || len(b) > 0 {
		t.Errorf("the reading has the records %q, %v", b, err)
	}
	// The reading has the gate of the release.
	if text := read1(t, "eval.yaml"); !strings.Contains(text, "\naccept: true\n") {
		t.Error("nobody judges the reading")
	}
}
