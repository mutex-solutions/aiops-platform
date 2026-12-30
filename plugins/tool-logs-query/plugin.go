// SPDX-License-Identifier: Apache-2.0

// Package toollogsquery is the row tool-logs-query of the default connector pack: the tool with which
// a run reads the logs store (05-c3-pillars.md section 5.5; ADR-053 decision 9). It asks logsQuery
// with the LogQL that the model wrote, and relies on its bounds, since nothing here parses a query.
package toollogsquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-logs-query"
	Name = "tool-logs-query"
)

// Config is the row config.
type Config struct {
	// Pillars are the ids of the pillars whose runs get the tool.
	Pillars []string `json:"pillars" title:"Pillars" description:"Pillars whose runs can use the log query tool."`
	// LinkTemplate makes the link of an answer to a page for a person, "" for none: a URL in which
	// {operation}, {query}, {from} and {to} stand for those of the call.
	LinkTemplate string `json:"linkTemplate" title:"Query result link" description:"URL template for a result page. Use {operation}, {query}, {from}, and {to}, or leave blank to omit links."`
	// Runbook is the name in content of the host runbook that is written for this store, "" for none.
	Runbook string `json:"runbook" title:"Store runbook" description:"Runbook name in the content plugin for this store. Leave blank to omit it."`
}

// The bounds of ADR-053 decision 9.
const (
	week    = 7 * 24 * time.Hour
	kept    = 3 * time.Hour // how long the store keeps patterns
	maxLine = 2 << 10       // the bytes of one line or pattern
)

func bounds() map[string]readtool.Bound {
	return map[string]readtool.Bound{
		"lines":    {Window: week, Limit: 500},
		"labels":   {Window: week, Limit: 200},
		"values":   {Window: week, Limit: 200},
		"patterns": {Window: kept, Limit: 50},
	}
}

func spec(runbook string) tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Reads the logs store. You write the query, in LogQL.
lines: the lines that a log query selects in a time range of 7 days at most, the newest first; 500 lines at most, each cut at 2 KiB. A query that counts lines is refused.
labels, values: the names of the labels, and the values of one label, in a range of 7 days at most; 200 entries at most.
patterns: the forms that the lines of a stream selector share, the most frequent first; 50 at most, in a range of 3 hours at most. The store keeps them for about the last 3 hours.
Filter in the query, by labels first and then by text.`,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation","from","to","limit"],"properties":{
"operation":{"type":"string","enum":["lines","labels","values","patterns"]},
"query":{"type":"string","description":"LogQL that selects lines, such as {namespace=\"shop\"} |= \"error\", for lines."},
"selector":{"type":"string","description":"A stream selector, such as {namespace=\"shop\"}, for patterns, labels and values."},
"label":{"type":"string","description":"The label of values."},
"from":{"type":"string","description":"The start of the range: UTC, RFC 3339, such as 2026-12-23T07:00:00Z."},
"to":{"type":"string","description":"The end of the range: UTC, RFC 3339."},
"oldestFirst":{"type":"boolean","description":"Read the oldest lines of the range first."},
"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The most lines or entries to return."}}}`),
		Operations: []tools.Operation{{Name: "lines", Needs: []string{"query"}}, {Name: "labels"}, {Name: "values", Needs: []string{"label"}}, {Name: "patterns", Needs: []string{"selector"}}},
		Effects:    tools.Read, Signal: tools.Logs, Dialect: "LogQL", ScopeNote: "every stream of the logs store that this tenant may read", Runbook: runbook,
	}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(logsquery.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Validate: func(cfg *Config) error {
		s := spec(cfg.Runbook)
		return errors.Join(readtool.Link(cfg.LinkTemplate).Check(), s.Check())
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars},
			&readtool.Tool{Act: c, Spec: spec(cfg.Runbook), Bounds: bounds(), Link: readtool.Link(cfg.LinkTemplate), Read: store{logsquery.Key.Of(c)}.read})
	},
})

type store struct{ q logsquery.Querier }

func (s store) read(ctx context.Context, c *readtool.Call) (*readtool.Answer, error) {
	var in struct {
		Query, Selector, Label string
		OldestFirst            bool
	}
	if err := c.Args(&in); err != nil {
		return nil, err
	}
	r := logsquery.Range{From: c.From, To: c.To, Limit: c.Limit, Forward: in.OldestFirst}
	a := &readtool.Answer{Query: in.Selector}
	switch c.Operation {
	case "lines":
		a.Query, a.How = in.Query, "the newest first"
		if in.OldestFirst {
			a.How = "the oldest first"
		}
		res, err := s.q.Range(ctx, in.Query, r)
		if errors.Is(err, logsquery.ErrNumbers) {
			return nil, readtool.Refuse("The query counts lines, and lines takes one that selects them. Take the function off it.")
		}
		if err != nil {
			return nil, err
		}
		cut := 0
		for _, stream := range res.Streams {
			a.Line("%s", readtool.Labels(stream.Labels))
			for _, l := range stream.Lines {
				text, short := readtool.OneLine(l.Text, maxLine)
				a.Line("  %s %s", readtool.Time(l.At), text)
				if short {
					cut++
				}
			}
		}
		if cut > 0 {
			a.Note("%d lines are longer than %d bytes and are cut there.", cut, maxLine)
		}
		a.Store(c, res.AtLimit, res.Warnings)
	case "labels":
		res, err := s.q.LabelNames(ctx, in.Selector, r)
		if err != nil {
			return nil, err
		}
		a.List(c, res)
	case "values":
		a.Query = strings.TrimSpace(in.Label + " " + in.Selector)
		res, err := s.q.LabelValues(ctx, in.Label, in.Selector, r)
		if err != nil {
			return nil, err
		}
		a.List(c, res)
	case "patterns":
		res, err := s.q.Patterns(ctx, in.Selector, r)
		if err != nil {
			return nil, err
		}
		for _, p := range res.Patterns {
			text, _ := readtool.OneLine(p.Text, maxLine)
			a.Line("%d lines: %s", p.Lines, text)
		}
		a.Store(c, res.AtLimit, res.Warnings)
	default:
		return nil, fmt.Errorf("no operation %.40q", c.Operation)
	}
	return a, nil
}
