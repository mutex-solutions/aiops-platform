// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"errors"
	"fmt"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Drive has each harness of the tenant of ctx do one run, for the generated two-tenant test: a
// question that names the tenant, with no tool, for a model that says what it was asked.
func (f *Fake) Drive(ctx context.Context) error {
	f.mu.Lock()
	a := f.cur
	f.mu.Unlock()
	if a == nil {
		return kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	var errs []error
	for _, e := range a.table.All(ctx) {
		in, end := calllog.Entry(ctx)
		text, said := calllog.Text(ctx), ""
		live := harnesses.Start(in, harnesses.LiveRun{Leaves: a.act.Std(), Handle: harnesses.NewRunHandle("run-of-the-drive"), Tenant: h, Rows: a.tenants, Budget: harnesses.BudgetOf(tenants.Limits{}, "incident", harnesses.Ask), Model: echo{},
			Keep: func(_ context.Context, s *harnesses.Step, _ string) error {
				said += fmt.Sprintf("%+v", s.Clone().Answer)
				return nil
			}, Dropped: func(string) {}})
		req := &harnesses.Request{Run: live.Handle, Task: harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: text}, FirstMessage: []harnesses.Block{{Name: "question", Text: text}},
			Tools: live.Views().Tools, Model: live.Views().Model, Budget: live.Budget, Tiers: harnesses.TierRange{Lowest: llm.Standard, Highest: llm.Standard}}
		answer, _, why, _ := live.Do(func(ctx context.Context, out harnesses.Sink) error {
			return a.guard.Do(ctx, h.Tenant(), e.Row, harnesses.Grace, e.Std, e.Enter, func(ctx context.Context) error { return e.Value.Run(ctx, req, out) })
		})
		if answer == nil {
			errs = append(errs, fmt.Errorf("the harness %q gave no answer: %w", e.Name, why))
		}
		errs = append(errs, calllog.Check(ctx, e.Name, said))
		live.End()
		end()
	}
	return errors.Join(errs...)
}

// echo is a model that answers with what it was asked last.
type echo struct{ noView }

func (echo) Stream(_ context.Context, _ llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	return out.Send(&llmproviders.Chunk{Model: "echo", Text: r.Messages[len(r.Messages)-1].Text, Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{InputTokens: 1, OutputTokens: 1}})
}
