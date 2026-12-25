// SPDX-License-Identifier: Apache-2.0

package incidentstest_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	incidentstest "github.com/mutex-solutions/aiops-platform/test/dist/plugins/incidents-test"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, seeds []conformance.Seed) *conformance.Env {
		open := []any{}
		for _, s := range seeds {
			if s.Resolved {
				continue
			}
			alerts := []any{}
			for _, fp := range s.Fingerprints {
				alerts = append(alerts, fp)
			}
			open = append(open, map[string]any{"tenant": s.Tenant, "key": s.Key.String(), "fingerprints": alerts})
		}
		root := kerneltest.New(t)
		return &conformance.Env{Root: root, Provider: root.Plugin(incidentstest.Plugin, map[string]any{"open": open})}
	})
}
