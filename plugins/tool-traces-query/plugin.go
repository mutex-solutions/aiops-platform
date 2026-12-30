// SPDX-License-Identifier: Apache-2.0

// Package tooltracesquery is the row tool-traces-query of the default connector pack: the tool with
// which a run reads the traces store (05-c3-pillars.md section 5.5; ADR-053 decision 9). No query key
// has traces, so it reads the store at the endpoint of its own config, under the rules of the two
// query rows (ADR-028 decision 10), with the TraceQL that the model wrote. It parses none of it.
package tooltracesquery

import (
	"encoding/json"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/tool-traces-query/internal/traces"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-traces-query"
	Name = "tool-traces-query"
)

// api is the base of the API of the store.
const api = "/api/"

// Config is the row config: that of a query row, and that of a read tool.
type Config struct {
	// Endpoint is the URL that stands before the path of the API: that of the store itself, or of
	// the gateway.
	Endpoint string         `json:"endpoint" title:"Trace store endpoint" description:"Base URL of the trace API, either at the store or through the gateway."`
	Auth     logsquery.Auth `json:"auth" title:"Trace store authentication" description:"Choose the secret name and authentication scheme for trace queries."`
	// CA is the PEM text of the authorities to trust in place of those of the system, normally a
	// ${file:...} reference.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificates to trust instead of the system certificate authorities."`
	// Timeout bounds one call, the body included.
	Timeout time.Duration `json:"timeout" default:"30s" title:"Query timeout" description:"Maximum time for one trace query, including reading the response body."`
	// MaxBytes is the size of the largest answer.
	MaxBytes int64 `json:"maxBytes" default:"8388608" title:"Response size limit" description:"Maximum trace query response size in bytes."`

	// Pillars are the ids of the pillars whose runs get the tool.
	Pillars []string `json:"pillars" title:"Pillars" description:"Pillars whose runs can use the trace query tool."`
	// LinkTemplate makes the link of an answer to a page for a person, "" for none: a URL in which
	// {operation}, {query}, {from} and {to} stand for those of the call.
	LinkTemplate string `json:"linkTemplate" title:"Query result link" description:"URL template for a result page. Use {operation}, {query}, {from}, and {to}, or leave blank to omit links."`
}

// store is the part of cfg that a query row has.
func (cfg *Config) store() *logsquery.Config {
	return &logsquery.Config{Endpoint: cfg.Endpoint, Auth: cfg.Auth, CA: cfg.CA, Timeout: cfg.Timeout, MaxBytes: cfg.MaxBytes}
}

func (cfg *Config) check() error {
	if _, err := cfg.store().Check(api); err != nil {
		return err
	}
	return readtool.Link(cfg.LinkTemplate).Check()
}

// The bounds of ADR-053 decision 9. That of one trace is traces.MaxSpans.
const day = 24 * time.Hour

func bounds() map[string]readtool.Bound {
	return map[string]readtool.Bound{
		"search": {Window: day, Limit: 50},
		"trace":  {},
		"tags":   {Window: day, Limit: 200},
		"values": {Window: day, Limit: 200},
	}
}

func spec() tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Reads the traces store. You write the query, in TraceQL.
search: the traces that a query matches in a time range of 24 hours at most, in no order; 50 at most.
trace: one trace by its id as a tree of its spans, each with its start in the trace, how long it takes, its service and its name; 500 spans at most, the failed and the slowest first. The range is where the store looks for it.
tags, values: the names of the tags, and the values of one, in a range of 24 hours at most; 200 entries at most.
To see a tag of the spans that a search matches, select it in the query.`,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["operation","from","to"],"properties":{
"operation":{"type":"string","enum":["search","trace","tags","values"]},
"query":{"type":"string","description":"TraceQL, such as { resource.service.name = \"checkout\" && status = error }, for search."},
"id":{"type":"string","pattern":"^[0-9a-fA-F]{1,32}$","description":"The id of the trace, in hex."},
"tag":{"type":"string","description":"The tag of values with its scope, such as resource.service.name."},
"from":{"type":"string","description":"The start of the range: UTC, RFC 3339, such as 2026-12-23T07:00:00Z."},
"to":{"type":"string","description":"The end of the range: UTC, RFC 3339."},
"limit":{"type":"integer","minimum":1,"maximum":200,"description":"The most traces or entries to return."}}}`),
		Operations: []tools.Operation{{Name: "search", Needs: []string{"query", "limit"}}, {Name: "trace", Needs: []string{"id"}},
			{Name: "tags", Needs: []string{"limit"}}, {Name: "values", Needs: []string{"tag", "limit"}}},
		Effects: tools.Read, Signal: tools.Traces, Dialect: "TraceQL", ScopeNote: "every trace of the traces store that this tenant may read",
	}
}

// Plugin is the row. It dials nothing before the first call, so while the store is away the row stays
// ACTIVE and each call fails.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(dialer.Key), kernel.Need(secrets.Key)},
	Durable:   sd.Spec{Secrets: true},
	Registers: []kernel.AnyKey{tools.Key},
	Validate:  (*Config).check,
	Apply: func(c *kernel.Context, cfg *Config) error {
		store, err := cfg.store().Open(c, dialer.Key.Of(c), secrets.Key.Of(c), api)
		if err != nil {
			return err
		}
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars},
			&readtool.Tool{Act: c, Spec: spec(), Bounds: bounds(), Link: readtool.Link(cfg.LinkTemplate), Read: traces.Store{Server: store}.Read})
	},
})
