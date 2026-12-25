// SPDX-License-Identifier: Apache-2.0

// Package fake is the provider of logsquery that answers with fixtures: responses in the
// dialect of the key, which a test loads (07-c4-plugin-sdk.md §8.1). A call that no fixture
// holds fails and names the call. It needs no server and no network.
package fake

import (
	"context"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Exchange is one call and the answer of the store: its status and its body as they are on
// the wire.
type Exchange = queryreplay.Exchange

// Asked is one call that the fake got, with the tenant of its context.
type Asked = queryreplay.Asked

// Fake holds the fixtures over every activation of its plugin. Load adds some, and Calls
// returns what was asked.
type Fake struct {
	calllog.Log
	queryreplay.Store
}

// New returns the fake, which holds no fixture, and the plugin that provides logsquery.Key. It
// takes no argument, so the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/logsquery-fake",
		Provides: []kernel.AnyKey{logsquery.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return logsquery.Key.Provide(c, recorder{f, logsquery.Client(func(ctx context.Context, call logsquery.Call) (int, []byte, error) {
				leave, ok := c.Enter()
				if !ok {
					return 0, nil, fmt.Errorf("logsquery fake after release: %w", kernel.ErrInactive)
				}
				defer leave()
				return f.Ask(ctx, call)
			})})
		},
	})
}

// Inventory returns nothing: a fake leaves no registration behind.
func (*Fake) Inventory() []string { return nil }

// recorder records each call in f, one that is refused for its context included.
type recorder struct {
	f *Fake
	q logsquery.Querier
}

func (r recorder) Range(ctx context.Context, q string, w logsquery.Range) (*logsquery.Streams, error) {
	r.f.Add(ctx, "Range", []byte(q))
	return r.q.Range(ctx, q, w)
}

func (r recorder) LabelNames(ctx context.Context, selector string, w logsquery.Range) (*logsquery.List, error) {
	r.f.Add(ctx, "LabelNames", []byte(selector))
	return r.q.LabelNames(ctx, selector, w)
}

func (r recorder) LabelValues(ctx context.Context, label, selector string, w logsquery.Range) (*logsquery.List, error) {
	r.f.Add(ctx, "LabelValues", []byte(selector))
	return r.q.LabelValues(ctx, label, selector, w)
}

func (r recorder) Patterns(ctx context.Context, selector string, w logsquery.Range) (*logsquery.Patterns, error) {
	r.f.Add(ctx, "Patterns", []byte(selector))
	return r.q.Patterns(ctx, selector, w)
}
