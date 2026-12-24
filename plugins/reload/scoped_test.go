// SPDX-License-Identifier: Apache-2.0

package reload_test

import (
	"slices"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// A live generation hands the loader the mark of a row of tenant scope, which the loader
// records and mounts nothing for, so the row is not judged here (ADR-065 decisions 5 and 6).
func TestARowOfTenantScopeIsRecordedAndNotJudged(t *testing.T) {
	w := newWorld(t, 4, 8)
	w.seed(row("keep", "aiops/p", nil))
	each := row("each", "aiops/p", nil)
	each.Scoped = true
	w.next = launch.Composition{Digest: launch.Digest{2}, Rows: []launch.Row{row("keep", "aiops/p", nil), each}}
	r := w.submit("test")
	if r.Status != def.Passed || r.Err != nil || !slices.Equal(ids(r.Applied), []string{"recorded each"}) {
		t.Fatalf("result = %+v", r)
	}
	if e, ok := w.ld.Locate("each"); !ok || e.Mount != loader.Scoped || !e.Spec.Scoped {
		t.Errorf("the loader holds %+v, %v", e, ok)
	}
	for _, row := range r.Report.Rows {
		if row.ID == "each" {
			t.Errorf("the verdict judges it: %+v", row)
		}
	}
}
