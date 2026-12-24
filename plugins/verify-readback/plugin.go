// SPDX-License-Identifier: Apache-2.0

// Package verifyreadback is the row verify-readback of aiops-base, which the worker role runs: the
// second of the checks after a write (00-decisions.md section 2.2; 05-c3-pillars.md section 5.6;
// ADR-066 decision 10). It has the executor of the change read its target back, through the
// dispatcher of executors, which gives a read-back no lease. It says whether the write is there, and
// nothing of the condition that the change was made for.
package verifyreadback

import (
	"context"
	"fmt"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the check is registered as.
const (
	ID   = "aiops/verify-readback"
	Name = "readback"
)

// Config is the row config, which has none: the ledger bounds the call, and the window is the action's.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(verifiers.Key), kernel.Need(executors.Key)},
	Registers: []kernel.AnyKey{verifiers.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return verifiers.Key.Of(c).Register(c, Name, verifiers.Write, readback{c, executors.Key.Of(c)})
	},
})

type readback struct {
	act       *kernel.Context
	executors executors.Registry
}

// Verify returns an error where nobody could look, which the ledger takes for Unreadable.
func (v readback) Verify(ctx context.Context, c changes.Change) (verifiers.Finding, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return "", fmt.Errorf("verify-readback after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	got, err := v.executors.Verify(ctx, c)
	if err != nil {
		return "", err
	}
	switch got.State {
	case executors.Applied:
		return verifiers.Written, nil
	case executors.NotApplied:
		return verifiers.NotWritten, nil
	}
	return verifiers.Unreadable, nil
}
