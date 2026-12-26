// SPDX-License-Identifier: Apache-2.0

// Package runs is how a harness in a process of its own reaches the run that it serves (ADR-051 decisions
// 9 and 14; ADR-012 decision 1; ADR-041 decision 13 and its addition of 2026-12-24 on a remote harness).
// The request of a run has 32 random bytes, the run handle, and each callback of the harness for its tools
// and its models carries them. This file is the end of the kernel process: a Table for each instance, which
// knows a handle while the call of the harness with it goes on and no longer. plugin.go is the end of the
// plugin process: the two views that the harness has of its run, over those callbacks.
//
// A callback of one instance therefore reaches no run that another one serves, whoever told it the handle,
// and none that has ended; the tenant is that of the run, and nothing that crosses names one. What the views
// refuse they refuse here, in the kernel process: a tool outside the set, a call or a request past a cap.
package runs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"google.golang.org/grpc/codes"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
)

// The bounds of what an instance holds here of one run.
const (
	answers  = 16       // the answers of models that have not ended or whose end nobody asked for
	parts    = 64       // the parts of one answer that wait to be asked for; the model then waits
	together = 1 << 20  // about how many bytes of parts one callback returns
	steps    = 1 << 12  // the steps of one call, each of which the kernel writes
	told     = 32 << 20 // and their bytes
)

// Views is Registry.Views of harnesses, which says whether the run of a handle goes on.
type Views func(ctx context.Context, secret []byte) (*harnesses.Views, error)

// Table is the runs that one instance serves now. The zero value is ready.
type Table struct {
	mu   sync.Mutex
	runs map[[sha256.Size]byte]*Run // by the digest of the handle, so that no compare tells of it
}

// Run is one call of a harness, while it goes on.
type Run struct {
	ctx    context.Context
	cancel context.CancelFunc
	views  Views
	pumps  sync.WaitGroup

	mu   sync.Mutex
	last uint64
	open map[uint64]*answer
	why  error // of the last callback that a view failed, nil after one that it served
	over error // the bound that the harness passed
}

// Open knows the run of h until done is called: the callbacks with its handle are answered by views, for as
// long as ctx, that of the call of the harness, goes on. done ends those that are in flight.
func (t *Table) Open(ctx context.Context, h harnesses.RunHandle, views Views) (r *Run, done func()) {
	ctx, cancel := context.WithCancel(ctx)
	r = &Run{ctx: ctx, cancel: cancel, views: views, open: map[uint64]*answer{}}
	at := sha256.Sum256(h.Secret())
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.runs == nil {
		t.runs = map[[sha256.Size]byte]*Run{}
	}
	t.runs[at] = r
	return r, func() {
		t.mu.Lock()
		delete(t.runs, at)
		t.mu.Unlock()
		cancel()
		r.mu.Lock() // no answer begins after this
		r.open = nil
		r.mu.Unlock()
		r.pumps.Wait()
	}
}

// Context is that of the call of the harness, which ends with the run and where the harness passes a bound.
func (r *Run) Context() context.Context { return r.ctx }

// Steps is send within the bounds of what one call may tell, since each step is kept, and code of a third
// party sends them. One past them ends the call.
func (r *Run) Steps(send func(*harnesses.Step) error) func(*harnesses.Step) error {
	n, size := 0, 0
	return func(s *harnesses.Step) error { // one at a time, as the steps come
		b, err := json.Marshal(s)
		if err != nil { // a JSON text that is none
			return fmt.Errorf("%w: a field that is JSON does not parse", harnesses.ErrStep)
		}
		if n, size = n+1, size+len(b); n > steps || size > told {
			r.mu.Lock()
			r.over = fmt.Errorf("the harness told more than the %d steps or the %d MiB that one call may", steps, told>>20)
			r.mu.Unlock()
			r.cancel()
			return r.over
		}
		return send(s)
	}
}

// Why is the error of err, that with which the harness ended its call, with the one of a view that it met
// last, which the instance was not told: so the dispatcher reads an overload as one, and whoever reads the
// run learns what failed. An error of the session, and one of a harness that no view failed, stay as they are.
func (r *Run) Why(err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over != nil {
		return r.over
	}
	if _, status := errors.AsType[*remote.Error](err); err == nil || status || r.why == nil {
		return err
	}
	return fmt.Errorf("%w: %w", err, r.why)
}

func (r *Run) note(err error) { r.mu.Lock(); r.why = err; r.mu.Unlock() }

// find is the run whose handle ctx has, with its views, and ctx for a call of them: with the tenant of the
// run, whatever that of the connection is, and no longer than the call of the harness.
func (t *Table) find(ctx context.Context) (context.Context, func(), *Run, *harnesses.Views, error) {
	handle := remote.Handle(ctx)
	t.mu.Lock()
	r := t.runs[sha256.Sum256(handle)]
	t.mu.Unlock()
	none := fmt.Errorf("no run that this plugin serves now has the handle: %w", kernel.ErrInactive)
	if r == nil || r.ctx.Err() != nil {
		return nil, nil, nil, nil, none
	}
	v, err := r.views(ctx, handle)
	if err != nil {
		return nil, nil, nil, nil, none
	}
	within, cancel := context.WithCancel(tenants.With(ctx, v.Tenant))
	off := context.AfterFunc(r.ctx, cancel)
	return within, func() { off(); cancel() }, r, v, nil
}

// crosses is err, of a view, as the instance reads it: the end of the run, that of the callback, or that
// the provider of definition failed, whose text stays here.
func (r *Run) crosses(ctx context.Context, definition string, err error) error {
	r.note(err)
	if errors.Is(err, harnesses.ErrEnded) || r.ctx.Err() != nil {
		return fmt.Errorf("the run has ended: %w", kernel.ErrInactive)
	}
	return remote.ErrorOf(ctx, definition, err)
}

// Tools answers the callbacks of tools.
func (t *Table) Tools() remote.CallbackServer { return remotetools.Callbacks(toolSet{t}) }

type toolSet struct{ *Table }

func (t toolSet) Specs(ctx context.Context, _ *remotetools.SpecsRequest) (*remotetools.SpecsReply, error) {
	_, leave, _, v, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	out := new(remotetools.SpecsReply)
	for _, s := range v.Tools.Specs() {
		out.Specs = append(out.Specs, remotetools.WireSpec(&s))
	}
	return out, nil
}

func (t toolSet) Invoke(ctx context.Context, in *remotetools.InvokeRequest) (*remotetools.InvokeReply, error) {
	ctx, leave, r, v, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	got, err := v.Tools.Invoke(ctx, remotetools.ReadCall(in))
	if err != nil {
		return nil, r.crosses(ctx, "tools", err)
	}
	r.note(nil)
	is := *got
	is.Whole = "" // which is for whoever keeps the run
	return &remotetools.InvokeReply{Result: remotetools.WireResult(&is)}, nil
}

// Models answers the callbacks of llm.
func (t *Table) Models() remote.CallbackServer { return remotellm.Callbacks(models{t}) }

type models struct{ *Table }

func (t models) Limits(ctx context.Context, in *remotellm.LimitsRequest) (*remotellm.LimitsReply, error) {
	ctx, leave, r, v, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	l, err := v.Model.Limits(llm.Tier(in.Tier))
	if err != nil {
		if no := remotellm.Refused(err); no != nil {
			return &remotellm.LimitsReply{Refusal: no}, nil
		}
		return nil, r.crosses(ctx, "llm", err)
	}
	return &remotellm.LimitsReply{Limits: remotellm.WireLimits(&l)}, nil
}

// answer is one answer of a model, from the callback that began it to the one that has its end.
type answer struct {
	ctx    context.Context
	cancel context.CancelFunc
	parts  chan *remotellm.Chunk // closed at the end
	err    error                 // read once parts is closed
}

func (a *answer) Send(k *llmproviders.Chunk) error {
	select {
	case a.parts <- remotellm.WireChunk(k):
		return nil
	case <-a.ctx.Done():
		return a.ctx.Err()
	}
}

// Stream has the model asked in a goroutine of the run, since an answer outlives the callback.
func (t models) Stream(ctx context.Context, in *remotellm.StreamRequest) (*remotellm.StreamReply, error) {
	_, leave, r, v, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	req := remotellm.ReadRequest(in.Request)
	if req == nil {
		req = new(llm.Request) // which the gateway refuses
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.open == nil:
		return nil, fmt.Errorf("the run has ended: %w", kernel.ErrInactive)
	case len(r.open) >= answers:
		return nil, remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf("%d answers of the run have not ended", answers)}.Err()
	}
	a := &answer{parts: make(chan *remotellm.Chunk, parts)}
	a.ctx, a.cancel = context.WithCancel(tenants.With(r.ctx, v.Tenant))
	r.last++
	r.open[r.last] = a
	r.pumps.Go(func() {
		defer close(a.parts)
		defer a.cancel()
		a.err = v.Model.Stream(a.ctx, llm.Tier(in.Tier), req, a)
	})
	return &remotellm.StreamReply{Answer: r.last}, nil
}

func (r *Run) answer(n uint64) *answer { r.mu.Lock(); defer r.mu.Unlock(); return r.open[n] }
func (r *Run) forget(n uint64)         { r.mu.Lock(); defer r.mu.Unlock(); delete(r.open, n) }

func (t models) Next(ctx context.Context, in *remotellm.NextRequest) (*remotellm.NextReply, error) {
	ctx, leave, r, _, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	a := r.answer(in.Answer)
	if a == nil {
		return nil, remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: "the run has no such answer"}.Err()
	}
	out, open, size := new(remotellm.NextReply), true, 0
	take := func(k *remotellm.Chunk, more bool) {
		if open = more; more {
			out.Chunks = append(out.Chunks, k)
			size += len(k.Text) + 64
			for _, c := range k.ToolCalls {
				size += len(c.Arguments) + 64
			}
		}
	}
	select {
	case k, more := <-a.parts:
		take(k, more)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for there := true; there && open && size < together; {
		select {
		case k, more := <-a.parts:
			take(k, more)
		default:
			there = false
		}
	}
	if open || a.err != nil && len(out.Chunks) > 0 { // why it broke off is for the next callback, after its parts
		return out, nil
	}
	r.forget(in.Answer)
	out.Ended, out.Refusal = true, remotellm.Refused(a.err)
	if a.err != nil && out.Refusal == nil {
		return nil, r.crosses(ctx, "llm", a.err)
	}
	r.note(a.err)
	return out, nil
}

func (t models) Stop(ctx context.Context, in *remotellm.StopRequest) (*remotellm.StopReply, error) {
	ctx, leave, r, _, err := t.find(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if a := r.answer(in.Answer); a != nil {
		a.cancel()
		for more := true; more; { // to its end, which waits for nobody now
			select {
			case _, more = <-a.parts:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		r.forget(in.Answer)
	}
	return &remotellm.StopReply{}, nil
}
