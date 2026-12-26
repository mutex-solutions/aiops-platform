// SPDX-License-Identifier: Apache-2.0

// Package toolsprobe is the test-distribution consumer of tools.Key, until agent-runs offers a run
// its tools, and the one tool of a composition that has no other: it answers with the text of the
// call and the tenant.
package toolsprobe

import (
	"context"
	"encoding/json"
	"fmt"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops-test/tools-probe"
	Name = "tool-probe"
)

// Config is the row config.
type Config struct {
	// Pillars are the pillars whose runs get the tool.
	Pillars []string `json:"pillars"`
}

// Plugin is the test plugin.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars}, probe{c})
	},
})

type probe struct{ c *kernel.Context }

func (probe) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: Name, Description: "Says the text of the call again.", Effects: tools.Read, Signal: tools.Platform,
		Params: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["text"],"properties":{"text":{"type":"string"}}}`)}, nil
}

func (p probe) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := p.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	var args struct{ Text string }
	if err := json.Unmarshal(req.Args, &args); err != nil {
		return &tools.InvokeResult{Status: tools.Refused, Body: "text is no text"}, nil
	}
	h, _ := tenants.FromContext(ctx)
	return &tools.InvokeResult{Body: fmt.Sprintf("%s says: %s", h.Tenant(), args.Text)}, ctx.Err()
}
