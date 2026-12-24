// SPDX-License-Identifier: Apache-2.0

// Package tracer is the definition of the spans of a plugin (00-decisions.md:213;
// 03-c3-kernel.md §8.2; ADR-064 decision 18). A plugin starts its spans on the handle that
// For returns, which records nothing while no provider is ACTIVE, so tracer is never a Need.
// The ids of a span travel in the context of the call either way.
package tracer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the tracer key, class -: open provider and consumer (00-decisions.md:213).
var Key = kernel.NewKey[Tracer]("tracer", 0)

// Errors of the tracer definition.
var (
	// ErrSpan refuses a malformed span.
	ErrSpan = errors.New("tracer: the span is refused")
	// ErrCaller refuses a caller that the module table does not hold, whose spans would
	// name no plugin.
	ErrCaller = errors.New("tracer: the caller has no entry in the module table")
)

// Attr is one attribute of a span.
type Attr struct{ Key, Value string }

// SpanData is one finished span.
type SpanData struct {
	Trace        [16]byte
	Span, Parent [8]byte // Parent is zero for the first span of a trace
	Name         string
	Start, End   time.Time
	Attrs        []Attr
	Error        string // why the work failed, "" when it did not
	// Plugin and Tenant are written by the provider, for the caller of its view and for
	// the handle of the context, and never read from a caller. Tenant is "" with no handle.
	Plugin, Tenant string
}

// Check returns why every provider refuses s, an error that matches ErrSpan, or nil.
func (s SpanData) Check() error {
	switch {
	case s.Name == "":
		return fmt.Errorf("%w: it has no name", ErrSpan)
	case s.Trace == [16]byte{} || s.Span == [8]byte{} || s.Span == s.Parent:
		return fmt.Errorf("%w: %q has no trace, no id or itself for a parent", ErrSpan, s.Name)
	case s.Start.IsZero() || s.End.Before(s.Start):
		return fmt.Errorf("%w: %q has no start or ends before it", ErrSpan, s.Name)
	}
	return nil
}

// Tracer is the tracer view of one plugin. A plugin records through For, and calls Record
// itself only where it records for another, as the proxy of a remote plugin does.
type Tracer interface {
	// Record takes a finished span of the plugin of this view, for the tenant of ctx. It
	// returns an error that matches ErrSpan, or kernel.ErrInactive once the provider is
	// released.
	Record(ctx context.Context, s SpanData) error
	// Finished returns a copy of the most recent spans of every plugin, oldest first. A
	// provider keeps a fixed number of them, and a span outlives the fiber that ended it.
	// It returns kernel.ErrInactive once the provider is released.
	Finished(ctx context.Context) ([]SpanData, error)
}

// Handle starts the spans of one fiber.
type Handle struct{ cur atomic.Pointer[Tracer] }

// For returns the handle of the fiber of c, which calls it once, in its Apply. The plugin
// lists kernel.Want(Key) in its Inject, so that its manifest names the key. The provider
// comes and goes with no restart of the fiber: a When child of it binds the handle.
func For(c *kernel.Context) *Handle {
	h := &Handle{}
	c.When([]kernel.Dep{kernel.Need(Key)}, func(w *kernel.Context) error {
		t := Key.Of(w)
		w.Defer("tracer handle", func(context.Context) error { h.cur.Store(nil); return nil })
		h.cur.Store(&t)
		return nil
	})
	return h
}

// Span is one span that was started.
type Span struct {
	h    *Handle
	ctx  context.Context
	d    SpanData
	once sync.Once
}

type spanKey struct{}

// Start starts a span and returns a context that carries its ids: a span that starts under
// it, on any handle, is its child. A span under a context with none starts a trace.
func (h *Handle) Start(ctx context.Context, name string, attrs ...Attr) (context.Context, *Span) {
	s := &Span{h: h, d: SpanData{Name: name, Start: time.Now(), Attrs: slices.Clone(attrs)}}
	if up, ok := ctx.Value(spanKey{}).(*Span); ok {
		s.d.Trace, s.d.Parent = up.d.Trace, up.d.Span
	} else {
		_, _ = rand.Read(s.d.Trace[:]) // it never fails (crypto/rand)
	}
	_, _ = rand.Read(s.d.Span[:])
	s.ctx = context.WithValue(ctx, spanKey{}, s)
	return s.ctx, s
}

// End finishes the span, with why its work failed or nil, and records it with the provider
// that is ACTIVE then, or with none. Only the first End counts. A span with no name is
// malformed and is not recorded.
func (s *Span) End(err error) {
	s.once.Do(func() {
		d := s.d
		if d.End = time.Now(); err != nil {
			d.Error = err.Error()
		}
		if cur := s.h.cur.Load(); cur != nil {
			_ = (*cur).Record(s.ctx, d) // telemetry never fails the work that it is about
		}
	})
}
