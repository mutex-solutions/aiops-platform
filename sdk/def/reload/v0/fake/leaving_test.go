// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A judge whose row is leaving, and is still registered, is not asked, and what it answers a
// rollback while it leaves does not count (reload.Judge).
func TestAJudgeThatLeavesIsPassedOver(t *testing.T) {
	for at, name := range map[int]string{1: "before the verdict", 3: "during the rollback"} {
		t.Run(name, func(t *testing.T) {
			f, p := fake.New()
			root := kerneltest.New(t)
			deftest.Active(t, root.Plugin(p, nil))
			row, c, rl := deftest.Consume(t, root, reload.Key)
			held, calls := make(chan struct{}), 0
			t.Cleanup(func() { close(held) })
			c.Go("held", func(context.Context) error { <-held; return nil })
			leave := func() {
				if err := row.Dispose(t.Context()); err != nil {
					t.Error(err)
				}
				<-c.Std().Done()
			}
			if err := rl.Judge(c, "judged", func(context.Context, launch.Plan) ([]composition.RowReport, error) {
				if calls++; calls == at-1 {
					leave()
				}
				return []composition.RowReport{{ID: "judged", Outcome: "fail"}}, nil
			}); err != nil {
				t.Fatal(err)
			}
			want := reload.RolledBack
			if at == 1 {
				leave()
				want = reload.Passed
			}
			id, _ := f.Submit(t.Context(), reload.Op{})
			if r, ok := f.Result(id); !ok || r.Status != want || calls != at-1 {
				t.Errorf("%d calls and the result %+v, want %s", calls, r, want)
			}
		})
	}
}
