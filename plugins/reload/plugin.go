// SPDX-License-Identifier: Apache-2.0

// Package reload is the reload row: the one queue that changes the tree
// (03-c3-kernel.md:65). Submit returns an operation id at once; one goroutine, started
// with Context.Go, composes, admits, plans, applies in one loader batch, settles,
// judges and publishes composition/applied for each submission in order
// (03-c3-kernel.md:374-382). The pipeline is in internal/engine. On one process the row is
// also the committer, whose lock and records are in internal/committer: it takes both keys
// for them, platformSql and audit, in sub-fibers, so the queue mounts where nothing provides
// them (ADR-065 decision 9).
//
// The reload key is consumer-bound and loader is too: the distribution lists this row
// among the consumers of loader and the rows that submit among those of reload
// (07-c4-plugin-sdk.md:557).
package reload

import (
	"context"
	"errors"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/committer"
	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/engine"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the config of the row, decoded by the rules of sdk/plugin. The docs ask
// for a bounded queue and a bounded history and give no number.
type Config struct {
	Queue   int // the most operations that wait; a Submit beyond it is refused. At least 1.
	History int // the results kept of final operations. At least 1.
}

// id is the plugin id of the reload row.
const id = "aiops/reload"

// New returns the reload row. Its activations share one engine.Memory and the
// records that no audit chain has yet, so a restart of
// the row (a generation that changes its config) goes on numbering operations and
// generations and keeps the results of the final ones. A binary makes one value, which
// its module table holds and its binding maps list.
func New() kernel.Plugin {
	m, records := engine.NewMemory(), &committer.Memory{}
	return plugin.Define(plugin.Spec[Config]{
		ID: id,
		Inject: []kernel.Dep{kernel.Need(loader.Key), kernel.Need(launch.ProfileContextKey),
			kernel.Need(launch.CatalogKey), kernel.Need(composition.Key), kernel.Need(kernel.LoggerKey)},
		Provides: []kernel.AnyKey{def.Key},
		Validate: validate,
		Apply:    func(c *kernel.Context, cfg *Config) error { return apply(c, *cfg, m, records) },
	})
}

func apply(c *kernel.Context, conf Config, m *engine.Memory, records *committer.Memory) error {
	applied, operation, told := def.Applied.Bind(c), def.Operation.Bind(c), def.Committer.Bind(c)
	artifacts := composition.Key.Of(c).Artifacts()
	profile, catalog := launch.ProfileContextKey.Of(c), launch.CatalogKey.Of(c)
	k := committer.New(committer.Deps{Profile: profile, Catalog: catalog, Tell: func(ctx context.Context, s def.CommitterState) error {
		return emit(ctx, told, artifacts, s)
	}, Log: kernel.LoggerKey.Of(c).For(c)}, records)
	e := engine.New(engine.Deps{
		Profile: profile, Catalog: catalog, Loader: loader.Key.Of(c),
		Publish: func(ctx context.Context, a composition.Applied) error {
			return announce(ctx, applied, artifacts, a)
		},
		Progress: func(ctx context.Context, r def.Result) error {
			return emit(ctx, operation, artifacts, r)
		},
		Self:   id,
		Go:     func(label string, run func(context.Context) error) error { return engine.Track(c, label, run) },
		Refuse: k.Refuse, Hold: k.Hold, Record: k.Record, Loss: k.Loss, Act: k.Act,
	}, m, conf.Queue, conf.History)
	k.Mount(c)
	c.Go("reload", e.Run)
	return def.Key.Provide(c, served{e})
}

// emit dispatches a to every row, each once: kernel.Unscoped reaches no row under an
// installed artifact, whose context carries the loader's origin scope, so those rows are
// the second audience (ADR-064 decision 3). A listener's failure is contained and is no
// error here; an error means that the activation or ctx ended, for both dispatches alike.
func emit[A any](ctx context.Context, d kernel.EventDispatcher[A], artifacts kernel.Audience, a A) error {
	if err := d.Emit(ctx, kernel.Unscoped, a); err != nil {
		return err
	}
	return d.Emit(ctx, artifacts, a)
}

// hearing bounds how long the listeners of composition/applied keep the next generation waiting.
const hearing = 5 * time.Second

// announce is emit for composition/applied, whose listeners watch and hold nothing: each hears it at
// the same time, and one that waits for the end of ctx is skipped and logged after hearing, so it
// keeps the event from no other listener and the queue from no generation (07-c4-plugin-sdk.md
// section 3.4). reload/operation stays with emit: a generation waits for the work of the rows that
// hear it, and restart-policy keeps its ctx until the operation ends.
func announce[A any](ctx context.Context, d kernel.EventDispatcher[A], artifacts kernel.Audience, a A) error {
	for _, to := range []kernel.Audience{kernel.Unscoped, artifacts} {
		heard, cancel := context.WithTimeout(ctx, hearing)
		err := d.Parallel(heard, to, a)
		late := heard.Err() != nil && ctx.Err() == nil
		cancel()
		if err != nil && !late {
			return err
		}
	}
	return nil
}

// served is what the reload key serves: the methods of def.Reload and no other, so no
// consumer reaches the engine's loop by a type assertion (07-c4-plugin-sdk.md:516).
type served struct{ e *engine.Engine }

func (s served) Submit(ctx context.Context, op def.Op) (def.ID, error) { return s.e.Submit(ctx, op) }
func (s served) Result(id def.ID) (def.Result, bool)                   { return s.e.Result(id) }
func (s served) Await(ctx context.Context, id def.ID) (def.Result, error) {
	return s.e.Await(ctx, id)
}

func (s served) Drained(ctx context.Context) ([]launch.DrainedAnswer, error) {
	return s.e.Drained(ctx)
}

func (s served) Audit(ctx context.Context, r audit.Record) error { return s.e.Audit(ctx, r) }

func (s served) Judge(c *kernel.Context, name string, fn def.JudgeFunc) error {
	return s.e.Judge(c, name, fn)
}

// validate holds the bounds to at least 1.
func validate(conf *Config) error {
	if conf.Queue < 1 || conf.History < 1 {
		return errors.New("reload: queue and history must be at least 1")
	}
	return nil
}
