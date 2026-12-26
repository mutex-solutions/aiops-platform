// SPDX-License-Identifier: Apache-2.0

// Package llm maps the callbacks of llm@0.1 by hand, over the wire form that the adapter generator writes
// from sdk/def/llm/v0/llm.proto (ADR-012 decision 1; ADR-041 decision 13). They are those of a harness for
// the run that it serves, and runs, below harnesses, has both of their ends.
package llm

import (
	"context"
	"errors"
	"slices"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process, whose manifest has to list it for the callbacks. A plugin
// opens no run and makes no key there: a harness has the models of its run in the request of the run.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, _ remote.Session) error { return def.Key.Provide(c, gateway{}) })

type gateway struct{}

func (gateway) Open(*kernel.Context, context.Context, def.Run) (def.View, error) {
	return nil, remote.ErrNotOffered
}
func (gateway) MakeKey(context.Context, string) (string, error) { return "", remote.ErrNotOffered }
func (gateway) DropKey(context.Context, string) error           { return remote.ErrNotOffered }

// The mapping of the messages, whose fields but the time of a budget cannot be wrong.
func WireRequest(r *def.Request) *Request    { return wireRequest(r) }
func ReadRequest(w *Request) *def.Request    { r, _ := readRequest(w); return r }
func WireLimits(l *def.Limits) *Limits       { return wireLimits(l) }
func ReadLimits(w *Limits) *def.Limits       { l, _ := readLimits(w); return l }
func WireChunk(k *llmproviders.Chunk) *Chunk { return wireChunk(k) }
func ReadChunk(w *Chunk) *llmproviders.Chunk { k, _ := readChunk(w); return k }

type refusal struct {
	error
	name string
}

// refusals are the errors that cross by their names.
func refusals() []refusal {
	return []refusal{{def.ErrTier, "tier"}, {def.ErrDenied, "denied"}, {def.ErrPaused, "paused"}, {def.ErrSuspended, "suspended"}, {llmproviders.ErrRequest, "request"}}
}

// Refused is err as a refusal that a harness can act on, or nil for an error that is none.
func Refused(err error) *Refusal {
	if c, ok := errors.AsType[*def.Cap](err); ok {
		return &Refusal{Cap: wireCap(c)}
	}
	if b, ok := errors.AsType[*def.Budget](err); ok {
		return &Refusal{Budget: wireBudget(b)}
	}
	if o, ok := errors.AsType[*llmproviders.Overloaded](err); ok {
		return &Refusal{Overloaded: wireOverloaded(&llmproviders.Overloaded{RetryAfter: o.RetryAfter})}
	}
	if i := slices.IndexFunc(refusals(), func(r refusal) bool { return errors.Is(err, r.error) }); i >= 0 {
		return &Refusal{Error: refusals()[i].name}
	}
	return nil
}

// ReadRefusal is the error that w stands for, nil for none.
func ReadRefusal(w *Refusal) error {
	if w == nil {
		return nil
	}
	if c, _ := readCap(w.Cap); c != nil {
		return c
	}
	if b, _ := readBudget(w.Budget); b != nil {
		return b
	}
	if o, _ := readOverloaded(w.Overloaded); o != nil {
		return o
	}
	if i := slices.IndexFunc(refusals(), func(r refusal) bool { return r.name == w.Error }); i >= 0 {
		return refusals()[i].error
	}
	return errors.New("the request was refused by the name " + w.Error)
}
