// SPDX-License-Identifier: Apache-2.0

package llmproviders

import (
	"context"
	"errors"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bind returns p for the life of the row of c: each call holds a lease on the row, a call that is
// in flight when the row unloads ends then, and it and every later call is kernel.ErrInactive. A
// row registers its provider through it. An answer may take minutes, which is longer than an
// unload may wait, so p has to end a call when its context ends.
func Bind(c *kernel.Context, p Provider) Provider { return life{c, p} }

type life struct {
	c *kernel.Context
	p Provider
}

func (l life) hold(ctx context.Context, call func(context.Context) error) error {
	leave, ok := l.c.Enter()
	if !ok {
		return fmt.Errorf("llmproviders: the row of the provider is released: %w", kernel.ErrInactive)
	}
	defer leave()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(l.c.Std(), func() { cancel(kernel.ErrInactive) })()
	err := call(ctx)
	if err != nil && errors.Is(context.Cause(ctx), kernel.ErrInactive) {
		return fmt.Errorf("llmproviders: the row of the provider unloads: %w", kernel.ErrInactive)
	}
	return err
}

func (l life) Complete(ctx context.Context, req *CompletionRequest) (resp *CompletionResponse, err error) {
	err = l.hold(ctx, func(ctx context.Context) (err error) { resp, err = l.p.Complete(ctx, req); return err })
	return resp, err
}

func (l life) Stream(ctx context.Context, req *CompletionRequest, out ChunkSink) error {
	return l.hold(ctx, func(ctx context.Context) error { return l.p.Stream(ctx, req, out) })
}

func (l life) Embed(ctx context.Context, req *EmbedRequest) (resp *EmbedResponse, err error) {
	err = l.hold(ctx, func(ctx context.Context) (err error) { resp, err = l.p.Embed(ctx, req); return err })
	return resp, err
}

func (l life) Models(ctx context.Context) (list []Model, err error) {
	err = l.hold(ctx, func(ctx context.Context) (err error) { list, err = l.p.Models(ctx); return err })
	return list, err
}
