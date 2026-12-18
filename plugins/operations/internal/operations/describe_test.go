// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"testing"

	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A rolled-back generation names each failed row with the reason it carries and
// then the restored generation. The generic failed-verdict cause is not part of
// the row's reason (ADR-061 decisions 52 and 61; ADR-063 decision 27).
func TestDescribeKeepsTheRowReasonsOfARolledBackGeneration(t *testing.T) {
	const reason = `the instance of acme/echo did not answer: run "aiopsctl plugin start acme/echo"`
	r := &reload.WireResult{
		Status:     reload.RolledBack,
		Generation: 3,
		Error:      &reload.WireError{Text: reload.ErrVerdict.Error(), Causes: []string{reload.CauseVerdict}},
		Report: reload.WireReport{Rows: []reload.WireRow{
			{ID: "echo:echo", Outcome: "fail", State: "PENDING", Detail: reason},
		}},
		Rollback: &reload.WireRollback{Generation: 4},
	}
	expectfail.Run(t, "the rolled-back description includes the failed verdict cause after the row reason", func(t testing.TB) {
		want := "row echo:echo fail: " + reason + "; rolled back to generation 4"
		if got := describe(r); got != want {
			t.Errorf("describe of a rolled-back generation: %q, want %q", got, want)
		}
	})
}
