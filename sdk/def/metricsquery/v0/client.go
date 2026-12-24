// SPDX-License-Identifier: Apache-2.0

package metricsquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
)

// Call is one read of the HTTP API of the dialect, its path below /api/v1/.
type Call = queryapi.Call

// Ask sends a call to a store.
type Ask = queryapi.Ask

// Server is a store that a provider reaches over HTTP. Its Ask is an Ask.
type Server = queryapi.Server

// BaseURL returns the base of the API at endpoint, the URL that stands before /api/v1. It
// refuses one that is no http or https URL or that holds a user, a query or a fragment.
func BaseURL(endpoint string) (string, error) { return queryapi.BaseURL(endpoint, "/api/v1/") }

// Client returns the Querier that speaks the dialect with the store behind ask: it checks a
// request, writes it as a call and reads the answer. A provider and the fake differ in ask
// alone.
func Client(ask Ask) Querier { return client{ask} }

type client struct{ ask Ask }

func (c client) Instant(ctx context.Context, q string, at time.Time) (*Result, error) {
	if at.IsZero() {
		return nil, fmt.Errorf("%w: a query has a time", ErrRequest)
	}
	return c.query(ctx, "query", q, url.Values{"time": {stamp(at)}})
}

func (c client) Range(ctx context.Context, q string, r Range) (*Result, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	return c.query(ctx, "query_range", q, url.Values{"start": {stamp(r.From)}, "end": {stamp(r.To)}, "step": {seconds(r.Step.Milliseconds())}})
}

func (c client) query(ctx context.Context, path, q string, p url.Values) (*Result, error) {
	if err := queryapi.CheckText(q); err != nil {
		return nil, err
	}
	p.Set("query", q)
	data, warnings, err := queryapi.Do(ctx, c.ask, Call{Path: path, Params: p})
	if err != nil {
		return nil, err
	}
	out, err := result(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAnswer, err)
	}
	out.Warnings = warnings
	return out, nil
}

func (c client) LabelNames(ctx context.Context, s Selection) (*List, error) {
	return c.list(ctx, "labels", s)
}

func (c client) LabelValues(ctx context.Context, label string, s Selection) (*List, error) {
	if err := queryapi.CheckLabel(label); err != nil {
		return nil, err
	}
	return c.list(ctx, "label/"+label+"/values", s)
}

func (c client) list(ctx context.Context, path string, s Selection) (*List, error) {
	out := &List{}
	var err error
	out.Values, out.AtLimit, out.Warnings, err = read[string](ctx, c, path, s)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c client) Series(ctx context.Context, s Selection) (*SeriesList, error) {
	if len(s.Match) == 0 {
		return nil, fmt.Errorf("%w: a list of series has a matcher", ErrRequest)
	}
	out := &SeriesList{}
	var err error
	out.Series, out.AtLimit, out.Warnings, err = read[Labels](ctx, c, "series", s)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// read returns a list of the store, cut to the limit for a store that knows none.
func read[T any](ctx context.Context, c client, path string, s Selection) (out []T, atLimit bool, warnings []string, err error) {
	if err := s.Check(); err != nil {
		return nil, false, nil, err
	}
	p := url.Values{"start": {stamp(s.From)}, "end": {stamp(s.To)}, "limit": {strconv.Itoa(s.Limit)}}
	if len(s.Match) > 0 {
		p["match[]"] = s.Match
	}
	data, warnings, err := queryapi.Do(ctx, c.ask, Call{Path: path, Params: p})
	if err == nil {
		err = queryapi.Decode(data, &out)
	}
	if err != nil {
		return nil, false, nil, err
	}
	out, atLimit = queryapi.Cut(out, s.Limit)
	return out, atLimit, warnings, nil
}

// stamp writes t as the API reads it, in seconds with three decimals at most.
func stamp(t time.Time) string { return seconds(t.UnixMilli()) }

func seconds(ms int64) string { return strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64) }

func result(data json.RawMessage) (*Result, error) {
	var in struct {
		ResultType Kind            `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	out := &Result{Kind: in.ResultType}
	switch in.ResultType {
	case Scalar, String:
		var raw []json.RawMessage
		if err := json.Unmarshal(in.Result, &raw); err != nil {
			return nil, err
		}
		if in.ResultType == String {
			_, err := pair(raw, &out.Text)
			return out, err
		}
		p, err := sample(raw)
		out.Series = []Series{{Points: []Point{p}}}
		return out, err
	case Vector, Matrix:
		var series []struct {
			Metric             Labels
			Value, Histogram   []json.RawMessage
			Values, Histograms [][]json.RawMessage
		}
		if err := json.Unmarshal(in.Result, &series); err != nil {
			return nil, err
		}
		for _, s := range series {
			if s.Value != nil {
				s.Values = append(s.Values, s.Value)
			}
			if s.Histogram != nil {
				s.Histograms = append(s.Histograms, s.Histogram)
			}
			if in.ResultType == Vector && len(s.Values)+len(s.Histograms) != 1 {
				return nil, errors.New("a series of a vector has one sample")
			}
			one := Series{Labels: s.Metric}
			for _, raw := range s.Values {
				p, err := sample(raw)
				if err != nil {
					return nil, err
				}
				one.Points = append(one.Points, p)
			}
			for _, raw := range s.Histograms {
				p, err := histogram(raw)
				if err != nil {
					return nil, err
				}
				one.Points = append(one.Points, p)
			}
			slices.SortStableFunc(one.Points, func(a, b Point) int { return a.At.Compare(b.At) })
			out.Series = append(out.Series, one)
		}
		return out, nil
	}
	return nil, fmt.Errorf("the result type %.40q", in.ResultType)
}

// pair reads [<seconds>, <v>].
func pair(raw []json.RawMessage, v any) (at time.Time, err error) {
	if len(raw) != 2 {
		return at, errors.New("a sample is a time and a value")
	}
	var s float64
	if err := errors.Join(json.Unmarshal(raw[0], &s), json.Unmarshal(raw[1], v)); err != nil {
		return at, err
	}
	return time.UnixMilli(int64(math.Round(s * 1000))).UTC(), nil
}

func sample(raw []json.RawMessage) (Point, error) {
	var text string
	at, err := pair(raw, &text)
	if err != nil {
		return Point{}, err
	}
	v, err := strconv.ParseFloat(text, 64)
	return Point{At: at, Value: v}, err
}

func histogram(raw []json.RawMessage) (Point, error) {
	var in struct {
		Count   string
		Sum     string
		Buckets [][]json.RawMessage
	}
	at, err := pair(raw, &in)
	if err != nil {
		return Point{}, err
	}
	h := &Histogram{}
	number := func(s string) float64 {
		v, e := strconv.ParseFloat(s, 64)
		err = errors.Join(err, e)
		return v
	}
	h.Count, h.Sum = number(in.Count), number(in.Sum)
	for _, b := range in.Buckets {
		var rule int // 0 (l,u], 1 [l,u), 2 (l,u), 3 [l,u]
		var bound [3]string
		if len(b) != 4 {
			return Point{}, errors.New("a bucket is a rule, two bounds and a count")
		}
		for i, v := range []any{&rule, &bound[0], &bound[1], &bound[2]} {
			err = errors.Join(err, json.Unmarshal(b[i], v))
		}
		h.Buckets = append(h.Buckets, Bucket{Lower: number(bound[0]), Upper: number(bound[1]), Count: number(bound[2]),
			IncludesLower: rule == 1 || rule == 3, IncludesUpper: rule == 0 || rule == 3})
	}
	return Point{At: at, Histogram: h}, err
}
