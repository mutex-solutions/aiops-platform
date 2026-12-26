// SPDX-License-Identifier: Apache-2.0

// Package harnesstoy is a harness of tenant scope of the test distribution: the copy in the tree of each
// tenant registers its own, all under one name. Its loop, in loop.go, is the least that passes the suite
// of harnesses, which the gate asks of whatever registers one.
package harnesstoy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the harness is registered as.
const (
	ID   = "aiops-test/harness-toy"
	Name = "harness-toy"
)

// Config is the row config.
type Config struct {
	// FailFor is a tenant in whose tree the row does not start.
	FailFor string `json:"failFor"`
	// Fail is a directory, "" for none: while it has a file with the name of a tenant, the copy in the
	// tree of that tenant fails, one that runs too.
	Fail string `json:"fail"`
}

// look is how often a copy that runs looks for its file.
const look = 50 * time.Millisecond

// Plugin is the toy.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(harnesses.Key)},
	Registers: []kernel.AnyKey{harnesses.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		of, _ := tenants.Scope.From(c)
		fails := func() error {
			_, err := os.Stat(filepath.Join(cfg.Fail, of.Tenant()))
			if of.Tenant() != "" && (of.Tenant() == cfg.FailFor || cfg.Fail != "" && err == nil) {
				return fmt.Errorf("the harness does not run for the tenant %q", of.Tenant())
			}
			return nil
		}
		if err := fails(); err != nil {
			return err
		}
		if cfg.Fail != "" {
			c.Go("the file that fails the toy", func(ctx context.Context) error {
				for {
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(look):
					}
					if err := fails(); err != nil {
						return err
					}
				}
			})
		}
		return harnesses.Key.Of(c).Register(c, Name, loop{})
	},
})
