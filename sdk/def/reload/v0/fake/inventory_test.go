// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory
// (ADR-060 decision 12).
var (
	_ func() (*fake.Reload, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }    = (*fake.Reload)(nil)
)

// A submission is a call and leaves nothing behind. A judge is a registration, which
// leaves with the row that made it.
func TestInventoryListsTheJudges(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	if _, err := f.Submit(t.Context(), reload.Op{}); err != nil || len(f.Inventory()) != 0 {
		t.Fatalf("Inventory after a submission = %v, %v", f.Inventory(), err)
	}
	row, c, rl := deftest.Consume(t, root, reload.Key)
	fn := func(context.Context, launch.Plan) ([]composition.RowReport, error) { return nil, nil }
	if err := rl.Judge(c, "trees", fn); err != nil || !slices.Equal(f.Inventory(), []string{"judge/trees"}) {
		t.Fatalf("Inventory = %v, %v", f.Inventory(), err)
	}
	deftest.Dispose(t, root, row)
	if got := f.Inventory(); len(got) != 0 {
		t.Fatalf("Inventory after the row left = %v", got)
	}
}
