// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// pythonPluginDir is the plugin directory of the Python stamper of the cross tests.
func pythonPluginDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("the file of the test is not known")
	}
	return filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(file))), "python", "tests", "plugins", "stamper_volatile")
}

// bootPythonStamper boots smoke with the Python stamper aiops-test/stamper-volatile
// installed as a locked remote plugin, its row stamper-volatile:s1 with the config {name: s1, note: a,
// suffix: t}, and its instance started as the pinned interpreter's own process (G4-D22).
func bootPythonStamper(t *testing.T) *world {
	t.Helper()
	rows := filepath.Join(t.TempDir(), "remote.yml")
	body := "- insert:\n" +
		"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n" +
		"    - {id: caller, plugin: aiops/example-caller, roles: [api]}\n" +
		"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [api]}\n" +
		"    - {id: tenant-handle, plugin: aiops/tenant-handle, roles: [api]}\n" +
		"    - {id: tenants-test, plugin: aiops-test/tenants-test, roles: [api], config: {tenants: [default]}}\n" +
		"- {id: stamper-volatile:s1, enabled: true, config: {name: s1, note: a, suffix: t}}\n"
	if err := os.WriteFile(rows, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := pythonPluginDir(t)
	return bootInstalled(t, harness.Options{Install: func(home string) error {
		bundle := []byte("- insert:\n    - {id: s1, plugin: aiops-test/stamper-volatile, roles: [api], enabled: false, config: {name: s1, note: a, suffix: t}}\n")
		if err := harness.PythonRemote(t, home, "smoke", dir, `{"stampers": {"version": "0.2", "suite": 6}}`, bundle); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, aiops-test/stamper-volatile]\n"), 0o644)
	}}, rows)
}

// stamp asks the caller to call every stamper with msg and returns the reply of the
// Python stamper s1.
func (w *world) stamp(msg string) string {
	w.t.Helper()
	control := filepath.Join(w.p.RunDir(), caller.Control)
	if err := os.WriteFile(control+".tmp", []byte(msg), 0o644); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Rename(control+".tmp", control); err != nil {
		w.t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(msg))
	var out caller.Outcome
	if _, ok := w.p.Until(budget, func(harness.Snapshot) bool {
		return w.p.ReadJSON(caller.Result, &out) && out.Request == hex.EncodeToString(sum[:])
	}); !ok {
		w.t.Fatalf("the caller did not answer %q: %+v", msg, out)
	}
	r := out.Stampers["s1"]
	if r.Error != "" {
		w.t.Fatalf("the Python stamper answered %q with an error: %s", msg, r.Error)
	}
	return r.Reply
}

// TestPythonStamperVolatile is case 2 of the S2b part of ADR-034, the Python half of case
// 9, through the harness (G4-D22): a live generation that changes only the volatile note
// of the row of the Python stamper passes, reload reports the row committed, the instance
// gets no second Activate (the reply still counts one activation), and a later call
// returns the new note.
func TestPythonStamperVolatile(t *testing.T) {
	if testing.Short() {
		t.Skip("the Python cross tests run outside -short")
	}
	if os.Getenv("AIOPS_PYTHON") == "" {
		t.Skip("AIOPS_PYTHON is not set: the cross tests need the pinned interpreter")
	}
	pythonStamperVolatile(t)
}

// pythonStamperVolatile is the body of the case, which the commit that makes it pass runs
// in place (ADR-063 decision 29).
func pythonStamperVolatile(t *testing.T) {
	w := bootPythonStamper(t)
	if s, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return s.RowState("stamper-volatile:s1") == "ACTIVE" }); !ok {
		t.Fatalf("the Python row is not ACTIVE: %+v", s.State.Rows)
	}
	if got := w.stamp("x"); got != "a t 1 x" {
		t.Fatalf("the reply before the generation: %q, want %q", got, "a t 1 x")
	}
	s := w.verdictOf(w.submitBody(liveBase+"- {id: stamper-volatile:s1, config: {name: s1, note: b, suffix: t}}\n", ""))
	if op := s.State.Reload; op.Status != "passed" || !contains(op.Applied["committed"], "stamper-volatile:s1") {
		t.Fatalf("the generation should pass and commit stamper-volatile:s1 in place: %+v", op)
	}
	for i := 0; ; i++ {
		got := w.stamp(fmt.Sprint("y", i))
		if got == fmt.Sprint("b t 1 y", i) {
			break
		}
		if got != fmt.Sprint("a t 1 y", i) || i == 100 {
			t.Fatalf("the reply after the commit: %q, want the new note and one activation", got)
		}
	}
	w.stop()
}
