// SPDX-License-Identifier: Apache-2.0

// Package jobstest is the test-distribution provider of jobs.Key. It keeps the jobs in
// memory and runs them with one worker, and takes part as every provider of a
// durable-class key does: it registers Drained() with the launcher and declares the
// reconciler of the job kinds. Its jobs are lost when it leaves. It is written apart from
// the fake of the definition, since the gate refuses every row of a binary that links a
// fake (ADR-060 decision 58).
package jobstest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const tick = 10 * time.Millisecond

// provide is the whole of the plugin over the jobs of s.
func provide(c *kernel.Context, s *store) error {
	w := &worker{s: s, c: c}
	modules := launch.ModuleTableKey.Of(c)
	if err := w.s.join(w); err != nil {
		return err
	}
	if err := jobs.Key.ProvideFor(c, func(caller *kernel.Context) jobs.Jobs {
		return &view{w: w, modules: modules, caller: caller}
	}); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, jobs.Key, w.s.drained); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(d *kernel.Context) error {
		return durable.Key.Of(d).Declare(d, durable.KindJobs, w.s.reconcile)
	})
	c.Go("jobs-test worker", func(std context.Context) error {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-std.Done():
				return nil
			case <-t.C:
				w.work(std)
			}
		}
	})
	return nil
}

type view struct {
	w       *worker
	modules launch.ModuleTable
	caller  *kernel.Context
}

var _ jobs.Jobs = (*view)(nil)

func (v *view) enter() (func(), error) {
	leave, ok := v.w.c.Enter()
	if !ok {
		return nil, fmt.Errorf("jobs-test after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// plugin returns the id of the calling plugin, and an error when it does not declare kind;
// "" asks for no kind.
func (v *view) plugin(kind string) (string, error) {
	entry, _ := kernel.EntryOf(v.caller)
	origin, _ := loader.OriginScope.From(v.caller)
	info, ok := v.modules.Lookup(entry, origin)
	if ok && (kind == "" || slices.ContainsFunc(info.Durable.Entries, func(e any) bool {
		m, _ := e.(map[string]any)
		if m["kind"] != "jobKind" || m["name"] != kind {
			return false
		}
		defer v.w.s.lock()()
		if v.w.s.classes == nil {
			v.w.s.classes = map[[2]string]string{}
		}
		v.w.s.classes[[2]string{info.ID, kind}], _ = m["class"].(string)
		return true
	})) {
		return info.ID, nil
	}
	return "", fmt.Errorf("%w: plugin %q, kind %q", jobs.ErrKindUndeclared, info.ID, kind)
}

// tenantOf returns the handle of ctx, or the zero one for a caller that injects platformSql.
func (v *view) tenantOf(ctx context.Context) (tenants.Handle, error) {
	h, err := handleOf(ctx)
	if errors.Is(err, jobs.ErrTenantRequired) {
		entry, _ := kernel.EntryOf(v.caller)
		origin, _ := loader.OriginScope.From(v.caller)
		if info, _ := v.modules.Lookup(entry, origin); slices.Contains(info.Inject, sql.PlatformKey.Name()) {
			return h, ctx.Err()
		}
	}
	return h, err
}

func (v *view) Limit(ctx context.Context, class durable.QueueClass, rate jobs.Rate) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	h, err := handleOf(ctx)
	if err != nil {
		return err
	}
	if err := jobs.CheckLimit(class, rate); err != nil {
		return err
	}
	defer v.w.s.lock()()
	if v.w.s.rates == nil {
		v.w.s.rates = map[limit]jobs.Rate{}
	}
	v.w.s.rates[limit{h.Tenant(), string(class)}] = rate
	return nil
}

func (v *view) Enqueue(ctx context.Context, j jobs.Job) (string, error) {
	leave, err := v.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	h, err := handleOf(ctx)
	if err != nil {
		return "", err
	}
	if err := j.Validate(); err != nil {
		return "", err
	}
	id, err := v.plugin(j.Kind)
	if err != nil {
		return "", err
	}
	s := v.w.s
	defer s.lock()()
	return s.insert(s.make(owner{id, h.Tenant()}, h, j)), nil
}

func (v *view) EnqueueTx(tx sql.Tx, j jobs.Job) (string, error) {
	leave, err := v.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if tx == nil {
		return "", fmt.Errorf("%w: EnqueueTx needs a transaction", jobs.ErrInvalidSpec)
	}
	h := tx.Tenant()
	if h.Tenant() == "" && !sql.OfPlatform(tx) {
		return "", fmt.Errorf("EnqueueTx in a transaction with no tenant: %w", jobs.ErrRule4)
	}
	if err := j.Validate(); err != nil {
		return "", err
	}
	id, err := v.plugin(j.Kind)
	if err != nil {
		return "", err
	}
	s := v.w.s
	defer s.lock()()
	made := s.make(owner{id, h.Tenant()}, h, j)
	w := s.writes(tx)
	for _, written := range [][]*job{s.jobs, w.made} {
		if o := made.holder(written); o != nil && !w.ended(o) {
			return o.ID, nil
		}
	}
	w.made = append(w.made, made)
	return made.ID, nil
}

func (v *view) Handle(c *kernel.Context, kind string, run jobs.Handler) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if kind == "" {
		return jobs.ErrKindRequired
	}
	if run == nil {
		return fmt.Errorf("%w: nil handler", jobs.ErrInvalidSpec)
	}
	id, err := v.plugin(kind)
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.caller)
	h := &handler{c: c, tree: tree.Tenant(), plugin: id, kind: kind, run: run}
	if err := add(c, v.w, "jobs:"+kind, &v.w.handlers, h, jobs.ErrKindTaken,
		func(o *handler) bool { return o.tree == h.tree && o.plugin == id && o.kind == kind }); err != nil {
		return err
	}
	c.Go("jobs-test attempts:"+kind, func(std context.Context) error {
		<-std.Done()
		v.w.end(h)
		return nil
	})
	return nil
}

func (v *view) Schedule(c *kernel.Context, ctx context.Context, s jobs.Schedule) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	h, err := v.tenantOf(ctx)
	if errors.Is(err, jobs.ErrTenantRequired) {
		return fmt.Errorf("a periodic schedule with no tenant: %w", jobs.ErrRule4)
	} else if err != nil {
		return err
	}
	cron, err := s.Parse()
	if err != nil {
		return err
	}
	id, err := v.plugin(s.Kind)
	if err != nil {
		return err
	}
	s.Payload = slices.Clone(s.Payload)
	sc := &schedule{Schedule: s, owner: owner{id, h.Tenant()}, handle: h, cron: cron, since: v.w.s.time()}
	return add(c, v.w, "jobs schedule "+s.ID, &v.w.schedules, sc, jobs.ErrScheduleTaken,
		func(o *schedule) bool { return o.owner == sc.owner && o.ID == s.ID })
}

// add keeps item in list as an effect of c, and refuses it with taken when same finds one.
func add[T any](c *kernel.Context, w *worker, label string, list *[]*T, item *T, taken error, same func(*T) bool) error {
	return c.Effect(label, func() (kernel.Disposer, error) {
		defer w.s.lock()()
		if slices.ContainsFunc(*list, same) {
			return nil, fmt.Errorf("%w: %s", taken, label)
		}
		*list = append(*list, item)
		return func(context.Context) error {
			defer w.s.lock()()
			*list = slices.DeleteFunc(*list, func(o *T) bool { return o == item })
			return nil
		}, nil
	})
}

// own runs fn on the caller's job id that is not final, with the store locked.
func (v *view) own(ctx context.Context, id string, fn func(*job) error) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	h, err := v.tenantOf(ctx)
	if err != nil {
		return err
	}
	plugin, err := v.plugin("")
	if err != nil {
		return err
	}
	defer v.w.s.lock()()
	j, err := v.w.s.find(owner{plugin, h.Tenant()}, id, v.w.s.jobs)
	if err != nil {
		return err
	}
	return fn(j)
}

func (v *view) Cancel(ctx context.Context, id string) error {
	return v.own(ctx, id, v.w.s.cancel)
}

func (v *view) CancelTx(tx sql.Tx, id string) error {
	if tx == nil {
		return fmt.Errorf("%w: CancelTx needs a transaction", jobs.ErrInvalidSpec)
	}
	if tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx) {
		return fmt.Errorf("CancelTx in a transaction with no tenant: %w", jobs.ErrRule4)
	}
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	plugin, err := v.plugin("")
	if err != nil {
		return err
	}
	s := v.w.s
	defer s.lock()()
	w := s.writes(tx)
	j, err := s.find(owner{plugin, tx.Tenant().Tenant()}, id, s.jobs, w.made)
	if err != nil || w.ended(j) {
		return fmt.Errorf("%w: %s", jobs.ErrNotFound, id)
	}
	w.ends = append(w.ends, j)
	return nil
}

func (v *view) Snooze(ctx context.Context, id string, until time.Time) error {
	return v.own(ctx, id, func(j *job) error {
		switch {
		case j.state != running:
			j.RunAt = until
		case j.by != v.w:
			return fmt.Errorf("%w: %s", jobs.ErrRunning, id)
		default:
			j.snoozed = &until
		}
		return nil
	})
}

func (v *view) Leader(ctx context.Context) (bool, error) {
	leave, err := v.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	defer v.w.s.lock()()
	return len(v.w.s.workers) > 0 && v.w.s.workers[0] == v.w, ctx.Err()
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.w.s.drained(ctx) }
