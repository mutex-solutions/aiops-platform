// SPDX-License-Identifier: Apache-2.0

package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	suite "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	indexprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/index-probe"
)

// rows are the rows of a server that reads an index, with the consumer that asks once.
const rows = `- insert:
    - {id: operations, plugin: aiops/operations, roles: [api]}
    - {id: dialer, plugin: aiops/dialer-guarded, roles: [api], config: {refuse: REFUSE}}
    - {id: plugin-index, plugin: aiops/plugin-index, roles: [api]}
    - {id: index-probe, plugin: aiops-test/index-probe, roles: [api], inject: [dialer], config: {query: logs, resolve: acme/old}}
`

// The built binary finds a plugin in an index that trust.yaml of its home names, and follows a
// rename; what its dialer refuses is not asked; and a site that names no index is told so.
func TestTheProcessReadsAnIndex(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	bin := harness.Binary(t)
	for name, c := range map[string]struct {
		refuse string
		xs     []suite.Listed
		check  func(s indexprobe.State, asks int32) bool
	}{
		"an index": {"[]", suite.Indexes()[:1], func(s indexprobe.State, asks int32) bool {
			return s.Error == "" && len(s.Found) == 2 && s.Found[0].Version == "0.2.0" && s.Resolved.ID == "acme/logs" && s.Resolved.RenamedFrom == "acme/old" && asks == 4
		}},
		"an address that the dialer refuses": {"[127.0.0.0/8]", suite.Indexes()[:1], func(s indexprobe.State, asks int32) bool {
			return strings.Contains(s.Error, "dialer: refused") && len(s.Found) == 0 && !s.NoIndex && asks == 0
		}},
		"no index": {"[]", nil, func(s indexprobe.State, asks int32) bool { return s.NoIndex && len(s.Found) == 0 && asks == 0 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			patch := filepath.Join(t.TempDir(), "index.yml")
			if err := os.WriteFile(patch, []byte(strings.Replace(rows, "REFUSE", c.refuse, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			var asks *atomic.Int32
			p, err := harness.Start(t, bin, harness.Options{Patches: []string{patch}, Context: t.Context(), Install: func(home string) error {
				root := kerneltest.New(t)
				_, l := launchfake.New()
				kerneltest.Mount(root, l)
				asks = serve(t, library(root), home, c.xs)
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Kill)
			var s indexprobe.State
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if b, err := os.ReadFile(filepath.Join(p.RunDir(), indexprobe.File)); err == nil && json.Unmarshal(b, &s) == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("the probe wrote nothing; the process says:\n%s", p.Output())
				}
			}
			if !c.check(s, asks.Load()) {
				t.Errorf("the probe says %+v, with %d requests; the process says:\n%s", s, asks.Load(), p.Output())
			}
		})
	}
}
