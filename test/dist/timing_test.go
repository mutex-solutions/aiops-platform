// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The in-process cases exercise the same distribution as the binary.
// A bounded delay below each of its one-second deadlines is not a fault.
func TestInProcessUsesTheTestDistributionDeadlines(t *testing.T) {
	expectfail.Test(t, "testdist: the in-process launcher overrides the distribution deadlines for all rows", func(t *testing.T) {
		for _, stage := range []string{"apply", "drain", "dispose"} {
			t.Run(stage, func(t *testing.T) {
				patch := filepath.Join(t.TempDir(), "bounded.yml")
				body := fmt.Sprintf("- {id: spine, required: true, config: {workers: 2, %sDelay: 350ms}}\n", stage)
				if err := os.WriteFile(patch, []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
				p := start(t, "smoke", patch)
				p.ready()
				if code := p.stop(); code != boot.ExitOK || strings.Contains(p.errb.String(), "passed its "+stage+" deadline") {
					t.Fatalf("bounded %s: exit %d: %s", stage, code, p.errb.String())
				}
			})
		}
	})
}
