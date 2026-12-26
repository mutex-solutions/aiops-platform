// SPDX-License-Identifier: Apache-2.0

package loop

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

type pair struct {
	h        harnesses.Harness
	first    string
	cancel   context.CancelFunc
	reads    []string
	requests []*llm.Request
	steps    []*harnesses.Step
}

func (p *pair) run(ctx context.Context) error {
	r := &harnesses.Request{Tools: p, Model: p, Answer: []byte(`{"type":"object"}`)}
	r.Budget.Steps, r.Budget.ToolCalls = 4, 1
	r.Budget.Deadline, r.Budget.WrapUp = 3*time.Second, time.Second
	return p.h.Run(ctx, r, p)
}

func (p *pair) Send(s *harnesses.Step) error { p.steps = append(p.steps, s); return nil }

func (p *pair) Limits(harnesses.Tier) (llm.Limits, error) { return llm.Limits{}, nil }

func (p *pair) Stream(ctx context.Context, _ harnesses.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	p.requests = append(p.requests, r)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(p.requests) == 1 {
		return out.Send(&llmproviders.Chunk{Finish: llmproviders.FinishToolCalls, ToolCalls: []llmproviders.ToolCallChunk{
			{ID: "a", Name: "look", Arguments: p.first}, {Index: 1, ID: "b", Name: "look", Arguments: "{}"},
		}})
	}
	return out.Send(&llmproviders.Chunk{Text: "{}", Finish: llmproviders.FinishStop})
}

func (p *pair) Specs() []tools.ToolSpec { return []tools.ToolSpec{{Name: "look"}} }

func (p *pair) Invoke(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	p.reads = append(p.reads, r.ID)
	if p.cancel != nil {
		p.cancel()
	}
	if r.ID == "a" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &tools.InvokeResult{Body: "read"}, nil
}

func (p *pair) checkLast(t *testing.T, why harnesses.StoppedBy) []llmproviders.Message {
	t.Helper()
	if len(p.requests) != 2 || len(p.requests[1].Tools) != 0 || string(p.requests[1].Answer) != `{"type":"object"}` {
		t.Fatalf("want one last request with the schema alone, got %v", p.requests)
	}
	m := p.requests[1].Messages
	if len(m) != 5 || m[2].ToolCallID != "a" || m[3].ToolCallID != "b" || m[4].Text != LastWords {
		t.Fatalf("want both replies in order before the last words, got %+v", m)
	}
	if a := p.steps[len(p.steps)-1].Answer; a == nil || a.StoppedBy != why || a.Text != "{}" {
		t.Fatalf("last answer = %+v, want it stopped by %s", a, why)
	}
	return m[2:4]
}

func TestWrapUpLeavesRoomForTheAnswerDuringARead(t *testing.T) {
	for _, h := range []harnesses.Harness{New("example", "1"), fake.NewLoop()} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			p := &pair{h: h, first: "{}"}
			if err := p.run(ctx); err != nil {
				t.Fatal(err)
			}
			if len(p.reads) != 1 || p.reads[0] != "a" || len(p.steps) != 6 || p.steps[1].ToolCall == nil {
				t.Fatalf("reads %v, steps %v; want only a started", p.reads, p.steps)
			}
			want := tools.Answer(nil, context.DeadlineExceeded).Body
			if r := p.steps[2].ToolResult; r == nil || r.CallID != "a" || r.Status != tools.Timeout || r.Seen != want {
				t.Fatalf("want a timeout for a, got %+v", r)
			}
			for _, m := range p.checkLast(t, harnesses.Deadline) {
				if m.Role != llmproviders.Tool || m.Text != want {
					t.Errorf("want a timeout, got %+v", m)
				}
			}
		})
	}
}

func TestCancellationDuringAReadLeavesNoAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &pair{h: New("example", "1"), first: "{}", cancel: cancel}
	if err := p.run(ctx); !errors.Is(err, context.Canceled) || len(p.requests) != 1 || len(p.steps) != 2 {
		t.Fatalf("got %v, %d requests and %d steps; want cancellation at the first read", err, len(p.requests), len(p.steps))
	}
}

func TestBadArgumentsUseTheLastCallOfTheSameAnswer(t *testing.T) {
	for _, h := range []harnesses.Harness{New("example", "1"), fake.NewLoop()} {
		p := &pair{h: h, first: "[]"}
		if err := p.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(p.reads) != 0 || len(p.steps) != 6 || p.steps[1].Note == nil || p.steps[2].Note == nil {
			t.Fatalf("reads %v, steps %v; want no calls made", p.reads, p.steps)
		}
		if m := p.checkLast(t, harnesses.ToolCalls); m[0].Text != "The arguments are no JSON object." || m[1].Text == "" {
			t.Errorf("want the argument error and a refusal, got %+v", m)
		}
	}
}
