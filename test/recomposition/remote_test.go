// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The rows that the remote cases add to smoke: the dispatcher of the toy registries, the
// caller that calls each echoer through it, sidecars-static, which reads the endpoint
// table of the home, tenant-handle, which mints the tenant of the callbacks, tenants-test, which
// the dispatcher needs and a process with no database has in place of tenant-directory, and the row of the remote Go echoer, enabled, with the fields that
// follow it.
const remoteRows = "- insert:\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n" +
	"    - {id: caller, plugin: aiops/example-caller, roles: [api]}\n" +
	"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [api]}\n" +
	"    - {id: tenant-handle, plugin: aiops/tenant-handle, roles: [api]}\n" +
	"    - {id: tenants-test, plugin: aiops-test/tenants-test, roles: [api], config: {tenants: [default]}}\n" +
	"- {id: echo:e1, enabled: true"

// bootRemote boots smoke with the remote Go echoer aiops-test/echo installed as a locked
// remote plugin, its row echo:e1 with the config {note: a, tag: t} of its bundle, or with
// config where it is not empty, which a layer of the operator may give where a bundle may
// not (ADR-060 decision 57), and its instance started as the test's own process
// (harness.Remote), with refs as the directory of the ${file:} references, or none where
// it is empty.
func bootRemote(t *testing.T, config, refs string) *world {
	t.Helper()
	rows := filepath.Join(t.TempDir(), "remote.yml")
	if config != "" {
		config = ", config: " + config
	}
	if err := os.WriteFile(rows, []byte(remoteRows+config+"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return bootInstalled(t, harness.Options{RefsDir: refs, Install: func(home string) error {
		bundle := []byte("- insert:\n    - {id: e1, plugin: aiops-test/echo, roles: [api], enabled: false, config: {note: a, tag: t}}\n")
		if _, err := harness.Remote(t, home, "smoke", "echo", bundle, `{"echoers": {"version": "0.2", "suite": 6}}`); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, aiops-test/echo]\n"), 0o644)
	}}, rows)
}

// reply asks the caller to call each echoer with msg and returns the reply of the echoer
// echo, the remote one.
func (w *world) reply(msg string) string {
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
	r := out.Echoers["echo"]
	if r.Error != "" {
		w.t.Fatalf("the remote echoer answered %q with an error: %s", msg, r.Error)
	}
	return r.Reply
}

// Case 1 of the S2b part of ADR-034, its reload half (the note of 2026-11-30 at ADR-063
// decision 30): on the built binary of the test distribution, a live generation that
// changes only the volatile note of the row of the remote Go echoer passes, and reload
// reports the row committed. The kernel process runs no second Apply of the proxy and so
// sends no second Activate, and the plugin process runs no second Apply of the plugin:
// a later call through the dispatcher returns the new note, and the reply still counts
// one Apply.
func TestAVolatileChangeOfARemoteRowCommitsInPlace(t *testing.T) {
	w := bootRemote(t, "", "")
	if s, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return s.RowState("echo:e1") == "ACTIVE" }); !ok {
		t.Fatalf("the remote row is not ACTIVE: %+v", s.State.Rows)
	}
	if got := w.reply("x"); got != "a t 1 x" {
		t.Fatalf("the reply before the generation: %q, want %q", got, "a t 1 x")
	}
	s := w.verdictOf(w.submitBody(liveBase+"- {id: echo:e1, config: {note: b, tag: t}}\n", ""))
	if op := s.State.Reload; op.Status != "passed" || !contains(op.Applied["committed"], "echo:e1") {
		t.Fatalf("the generation should pass and commit echo:e1 in place: %+v", op)
	}
	for i := 0; ; i++ {
		got := w.reply(fmt.Sprint("y", i))
		if strings.HasPrefix(got, "b t 1 ") {
			break
		}
		if !strings.HasPrefix(got, "a t 1 ") || i == 100 {
			t.Fatalf("the reply after the commit: %q, want the new note and one Apply", got)
		}
	}
	w.stop()
}

// Case 3 of the S2b part of ADR-034: a reference that did not change, beside a literal
// that did. The note of the row of the remote Go echoer is "${file:note}"; the harness
// rewrites the file, and a generation that changes only tag commits in place. Under Q1
// (b) (ADR-034 decision 21) the reference is resolved again at the commit and the proxy
// forwards the committed config whole, so a later call returns the new tag and the new
// content of the file, and the reply still counts one Apply.
func TestATagCommittedBesideAReferenceOfARemoteRowReadsTheReferenceAgain(t *testing.T) {
	refs := t.TempDir()
	note := filepath.Join(refs, "note")
	if err := os.WriteFile(note, []byte("file-one"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := bootRemote(t, `{note: "${file:note}", tag: t}`, refs)
	if s, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return s.RowState("echo:e1") == "ACTIVE" }); !ok {
		t.Fatalf("the remote row is not ACTIVE: %+v", s.State.Rows)
	}
	if got := w.reply("x"); got != "file-one t 1 x" {
		t.Fatalf("the reply before the generation: %q, want %q", got, "file-one t 1 x")
	}
	if err := os.WriteFile(note, []byte("file-two"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := w.verdictOf(w.submitBody(liveBase+"- {id: echo:e1, config: {note: \"${file:note}\", tag: u}}\n", ""))
	if op := s.State.Reload; op.Status != "passed" || !contains(op.Applied["committed"], "echo:e1") {
		t.Fatalf("the generation should pass and commit echo:e1 in place: %+v", op)
	}
	for i := 0; ; i++ {
		got := w.reply(fmt.Sprint("y", i))
		if got == fmt.Sprint("file-two u 1 y", i) {
			break
		}
		if !strings.HasPrefix(got, "file-one t 1 ") || i == 100 {
			t.Fatalf("the reply after the commit: %q, want the new tag, the new content of the file and one Apply", got)
		}
	}
	w.stop()
}
