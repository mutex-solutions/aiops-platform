// SPDX-License-Identifier: Apache-2.0

// Package verifyalertcleared is the row verify-alert-cleared of aiops-base, which the worker role runs:
// the first of the checks after a write (00-decisions.md section 2.2; 03-c3-kernel.md section 8.3;
// 05-c3-pillars.md section 5.6). It reads whether the alerts of the incident that a change was proposed
// for are over, from the signals that are stored already. It asks no sender and no telemetry store, so
// it is the same for every family of senders. It says nothing of the write.
package verifyalertcleared

import (
	"context"
	"errors"
	"fmt"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the check is registered as.
const (
	ID   = "aiops/verify-alert-cleared"
	Name = "alert-cleared"
)

// Config is the row config.
type Config struct {
	// Quiet is how long after the write an alert that was over before it has to stay so until it counts.
	// It has to be within the window of the action, or such an alert says nothing.
	Quiet time.Duration `json:"quiet" default:"5m"`
}

// Plugin is the row. With no provider of incidents, as in a site with no incident pillar, nothing knows
// what a change was for, and the row waits.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(verifiers.Key), kernel.Need(signals.Key), kernel.Need(incidents.Key), kernel.Need(clock.Key)},
	Registers: []kernel.AnyKey{verifiers.Key},
	Validate: func(cfg *Config) error {
		if cfg.Quiet < 0 || cfg.Quiet > 24*time.Hour {
			return errors.New("quiet must be from 0 to 24h")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return verifiers.Key.Of(c).Register(c, Name, verifiers.Condition, check{c, cfg.Quiet, signals.Key.Of(c), incidents.Key.Of(c), clock.Key.Of(c)})
	},
})

type check struct {
	act       *kernel.Context
	quiet     time.Duration
	signals   signals.Registry
	incidents incidents.Incidents
	clock     clock.Clock
}

// Verify finds Cleared once every alert of the incident is over, and NotYet while one fires. Where
// neither can be said it finds Unreadable, of which the ledger makes no_data: the change is of no
// incident, or its incident has no alert; the sender of one that fires never tells that it is over; or
// one was over before the write, and the quiet period has not ended.
func (v check) Verify(ctx context.Context, c changes.Change) (verifiers.Finding, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return "", fmt.Errorf("verify-alert-cleared after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	alerts, err := v.incidents.Behind(ctx, c.ID)
	if errors.Is(err, incidents.ErrNotFound) || err == nil && len(alerts) == 0 {
		return verifiers.Unreadable, nil
	}
	if err != nil {
		return "", err
	}
	found := verifiers.Cleared
	for _, a := range alerts {
		s, err := v.signals.Latest(ctx, a.Row, a.SourceID)
		switch {
		case errors.Is(err, signals.ErrUnknown): // it is not kept any more
			found = verifiers.Unreadable
		case err != nil:
			return "", err
		case s.State == signals.Firing && !s.NoResolve:
			return verifiers.NotYet, nil
		case s.State != signals.Resolved || !over(s).After(c.Applied) && v.clock.Now().Sub(c.Applied) < v.quiet:
			found = verifiers.Unreadable
		}
	}
	return found, nil
}

// over is when the alert ended: as its sender says, but no later than the first notice,
// since the clock of a sender may be ahead and the same notice may come again.
func over(s signals.Stored) time.Time {
	heard := s.FirstResolved
	if heard.IsZero() {
		heard = s.Seen
	}
	if !s.EndsAt.IsZero() && s.EndsAt.Before(heard) {
		return s.EndsAt
	}
	return heard
}
