// SPDX-License-Identifier: Apache-2.0

// Package llmgateway is the row llm-gateway, the provider of llm and the dispatcher of
// llmProviders: the one way to a model (ADR-012; 03-c3-kernel.md section 8.7). It scrubs each
// request, holds the caps of its run and the daily budget of its tenant, and writes a row for each
// call that reached a model. Its HTTP surface, for the process of an external harness, is off
// until the row turns it on.
package llmgateway

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/llm-gateway/internal/core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/llm-gateway"

// Config is the row config.
type Config struct {
	// Models are the entries, of which each tier has one.
	Models []Model `json:"models"`
	// Budget is the amount of a day for a tenant whose limits name none.
	Budget Budget `json:"budget"`
	// Surface is the HTTP surface on the internal listener.
	Surface Surface `json:"surface"`
}

// Model is one entry. Its limits are values of the operator (ADR-012 decision 7).
type Model struct {
	Alias string `json:"alias"`
	// Tiers are the tiers that the entry serves. The only entry may leave them out and serves all.
	Tiers []string `json:"tiers"`
	// Provider is the name that a row of llmProviders registered, and Model the id at its upstream.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Price has to be stated: with no price, or a rate left out, the row does not start.
	Price         Price `json:"price"`
	ContextTokens int64 `json:"contextTokens"`
	OutputTokens  int64 `json:"outputTokens"`
	// Parallel is how many calls the entry takes at once from one tenant.
	Parallel int `json:"parallel" default:"2"`
	// Deadline bounds one call.
	Deadline time.Duration `json:"deadline" default:"15m"`
}

// Price is in dollars for a million tokens, each a decimal in quotes. A model that costs nothing
// has the three rates "0", and the budget of a day then counts runs.
type Price struct {
	InputPerMillion       string `json:"inputPerMillion"`
	CachedInputPerMillion string `json:"cachedInputPerMillion"`
	OutputPerMillion      string `json:"outputPerMillion"`
}

// Budget is an amount in each unit, of which the price of the models chooses one.
type Budget struct {
	Runs int64  `json:"runs" default:"100"`
	USD  string `json:"usd" default:"20"`
}

// Surface is the OpenAI-compatible surface at /v1/llm, which whoever installs an external harness
// turns on.
type Surface struct {
	Enabled bool `json:"enabled"`
}

// ratesOf reads a price. A rate that is left out is no zero (ADR-012 decision 7).
func ratesOf(p Price) (out core.Price, err error) {
	if p == (Price{}) {
		return out, errors.New(`there is no price; a model that costs nothing has each rate "0"`)
	}
	for _, r := range []struct {
		field, rate string
		to          *int64
	}{{"inputPerMillion", p.InputPerMillion, &out.Input}, {"cachedInputPerMillion", p.CachedInputPerMillion, &out.Cached}, {"outputPerMillion", p.OutputPerMillion, &out.Output}} {
		if r.rate == "" {
			return out, fmt.Errorf(`price.%s is left out; a rate of zero is written "0"`, r.field)
		}
		if *r.to, err = core.MicroUSD(r.rate); err != nil {
			return out, fmt.Errorf("price.%s %w", r.field, err)
		}
	}
	return out, nil
}

// compile reads the config.
func compile(cfg *Config) (core.Config, error) {
	serves, aliases, unit := map[llm.Tier]*core.Entry{}, map[string]bool{}, llm.Unit("")
	for i, m := range cfg.Models {
		fail := func(format string, a ...any) (core.Config, error) {
			return core.Config{}, fmt.Errorf("models[%d], %q: %w", i, m.Alias, fmt.Errorf(format, a...))
		}
		p, err := ratesOf(m.Price)
		switch {
		case m.Alias == "" || aliases[m.Alias]:
			return fail("alias is empty, or that of another entry")
		case m.Provider == "" || m.Model == "":
			return fail("provider and model are needed")
		case err != nil:
			return fail("%w", err)
		case unit != "" && unit != p.Unit():
			return fail("its budget counts %s and that of another entry %s: a day has one budget", p.Unit(), unit)
		case m.ContextTokens < 1 || m.OutputTokens < 1 || m.ContextTokens > 1e9 || m.OutputTokens > 1e9:
			return fail("contextTokens and outputTokens are needed, from 1 to 1000000000")
		case m.Parallel < 1 || m.Deadline <= 0:
			return fail("parallel and deadline are positive")
		}
		aliases[m.Alias], unit = true, p.Unit()
		if len(m.Tiers) == 0 && len(cfg.Models) == 1 {
			for _, t := range llm.Tiers() {
				m.Tiers = append(m.Tiers, string(t))
			}
		}
		if len(m.Tiers) == 0 {
			return fail("tiers is empty")
		}
		e := &core.Entry{Alias: m.Alias, Provider: m.Provider, Model: m.Model, Price: p, ContextTokens: m.ContextTokens, OutputTokens: m.OutputTokens,
			Parallel: m.Parallel, Deadline: m.Deadline}
		for _, t := range m.Tiers {
			if !slices.Contains(llm.Tiers(), llm.Tier(t)) || serves[llm.Tier(t)] != nil {
				return fail("the tier %q is none of %v, or has an entry", t, llm.Tiers())
			}
			serves[llm.Tier(t)] = e
		}
	}
	for _, t := range llm.Tiers() {
		if serves[t] == nil {
			return core.Config{}, fmt.Errorf("models: no entry serves the tier %s", t)
		}
	}
	usd, err := core.MicroUSD(cfg.Budget.USD)
	if err != nil {
		return core.Config{}, fmt.Errorf("budget.usd %w", err)
	}
	if cfg.Budget.Runs < 0 || cfg.Budget.Runs > limiter.MaxLimit {
		return core.Config{}, errors.New("budget.runs is negative or too high")
	}
	amount := cfg.Budget.Runs
	if unit == llm.USD {
		amount = usd
	}
	return core.Config{Serves: serves, Unit: unit, Amount: amount, Surface: cfg.Surface.Enabled}, nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(audit.Key), kernel.Need(clock.Key), kernel.Need(limiter.Key), kernel.Need(pii.Key), kernel.Need(launch.KillSwitchesKey),
		kernel.Need(tenants.Key), kernel.Need(tenants.MintKey), kernel.Need(composition.Key), kernel.Need(identities.Key), kernel.Need(httpdef.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key), kernel.Want(tenanttrees.Key)},
	Provides:  []kernel.AnyKey{llm.Key, llmproviders.Key},
	Registers: []kernel.AnyKey{identities.Key},
	Durable:   sd.Spec{Schema: core.Schema()},
	Validate:  func(cfg *Config) error { _, err := compile(cfg); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		read, err := compile(cfg)
		if err != nil {
			return err
		}
		return core.Apply(c, read)
	},
})
