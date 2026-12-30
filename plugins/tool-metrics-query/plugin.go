// SPDX-License-Identifier: Apache-2.0

// Package toolmetricsquery is the row tool-metrics-query of the default connector pack: the tool with
// which a run reads the metrics store (05-c3-pillars.md section 5.5; ADR-053 decision 9). It asks
// metricsQuery with the PromQL that the model wrote, and parses none of it.
package toolmetricsquery

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-metrics-query"
	Name = "tool-metrics-query"
)

// Config is the row config.
type Config struct {
	// Pillars are the ids of the pillars whose runs get the tool.
	Pillars []string `json:"pillars" title:"Pillars" description:"Pillars whose runs can use the metrics query tool."`
	// LinkTemplate makes the link of an answer to a page for a person, "" for none: a URL in which
	// {operation}, {query}, {from} and {to} stand for those of the call.
	LinkTemplate string `json:"linkTemplate" title:"Query result link" description:"URL template for a result page. Use {operation}, {query}, {from}, and {to}, or leave blank to omit links."`
}

// The bounds of ADR-053 decision 9. A step is at least minStep and the range over maxSteps.
const (
	month    = 30 * 24 * time.Hour
	minStep  = 15 * time.Second
	maxSteps = 240
)

func bounds() map[string]readtool.Bound {
	return map[string]readtool.Bound{
		"instant": {Limit: 50},
		"range":   {Window: month, Limit: 20},
		"labels":  {Window: month, Limit: 200},
		"values":  {Window: month, Limit: 200},
		"series":  {Window: month, Limit: 200},
	}
}

func spec() tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Reads the metrics store. You write the query, in PromQL.
instant: the value of each series of a query at one time; 50 series at most.
range: the values of a query over a time range of 30 days at most; 20 series at most. A step is at least 15 s and a 240th of the range, which is the default.
labels, values, series: the names of the labels, the values of one label, and the label sets that a series selector matches, in a range of 30 days at most; 200 entries at most. The first two take a selector too.
Aggregate in the query when it has more series than you can read.`,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation","limit"],"properties":{
"operation":{"type":"string","enum":["instant","range","labels","values","series"]},
"query":{"type":"string","description":"PromQL, for instant and range."},
"at":{"type":"string","description":"The time of instant: UTC, RFC 3339, such as 2026-12-23T07:00:00Z."},
"from":{"type":"string","description":"The start of the range: UTC, RFC 3339."},
"to":{"type":"string","description":"The end of the range: UTC, RFC 3339."},
"step":{"type":"integer","minimum":15,"maximum":2592000,"description":"Seconds between two values of range."},
"label":{"type":"string","description":"The label of values."},
"match":{"type":"string","description":"A series selector, such as up{job=\"api\"}, for series, labels and values."},
"limit":{"type":"integer","minimum":1,"maximum":200,"description":"The most series or entries to return."}}}`),
		Operations: []tools.Operation{{Name: "instant", Needs: []string{"query", "at"}}, {Name: "range", Needs: []string{"query", "from", "to"}},
			{Name: "labels", Needs: []string{"from", "to"}}, {Name: "values", Needs: []string{"label", "from", "to"}}, {Name: "series", Needs: []string{"match", "from", "to"}}},
		Effects: tools.Read, Signal: tools.Metrics, Dialect: "PromQL", ScopeNote: "every series of the metrics store that this tenant may read",
	}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(metricsquery.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Validate:  func(cfg *Config) error { return readtool.Link(cfg.LinkTemplate).Check() },
	Apply: func(c *kernel.Context, cfg *Config) error {
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars},
			&readtool.Tool{Act: c, Spec: spec(), Bounds: bounds(), Link: readtool.Link(cfg.LinkTemplate), Read: store{metricsquery.Key.Of(c)}.read})
	},
})

type store struct{ q metricsquery.Querier }

func (s store) read(ctx context.Context, c *readtool.Call) (*readtool.Answer, error) {
	var in struct {
		Query, Label, Match string
		At                  time.Time
		Step                int64
	}
	if err := c.Args(&in); err != nil {
		return nil, err
	}
	sel := metricsquery.Selection{From: c.From, To: c.To, Limit: c.Limit}
	if in.Match != "" {
		sel.Match = []string{in.Match}
	}
	a := &readtool.Answer{Query: in.Match}
	switch c.Operation {
	case "instant":
		c.From, c.To, a.Query = in.At, in.At, in.Query
		res, err := s.q.Instant(ctx, in.Query, in.At)
		if err != nil {
			return nil, err
		}
		samples(a, c, res)
	case "range":
		least := max(minStep, (c.To.Sub(c.From)/maxSteps + time.Second - 1).Truncate(time.Second))
		step := time.Duration(in.Step) * time.Second
		if step == 0 {
			step = least
		}
		if step < least {
			return nil, readtool.Refuse("The step of this range is at least %d seconds.", least/time.Second)
		}
		a.Query, a.How = in.Query, "step "+step.String()
		res, err := s.q.Range(ctx, in.Query, metricsquery.Range{From: c.From, To: c.To, Step: step})
		if err != nil {
			return nil, err
		}
		samples(a, c, res)
	case "labels":
		res, err := s.q.LabelNames(ctx, sel)
		if err != nil {
			return nil, err
		}
		a.List(c, res)
	case "values":
		a.Query = strings.TrimSpace(in.Label + " " + in.Match)
		res, err := s.q.LabelValues(ctx, in.Label, sel)
		if err != nil {
			return nil, err
		}
		a.List(c, res)
	case "series":
		res, err := s.q.Series(ctx, sel)
		if err != nil {
			return nil, err
		}
		for _, l := range res.Series {
			a.Line("%s", readtool.Labels(l))
		}
		a.Store(c, res.AtLimit, res.Warnings)
	default:
		return nil, fmt.Errorf("no operation %.40q", c.Operation)
	}
	return a, nil
}

// samples writes the first series of res, as many as c asks for.
func samples(a *readtool.Answer, c *readtool.Call, res *metricsquery.Result) {
	if res.Kind == metricsquery.String {
		a.Line("%s", res.Text)
	}
	for _, s := range res.Series[:min(len(res.Series), c.Limit)] {
		a.Line("%s", readtool.Labels(s.Labels))
		points(a, s.Points)
	}
	if n := len(res.Series); n > c.Limit {
		a.Note("The answer has %d series, and the first %d are shown.", n, c.Limit)
	}
	a.Store(c, false, res.Warnings)
}

// points writes each value with its time, some to a line, each line of one day.
func points(a *readtool.Answer, all []metricsquery.Point) {
	const inLine = 8
	day, n := "", 0
	for _, p := range all {
		at := p.At.UTC()
		if d := at.Format(time.DateOnly); d != day || n == inLine {
			if day != "" {
				a.Line("")
			}
			fmt.Fprintf(&a.Body, "  %s ", d)
			day, n = d, 0
		} else {
			a.Body.WriteString(", ")
		}
		fmt.Fprintf(&a.Body, "%s %s", at.Format("15:04:05.999"), value(p))
		n++
	}
	if day != "" {
		a.Line("")
	}
}

func value(p metricsquery.Point) string {
	h := p.Histogram
	if h == nil {
		return number(p.Value)
	}
	out := "count " + number(h.Count) + " sum " + number(h.Sum)
	for _, b := range h.Buckets {
		from, to := "(", ")"
		if b.IncludesLower {
			from = "["
		}
		if b.IncludesUpper {
			to = "]"
		}
		out += " " + from + number(b.Lower) + ".." + number(b.Upper) + to + "=" + number(b.Count)
	}
	return out
}

func number(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
