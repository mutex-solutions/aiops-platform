// SPDX-License-Identifier: Apache-2.0

package traces

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// MaxSpans is the most spans of one trace that an answer has, and detailed how many of the slowest
// are written with their attributes, as each failed one is.
const (
	MaxSpans = 500
	detailed = 10
)

// span is one span of a trace, in the JSON of OpenTelemetry.
type span struct {
	SpanID, ParentSpanID               string
	Name                               string
	Kind                               any
	StartTimeUnixNano, EndTimeUnixNano json.Number
	Attributes                         []attribute
	Events                             []struct {
		Name       string
		Attributes []attribute
	}
	Status struct {
		Code    any
		Message string
	}

	service    string
	start, end int64
	failed     bool

	parent *span
	kids   []*span
	walk   int // the walk that saw it, from 1
	shown  bool
	detail bool
}

func (s *span) length() int64 { return max(0, s.end-s.start) }

// named returns an enum value without the prefix of its type.
func named(v any, prefix string) string { return strings.TrimPrefix(fmt.Sprint(v), prefix) }

func (s Store) trace(ctx context.Context, a *readtool.Answer, id string, p url.Values) error {
	var out struct {
		Trace struct {
			ResourceSpans []struct {
				Resource   struct{ Attributes []attribute }
				ScopeSpans []struct{ Spans []*span }
			}
		}
		Status  any
		Message string
	}
	if _, err := s.get(ctx, "v2/traces/"+id, p, &out); err != nil {
		return err
	}
	var all []*span
	for _, r := range out.Trace.ResourceSpans {
		service := "?"
		for _, at := range r.Resource.Attributes {
			if v, ok := at.Value["stringValue"].(string); ok && at.Key == "service.name" {
				service = v
			}
		}
		for _, sc := range r.ScopeSpans {
			for _, sp := range sc.Spans {
				if sp == nil {
					continue
				}
				code := named(sp.Status.Code, "STATUS_CODE_")
				sp.service, sp.start, sp.end, sp.failed = service, nanos(sp.StartTimeUnixNano), nanos(sp.EndTimeUnixNano), code == "ERROR" || code == "2"
				all = append(all, sp)
			}
		}
	}
	if len(all) == 0 {
		a.Note("The store has no such trace in this range. A trace is also gone after its retention.")
		return nil
	}
	tree(a, all)
	if out.Message != "" {
		a.Note("The store says: %s", out.Message)
	} else if st := fmt.Sprint(out.Status); st == "PARTIAL" || st == "1" {
		a.Note("The store says that a part of the trace is missing.")
	}
	return nil
}

// tree writes at most MaxSpans of all, the failed and the slowest and the parents that they need.
func tree(a *readtool.Answer, all []*span) {
	roots := link(all)
	first, last := all[0].start, all[0].end
	for _, sp := range all {
		first, last = min(first, sp.start), max(last, sp.end)
	}
	byWeight := slices.Clone(all)
	slices.SortStableFunc(byWeight, func(x, y *span) int { return cmp.Compare(y.length(), x.length()) })
	for _, sp := range byWeight[:min(detailed, len(all))] {
		sp.detail = true
	}
	slices.SortStableFunc(byWeight, func(x, y *span) int {
		switch {
		case x.failed == y.failed:
			return 0
		case x.failed:
			return -1
		}
		return 1
	})
	shown := 0
	for _, sp := range byWeight {
		var need []*span
		for up := sp; up != nil && !up.shown && shown+len(need) <= MaxSpans; up = up.parent {
			need = append(need, up)
		}
		if shown+len(need) > MaxSpans {
			continue
		}
		for _, n := range need {
			n.shown = true
		}
		shown += len(need)
	}
	a.Line("%d spans in %s from %s", len(all), short(last-first), readtool.Time(time.Unix(0, first)))
	for _, sp := range roots {
		sp.write(a, first, 0)
	}
	if shown < len(all) {
		a.Note("The trace has %d spans, and %d are shown: the failed and the slowest, with their parents.", len(all), shown)
	}
}

// link gives each span its parent and its children, by their start, and returns those with no parent
// in the trace. The ids are what a program sent: a span that would be above itself has none.
func link(all []*span) (roots []*span) {
	byID := map[string]*span{}
	for _, sp := range all {
		byID[sp.SpanID] = sp
	}
	delete(byID, "") // which a span with no parent names
	for _, sp := range all {
		sp.parent = byID[sp.ParentSpanID]
	}
	for i, sp := range all {
		for up := sp; up != nil && up.walk == 0; up = up.parent {
			up.walk = i + 1
			if up.parent != nil && up.parent.walk == i+1 {
				up.parent = nil
			}
		}
	}
	slices.SortStableFunc(all, func(x, y *span) int { return cmp.Compare(x.start, y.start) })
	for _, sp := range all {
		if sp.parent == nil {
			roots = append(roots, sp)
		} else {
			sp.parent.kids = append(sp.parent.kids, sp)
		}
	}
	return roots
}

// write writes the span and what is below it. A child that is shown has a parent that is.
func (s *span) write(a *readtool.Answer, first int64, depth int) {
	if !s.shown {
		return
	}
	line := fmt.Sprintf("%s+%s %s %s %s", strings.Repeat("  ", min(depth, 20)), short(s.start-first), short(s.length()), text(s.service), text(s.Name))
	if kind := strings.ToLower(named(s.Kind, "SPAN_KIND_")); kind == "client" || kind == "server" || kind == "producer" || kind == "consumer" {
		line += " [" + kind + "]"
	}
	if s.failed {
		line += strings.TrimRight(" FAILED "+text(s.Status.Message), " ")
	}
	if s.failed || s.detail {
		line += list(s.Attributes)
	}
	if s.failed {
		for _, e := range s.Events {
			line += " event " + text(e.Name) + list(e.Attributes)
		}
	}
	a.Line("%s", line)
	for _, kid := range s.kids {
		kid.write(a, first, depth+1)
	}
}
