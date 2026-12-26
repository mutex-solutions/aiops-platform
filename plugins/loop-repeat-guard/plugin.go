// SPDX-License-Identifier: Apache-2.0

// Package looprepeatguard is the row loop-repeat-guard of aiops-base (ADR-052 decision 10;
// 05-c3-pillars.md section 5.4). A model that asks the same tool with the same arguments, whatever the
// order of their keys, is reminded at the third call, and from the fifth on the result is withheld from
// it. A run whose steps bring no result that it has not seen has to answer.
package looprepeatguard

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Row the name under which a pillar overrides the config of the row.
const (
	ID  = "aiops/loop-repeat-guard"
	Row = "loop-repeat-guard"
)

// Config is the row config, and what a pillar overrides of it.
type Config struct {
	// RemindAt is the call at which the model is told that it repeats itself, and WithholdAt the one
	// from which on it does not get the result.
	RemindAt   int `json:"remindAt" default:"3"`
	WithholdAt int `json:"withholdAt" default:"5"`
	// IdleSteps is after how many steps in a row with no new result the model has to answer.
	IdleSteps int `json:"idleSteps" default:"4"`
}

func validate(cfg *Config) error {
	if cfg.RemindAt < 2 || cfg.WithholdAt <= cfg.RemindAt || cfg.IdleSteps < 1 {
		return errors.New("remindAt is 2 or more, withholdAt above it, and idleSteps positive")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(agentloop.Key)},
	Hooks:    []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageRepeat), agentloop.ToolResult.Use(kernel.DefaultStage)},
	Validate: validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		of := func(o *agentloop.Of) (Config, error) {
			own := *cfg
			return own, errors.Join(o.Settings(Row, &own), validate(&own))
		}
		agentloop.OnPreStep(c, agentloop.StageRepeat, func(_ context.Context, p *agentloop.Plan) error {
			own, err := of(&p.Of)
			if err == nil {
				own.remind(p)
			}
			return err
		})
		agentloop.OnToolResult(c, func(_ context.Context, o *agentloop.Outcome) error {
			own, err := of(&o.Of)
			if err != nil {
				return err
			}
			if n := times(append(o.Earlier(), &o.Call), &o.Call); n >= own.WithholdAt {
				o.Replace(o.Say("withheld", "tool", o.Call.Tool, "times", strconv.Itoa(n)))
			}
			return nil
		})
		return nil
	},
})

// times is how often calls hold the same as c.
func times(calls []*agentloop.Call, c *agentloop.Call) (n int) {
	for _, o := range calls {
		if o.Same(c) {
			n++
		}
	}
	return n
}

func (cfg Config) remind(p *agentloop.Plan) {
	if p.Directive != agentloop.Continue {
		return
	}
	if idle(p.History.Steps) >= cfg.IdleSteps {
		p.Answer(harnesses.NoProgress)
		return
	}
	calls := p.Calls()
	for i, c := range calls {
		// The first call of each kind stands for the others: a notice is about it.
		about := fmt.Sprintf("%s:%x", Row, sha256.Sum256([]byte(c.ID)))
		if n := times(calls, c); n >= cfg.RemindAt && times(calls[:i], c) == 0 && !p.Told(about) {
			p.Tell(about, p.Say("repeat", "tool", c.Tool, "times", strconv.Itoa(n)))
			return // one notice for a request, and the next one at the next
		}
	}
}

// idle is how many steps at the end of the run have brought no new result. One whose calls the loop
// did not make has none.
func idle(steps []agentloop.Past) (n int) {
	seen := map[string]bool{}
	for _, s := range steps {
		n++
		for _, c := range s.Calls {
			if !c.Refused && !seen[c.Hash] {
				seen[c.Hash], n = true, 0
			}
		}
	}
	return n
}
