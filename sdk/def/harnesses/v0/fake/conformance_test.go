// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"testing"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/agent-runs has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		w := conformance.Around(t, root)
		f, p := fake.NewOnSite()
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{World: w, Pause: f.Pause, Choose: f.Choose, Default: fake.Default, Slots: 2,
			Dropped: func() int { return len(f.Dropped()) }}), root
	})
}

// The loop of the fake passes the obligations half, under the fake.
func TestObligations(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops/loop-fake", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
			Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "loop", fake.NewLoop()) }}), nil)), root
	})
}

// What the test of a consumer has: a script, a refusal, and a run that another process works.
func TestNewForAConsumer(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	var reg harnesses.Registry
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = harnesses.Key.Of(c); return nil }}))
	ctx := tenantsfake.As(t.Context(), "acme")
	task := &harnesses.Task{Kind: harnesses.Ask, Agent: "any", Question: "why", Run: "run-00000001"}
	refusal := &harnesses.Wait{Why: harnesses.NoSlot, After: time.Minute}
	f.Refuse(refusal)
	if _, err := reg.Dispatch(ctx, task); !errors.Is(err, error(refusal)) {
		t.Errorf("Dispatch = %v, want the refusal", err)
	}
	f.Refuse(nil)
	f.Script(&harnesses.Step{Message: &harnesses.Message{Text: "so far"}}, &harnesses.Step{Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})
	f.HandOver(true)
	if r, err := reg.Dispatch(ctx, task); err != nil || r.StoppedBy != "" || r.Run != task.Run {
		t.Fatalf("Dispatch with no worker = %+v, %v; want the id alone", r, err)
	}
	if err := f.Work(ctx, reg); err != nil {
		t.Fatal(err)
	}
	var steps []*harnesses.Written
	r, err := reg.Follow(ctx, task.Run, 0, func(w *harnesses.Written) error { steps = append(steps, w); return nil })
	if err != nil || r.Result.Answer == nil || r.Result.Answer.Text != "because" || len(steps) != 2 {
		t.Errorf("the run = %+v with %d steps, %v", r, len(steps), err)
	}
	if got := f.Inventory(); len(got) != 0 {
		t.Errorf("after the run the fake holds %v", got)
	}
	within, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := reg.Follow(within, "run-00000002", 0, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Follow of a run that is not there = %v, want the end of the context", err)
	}
}
