// SPDX-License-Identifier: Apache-2.0

// Package identity is the dispatcher of the registry identities and its one provider: a
// row that knows a kind of credential registers a verifier with it, and http-server and the
// surfaces ask it who a request is from (03-c3-kernel.md section 3; ADR-066 decisions 2 and
// 3). It holds no credential and injects none of the platform's keys: which claims make a
// caller is the rule of the definition (identities.Table), and what this plugin adds is the
// guard of each row.
package identity

import (
	"cmp"
	"context"
	"errors"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/identity"

// Config is the row config: the limits of the guard, each per row of a verifier and positive.
type Config struct {
	// Deadline is how long one verifier may take for one request: its context ends then.
	Deadline time.Duration `default:"5s"`
	// InFlight is how many requests one row may be judging at once.
	InFlight int `default:"64"`
	// BreakAfter is how many calls of one row fail in a row before its breaker opens. A
	// credential that is refused is no failure.
	BreakAfter int `default:"5"`
	// Rest is how long an open breaker withholds every call before it lets one through as a
	// trial, and again after a trial that fails.
	Rest time.Duration `default:"5s"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey)},
	Provides: []kernel.AnyKey{identities.Key},
	Validate: func(cfg *Config) error {
		switch {
		case cfg.Deadline <= 0:
			return errors.New("deadline is not positive")
		case cfg.InFlight <= 0:
			return errors.New("inFlight is not positive")
		case cfg.BreakAfter <= 0:
			return errors.New("breakAfter is not positive")
		case cfg.Rest <= 0:
			return errors.New("rest is not positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		g := guard.New(guard.Limits(*cfg), time.Now, kernel.LoggerKey.Of(c).For(c))
		return identities.Provide(c, identities.NewTable(c, func(ctx context.Context, r identities.Registration, fiber context.Context, enter func() (leave func(), ok bool), call func(context.Context) error) error {
			// The tenant is the one of the tree that the verifier is in, since a call has none
			// yet, and a row that no loader mounted is its name.
			held, stop := guard.While(ctx, fiber, c.Std())
			defer stop()
			return g.Do(held, r.Tenant, cmp.Or(r.Row, r.Name), enter, call, "name", r.Name)
		}))
	},
})
