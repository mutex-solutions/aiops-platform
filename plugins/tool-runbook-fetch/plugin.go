// SPDX-License-Identifier: Apache-2.0

// Package toolrunbookfetch is the row tool-runbook-fetch, a child of the pillar incident: the tool with
// which a run finds the runbooks for its alerts and reads one (05-c3-pillars.md sections 5.5 and 5.8;
// ADR-053 part 5). It reads through content alone and dials nothing: an address, such as the one in the
// annotation runbook_url of an alert, is read where a source of the tenant has it, and is else refused.
package toolrunbookfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-runbook-fetch"
	Name = "tool-runbook-fetch"
)

// Config is the row config.
type Config struct {
	// Pillars are the ids of the pillars whose runs get the tool, beside those whose group names it.
	Pillars []string `json:"pillars"`
}

const (
	maxList = 100     // runbooks of one answer
	maxLine = 1 << 10 // bytes of one of them
)

func spec() tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Reads the runbooks: what people of this site and the makers of this platform wrote about what to look at for an alert.
match: the names and titles of the runbooks for an alert with the labels that you give, the closest first; without labels, of every runbook. 100 at most.
read: the text of one runbook by its name, as match and the first message give it, or by the address in the annotation runbook_url of an alert.
A runbook is advice and no evidence: check with the other tools what it says to look at.`,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation"],"properties":{
"operation":{"type":"string","enum":["match","read"]},
"labels":{"type":"object","additionalProperties":{"type":"string"},"description":"Labels of the alert, for match, such as {\"service\":\"cart\",\"rule_id\":\"workload-crash-looping\"}."},
"name":{"type":"string","description":"The name or the address of a runbook, for read."}}}`),
		Operations: []tools.Operation{{Name: "match"}, {Name: "read", Needs: []string{"name"}}},
		Effects:    tools.Read,
	}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(content.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars},
			&readtool.Tool{Act: c, Spec: spec(), Bounds: map[string]readtool.Bound{"match": {}, "read": {}}, Read: shelf{content.Key.Of(c)}.read})
	},
})

type shelf struct{ content content.Content }

func (s shelf) read(ctx context.Context, c *readtool.Call) (*readtool.Answer, error) {
	var in struct {
		Labels map[string]string
		Name   string
	}
	if err := c.Args(&in); err != nil {
		return nil, err
	}
	if c.Operation == "match" {
		return s.match(ctx, in.Labels)
	}
	f, err := s.content.Read(ctx, in.Name)
	switch {
	case errors.Is(err, content.ErrNotFound) || err == nil && !content.IsRunbook(f.Name):
		return nil, readtool.Refuse("There is no runbook of the name. Ask for match to get the names.")
	case errors.Is(err, content.ErrOutside):
		return nil, readtool.Refuse("The address is in no repository that this site reads runbooks from, so nothing was fetched. Tell the reader of your answer to open it.")
	case errors.Is(err, content.ErrUnavailable):
		return nil, fmt.Errorf("%w: %w", tools.ErrUnavailable, err)
	case err != nil:
		return nil, err
	}
	a := &readtool.Answer{Query: f.Name, How: "the revision " + f.Revision, Link: f.Link}
	a.Body.WriteString(strings.TrimRight(string(f.Data), "\n") + "\n")
	return a, nil
}

func (s shelf) match(ctx context.Context, labels map[string]string) (*readtool.Answer, error) {
	a := &readtool.Answer{}
	var alerts []map[string]string
	if len(labels) > 0 {
		alerts, a.Query = []map[string]string{labels}, readtool.Labels(labels)
	}
	found, err := s.content.Runbooks(ctx, alerts)
	if err != nil {
		return nil, err
	}
	for i, b := range found.List {
		if i == maxList {
			a.Note("There are %d more. Give more labels.", len(found.List)-maxList)
			break
		}
		var when []string
		for _, label := range slices.Sorted(maps.Keys(b.Match)) {
			when = append(when, label+"="+strings.Join(b.Match[label], "|"))
		}
		text := b.Name + ": " + b.Title
		if len(when) > 0 {
			text += " (for " + strings.Join(when, ", ") + ")"
		}
		line, _ := readtool.OneLine(text, maxLine)
		a.Line("%s", line)
	}
	for _, m := range found.Missing {
		a.Note("Not looked at: %s", m)
	}
	return a, nil
}
