// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"testing"

	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// A rolled-back generation names each failed row with the reason it carries and
// then the restored generation. The generic failed-verdict cause is not part of
// the row's reason (ADR-061 decisions 52 and 61; ADR-063 decision 27).
func TestDescribeKeepsTheRowReasonsOfARolledBackGeneration(t *testing.T) {
	const reason = `the instance of acme/echo did not answer: run "aiopsctl plugin start acme/echo"`
	r := &wire.Result{
		Status:     reload.RolledBack,
		Generation: 3,
		Error:      &wire.Error{Text: reload.ErrVerdict.Error(), Causes: []string{wire.CauseVerdict}},
		Report: wire.Report{Rows: []wire.Row{
			{ID: "echo:echo", Outcome: "fail", State: "PENDING", Detail: reason},
		}},
		Rollback: &wire.Rollback{Generation: 4},
	}
	want := "row echo:echo fail: " + reason + "; rolled back to generation 4"
	if got := describe(r); got != want {
		t.Errorf("describe of a rolled-back generation: %q, want %q", got, want)
	}
}
