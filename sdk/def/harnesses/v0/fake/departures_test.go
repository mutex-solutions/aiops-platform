// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A harness that says what it departs from is taken, where a dispatcher makes that good.
func TestAHarnessMayDepart(t *testing.T) {
	root := kerneltest.New(t)
	_, p := fake.New()
	kerneltest.Mount(root, p)
	loop := fake.NewLoop()
	loop.Is.Departures = []harnesses.Departure{harnesses.AdvisorySteps, harnesses.BestEffortCancel, harnesses.OpaqueHistory, harnesses.NoModelSteps, harnesses.WrappedPrompt, harnesses.NoAnswerSchema}
	if err := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/departs", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "departs", loop) }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
}
