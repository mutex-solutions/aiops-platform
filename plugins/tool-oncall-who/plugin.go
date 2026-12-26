// SPDX-License-Identifier: Apache-2.0

// Package tooloncallwho is the row tool-oncall-who of aiops-base: the tool with which a run names who
// is on call (06-c3-chatops-oncall.md sections 8 and 9.2; 05-c3-pillars.md section 5.5; ADR-053 part
// 5). It asks oncallProviders, whose provider answers from a cache of a minute, so no run waits for a
// provider. It is offered only for a tenant that has a provider, and it says who is on call and never how to
// reach them.
package tooloncallwho

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// ID is the plugin id, and Name the name of the tool.
const (
	ID   = "aiops/tool-oncall-who"
	Name = "tool-oncall-who"
)

// Config is the row config.
type Config struct {
	// Pillars are the ids of the pillars whose runs get the tool, beside those whose group names it.
	Pillars []string `json:"pillars"`
}

const maxLine = 1 << 10 // the bytes of one line

func spec() tools.ToolSpec {
	return tools.ToolSpec{
		Name: Name,
		Description: `Says who is on call now for each part of this site, as the on-call provider had it a minute ago at most. It returns names and no way to reach anybody, and it pages nobody.
Use it to say in an answer whom a finding is for.`,
		Params:        json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`),
		Effects:       tools.Read,
		Prerequisites: []string{"An on-call provider that is registered for the tenant"},
	}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(tools.Key), kernel.Need(oncallproviders.Key)},
	Registers: []kernel.AnyKey{tools.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return tools.Key.Of(c).Register(c, Name, tools.Options{Pillars: cfg.Pillars}, &tool{act: c, oncall: oncallproviders.Key.Of(c)})
	},
})

type tool struct {
	act    *kernel.Context
	oncall oncallproviders.Registry
}

// Describe returns the spec, and tools.ErrPrerequisite for a tenant with no provider: a site with none
// pages nobody and has nobody to name (ADR-055 decision 3).
func (t *tool) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	s := spec()
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return &s, nil
	}
	leave, ok := t.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	names, err := t.oncall.Providers(ctx)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: %s", tools.ErrPrerequisite, s.Prerequisites[0])
	}
	return &s, nil
}

// Invoke implements tools.Tool.
func (t *tool) Invoke(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := t.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	duties, err := t.oncall.WhoIsOnCall(ctx)
	if err != nil {
		return nil, err
	}
	out := "who is on call\n"
	for _, d := range duties {
		out += line(d) + "\n"
	}
	if len(duties) == 0 {
		out += "Nothing is bound to an on-call provider, so nobody is on call here.\n"
	}
	return &tools.InvokeResult{Body: out, Reference: &tools.Reference{Query: "who is on call"}}, nil
}

// line is who is on call by one binding. An answer that is too old is none: who was on call then may be
// asleep now (06-c3-chatops-oncall.md section 8).
func line(d oncallproviders.Duty) string {
	of := d.Binding.Match
	if of == oncallproviders.Every {
		of = "everything else"
	}
	var names []string
	for _, r := range d.OnCall.Responders {
		name := r.Name
		if name == "" {
			name = r.Subject
		}
		names = append(names, name)
	}
	who := strings.Join(names, ", then ")
	if who == "" {
		who = "nobody"
	}
	text := fmt.Sprintf("%s: %s, by %s of %s, as of %s", of, who, d.Binding.Policy, d.Binding.Provider, readtool.Time(d.At))
	if !d.Known {
		text = fmt.Sprintf("%s: on-call unknown, by %s of %s", of, d.Binding.Policy, d.Binding.Provider)
		if !d.At.IsZero() {
			text += "; the last answer is of " + readtool.Time(d.At)
		}
	}
	text, _ = readtool.OneLine(text, maxLine)
	return text
}
