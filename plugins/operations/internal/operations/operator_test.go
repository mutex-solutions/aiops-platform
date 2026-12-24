// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The first command that asks the running process makes the key pair of the site operator, which
// the site user alone can read (ADR-067 decision 9).
func TestTheFirstCommandMakesTheKeyOfTheOperator(t *testing.T) {
	rows := []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}}
	l := Library{Box: rowsBox{installBox{&packBox{}}, launch.Rendered{Composition: launch.Composition{Rows: rows}}}, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
	put(t, h, "run/status.json", `{"phase": "running", "profile": "dev"}`)
	_, _ = l.Disable(t.Context(), def.RowRequest{Home: h.Dir, Profile: "dev", Row: "echo", ConnectWait: 100 * time.Millisecond})
	for name, mode := range map[string]os.FileMode{"operator": 0o700 | os.ModeDir, "operator/site.key": 0o600, "operator/site.pub": 0o600} {
		if fi, err := os.Stat(h.path(name)); err != nil || fi.Mode() != mode {
			t.Errorf("%s is %v, %v; want %v", name, fi, err, mode)
		}
	}
}
