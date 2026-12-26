// SPDX-License-Identifier: Apache-2.0

// Package traces asks the traces store and writes what it answers as text. This file has the calls
// and tree.go one trace.
package traces

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// Store is the store of one row, reached with the credential of the tenant of the call and by GET
// alone, as the two query rows reach theirs.
type Store struct{ *logsquery.Server }

// maxQuery is the length of the longest query, as the two query definitions have it.
const maxQuery = 8 << 10

// Read answers one call of the tool.
func (s Store) Read(ctx context.Context, c *readtool.Call) (*readtool.Answer, error) {
	var in struct{ Query, ID, Tag string }
	if err := c.Args(&in); err != nil {
		return nil, err
	}
	// The store counts whole seconds, and the range is never shortened to them.
	p := url.Values{"start": {strconv.FormatInt(c.From.Unix(), 10)}, "end": {strconv.FormatFloat(math.Ceil(float64(c.To.UnixMilli())/1000), 'f', 0, 64)}}
	if c.Limit > 0 {
		p.Set("limit", strconv.Itoa(c.Limit))
	}
	a := &readtool.Answer{}
	switch c.Operation {
	case "search":
		if strings.TrimSpace(in.Query) == "" || len(in.Query) > maxQuery {
			return nil, readtool.Refuse("A query has 1 to %d bytes and is not blank.", maxQuery)
		}
		a.Query = in.Query
		p.Set("q", in.Query)
		return a, s.search(ctx, c, a, p)
	case "trace":
		a.Query = in.ID
		delete(p, "limit")
		return a, s.trace(ctx, a, in.ID, p)
	case "tags":
		return a, s.tags(ctx, c, a, p)
	}
	a.Query = in.Tag
	return a, s.values(ctx, c, a, in.Tag, p)
}

// get reads the answer to one call into out. found is false where the store has no such thing.
func (s Store) get(ctx context.Context, path string, p url.Values, out any) (found bool, err error) {
	status, body, err := s.Ask(ctx, logsquery.Call{Path: path, Params: p})
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return false, nil
	case status != http.StatusOK:
		return false, s.Refusal(status, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, fmt.Errorf("%w: %w", logsquery.ErrAnswer, err)
	}
	return true, nil
}

// must is get for a path that every such store serves.
func (s Store) must(ctx context.Context, path string, p url.Values, out any) error {
	found, err := s.get(ctx, path, p, out)
	if err == nil && !found {
		return s.Refusal(http.StatusNotFound, []byte("there is no traces API at the endpoint"))
	}
	return err
}

func (s Store) search(ctx context.Context, c *readtool.Call, a *readtool.Answer, p url.Values) error {
	type set struct {
		Spans []struct {
			Name          string
			DurationNanos json.Number
			Attributes    []attribute
		}
		Matched int
	}
	var out struct {
		Traces []struct {
			TraceID, RootServiceName, RootTraceName string
			StartTimeUnixNano                       json.Number
			DurationMs                              json.Number
			SpanSets                                []set
			SpanSet                                 set // of a release that has one set alone
		}
	}
	if err := s.must(ctx, "search", p, &out); err != nil {
		return err
	}
	for i, t := range out.Traces {
		if i == c.Limit {
			break
		}
		a.Line("%s %s %s %s", text(t.TraceID), readtool.Time(time.Unix(0, nanos(t.StartTimeUnixNano))),
			time.Duration(nanos(t.DurationMs))*time.Millisecond, strings.TrimSpace(text(t.RootServiceName)+" "+text(t.RootTraceName)))
		if len(t.SpanSets) == 0 {
			t.SpanSets = []set{t.SpanSet}
		}
		for _, set := range t.SpanSets {
			for _, sp := range set.Spans {
				a.Line("  %s", strings.TrimSpace(short(nanos(sp.DurationNanos))+" "+text(sp.Name))+list(sp.Attributes))
			}
			if more := set.Matched - len(set.Spans); more > 0 {
				a.Line("  and %d more spans that match", more)
			}
		}
	}
	a.Store(c, len(out.Traces) >= c.Limit, nil)
	return nil
}

func (s Store) tags(ctx context.Context, c *readtool.Call, a *readtool.Answer, p url.Values) error {
	var out struct {
		Scopes []struct {
			Name string
			Tags []string
		}
	}
	if err := s.must(ctx, "v2/search/tags", p, &out); err != nil {
		return err
	}
	l := &logsquery.List{}
	for _, scope := range out.Scopes {
		before := scope.Name + "."
		if scope.Name == "intrinsic" { // which a query names with no scope
			before = ""
		}
		for _, t := range scope.Tags {
			l.Values = append(l.Values, before+t)
		}
		l.AtLimit = l.AtLimit || len(scope.Tags) >= c.Limit // the store has a limit for each scope
	}
	if len(l.Values) >= c.Limit {
		l.Values, l.AtLimit = l.Values[:c.Limit], true
	}
	a.List(c, l)
	return nil
}

func (s Store) values(ctx context.Context, c *readtool.Call, a *readtool.Answer, tag string, p url.Values) error {
	if tag == "" || tag == "." || tag == ".." || len(tag) > 256 || strings.ContainsAny(tag, `/\`) || strings.ContainsFunc(tag, unicode.IsControl) {
		return readtool.Refuse("A tag has 1 to 256 bytes, and one whose name holds a slash has no values here.")
	}
	var out struct {
		TagValues []struct{ Value string }
	}
	if err := s.must(ctx, "v2/search/tag/"+url.PathEscape(tag)+"/values", p, &out); err != nil {
		return err
	}
	l := &logsquery.List{}
	for i, v := range out.TagValues {
		if i == c.Limit {
			break
		}
		l.Values = append(l.Values, v.Value)
	}
	l.AtLimit = len(out.TagValues) >= c.Limit
	a.List(c, l)
	return nil
}

// attribute is one tag of a span.
type attribute struct {
	Key   string
	Value map[string]any // one field, by the type of the value
}

// The most of the attributes of one span that a line has.
const (
	maxText = 200
	maxList = 800
)

func text(s string) string { s, _ = readtool.OneLine(s, maxText); return s }

// list writes attributes, with a space before each.
func list(all []attribute) string {
	var b strings.Builder
	for _, at := range all {
		for _, v := range at.Value {
			value, ok := v.(string)
			if !ok {
				raw, _ := json.Marshal(v)
				value = string(raw)
			}
			b.WriteString(" " + text(at.Key) + "=" + text(value))
		}
	}
	out, _ := readtool.OneLine(b.String(), maxList)
	return out
}

// nanos reads a count that the store writes as a number or as a text, 0 for none.
func nanos(n json.Number) int64 { v, _ := n.Int64(); return v }

// short writes a duration with three digits or so.
func short(ns int64) string {
	d := time.Duration(ns)
	for unit := time.Second; unit >= time.Microsecond; unit /= 1000 {
		if d >= unit {
			return d.Round(unit / 100).String()
		}
	}
	return d.String()
}
