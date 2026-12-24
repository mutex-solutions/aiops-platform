// SPDX-License-Identifier: Apache-2.0

// Package freezetoy is the change freeze of the test distribution: a listener on every gate of the
// policy spine, whose verdict on each is its config (07-c4-plugin-sdk.md section 3.4). It says to the
// log for which tenant it was asked, so that a test sees who heard a check, and a test can have it fail
// while it runs, or stay in its unload.
//
// The same listeners run in the tree of a tenant (aiops-test/freeze-tree) and in a process of their own
// (test/remotewire/cmd/freeze-remote).
package freezetoy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/test/dist/def"
)

// ID is the plugin id.
const ID = "aiops-test/freeze-toy"

// Config is the row config.
type Config struct {
	// The verdict on each of the three gates.
	Approval approval.Verdict      `json:"approval" default:"allow"`
	Dispatch changes.Ruling        `json:"dispatch" default:"allow"`
	Send     notifiers.SendVerdict `json:"send" default:"allow"`
	// Fail is a file: while it exists the row is FAILED.
	Fail string `json:"fail"`
	// Broken has every listener of the row fail while the row is ACTIVE: "error" returns one, and "hang"
	// waits until the check or the dispatch ends.
	Broken string `json:"broken"`
	// When is a file: with it the listeners are broken only while it exists.
	When string `json:"when"`
	// Hold is a file: the unload of the row waits until it exists, or until the kernel gives the row up.
	Hold string `json:"hold"`
}

// Validate refuses a verdict that is none of its gate.
func Validate(cfg *Config) error {
	if !slices.Contains([]approval.Verdict{approval.Allow, approval.Raise, approval.Deny}, cfg.Approval) ||
		!slices.Contains([]changes.Ruling{changes.Allow, changes.Raise, changes.Deny}, cfg.Dispatch) ||
		!slices.Contains([]notifiers.SendVerdict{notifiers.Allow, notifiers.Delay, notifiers.Drop}, cfg.Send) {
		return errors.New("a verdict is none of its gate")
	}
	if !slices.Contains([]string{"", "error", "hang"}, cfg.Broken) {
		return errors.New("broken must be error or hang")
	}
	return nil
}

// Hooks are the gates that a freeze listens on.
func Hooks() []kernel.HookUse {
	return []kernel.HookUse{approval.Gates.Use("window"), changes.PreDispatch.Use("window"), notifiers.PreSend.Use("window")}
}

// Plugin is the freeze of the whole process. It also hears composition/applied, an event, whose
// listeners change no outcome.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(kernel.LoggerKey)},
	Hooks:    append(Hooks(), reload.Applied.Use(kernel.DefaultStage)),
	Validate: Validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		log := kernel.LoggerKey.Of(c).For(c)
		reload.Applied.On(c, kernel.DefaultStage, func(ctx context.Context, a composition.Applied) (any, error) {
			log.Info(Heard(a.Generation))
			return nil, cfg.broken(ctx)
		})
		return Apply(c, cfg)
	},
})

// Apply has the row of c listen on the gates of Hooks.
func Apply(c *kernel.Context, cfg *Config) error {
	if cfg.Fail != "" {
		broken := errors.New("freeze-toy: the calendar does not answer")
		if _, err := os.Stat(cfg.Fail); err == nil {
			return broken
		}
		c.Go("freeze-toy calendar", func(ctx context.Context) error {
			if def.AwaitFile(cfg.Fail, ctx.Done()) {
				return broken
			}
			return nil
		})
	}
	if cfg.Hold != "" {
		c.Defer("freeze-toy holds", func(ctx context.Context) error { def.AwaitFile(cfg.Hold, ctx.Done()); return nil })
	}
	listen(c, approval.Gates, cfg.Approval, cfg)
	listen(c, changes.PreDispatch, cfg.Dispatch, cfg)
	listen(c, notifiers.PreSend, cfg.Send, cfg)
	return nil
}

func listen[A any, V comparable](c *kernel.Context, g *gate.Gate[A, V], says V, cfg *Config) {
	row, _ := composition.RowOf(c)
	log := kernel.LoggerKey.Of(c).For(c)
	g.On(c, "window", func(ctx context.Context, _ A) (V, error) {
		h, _ := tenants.FromContext(ctx)
		log.Info(Asked(row, g.Name(), h.Tenant()))
		return says, cfg.broken(ctx)
	})
}

// broken is what a listener of the row returns beside its verdict, for "hang" once ctx has ended.
func (cfg *Config) broken(ctx context.Context) error {
	if cfg.When != "" {
		if _, err := os.Stat(cfg.When); err != nil {
			return nil
		}
	}
	switch cfg.Broken {
	case "error":
		return ErrBroken
	case "hang":
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

// ErrBroken is the error of a listener of a row whose config says that it errors.
var ErrBroken = errors.New("freeze-toy: the listener is broken")

// Heard is the line of the log that says that the row heard of a generation.
func Heard(generation uint64) string {
	return fmt.Sprintf("freeze heard of generation %d.", generation)
}

// Asked is the line of the log that says that the row was asked on a gate for the tenant.
func Asked(row, gate, tenant string) string {
	return fmt.Sprintf("freeze %s asked on %s for %s.", row, gate, tenant)
}
