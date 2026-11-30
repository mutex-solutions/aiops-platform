// SPDX-License-Identifier: Apache-2.0

package stampers_test

import (
	"os"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{stampers.Key}})
}

// stampers is marked contrib at its minor 0.2, with no compatibleFrom (ADR-063 decisions
// 14 and 48): a plugin built against 0.1 is refused, and the adapter generator writes its
// remote adapter.
func TestContribMinor(t *testing.T) {
	expectfail.Run(t, "definition.yaml of stampers moves to its contrib minor 0.2 with its adapter (ADR-063 decisions 14 and 48)", func(t testing.TB) {
		src, err := os.ReadFile("definition.yaml")
		if err != nil {
			t.Fatal(err)
		}
		f, err := deftest.Parse(string(src))
		if err != nil || f.Version != "0.2" || f.Remote != "contrib" || f.CompatibleFrom != "" {
			t.Errorf("definition.yaml: version %q, remote %q, compatibleFrom %q (%v); want 0.2, contrib and none", f.Version, f.Remote, f.CompatibleFrom, err)
		}
	})
}
