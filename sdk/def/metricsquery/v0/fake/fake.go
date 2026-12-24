// SPDX-License-Identifier: Apache-2.0

// Package fake is the provider of metricsquery that answers with fixtures: responses in the
// dialect of the key, which a test loads (07-c4-plugin-sdk.md §8.1). A call that no fixture
// holds fails and names the call. It needs no server and no network.
package fake

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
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

// New returns the fake, which holds no fixture, and the plugin that provides metricsquery.Key. It
// takes no argument, so the generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/metricsquery-fake",
		Provides: []kernel.AnyKey{metricsquery.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return metricsquery.Key.Provide(c, recorder{f, metricsquery.Client(func(ctx context.Context, call metricsquery.Call) (int, []byte, error) {
				leave, ok := c.Enter()
				if !ok {
					return 0, nil, fmt.Errorf("metricsquery fake after release: %w", kernel.ErrInactive)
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
	q metricsquery.Querier
}

func (r recorder) Instant(ctx context.Context, q string, at time.Time) (*metricsquery.Result, error) {
	r.f.Add(ctx, "Instant", []byte(q))
	return r.q.Instant(ctx, q, at)
}

func (r recorder) Range(ctx context.Context, q string, w metricsquery.Range) (*metricsquery.Result, error) {
	r.f.Add(ctx, "Range", []byte(q))
	return r.q.Range(ctx, q, w)
}

func (r recorder) LabelNames(ctx context.Context, s metricsquery.Selection) (*metricsquery.List, error) {
	r.f.Add(ctx, "LabelNames", []byte(strings.Join(s.Match, " ")))
	return r.q.LabelNames(ctx, s)
}

func (r recorder) LabelValues(ctx context.Context, label string, s metricsquery.Selection) (*metricsquery.List, error) {
	r.f.Add(ctx, "LabelValues", []byte(strings.Join(s.Match, " ")))
	return r.q.LabelValues(ctx, label, s)
}

func (r recorder) Series(ctx context.Context, s metricsquery.Selection) (*metricsquery.SeriesList, error) {
	r.f.Add(ctx, "Series", []byte(strings.Join(s.Match, " ")))
	return r.q.Series(ctx, s)
}
