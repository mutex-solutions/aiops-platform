// SPDX-License-Identifier: Apache-2.0

package incidents_test

import (
	"testing"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{incidents.Key}, Signed: []string{"incident/investigate"},
		Hooks:   []deftest.Hook{deftest.Gate(incidents.Investigate)},
		Provide: func(c *kernel.Context) error { return incidents.Key.Provide(c, nil) }})
}
