// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"strings"
	"testing"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, cp := compositionfake.New()
		_, tp := tenantsfake.NewWithComposition()
		f, p := fake.New()
		kerneltest.Mount(root, cp, tp)
		_, _, dir := deftest.Consume(t, root, tenants.Key)
		return conformance.Subject{Fiber: root.Plugin(p, nil), Play: func(ctx context.Context, s conformance.Scene) (*conformance.Ran, error) {
			aud, err := dir.Audience(ctx)
			if err != nil {
				return nil, err
			}
			got, err := f.Play(ctx, fake.Script{Of: agentloop.Of{Kind: harnesses.Ask, Loop: []byte(s.Loop)}, Tools: s.Tools, Bytes: 100, Audience: aud,
				First: []harnesses.Block{{Stage: "answer", Name: "answer", Text: conformance.AnswerKeys}}, Steps: fake.Turns(s.Turns...)})
			out := &conformance.Ran{}
			if err != nil {
				out.Failure = err.Error()
			}
			if got == nil {
				return out, nil
			}
			out.Steps = got.Steps
			for _, plan := range got.Plans {
				if plan.Directive == agentloop.Stop {
					out.Failure = "the loop was stopped by " + got.Notes(harnesses.Stopped)[0].By
					break
				}
				offered := []string{}
				if plan.Directive == agentloop.Continue {
					offered = plan.Tools
				}
				out.Offered = append(out.Offered, offered)
				out.Results, out.Said = nil, ""
				for _, c := range plan.Calls() {
					out.Results = append(out.Results, c.Seen)
				}
				for _, n := range plan.Notices {
					out.Said += n.Text + "\n"
				}
			}
			return out, nil
		}}, root
	})
}

// A call that the loop did not make stands in a transcript as a note, and counts as a call alone.
func TestARefusedCallOfATranscript(t *testing.T) {
	f, p := fake.New()
	kerneltest.Mount(kerneltest.New(t), p)
	steps := append(fake.Turns(nil), &harnesses.Step{Note: &harnesses.Note{Kind: harnesses.Notice, By: "x", Tool: "look", Text: "q is required and missing"}})
	got, err := f.Play(t.Context(), fake.Script{Tools: []string{"look"}, Steps: append(steps, fake.Turns([]fake.Did{{Tool: "gone"}})...)})
	if err != nil {
		t.Fatal(err)
	}
	if last := got.Last(); last.Spent.ToolCalls != 2 || len(last.Calls()) != 0 || last.History.Steps[0].Calls[0].Seen != "q is required and missing" || !last.History.Steps[1].Calls[0].Refused {
		t.Errorf("the last plan is %+v, want two calls that were not made", last)
	}
	if _, err := f.Play(t.Context(), fake.Script{Steps: steps[1:]}); err == nil || !strings.Contains(err.Error(), "begins with a request") {
		t.Errorf("a transcript with no request = %v", err)
	}
}
