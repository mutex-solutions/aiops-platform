// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// With the row reload-watch-files a layer file that changes on disk is applied by the running process, and
// nobody submits it (00-decisions.md section 4.4; 03-c3-kernel.md section 9): one that says something else is one
// generation, one that breaks a row is tried once and rolled back, and the files as they were are none.
func TestALayerFileThatChangesIsApplied(t *testing.T) {
	dir := t.TempDir()
	rows, live := filepath.Join(dir, "rows.yml"), filepath.Join(dir, "live.yml")
	write := func(at, body string) {
		t.Helper()
		if err := os.WriteFile(at, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const off, on = "- {id: extra, enabled: false}\n", "- {id: extra, enabled: true}\n"
	write(rows, "- insert:\n    - {id: reload-watch-files, plugin: aiops/reload-watch-files, roles: [api], config: {interval: 50ms}}\n")
	write(live, off)
	p := start(t, build(t), nil, rows, live)
	p.waitState(func(s teststate.State) bool { return s.Ready && rowState(s, "reload-watch-files") == "ACTIVE" })

	ends := func(id uint64, status string) {
		t.Helper()
		s := p.waitState(func(s teststate.State) bool {
			return s.Reload != nil && s.Reload.ID == id && s.Reload.Status != "queued" && s.Reload.Status != "running"
		})
		if s.Reload.Status != status {
			t.Fatalf("the operation %d ends as %+v, want %s", id, s.Reload, status)
		}
	}
	write(live, on)
	ends(1, "passed")
	p.waitState(func(s teststate.State) bool { return rowState(s, "extra") == "ACTIVE" })
	write(live, on+"- insert:\n    - {id: broken, plugin: aiops-test/fail-apply, roles: [api], config: {message: broken on purpose}}\n")
	ends(2, "rolled back")
	write(live, "- {id: extra, enabled: maybe\n")
	ends(3, "rejected")
	write(live, on)  // what runs
	write(live, off) // so the fourth operation is this one, and not the one before
	ends(4, "passed")
	p.waitState(func(s teststate.State) bool { return rowState(s, "extra") != "ACTIVE" })
	p.stop()
}
