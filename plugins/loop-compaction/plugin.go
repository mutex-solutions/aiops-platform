// SPDX-License-Identifier: Apache-2.0

// Package loopcompaction is the row loop-compaction of aiops-base (ADR-052 decision 10;
// 05-c3-pillars.md section 5.4), in its deterministic stage: once the next request fills most of the
// context of its model, the oldest results give way to what they were, their reference and one line,
// until enough is free. The first message, the answer keys and the last two steps stay, and so does a
// result that another row has pinned. The run keeps the whole results.
package loopcompaction

import (
	"context"
	"errors"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Row the name under which a pillar overrides the config of the row.
const (
	ID  = "aiops/loop-compaction"
	Row = "loop-compaction"
)

// Config is the row config, and what a pillar overrides of it. Both are percentages of the context of
// the model, by the estimate that its gateway holds a request to.
type Config struct {
	// StartAt is how full the context is when the row begins, and Until when it has done enough.
	StartAt int `json:"startAt" default:"60"`
	Until   int `json:"until" default:"40"`
}

func validate(cfg *Config) error {
	if cfg.Until < 1 || cfg.StartAt <= cfg.Until || cfg.StartAt > 100 {
		return errors.New("until is 1 or more, and startAt above it and 100 at most")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(agentloop.Key)},
	Hooks:    []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageCompaction)},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		agentloop.OnPreStep(c, agentloop.StageCompaction, func(_ context.Context, p *agentloop.Plan) error {
			own := *cfg
			if err := errors.Join(p.Settings(Row, &own), validate(&own)); err != nil {
				return err
			}
			own.compact(p)
			return nil
		})
		return nil
	},
})

// untouched are the last steps that no row shortens.
const untouched = 2

func (cfg Config) compact(p *agentloop.Plan) {
	whole := p.Limits.ContextTokens
	if whole <= 0 || p.Estimate()*100 < whole*int64(cfg.StartAt) {
		return
	}
	for i := range max(len(p.History.Steps)-untouched, 0) {
		for j := range p.History.Steps[i].Calls {
			if p.Estimate()*100 <= whole*int64(cfg.Until) {
				return
			}
			if c := &p.History.Steps[i].Calls[j]; !c.Refused && !c.Pinned {
				if is := c.Short(); len(is) < len(c.Seen) {
					c.Seen = is
				}
			}
		}
	}
}
