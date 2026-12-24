// SPDX-License-Identifier: Apache-2.0

// Package metrics is the definition of the metrics of a plugin (00-decisions.md:213;
// 03-c3-kernel.md §8.2; ADR-064 decision 18). A plugin declares its metrics on the handle
// that For returns, which is a no-op while no provider is ACTIVE, so metrics is never a
// Need. Its series carry the label plugin, and the label tenant where the call has a tenant
// handle, and they leave with its fiber.
package metrics

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the metrics key, class -: open provider and consumer (00-decisions.md:213). Its
// intercept config is Bounds.
var Key = kernel.NewKey[Metrics]("metrics", 0, kernel.InterceptConfig[Bounds]())

// Errors of the metrics definition.
var (
	// ErrDesc refuses a malformed Desc, and one that differs from what the same fiber
	// registered under the same name.
	ErrDesc = errors.New("metrics: the description of the metric is refused")
	// ErrCaller refuses a caller that the module table does not hold, whose series would
	// have no label plugin.
	ErrCaller = errors.New("metrics: the caller has no entry in the module table")
	// ErrObservation is the reason of Desc.Admits.
	ErrObservation = errors.New("metrics: the observation is dropped")
)

// Bounds are the bounds of what one instance of a remote plugin sends, over all its
// metrics; a zero field keeps the default of the distribution. The operator writes them on
// the row, as the intercept config of Key, which an artifact cannot, and the proxy of the
// instance applies them (ADR-064 decision 39). No provider reads them.
type Bounds struct{ Series, AttributeKeys, ValueBytes, ExportsPerSecond, RecordsPerExport int }

// Kind says what an observation does to a series.
type Kind string

// The kinds.
const (
	Counter   Kind = "counter"   // adds the value, which is not negative
	Gauge     Kind = "gauge"     // sets the value
	Histogram Kind = "histogram" // counts the value in its bucket and adds it to the sum
)

// The labels that a provider writes, which no Desc may name.
const LabelPlugin, LabelTenant = "plugin", "tenant"

// Desc declares one metric.
type Desc struct {
	// Name is aiops_<area>_<name>_<unit> (00-decisions.md:674), where <name> may hold
	// more than one word. The unit of a counter is total, and of nothing else.
	Name, Help string
	Kind       Kind
	// Keys are the label keys, whose values each observation gives in this order. Every
	// combination of values is a series that lives as long as the fiber, so a key has few
	// values: an id is none.
	Keys []string
	// Bounds are the upper bounds of the buckets of a histogram, ascending, each part of
	// its bucket; one more bucket holds what is above the last. None takes the defaults.
	Bounds []float64
}

// maxName bounds a name, which a remote plugin may choose.
const maxName = 128

var (
	nameRule = regexp.MustCompile(`^aiops(_[a-z][a-z0-9]*){3,}$`)
	keyRule  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	defaults = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}
)

// Check returns why every provider refuses d, an error that matches ErrDesc, or nil.
func (d Desc) Check() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %.*q: %s", ErrDesc, maxName, d.Name, fmt.Sprintf(format, a...))
	}
	switch {
	case d.Kind != Counter && d.Kind != Gauge && d.Kind != Histogram:
		return bad("unknown kind %q", d.Kind)
	case len(d.Name) > maxName || !nameRule.MatchString(d.Name):
		return bad("the name is not aiops_<area>_<name>_<unit> in at most %d bytes", maxName)
	case (d.Kind == Counter) != strings.HasSuffix(d.Name, "_total"):
		return bad("a counter, and nothing else, ends in _total")
	case d.Kind != Histogram && len(d.Bounds) > 0:
		return bad("a %s has no buckets", d.Kind)
	}
	for i, k := range d.Keys {
		if !keyRule.MatchString(k) || k == LabelPlugin || k == LabelTenant || slices.Contains(d.Keys[:i], k) {
			return bad("the label key %q is malformed, taken by the provider or there twice", k)
		}
	}
	for i, b := range d.Bounds {
		if math.IsNaN(b) || math.IsInf(b, 0) || i > 0 && b <= d.Bounds[i-1] {
			return bad("the bounds %v do not ascend", d.Bounds)
		}
	}
	return nil
}

// Buckets returns a copy of the upper bounds of a histogram, the defaults where it names
// none.
func (d Desc) Buckets() []float64 {
	b := d.Bounds
	if d.Kind == Histogram && len(b) == 0 {
		b = defaults
	}
	return slices.Clone(b)
}

// Equal reports whether d and o declare the same metric.
func (d Desc) Equal(o Desc) bool {
	return d.Name == o.Name && d.Help == o.Help && d.Kind == o.Kind && slices.Equal(d.Keys, o.Keys) && slices.Equal(d.Buckets(), o.Buckets())
}

// Admits returns why every provider drops an observation of v under values, an error that
// matches ErrObservation, or nil.
func (d Desc) Admits(v float64, values []string) error {
	switch {
	case len(values) != len(d.Keys):
		return fmt.Errorf("%w: %d values for the %d label keys of %s", ErrObservation, len(values), len(d.Keys), d.Name)
	case math.IsNaN(v) || math.IsInf(v, 0) || d.Kind == Counter && v < 0:
		return fmt.Errorf("%w: %v of the %s %s", ErrObservation, v, d.Kind, d.Name)
	}
	return nil
}

// Instrument takes the observations of one metric.
type Instrument interface {
	// Record adds, sets or observes v in the series of values, one for each key of the
	// Desc in its order, and of the tenant whose handle ctx carries. It never fails its
	// caller: an observation that Desc.Admits refuses is dropped, and so is one for a
	// fiber or a provider that left. A byte of a value that is no UTF-8 is replaced.
	Record(ctx context.Context, v float64, values ...string)
}

// Metrics is the metrics view of one plugin. A plugin declares through For, and calls
// Register itself only where it registers for another, as the proxy of a remote plugin does.
type Metrics interface {
	// Register declares d as an effect of the fiber of c, under Label(d.Name): the series
	// leave with that fiber. The label plugin is that of the view, whatever c is. An equal
	// Desc of the same fiber returns the same instrument. It returns kernel.ErrInactive
	// once the provider is released, and kernel.ErrInactiveEffect for a fiber that is.
	Register(c *kernel.Context, d Desc) (Instrument, error)
	// Gather returns a copy of every series of every plugin that has an observation, in
	// the order of Compare. Two rows of one plugin have the same labels, so their series
	// are one, whose values are added up. It returns kernel.ErrInactive once the provider
	// is released.
	Gather(ctx context.Context) ([]Series, error)
	// Inventory lists the names of the registered metrics, sorted, one for each fiber.
	Inventory() []string
}

// Label is the label of the effect of Register in the ledger of the fiber.
func Label(name string) string { return "metrics:" + name }

// Attr is one label of a series.
type Attr struct{ Key, Value string }

// Series is one series as Gather read it.
type Series struct {
	Name, Help string
	Kind       Kind
	Labels     []Attr // plugin, then tenant where the call had one, then the keys of the Desc
	// Value is the total of a counter, the value of a gauge or the sum of a histogram.
	Value float64
	// Of a histogram only: how many values it holds, the upper bounds of its buckets, and
	// how many values each bucket holds, one more bucket than bounds.
	Count   uint64
	Bounds  []float64
	Buckets []uint64
}

// Compare orders series by name and then by their labels.
func Compare(a, b Series) int {
	return cmp.Or(strings.Compare(a.Name, b.Name), slices.CompareFunc(a.Labels, b.Labels, func(x, y Attr) int {
		return cmp.Or(strings.Compare(x.Key, y.Key), strings.Compare(x.Value, y.Value))
	}))
}
