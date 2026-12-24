// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the metricsquery definition: a corpus limited to the
// queries that first-party readers send, replayed against the provider (07-c4-plugin-sdk.md
// §8.2). The store of a case answers a call that the corpus holds to the letter and no other,
// so a provider that changes a query fails, and a query outside the dialect is the error of
// the store.
package conformance

import (
	"context"
	_ "embed"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// CorpusFile is the corpus, made from the samples of corpus/seed.txt.
//
//go:embed corpus/corpus.json
var CorpusFile []byte

// Store is the metrics store of a case. Serve gives it an address, and Exchanges what it
// answers.
type Store = queryreplay.Store

// Corpus is what CorpusFile holds.
type Corpus = queryreplay.Corpus

// ReadCorpus reads a file of the form of CorpusFile.
func ReadCorpus(file []byte) (Corpus, error) { return queryreplay.Read(file) }

// Mount mounts the provider under test on a root of its own, with store as the store of
// every tenant.
type Mount func(t *testing.T, store *Store) *Env

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Calls returns the calls that reached the store.
	Calls func() []queryreplay.Asked
}

// The samples of the corpus are one minute apart, from start to end.
var (
	start = time.Unix(1766400000, 0).UTC()
	end   = start.Add(2 * time.Minute)
)

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	corpus, err := ReadCorpus(CorpusFile)
	if err != nil {
		t.Fatal(err)
	}
	rec := deftest.Ran(t, "metricsquery", "obligations", "guard")
	open := func(t *testing.T, more ...queryreplay.Exchange) (context.Context, *Env, metricsquery.Querier) {
		store := &Store{}
		store.Load(corpus.Exchanges...)
		store.Load(more...)
		env := mount(t, store)
		_, _, q := deftest.Consume(t, env.Root, metricsquery.Key)
		return tenantsfake.As(t.Context(), "acme"), env, q
	}
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, context.Context, *Env, metricsquery.Querier)
		}{
			{"metricsquery.O1 an instant query returns each kind of result", instants},
			{"metricsquery.O2 a range query returns the points of each series in the order of time", ranges},
			{"metricsquery.O3 labels, values and series are listed up to the limit", lists},
			{"metricsquery.O4 a query that the store refuses is ErrQuery with its reason", refused},
			{"metricsquery.O5 a malformed request is ErrRequest and reaches no store", malformed},
			{"metricsquery.O6 a call with no tenant is ErrTenantRequired and reaches no store", tenantless},
			{"metricsquery.O7 an ended context ends the call", ended},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				ctx, env, q := open(t)
				c.run(t, ctx, env, q)
			})
		}
		rec.Run(t, "metricsquery.O8 each other answer of a store is the error of its kind", func(t *testing.T) {
			call := corpus.Exchanges[slices.IndexFunc(corpus.Exchanges, func(e queryreplay.Exchange) bool { return e.Path == "query" && e.Params.Get("query") == "node_load1" })].Call
			for _, r := range queryreplay.Refusals {
				ctx, env, q := open(t, queryreplay.Exchange{Call: call, Status: r.Status, Body: r.Body})
				res, err := q.Instant(ctx, "node_load1", end)
				if res != nil || !errors.Is(err, r.Err) || slices.ContainsFunc(env.Calls(), func(a queryreplay.Asked) bool { return a.Repeats(err) }) {
					t.Errorf("a %d with the body %q: %+v, %v; want %v without the credential", r.Status, r.Body, res, err, r.Err)
				}
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "metricsquery.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			ctx, env, q := open(t)
			_, c, _ := deftest.Consume(t, env.Root, metricsquery.Key)
			deftest.Dispose(t, env.Root, env.Provider)
			if err := deftest.ReadError(func() { metricsquery.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Key.Of after the release: %v, want ErrInactive", err)
			}
			if _, err := q.Instant(ctx, "node_load1", end); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a query after the release: %v, want ErrInactive", err)
			}
		})
		rec.Run(t, "metricsquery.G2 no side door", func(t *testing.T) {
			_, _, q := open(t)
			if doors := deftest.SideDoors[metricsquery.Querier](q); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// values returns the value of each series by its host_name, "" with none.
func values(res *metricsquery.Result) map[string]float64 {
	out := map[string]float64{}
	for _, s := range res.Series {
		for _, p := range s.Points {
			if p.At.Equal(end) {
				out[s.Labels["host_name"]] = p.Value
			}
		}
	}
	return out
}

func instants(t *testing.T, ctx context.Context, _ *Env, q metricsquery.Querier) {
	get := func(query string, kind metricsquery.Kind) *metricsquery.Result {
		t.Helper()
		res, err := q.Instant(ctx, query, end)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if res.Kind != kind {
			t.Errorf("%s is a %s, want a %s", query, res.Kind, kind)
		}
		return res
	}
	for query, want := range map[string]map[string]float64{
		"node_load1": {"web-1": 2, "web-2": 4},
		`count_over_time(node_load1{fleet_collector_id="agent-1"}[5m])`: {"web-1": 3},
		"node_load1 / 0": {"web-1": math.Inf(1), "web-2": math.Inf(1)},
		"node_absent":    {},
	} {
		if got := values(get(query, metricsquery.Vector)); !maps.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}
	if s := get("node_load1", metricsquery.Vector).Series[0]; s.Labels["__name__"] != "node_load1" || !strings.HasPrefix(s.Labels["fleet_collector_id"], "agent-") {
		t.Errorf("the labels of node_load1 are %v", s.Labels)
	}
	if got, ok := values(get("vector(0) / 0", metricsquery.Vector))[""]; !ok || !math.IsNaN(got) {
		t.Errorf("vector(0) / 0 = %v, want no number", got)
	}
	if got := values(get("scalar(count(node_load1))", metricsquery.Scalar)); !maps.Equal(got, map[string]float64{"": 2}) {
		t.Errorf("the scalar is %v, want 2", got)
	}
	if got := get(`"a text"`, metricsquery.String); got.Text != "a text" {
		t.Errorf("the string is %q", got.Text)
	}
	if got := get("quantile(2, node_load1)", metricsquery.Vector); len(got.Warnings) == 0 {
		t.Error("the warning of the store is lost")
	}
}

func ranges(t *testing.T, ctx context.Context, _ *Env, q metricsquery.Querier) {
	res, err := q.Range(ctx, "node_load1", metricsquery.Range{From: start, To: end, Step: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != metricsquery.Matrix || len(res.Series) != 2 {
		t.Fatalf("the result is %+v, want a matrix of two series", res)
	}
	want := map[string][]float64{"web-1": {0.5, 1.25, 2}, "web-2": {4, 4, 4}}
	for _, s := range res.Series {
		var got []float64
		for i, p := range s.Points {
			got = append(got, p.Value)
			if at := start.Add(time.Duration(i) * time.Minute); !p.At.Equal(at) {
				t.Errorf("point %d is at %s, want %s", i, p.At, at)
			}
		}
		if host := s.Labels["host_name"]; !slices.Equal(got, want[host]) {
			t.Errorf("%s has %v, want %v", host, got, want[host])
		}
	}
}

func lists(t *testing.T, ctx context.Context, _ *Env, q metricsquery.Querier) {
	all := metricsquery.Selection{From: start, To: end, Limit: 10}
	one, load := all, all
	one.Limit, load.Match = 1, []string{"node_load1"}
	names, err := q.LabelNames(ctx, load)
	if err != nil || names.AtLimit || !slices.Equal(names.Values, []string{"__name__", "fleet_collector_id", "host_name"}) {
		t.Errorf("LabelNames = %+v, %v", names, err)
	}
	for _, c := range []struct {
		s    metricsquery.Selection
		want []string
	}{{all, []string{"web-1", "web-2"}}, {one, []string{"web-1"}}} {
		if got, err := q.LabelValues(ctx, "host_name", c.s); err != nil || !slices.Equal(got.Values, c.want) || got.AtLimit != (c.s.Limit == 1) {
			t.Errorf("LabelValues to a limit of %d = %+v, %v; want %q", c.s.Limit, got, err, c.want)
		}
	}
	two, none := all, all
	two.Match, none.Match = []string{`node_load1{host_name="web-2"}`, `node_load1{host_name="web-1"}`}, []string{"node_absent"}
	series, err := q.Series(ctx, two)
	if err != nil || len(series.Series) != 2 || series.AtLimit || series.Series[0]["__name__"] != "node_load1" {
		t.Errorf("Series of two matchers = %+v, %v; want two", series, err)
	}
	if series, err = q.Series(ctx, none); err != nil || len(series.Series) != 0 || series.AtLimit {
		t.Errorf("Series of a matcher that matches nothing = %+v, %v; want none", series, err)
	}
}

func refused(t *testing.T, ctx context.Context, env *Env, q metricsquery.Querier) {
	foreign := `{evidence="change"} |= "openssl"`
	for query, reason := range map[string]string{foreign: "parse error", "node_load1 * on() node_load1": "many-to-many"} {
		if res, err := q.Instant(ctx, query, end); res != nil || !errors.Is(err, metricsquery.ErrQuery) || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %+v, %v; want ErrQuery with %q", query, res, err, reason)
		}
	}
	if !slices.ContainsFunc(env.Calls(), func(a queryreplay.Asked) bool { return a.Params.Get("query") == foreign }) {
		t.Error("the store did not get the query as it was written")
	}
	if _, err := q.Range(ctx, "node_load1", metricsquery.Range{From: start, To: end, Step: time.Millisecond}); !errors.Is(err, metricsquery.ErrQuery) {
		t.Errorf("a range with too many steps: %v, want ErrQuery", err)
	}
}

func malformed(t *testing.T, ctx context.Context, env *Env, q metricsquery.Querier) {
	good := metricsquery.Selection{Match: []string{"up"}, From: start, To: end, Limit: 1}
	sel := func(change func(*metricsquery.Selection)) metricsquery.Selection { s := good; change(&s); return s }
	instant := func(query string, at time.Time) error { _, err := q.Instant(ctx, query, at); return err }
	between := func(from, to time.Time, step time.Duration) error {
		_, err := q.Range(ctx, "up", metricsquery.Range{From: from, To: to, Step: step})
		return err
	}
	series := func(s metricsquery.Selection) error { _, err := q.Series(ctx, s); return err }
	label := func(name string) error { _, err := q.LabelValues(ctx, name, good); return err }
	for what, err := range map[string]error{
		"a blank query":            instant(" \n", end),
		"a query of 9 KiB":         instant(strings.Repeat("a", 9<<10), end),
		"a query that is no UTF-8": instant("up\xff", end),
		"a query at no time":       instant("up", time.Time{}),
		"a range with no start":    between(time.Time{}, end, time.Minute),
		"a range that ends first":  between(end, start, time.Minute),
		"a range with no step":     between(start, end, 0),
		"series with no matcher":   series(sel(func(s *metricsquery.Selection) { s.Match = nil })),
		"series of a blank one":    series(sel(func(s *metricsquery.Selection) { s.Match = []string{"up", ""} })),
		"series with no limit":     series(sel(func(s *metricsquery.Selection) { s.Limit = 0 })),
		"series with no time":      series(sel(func(s *metricsquery.Selection) { s.From = time.Time{} })),
		"no label":                 label(""),
		"a label that is a path":   label("../../../admin"),
	} {
		if !errors.Is(err, metricsquery.ErrRequest) {
			t.Errorf("%s: %v, want ErrRequest", what, err)
		}
	}
	if got := env.Calls(); len(got) != 0 {
		t.Errorf("the store got %+v", got)
	}
}

func tenantless(t *testing.T, _ context.Context, env *Env, q metricsquery.Querier) {
	if _, err := q.Instant(t.Context(), "node_load1", end); !errors.Is(err, metricsquery.ErrTenantRequired) {
		t.Errorf("a query with no handle: %v, want ErrTenantRequired", err)
	}
	if got := env.Calls(); len(got) != 0 {
		t.Errorf("the store got %+v", got)
	}
}

func ended(t *testing.T, ctx context.Context, _ *Env, q metricsquery.Querier) {
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := q.Instant(ctx, "node_load1", end); !errors.Is(err, context.Canceled) {
		t.Errorf("a query under an ended context: %v, want context.Canceled", err)
	}
}
