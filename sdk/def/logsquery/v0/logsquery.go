// SPDX-License-Identifier: Apache-2.0

// Package logsquery is the definition of the reads of a logs store. It is a dialect contract,
// as sql is: the Loki HTTP query API with LogQL (00-decisions.md §4.1; 07-c4-plugin-sdk.md
// §4.3). A row of a connector pack or of a stack bundle alone injects it, since its caller
// writes LogQL. A store that speaks the dialect is reached by the endpoint of the provider's
// row, and one that does not provides nothing: no provider translates a query, and the key has
// no remote form. Nothing here parses a query, so a reader relies on the bounds of its calls.
package logsquery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the logsQuery key, singular and open on both sides.
var Key = kernel.NewKey[Querier]("logsQuery", 0)

// Errors of the definition. None holds a credential.
var (
	// ErrTenantRequired refuses a call under a context that carries no tenant handle.
	ErrTenantRequired = queryapi.ErrTenantRequired
	// ErrRequest refuses a call that is malformed before the query is read. It reaches no store.
	ErrRequest = queryapi.ErrRequest
	// ErrQuery is a query that the store refused: it is none of the dialect, or it is over a
	// limit of the store. The error holds the reason in the words of the store.
	ErrQuery = queryapi.ErrQuery
	// ErrDenied is a credential that is not there or that the store refused. One that cannot be
	// read now is ErrUnavailable.
	ErrDenied = queryapi.ErrDenied
	// ErrBusy is a store that sheds queries. The same query may pass later.
	ErrBusy = queryapi.ErrBusy
	// ErrUnavailable is a store that was not reached, failed or does not serve the call, as
	// one does that finds no patterns.
	ErrUnavailable = queryapi.ErrUnavailable
	// ErrTooLarge is an answer above the byte cap of the provider. No part of it is returned.
	ErrTooLarge = queryapi.ErrTooLarge
	// ErrAnswer is an answer that is none of the dialect, and one that holds no lines: a query
	// that counts lines answers with numbers.
	ErrAnswer = queryapi.ErrAnswer
	// ErrNumbers is in that error for a query that counts lines, where the fault is the query's.
	ErrNumbers = errors.New("the query counts lines, and its answer holds none")
)

// Querier reads the store of the tenant whose handle is in ctx, on demand: it follows no log.
// No method changes the store. Each returns the error of ctx once that ends, and
// kernel.ErrInactive once the provider is released.
type Querier interface {
	// Range returns the lines that q selects in r.
	Range(ctx context.Context, q string, r Range) (*Streams, error)
	// LabelNames lists the names of the labels of the streams that selector selects, "" for
	// every stream.
	LabelNames(ctx context.Context, selector string, r Range) (*List, error)
	// LabelValues lists the values of one label.
	LabelValues(ctx context.Context, label, selector string, r Range) (*List, error)
	// Patterns lists the patterns of the lines that selector selects, the most frequent first.
	// A store may leave out a pattern that few lines have.
	Patterns(ctx context.Context, selector string, r Range) (*Patterns, error)
}

// Range is what one call reads: the time from From up to To, that one not included, and at
// most Limit lines or entries of a list, which is 1 or more. The store has a highest limit of
// its own.
type Range struct {
	From, To time.Time
	Limit    int
	// Forward reads the oldest lines first, and so the oldest ones when there are more than
	// Limit. Without it they are the newest. A list has no order of time.
	Forward bool
}

// Streams is the answer to a query. One with no streams is an answer: nothing matched.
type Streams struct {
	Streams []Stream
	// AtLimit says that the answer holds as many lines as the range allows, so the store may
	// hold more.
	AtLimit bool
	// Warnings are what the store says about the answer, in its words.
	Warnings []string
}

// Stream is the lines with one set of labels, in the order of the range. Labels holds what
// the query and the store add to the labels of the stream too, structured metadata among it.
type Stream struct {
	Labels map[string]string
	Lines  []Line
}

// Line is one log line.
type Line struct {
	At   time.Time
	Text string
}

// List is a list of names or values.
type List = queryapi.List

// Patterns is a list of patterns. AtLimit and Warnings are those of List.
type Patterns struct {
	Patterns []Pattern
	AtLimit  bool
	Warnings []string
}

// Pattern is a form that lines share, each part that differs written <_> or <*>, and how many
// lines of the range have it.
type Pattern struct {
	Text  string
	Lines int64
}

// Check returns ErrRequest for a range that holds no time or no limit.
func (r Range) Check() error {
	switch {
	case r.From.IsZero() || !r.From.Before(r.To):
		return fmt.Errorf("%w: a range has a start and an end after it", ErrRequest)
	case r.Limit < 1:
		return fmt.Errorf("%w: a range has a limit of 1 or more", ErrRequest)
	}
	return nil
}
