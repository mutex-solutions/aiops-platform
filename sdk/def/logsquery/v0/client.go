// SPDX-License-Identifier: Apache-2.0

package logsquery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
)

// Call is one read of the HTTP API of the dialect, its path below the base of the API.
type Call = queryapi.Call

// Ask sends a call to a store.
type Ask = queryapi.Ask

// Server is a store that a provider reaches over HTTP. Its Ask is an Ask.
type Server = queryapi.Server

// BaseURL returns the base of the API below prefix at endpoint. The provider names prefix,
// which the dialect fixes. It refuses an endpoint that is no http or https URL or that holds
// a user, a query or a fragment.
func BaseURL(endpoint, prefix string) (string, error) { return queryapi.BaseURL(endpoint, prefix) }

// Client returns the Querier that speaks the dialect with the store behind ask: it checks a
// request, writes it as a call and reads the answer. A provider and the fake differ in ask
// alone.
func Client(ask Ask) Querier { return client{ask} }

type client struct{ ask Ask }

func (c client) Range(ctx context.Context, q string, r Range) (*Streams, error) {
	if err := cmp.Or(r.Check(), queryapi.CheckText(q)); err != nil {
		return nil, err
	}
	p := window(r)
	p.Set("query", q)
	p.Set("limit", strconv.Itoa(r.Limit))
	p.Set("direction", "backward")
	if r.Forward {
		p.Set("direction", "forward")
	}
	data, warnings, err := queryapi.Do(ctx, c.ask, Call{Path: "query_range", Params: p})
	if err != nil {
		return nil, err
	}
	out, err := streams(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAnswer, err)
	}
	n := 0
	for _, s := range out {
		n += len(s.Lines)
	}
	return &Streams{Streams: out, AtLimit: n >= r.Limit, Warnings: warnings}, nil
}

func (c client) LabelNames(ctx context.Context, selector string, r Range) (*List, error) {
	return c.list(ctx, "labels", selector, r)
}

func (c client) LabelValues(ctx context.Context, label, selector string, r Range) (*List, error) {
	if err := queryapi.CheckLabel(label); err != nil {
		return nil, err
	}
	return c.list(ctx, "label/"+label+"/values", selector, r)
}

func (c client) list(ctx context.Context, path, selector string, r Range) (*List, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	p := window(r)
	if selector != "" {
		if err := queryapi.CheckText(selector); err != nil {
			return nil, err
		}
		p.Set("query", selector)
	}
	data, warnings, err := queryapi.Do(ctx, c.ask, Call{Path: path, Params: p})
	if err != nil {
		return nil, err
	}
	out := &List{Warnings: warnings}
	if data != nil { // the store leaves out a list with nothing in it
		if err := queryapi.Decode(data, &out.Values); err != nil {
			return nil, err
		}
	}
	out.Values, out.AtLimit = queryapi.Cut(out.Values, r.Limit)
	return out, nil
}

func (c client) Patterns(ctx context.Context, selector string, r Range) (*Patterns, error) {
	if err := cmp.Or(r.Check(), queryapi.CheckText(selector)); err != nil {
		return nil, err
	}
	p := window(r)
	p.Set("query", selector)
	data, warnings, err := queryapi.Do(ctx, c.ask, Call{Path: "patterns", Params: p})
	if err != nil {
		return nil, err
	}
	var in []struct {
		Pattern string
		Samples [][]int64
	}
	if data != nil {
		if err := queryapi.Decode(data, &in); err != nil {
			return nil, err
		}
	}
	// The store may split a pattern by the level of its lines.
	lines := map[string]int64{}
	for _, one := range in {
		for _, s := range one.Samples {
			if len(s) != 2 {
				return nil, fmt.Errorf("%w: a sample of a pattern is a time and a count", ErrAnswer)
			}
			lines[one.Pattern] += s[1]
		}
	}
	out := &Patterns{Warnings: warnings}
	for text, n := range lines {
		out.Patterns = append(out.Patterns, Pattern{Text: text, Lines: n})
	}
	slices.SortFunc(out.Patterns, func(a, b Pattern) int { return cmp.Or(cmp.Compare(b.Lines, a.Lines), cmp.Compare(a.Text, b.Text)) })
	out.Patterns, out.AtLimit = queryapi.Cut(out.Patterns, r.Limit)
	return out, nil
}

// window writes the two times of r as the API reads them, in nanoseconds.
func window(r Range) url.Values {
	return url.Values{"start": {strconv.FormatInt(r.From.UnixNano(), 10)}, "end": {strconv.FormatInt(r.To.UnixNano(), 10)}}
}

func streams(data json.RawMessage) ([]Stream, error) {
	var in struct {
		ResultType string `json:"resultType"`
		Result     json.RawMessage
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	if in.ResultType != "streams" {
		return nil, fmt.Errorf("the result type %.40q holds no lines", in.ResultType)
	}
	var result []struct {
		Stream map[string]string
		Values [][]string
	}
	if err := json.Unmarshal(in.Result, &result); err != nil {
		return nil, err
	}
	var out []Stream
	for _, s := range result {
		one := Stream{Labels: s.Stream}
		for _, v := range s.Values {
			if len(v) != 2 {
				return nil, errors.New("a line is a time and a text")
			}
			ns, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				return nil, err
			}
			one.Lines = append(one.Lines, Line{At: time.Unix(0, ns).UTC(), Text: v[1]})
		}
		out = append(out, one)
	}
	return out, nil
}
