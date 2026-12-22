// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"errors"
	"testing"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// A row whose mounted context does not own the loader key refuses the origin scope:
// buildFrom returns a stand-in whose Apply reports the scope error and leaves the
// caller context unchanged (ADR-064 decision 3).
func TestOriginScopeRefusalBecomesStandIn(t *testing.T) {
	root, _ := bareKernel(t)
	pc := root.Context()
	tr := &tree{}
	p, cfg, mc, rebuild, reason := tr.buildFrom(t.Context(), pc, def.EntrySpec{ID: "r", Plugin: "missing", Origin: "acme/pack"})
	if cfg != nil || mc != pc || rebuild || reason != nil {
		t.Fatalf("buildFrom = cfg %v mc %v rebuild %v reason %v", cfg, mc, rebuild, reason)
	}
	err := p.Apply(nil, nil)
	if !errors.Is(err, kernel.ErrScope) {
		t.Fatalf("stand-in Apply = %v, want ErrScope", err)
	}
}
