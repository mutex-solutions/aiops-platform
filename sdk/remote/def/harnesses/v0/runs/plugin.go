// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
)

// stopTime bounds the callback that ends an answer which its caller gave up.
const stopTime = 2 * time.Second

// session is the session of the instance for one run, whose handle each callback has.
type session struct {
	run    context.Context // of the call of the harness
	s      remote.Session
	handle []byte
}

// with is ctx for a callback of the run. A callback needs a deadline: where ctx has none it is that of the run.
func (s session) with(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx = remote.WithHandle(ctx, s.handle)
	if at, ok := s.run.Deadline(); ok {
		return context.WithDeadline(ctx, at)
	}
	return context.WithCancel(ctx)
}

// ended is err, where a handle that nobody knows any more is the end of the run.
func ended(err error) error {
	if errors.Is(err, kernel.ErrInactive) {
		return fmt.Errorf("%w: %w", harnesses.ErrEnded, err)
	}
	return err
}

// Set returns the tools of the run whose request had handle, in the process of its harness. ctx is that of
// the call of the harness.
func Set(ctx context.Context, s remote.Session, handle []byte) (harnesses.ToolSet, error) {
	t := toolsOf{session: session{ctx, s, handle}}
	ctx, cancel := t.with(ctx)
	defer cancel()
	out, err := remotetools.Client{S: s}.Specs(ctx, &remotetools.SpecsRequest{})
	if err != nil {
		return nil, ended(err)
	}
	for _, w := range out.Specs {
		t.specs = append(t.specs, *remotetools.ReadSpec(w))
	}
	return t, nil
}

type toolsOf struct {
	session
	specs []tools.ToolSpec
}

func (t toolsOf) Specs() []tools.ToolSpec { return slices.Clone(t.specs) }

func (t toolsOf) Invoke(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: there is no call", harnesses.ErrStep)
	}
	ctx, cancel := t.with(ctx)
	defer cancel()
	out, err := remotetools.Client{S: t.s}.Invoke(ctx, remotetools.WireCall(r))
	if err != nil {
		return nil, ended(err)
	}
	return remotetools.ReadResult(out.Result)
}

// Model returns the models of the run, as Set does its tools.
func Model(ctx context.Context, s remote.Session, handle []byte) harnesses.Model {
	return modelOf{session{ctx, s, handle}}
}

type modelOf struct{ session }

func (m modelOf) Limits(t harnesses.Tier) (llm.Limits, error) {
	ctx, cancel := m.with(m.run)
	defer cancel()
	out, err := remotellm.Client{S: m.s}.Limits(ctx, &remotellm.LimitsRequest{Tier: string(t)})
	if err == nil {
		err = remotellm.ReadRefusal(out.Refusal)
	}
	if err != nil || out.Limits == nil {
		return llm.Limits{}, ended(err)
	}
	return *remotellm.ReadLimits(out.Limits), nil
}

func (m modelOf) Stream(ctx context.Context, t harnesses.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	ctx, cancel := m.with(ctx)
	defer cancel()
	calls := remotellm.Client{S: m.s}
	begun, err := calls.Stream(ctx, &remotellm.StreamRequest{Tier: string(t), Request: remotellm.WireRequest(r)})
	if err != nil {
		return ended(err)
	}
	for {
		next, err := calls.Next(ctx, &remotellm.NextRequest{Answer: begun.Answer})
		if err = ended(err); err == nil {
			for _, k := range next.Chunks {
				if err = out.Send(remotellm.ReadChunk(k)); err != nil {
					break
				}
			}
		}
		if err != nil { // the caller gave up, or the model broke off, which the kernel then has forgotten
			late, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTime)
			defer cancel()
			_, _ = calls.Stop(late, &remotellm.StopRequest{Answer: begun.Answer})
			return err
		}
		if next.Ended {
			return remotellm.ReadRefusal(next.Refusal)
		}
	}
}
