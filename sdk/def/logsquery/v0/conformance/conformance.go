// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the logsquery definition: a corpus limited to the
// queries that first-party readers send, replayed against the provider (07-c4-plugin-sdk.md
// §8.2). The store of a case answers a call that the corpus holds to the letter and no other,
// so a provider that changes a query fails, and a query outside the dialect is the error of
// the store.
package conformance

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// CorpusFile is the corpus, made from the lines of corpus/seed.json.
//
//go:embed corpus/corpus.json
var CorpusFile []byte

// Store is the logs store of a case. Serve gives it an address, and Exchanges what it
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

// The lines of the corpus are one, two and three seconds after start.
var start = time.Unix(1798010640, 0).UTC()

const (
	change  = `{evidence="change"}`
	openssl = "upgrade openssl:amd64 3.0.15-1 3.0.17-1"
	curl    = "upgrade curl:amd64 8.14.1-1 8.14.1-2"
	nginx   = "Restarted nginx.service"
	// shop has enough lines of each pattern and level: a store lists no pattern of a few.
	shop = `{job="shop"}`
)

// minute is the range of the corpus.
func minute(limit int, forward bool) logsquery.Range {
	return logsquery.Range{From: start, To: start.Add(time.Minute), Limit: limit, Forward: forward}
}

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	corpus, err := ReadCorpus(CorpusFile)
	if err != nil {
		t.Fatal(err)
	}
	rec := deftest.Ran(t, "logsquery", "obligations", "guard")
	open := func(t *testing.T, more ...queryreplay.Exchange) (context.Context, *Env, logsquery.Querier) {
		store := &Store{}
		store.Load(corpus.Exchanges...)
		store.Load(more...)
		env := mount(t, store)
		_, _, q := deftest.Consume(t, env.Root, logsquery.Key)
		return tenantsfake.As(t.Context(), "acme"), env, q
	}
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, context.Context, *Env, logsquery.Querier)
		}{
			{"logsquery.O1 a query returns the lines from the end that the range names, up to its limit", ranges},
			{"logsquery.O2 labels and values are listed up to the limit", lists},
			{"logsquery.O3 patterns are listed over the levels of their lines, the most frequent first", patterns},
			{"logsquery.O4 a query that the store refuses is ErrQuery with its reason", refused},
			{"logsquery.O5 an answer with no lines is ErrAnswer", numbers},
			{"logsquery.O6 a malformed request is ErrRequest and reaches no store", malformed},
			{"logsquery.O7 a call with no tenant is ErrTenantRequired and reaches no store", tenantless},
			{"logsquery.O8 an ended context ends the call", ended},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				ctx, env, q := open(t)
				c.run(t, ctx, env, q)
			})
		}
		rec.Run(t, "logsquery.O9 each other answer of a store is the error of its kind", func(t *testing.T) {
			call := corpus.Exchanges[slices.IndexFunc(corpus.Exchanges, func(e queryreplay.Exchange) bool {
				return e.Path == "query_range" && e.Params.Get("query") == change && e.Params.Get("direction") == "backward" && e.Params.Get("limit") == "10"
			})].Call
			for _, r := range queryreplay.Refusals {
				ctx, env, q := open(t, queryreplay.Exchange{Call: call, Status: r.Status, Body: r.Body})
				res, err := q.Range(ctx, change, minute(10, false))
				if res != nil || !errors.Is(err, r.Err) || slices.ContainsFunc(env.Calls(), func(a queryreplay.Asked) bool { return a.Repeats(err) }) {
					t.Errorf("a %d with the body %q: %+v, %v; want %v without the credential", r.Status, r.Body, res, err, r.Err)
				}
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "logsquery.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			ctx, env, q := open(t)
			_, c, _ := deftest.Consume(t, env.Root, logsquery.Key)
			deftest.Dispose(t, env.Root, env.Provider)
			if err := deftest.ReadError(func() { logsquery.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Key.Of after the release: %v, want ErrInactive", err)
			}
			if _, err := q.Range(ctx, change, minute(10, false)); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a query after the release: %v, want ErrInactive", err)
			}
		})
		rec.Run(t, "logsquery.G2 no side door", func(t *testing.T) {
			_, _, q := open(t)
			if doors := deftest.SideDoors[logsquery.Querier](q); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

func ranges(t *testing.T, ctx context.Context, _ *Env, q logsquery.Querier) {
	at := map[string]time.Time{openssl: start.Add(time.Second), curl: start.Add(2 * time.Second), nginx: start.Add(3 * time.Second)}
	for _, c := range []struct {
		query   string
		limit   int
		forward bool
		want    []string
	}{
		{change, 10, false, []string{nginx, curl, openssl}},
		{change, 10, true, []string{openssl, curl, nginx}},
		{change, 2, true, []string{openssl, curl}},
		{`{evidence="change", source="package", host_name="web-1"} |= "openssl"`, 10, false, []string{openssl}},
		{`{evidence="none"}`, 10, false, nil},
	} {
		res, err := q.Range(ctx, c.query, minute(c.limit, c.forward))
		if err != nil {
			t.Fatalf("%s: %v", c.query, err)
		}
		var lines []logsquery.Line
		for _, s := range res.Streams {
			lines = append(lines, s.Lines...)
			if s.Labels["evidence"] != "change" || s.Labels["outcome"] != "succeeded" {
				t.Errorf("%s: the labels are %v, want those of the stream and the metadata", c.query, s.Labels)
			}
		}
		// The streams of an answer have no order among them.
		slices.SortFunc(lines, func(a, b logsquery.Line) int {
			if c.forward {
				return a.At.Compare(b.At)
			}
			return b.At.Compare(a.At)
		})
		var got []string
		for _, l := range lines {
			got = append(got, l.Text)
			if !l.At.Equal(at[l.Text]) {
				t.Errorf("%q is at %s, want %s", l.Text, l.At, at[l.Text])
			}
		}
		if !slices.Equal(got, c.want) || res.AtLimit != (len(c.want) == c.limit) {
			t.Errorf("%s to a limit of %d, forward %t: %q, at the limit %t; want %q", c.query, c.limit, c.forward, got, res.AtLimit, c.want)
		}
	}
}

func lists(t *testing.T, ctx context.Context, _ *Env, q logsquery.Querier) {
	names, err := q.LabelNames(ctx, "", minute(10, false))
	if err != nil || names.AtLimit {
		t.Fatalf("LabelNames = %+v, %v", names, err)
	}
	for _, want := range []string{"evidence", "host_name", "source"} {
		if !slices.Contains(names.Values, want) {
			t.Errorf("LabelNames = %q, want %s in it", names.Values, want)
		}
	}
	if none, err := q.LabelNames(ctx, `{evidence="none"}`, minute(10, false)); err != nil || len(none.Values) != 0 || none.AtLimit {
		t.Errorf("LabelNames of no stream = %+v, %v; want none", none, err)
	}
	for limit, want := range map[int][]string{10: {"package", "unit"}, 1: {"package"}} {
		if got, err := q.LabelValues(ctx, "source", change, minute(limit, false)); err != nil || !slices.Equal(got.Values, want) || got.AtLimit != (limit == 1) {
			t.Errorf("LabelValues to a limit of %d = %+v, %v; want %q", limit, got, err, want)
		}
	}
}

func patterns(t *testing.T, ctx context.Context, _ *Env, q logsquery.Querier) {
	all, err := q.Patterns(ctx, shop, minute(10, false))
	if err != nil || len(all.Patterns) != 2 || all.AtLimit {
		t.Fatalf("Patterns = %+v, %v; want two", all, err)
	}
	if first, second := all.Patterns[0], all.Patterns[1]; !strings.HasPrefix(first.Text, "served cart ") || first.Lines != 70 || !strings.HasPrefix(second.Text, "worker ") || second.Lines != 40 {
		t.Errorf("Patterns = %+v, want the 70 carts of both levels and then the 40 jobs", all.Patterns)
	}
	if one, err := q.Patterns(ctx, shop, minute(1, false)); err != nil || !slices.Equal(one.Patterns, all.Patterns[:1]) || !one.AtLimit {
		t.Errorf("Patterns to a limit of 1 = %+v, %v", one, err)
	}
}

func refused(t *testing.T, ctx context.Context, env *Env, q logsquery.Querier) {
	const foreign = "rate(node_load1[5m])"
	for _, c := range []struct {
		query, reason string
		limit         int
	}{{foreign, "syntax error", 10}, {change, "max entries limit", 1000000}} {
		if res, err := q.Range(ctx, c.query, minute(c.limit, false)); res != nil || !errors.Is(err, logsquery.ErrQuery) || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s to a limit of %d: %+v, %v; want ErrQuery with %q", c.query, c.limit, res, err, c.reason)
		}
	}
	if !slices.ContainsFunc(env.Calls(), func(a queryreplay.Asked) bool { return a.Params.Get("query") == foreign }) {
		t.Error("the store did not get the query as it was written")
	}
}

func numbers(t *testing.T, ctx context.Context, _ *Env, q logsquery.Querier) {
	if res, err := q.Range(ctx, "count_over_time("+change+"[1m])", minute(10, false)); res != nil || !errors.Is(err, logsquery.ErrAnswer) {
		t.Errorf("a query that counts lines: %+v, %v; want ErrAnswer", res, err)
	}
}

func malformed(t *testing.T, ctx context.Context, env *Env, q logsquery.Querier) {
	lines := func(query string, change func(*logsquery.Range)) error {
		r := minute(1, false)
		change(&r)
		_, err := q.Range(ctx, query, r)
		return err
	}
	same := func(*logsquery.Range) {}
	_, noSelector := q.Patterns(ctx, "", minute(1, false))
	_, noLimit := q.LabelNames(ctx, "", minute(0, false))
	_, path := q.LabelValues(ctx, "../../../admin", "", minute(1, false))
	for what, err := range map[string]error{
		"a blank query":            lines(" ", same),
		"a query of 9 KiB":         lines(strings.Repeat("a", 9<<10), same),
		"a query that is no UTF-8": lines("{a=\"\xff\"}", same),
		"a range with no start":    lines(change, func(r *logsquery.Range) { r.From = time.Time{} }),
		"a range with no length":   lines(change, func(r *logsquery.Range) { r.To = r.From }),
		"a range with no limit":    lines(change, func(r *logsquery.Range) { r.Limit = 0 }),
		"patterns of no selector":  noSelector,
		"a list with no limit":     noLimit,
		"a label that is a path":   path,
	} {
		if !errors.Is(err, logsquery.ErrRequest) {
			t.Errorf("%s: %v, want ErrRequest", what, err)
		}
	}
	if got := env.Calls(); len(got) != 0 {
		t.Errorf("the store got %+v", got)
	}
}

func tenantless(t *testing.T, _ context.Context, env *Env, q logsquery.Querier) {
	if _, err := q.Range(t.Context(), change, minute(10, false)); !errors.Is(err, logsquery.ErrTenantRequired) {
		t.Errorf("a query with no handle: %v, want ErrTenantRequired", err)
	}
	if got := env.Calls(); len(got) != 0 {
		t.Errorf("the store got %+v", got)
	}
}

func ended(t *testing.T, ctx context.Context, _ *Env, q logsquery.Querier) {
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := q.Range(ctx, change, minute(10, false)); !errors.Is(err, context.Canceled) {
		t.Errorf("a query under an ended context: %v, want context.Canceled", err)
	}
}
