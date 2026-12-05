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
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The rows that the remote cases add to smoke: the dispatcher of the toy registries, the
// caller that calls each echoer through it, sidecars-static, which reads the endpoint
// table of the home, and the row of the remote Go echoer, enabled.
const remoteRows = "- insert:\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n" +
	"    - {id: caller, plugin: aiops/example-caller, roles: [api]}\n" +
	"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [api]}\n" +
	"- {id: echo:e1, enabled: true}\n"

// bootRemote boots smoke with the remote Go echoer aiops-test/echo installed as a locked
// remote plugin, its row echo:e1 with the config of its bundle, and its instance started
// as the test's own process (harness.Remote).
func bootRemote(t *testing.T) *world {
	t.Helper()
	rows := filepath.Join(t.TempDir(), "remote.yml")
	if err := os.WriteFile(rows, []byte(remoteRows), 0o644); err != nil {
		t.Fatal(err)
	}
	return bootInstalled(t, func(home string) error {
		bundle := []byte("- insert:\n    - {id: e1, plugin: aiops-test/echo, roles: [api], enabled: false, config: {note: a, tag: t}}\n")
		if err := harness.Remote(t, home, "smoke", "echo", bundle, `{"echoers": {"version": "0.2", "suite": 5}}`); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, aiops-test/echo]\n"), 0o644)
	}, rows)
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
	if testing.Short() { // the mark runs the test again in a process of its own, with no -short
		t.Log(harness.SkipMessage)
		t.Skip(harness.SkipMessage)
	}
	expectfail.Test(t, "the harness installs no remote test plugin until its install is built", func(t *testing.T) {
		w := bootRemote(t)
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
	})
}
