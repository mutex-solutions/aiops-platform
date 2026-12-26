// SPDX-License-Identifier: Apache-2.0

package correlator_test

import (
	"testing"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{correlator.Key}, Signed: []string{"incident/correlate"},
		Hooks:   []deftest.Hook{deftest.Waterfall(correlator.Correlate, "storm", "fold")},
		Provide: func(c *kernel.Context) error { return correlator.Key.Provide(c, nil) }})
}

// Who raises an incident with an alert that joins takes the higher of the two (ADR-026 decision 4).
func TestHigher(t *testing.T) {
	for _, c := range [][3]string{{"P3", "P1", "P1"}, {"P1", "P3", "P1"}, {"", "P4", "P4"}, {"P4", "", "P4"}, {"P2", "P2", "P2"}, {"", "", ""}} {
		if got := correlator.Higher(c[0], c[1]); got != c[2] {
			t.Errorf("Higher(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
