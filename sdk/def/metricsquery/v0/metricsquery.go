// SPDX-License-Identifier: Apache-2.0

// Package metricsquery is the definition of the reads of a metrics store. It is a dialect
// contract, as sql is: the Prometheus HTTP query API with PromQL (00-decisions.md §4.1;
// 07-c4-plugin-sdk.md §4.3). A row of a connector pack or of a stack bundle alone injects it,
// since its caller writes PromQL. A store that speaks the dialect is reached by the endpoint of
// the provider's row, and one that does not provides nothing: no provider translates a query,
// and the key has no remote form.
package metricsquery

import (
	"context"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the metricsQuery key, singular and open on both sides.
var Key = kernel.NewKey[Querier]("metricsQuery", 0)

// Errors of the definition. None holds a credential.
var (
	// ErrTenantRequired refuses a call under a context that carries no tenant handle.
	ErrTenantRequired = queryapi.ErrTenantRequired
	// ErrRequest refuses a call that is malformed before the query is read. It reaches no store.
	ErrRequest = queryapi.ErrRequest
	// ErrQuery is a query that the store refused: it is none of the dialect, or it cannot be
	// evaluated. The error holds the reason in the words of the store.
	ErrQuery = queryapi.ErrQuery
	// ErrDenied is a credential that is not there or that the store refused. One that cannot be
	// read now is ErrUnavailable.
	ErrDenied = queryapi.ErrDenied
	// ErrBusy is a store that sheds queries. The same query may pass later.
	ErrBusy = queryapi.ErrBusy
	// ErrUnavailable is a store that was not reached, failed or does not serve the call.
	ErrUnavailable = queryapi.ErrUnavailable
	// ErrTooLarge is an answer above the byte cap of the provider. No part of it is returned.
	ErrTooLarge = queryapi.ErrTooLarge
	// ErrAnswer is an answer that is none of the dialect.
	ErrAnswer = queryapi.ErrAnswer
)

// Querier reads the store of the tenant whose handle is in ctx. No method changes the store.
// Each returns the error of ctx once that ends, and kernel.ErrInactive once the provider is
// released.
type Querier interface {
	// Instant evaluates q at one time.
	Instant(ctx context.Context, q string, at time.Time) (*Result, error)
	// Range evaluates q at each step of r.
	Range(ctx context.Context, q string, r Range) (*Result, error)
	// LabelNames lists the names of the labels of the series that s selects.
	LabelNames(ctx context.Context, s Selection) (*List, error)
	// LabelValues lists the values of one label. A name that is not letters, digits and
	// underscores is written in the escaped form of the dialect, which begins with U__.
	LabelValues(ctx context.Context, label string, s Selection) (*List, error)
	// Series lists the label sets of the series that s selects by one matcher or more.
	Series(ctx context.Context, s Selection) (*SeriesList, error)
}

// Range is the times that a query is evaluated at: From, and each Step after it up to To,
// that one included. Times and steps count in whole milliseconds.
type Range struct {
	From, To time.Time
	Step     time.Duration
}

// Selection is what a list is taken from: the series that one of Match selects, or every
// series with none, and that have a sample between From and To. A store may round the two
// times. A list holds at most Limit entries, which is 1 or more.
type Selection struct {
	Match    []string
	From, To time.Time
	Limit    int
}

// Kind is the type of a result.
type Kind string

// The four kinds.
const (
	Vector Kind = "vector" // one point for each series
	Matrix Kind = "matrix" // the points of each series, in the order of time
	Scalar Kind = "scalar" // one series with no labels and one point
	String Kind = "string" // Text
)

// Result is the answer to a query. One with no series is an answer: nothing matched.
type Result struct {
	Kind   Kind
	Series []Series
	Text   string
	// Warnings are what the store says about the answer, in its words, such as that a part
	// of it is missing.
	Warnings []string
}

// Labels are the labels of a series, its name under __name__.
type Labels map[string]string

// Series is one series of a result.
type Series struct {
	Labels Labels
	Points []Point
}

// Point is one sample. A value may be infinite or not a number.
type Point struct {
	At    time.Time
	Value float64
	// Histogram is the sample of a native histogram, which has no Value.
	Histogram *Histogram
}

// Histogram is a sample of a native histogram.
type Histogram struct {
	Count, Sum float64
	Buckets    []Bucket
}

// Bucket is one bucket with an observation, and the number of observations in it.
type Bucket struct {
	Lower, Upper                 float64
	IncludesLower, IncludesUpper bool
	Count                        float64
}

// List is a list of names or values.
type List = queryapi.List

// SeriesList is a list of label sets. AtLimit and Warnings are those of List.
type SeriesList struct {
	Series   []Labels
	AtLimit  bool
	Warnings []string
}

// Check returns ErrRequest for a range that has no steps.
func (r Range) Check() error {
	switch {
	case r.From.IsZero() || r.To.Before(r.From):
		return fmt.Errorf("%w: a range has a start and an end that is not before it", ErrRequest)
	case r.Step < time.Millisecond:
		return fmt.Errorf("%w: a range has a step of a millisecond or more", ErrRequest)
	}
	return nil
}

// Check returns ErrRequest for a selection with no time range, no limit or a blank matcher.
func (s Selection) Check() error {
	switch {
	case s.From.IsZero() || s.To.Before(s.From):
		return fmt.Errorf("%w: a selection has a start and an end that is not before it", ErrRequest)
	case s.Limit < 1:
		return fmt.Errorf("%w: a selection has a limit of 1 or more", ErrRequest)
	}
	for _, m := range s.Match {
		if err := queryapi.CheckText(m); err != nil {
			return err
		}
	}
	return nil
}
