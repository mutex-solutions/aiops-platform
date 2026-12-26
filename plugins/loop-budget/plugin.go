// SPDX-License-Identifier: Apache-2.0

// Package loopbudget is the row loop-budget of aiops-base (ADR-052 decision 10; 05-c3-pillars.md
// section 5.4): a notice for each cap once a run has used most of it, and the answer at once where the
// cap is reached. The caps on tokens are read without the room that the last request needs, so that the
// request finds it. What holds a cap are the views of the run; this row has a run end well before.
package loopbudget

import (
	"context"
	"errors"
	"strconv"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Row the name under which a pillar overrides the config of the row.
const (
	ID  = "aiops/loop-budget"
	Row = "loop-budget"
)

// Config is the row config, and what a pillar overrides of it.
type Config struct {
	// NoticeAt is the part of a cap, in percent, at which the model is told.
	NoticeAt int `json:"noticeAt" default:"80"`
}

func validate(cfg *Config) error {
	if cfg.NoticeAt < 1 || cfg.NoticeAt > 99 {
		return errors.New("noticeAt is a percentage from 1 to 99")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(agentloop.Key)},
	Hooks:    []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageBudget)},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
			own := *cfg
			if err := errors.Join(p.Settings(Row, &own), validate(&own)); err != nil {
				return err
			}
			own.hold(p)
			return nil
		})
		return nil
	},
})

func (cfg Config) hold(p *agentloop.Plan) {
	if p.Directive != agentloop.Continue || len(p.Tools) == 0 { // the next request is the last one
		return
	}
	in, out := p.Usable()
	caps := []struct {
		name         harnesses.StoppedBy
		used, usable int64
	}{{harnesses.ToolCalls, int64(p.Spent.ToolCalls), int64(p.Budget.ToolCalls)}, {harnesses.InputTokens, p.Spent.InputTokens, in}, {harnesses.OutputTokens, p.Spent.OutputTokens, out}}
	for _, x := range caps {
		if x.used >= x.usable {
			p.Answer(x.name)
			return
		}
	}
	for _, x := range caps {
		about := Row + ":" + string(x.name)
		if x.used*100 >= x.usable*int64(cfg.NoticeAt) && !p.Told(about) {
			p.Tell(about, p.Say("budget", "cap", string(x.name), "used", strconv.FormatInt(x.used, 10), "limit", strconv.FormatInt(x.usable, 10)))
			return // one notice for a request, and the next cap at the next one
		}
	}
}
