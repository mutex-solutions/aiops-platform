// SPDX-License-Identifier: Apache-2.0

// Package looptoolfailures is the row loop-tool-failures of aiops-base (ADR-052 decision 11;
// 05-c3-pillars.md section 5.4): a tool that failed twice in the same way, unavailable, late or
// failed, is withdrawn for the rest of the run, and the model is told once. A call that was refused, by
// the loop or by the tool, is a fault of the call and does not count.
package looptoolfailures

import (
	"context"
	"errors"
	"slices"
	"strings"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Row the name under which a pillar overrides the config of the row.
const (
	ID  = "aiops/loop-tool-failures"
	Row = "loop-tool-failures"
)

// Config is the row config, and what a pillar overrides of it.
type Config struct {
	// After is how many failures of one class withdraw a tool.
	After int `json:"after" default:"2"`
}

func validate(cfg *Config) error {
	if cfg.After < 1 {
		return errors.New("after is positive")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(agentloop.Key)},
	Hooks:    []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageFailures)},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		agentloop.OnPreStep(c, agentloop.StageFailures, func(_ context.Context, p *agentloop.Plan) error {
			own := *cfg
			if err := errors.Join(p.Settings(Row, &own), validate(&own)); err != nil {
				return err
			}
			own.withdraw(p)
			return nil
		})
		return nil
	},
})

func (cfg Config) withdraw(p *agentloop.Plan) {
	type class struct {
		tool   string
		status tools.Status
	}
	failed, gone, why := map[class]int{}, []string{}, []string{}
	for _, c := range p.Calls() {
		if !c.Status.Failure() {
			continue
		}
		of := class{c.Tool, c.Status}
		if failed[of]++; failed[of] >= cfg.After && slices.Contains(p.Tools, c.Tool) {
			p.Withdraw(c.Tool)
			gone = append(gone, c.Tool)
			if !slices.Contains(why, string(c.Status)) {
				why = append(why, string(c.Status))
			}
		}
	}
	if len(gone) > 0 {
		p.Tell(Row, p.Say("withdrawn", "tool", strings.Join(gone, " "), "failure", strings.Join(why, " ")))
	}
}
