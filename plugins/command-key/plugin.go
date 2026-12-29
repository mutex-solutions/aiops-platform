// SPDX-License-Identifier: Apache-2.0

// Package commandkey is the row command-key of aiops-cli: key generate writes a key
// pair through GenerateKey and key show prints a key file's fingerprint through ShowKey
// (ADR-061 decisions 16, 20 and 30; ADR-020 decisions 4 and 21; ADR-073 decision 17).
package commandkey

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-key"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(operations.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		r, ops := commands.Key.Of(c), operations.Key.Of(c)
		if err := r.Register(c, generateSpec(), generate{ops}); err != nil {
			return err
		}
		return r.Register(c, showSpec(), show{ops})
	},
})

func generateSpec() commands.Spec {
	return commands.Spec{Path: []string{"key", "generate"}, Summary: "Write a signing key pair, <prefix>.key and <prefix>.pub; the password of the private key is AIOPS_KEY_PASSWORD.",
		Args: []string{"<prefix>"}, Min: 1, Max: 1}
}
func showSpec() commands.Spec {
	return commands.Spec{Path: []string{"key", "show"}, Summary: "Print the fingerprint of a public or private key file; the password of a private key is AIOPS_KEY_PASSWORD.",
		Args: []string{"<file>"}, Min: 1, Max: 1}
}

func usage(err error) error {
	if errors.Is(err, operations.ErrUsage) {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	return err
}

// generate is key generate.
type generate struct{ ops operations.Operations }

func (g generate) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prefix := resolve(inv, inv.Args[0])
	w, err := g.ops.GenerateKey(ctx, operations.KeyRequest{Caller: operations.Caller{Env: inv.Env, Progress: inv.Err}, Prefix: prefix})
	if err != nil {
		return usage(err)
	}
	for _, p := range w.Paths {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	k, err := g.ops.ShowKey(ctx, operations.KeyShowRequest{Caller: operations.Caller{Env: inv.Env, Progress: inv.Err}, Key: prefix + ".pub"})
	if err != nil {
		return usage(err)
	}
	fmt.Fprintln(inv.Err, "fingerprint "+k.Fingerprint)
	return nil
}

// show is key show.
type show struct{ ops operations.Operations }

func (s show) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k, err := s.ops.ShowKey(ctx, operations.KeyShowRequest{Caller: operations.Caller{Env: inv.Env, Progress: inv.Err}, Key: resolve(inv, inv.Args[0])})
	if err != nil {
		return usage(err)
	}
	_, err = fmt.Fprintln(inv.Out, k.Fingerprint)
	return err
}

// resolve resolves p against the working directory of the invocation.
func resolve(inv commands.Invocation, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(inv.Dir, p)
}
