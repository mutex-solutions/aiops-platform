// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the jobs definition, with a manual clock
// (07-c4-plugin-sdk.md:1458; ADR-064 decision 11). It keeps the rules a consumer can
// see: a job of EnqueueTx exists from the commit of its transaction, attempts back off
// and end discarded, a job of an unowned kind snoozes, and each kind, unique key and
// schedule belongs to one plugin. It imports the standard library, sdk/kernel and
// sdk/def.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	defaultAttempts = 25
	unownedSnooze   = 2 * time.Second // of a job that no live handler owns
	retention       = 24 * time.Hour  // of a final job
)

// State is where a job is. The last three are final.
type State string

const (
	Waiting   State = "waiting"
	Running   State = "running"
	Completed State = "completed"
	Cancelled State = "cancelled"
	Discarded State = "discarded"
)

func (s State) final() bool { return s != Waiting && s != Running }

// Held is one job that the fake holds. Attempts counts the attempts that count.
type Held struct {
	Job      jobs.Job
	Plugin   string // the plugin that wrote it
	Tenant   string
	State    State
	Attempts int
}

type record struct {
	Held
	handle  tenants.Handle
	seq     int
	fetches int
	ended   time.Time // of a final job

	// Of a running attempt.
	by        *process
	stop      context.CancelFunc
	cancelled bool
	snoozed   *time.Time
}

type staged struct {
	tx sql.Tx
	r  *record
}

type kindOf struct{ plugin, kind string }

type limitKey struct {
	tenant string
	class  durable.QueueClass
}

type bucketKey struct {
	tenant string
	kindOf
}

// owned is a kind in the tree of a tenant, "" for the rows of the process.
type owned struct {
	tree string
	kindOf
}

type registration struct {
	c  *kernel.Context
	fn jobs.Handler
}

type scheduleKey struct{ tenant, plugin, id string }

type schedule struct {
	key    scheduleKey
	handle tenants.Handle
	spec   jobs.Schedule
	cron   jobs.Cron
	since  time.Time // the registration, and then the last minute that gave a run
}

// process is one activation of a provider over the store: its handlers and schedules, as
// one process of a site holds them.
type process struct {
	c         *kernel.Context
	handlers  map[owned]registration
	schedules []*schedule
}

// handler is what p has for the jobs of the tenant: that in its tree, or that of the process.
func (p *process) handler(tenant string, k kindOf) (r registration, ok bool) {
	if r, ok = p.handlers[owned{tenant, k}]; !ok {
		r, ok = p.handlers[owned{"", k}]
	}
	return r, ok
}

// Fake is the store. Its methods are the test's; a plugin sees jobs.Jobs alone.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	clock   func() time.Time
	skew    time.Duration
	modules launch.ModuleTable
	entries map[kernel.Entry]string
	seq     int
	jobs    map[string]*record
	staged  []staged                      // the jobs that an open transaction enqueued
	ending  []staged                      // and those that waited and that it cancelled
	classes map[kindOf]durable.QueueClass // of the kinds that a module table declared
	rates   map[limitKey]jobs.Rate
	buckets map[bucketKey]*jobs.Bucket
	procs   []*process // the first one leads
	led     time.Time  // since when
}

// lock locks f and returns what unlocks it.
func (f *Fake) lock() func() { f.mu.Lock(); return f.mu.Unlock }

// New returns the fake and the plugin that provides jobs.Key. Its clock stands still but
// for Advance.
func New() (*Fake, kernel.Plugin) {
	start := time.Now()
	return NewWith(func() time.Time { return start })
}

// NewWith is New on the clock now, to which Advance adds.
func NewWith(now func() time.Time) (*Fake, kernel.Plugin) {
	f := &Fake{clock: now, entries: map[kernel.Entry]string{}, jobs: map[string]*record{},
		classes: map[kindOf]durable.QueueClass{}, rates: map[limitKey]jobs.Rate{}, buckets: map[bucketKey]*jobs.Bucket{}}
	return f, f.Provider("aiops/jobs-fake")
}

// Provider returns one more plugin that provides jobs.Key over the store of f, which
// stands for a second process of the site when it is mounted on a second root.
func (f *Fake) Provider(id string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Provides: []kernel.AnyKey{jobs.Key},
		Apply: func(c *kernel.Context, _ any) error { return f.serve(c) }})
}

func (f *Fake) serve(c *kernel.Context) error {
	p := &process{c: c, handlers: map[owned]registration{}}
	if err := c.Effect("jobs process", func() (kernel.Disposer, error) {
		defer f.lock()()
		if len(f.procs) == 0 {
			f.led = f.now()
		}
		f.procs = append(f.procs, p)
		return func(context.Context) error {
			defer f.lock()()
			if f.procs[0] == p {
				f.led = f.now() // of the next one
			}
			f.procs = slices.DeleteFunc(f.procs, func(q *process) bool { return q == p })
			return nil
		}, nil
	}); err != nil {
		return err
	}
	return jobs.Key.ProvideFor(c, func(caller *kernel.Context) jobs.Jobs { return &view{f: f, p: p, caller: caller} })
}

// Modules sets the module table in which a caller's plugin and its declared kinds are
// looked up. Without one a caller is known by its entry and declares every kind, so that
// a plugin under test needs no table.
func (f *Fake) Modules(t launch.ModuleTable) {
	defer f.lock()()
	f.modules = t
}

// now is the clock of f, which the caller has locked.
func (f *Fake) now() time.Time { return f.clock().Add(f.skew) }

// Now is the clock of the fake.
func (f *Fake) Now() time.Time {
	defer f.lock()()
	return f.now()
}

// Advance moves the clock by d and runs nothing: RunDue does.
func (f *Fake) Advance(d time.Duration) {
	defer f.lock()()
	f.skew += d
}

// Held lists the jobs that the fake holds, in enqueue order.
func (f *Fake) Held() []Held {
	defer f.lock()()
	var all []*record
	for id, r := range f.jobs {
		if id == r.Job.ID { // and not the second name of a job, which insert gives
			all = append(all, r)
		}
	}
	slices.SortFunc(all, func(a, b *record) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]Held, len(all))
	for i, r := range all {
		out[i] = r.Held
		out[i].Job.Payload = slices.Clone(r.Job.Payload)
	}
	return out
}

// Inventory lists the handlers and the schedules that callers have registered, sorted.
func (f *Fake) Inventory() []string {
	defer f.lock()()
	var out []string
	for _, p := range f.procs {
		for k := range p.handlers {
			out = append(out, "handler "+k.kind)
		}
		for _, s := range p.schedules {
			out = append(out, "schedule "+s.key.id)
		}
	}
	slices.Sort(out)
	return out
}

// Rate is the Limit of a tenant for a queue class, jobs.DefaultRate without one.
func (f *Fake) Rate(tenant string, class durable.QueueClass) jobs.Rate {
	defer f.lock()()
	return f.rate(tenant, class)
}

func (f *Fake) rate(tenant string, class durable.QueueClass) jobs.Rate {
	if r, ok := f.rates[limitKey{tenant, class}]; ok {
		return r
	}
	return jobs.DefaultRate
}

// Drained is what a provider registers with the launcher: true when no job is held.
func (f *Fake) Drained(ctx context.Context) (bool, error) {
	defer f.lock()()
	return len(f.jobs) == 0, ctx.Err()
}

// Reconcile is the durable.Reconciler of the job kinds. A purge drops every job of the
// plugin scope and of the tenant of ctx, those of the platform under its reserved id; a
// running one loses its context.
func (f *Fake) Reconcile(ctx context.Context, op durable.Operation, scope string) error {
	switch op {
	case durable.OpCreate:
		return ctx.Err() // a kind needs nothing before its first job
	case durable.OpPurge:
	default:
		return fmt.Errorf("jobs fake: unknown operation %q", op)
	}
	h, err := handleOf(ctx)
	if err != nil {
		return err
	}
	defer f.lock()()
	for id, r := range f.jobs {
		if r.Plugin == scope && cmp.Or(r.Tenant, tenants.Platform) == h.Tenant() {
			if r.State == Running {
				r.stop()
			}
			delete(f.jobs, id)
		}
	}
	return ctx.Err()
}

func handleOf(ctx context.Context) (tenants.Handle, error) {
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() == "" {
		return h, jobs.ErrTenantRequired
	}
	return h, ctx.Err()
}

// RunDue makes the runs of the schedules that are due and runs each due job once, one at
// a time, by priority, time and enqueue order, on the calling goroutine. It returns how
// many attempts ran. Two calls at once are two workers.
func (f *Fake) RunDue(ctx context.Context) (int, error) { return f.runDue(ctx, "") }

// Drive runs each registered handler once under ctx, on a job of its kind that it drops
// afterwards, and then, for a second at most, the due jobs of that tenant, which those
// handlers left. What a handler answers is its own matter.
func (f *Fake) Drive(ctx context.Context) error {
	h, _ := tenants.FromContext(ctx)
	type handler struct {
		p *process
		k kindOf
	}
	var all []handler
	unlock := f.lock()
	for _, p := range f.procs {
		for k := range p.handlers {
			if k.tree == "" || k.tree == h.Tenant() {
				all = append(all, handler{p, k.kindOf})
			}
		}
	}
	unlock()
	slices.SortStableFunc(all, func(a, b handler) int { return cmp.Compare(a.k.kind, b.k.kind) })
	var errs []error
	for _, a := range all {
		within, cancel := calllog.Entry(ctx)
		unlock := f.lock()
		r := f.record(a.k.plugin, h, jobs.Job{Kind: a.k.kind, Payload: []byte(calllog.Text(ctx))})
		f.insert(r)
		run := f.claim(within, a.p, r)
		unlock()
		if run != nil {
			run()
		} else {
			errs = append(errs, fmt.Errorf("the handler of %q was not called: %w", a.k.kind, kernel.ErrInactive))
		}
		cancel()
		unlock = f.lock()
		delete(f.jobs, r.Job.ID)
		unlock()
	}
	within, cancel := calllog.Entry(ctx)
	defer cancel()
	_, _ = f.runDue(within, h.Tenant())
	return errors.Join(errs...)
}

// runDue is RunDue for the jobs of one tenant, or of each with "".
func (f *Fake) runDue(ctx context.Context, tenant string) (int, error) {
	seen := map[*record]bool{}
	for ran := 0; ; ran++ {
		if err := ctx.Err(); err != nil {
			return ran, err
		}
		run, err := f.next(ctx, tenant, seen)
		if run == nil || err != nil {
			return ran, err
		}
		run()
	}
}

// next claims the first due job that finds its handler and returns its attempt, nil when
// none is left. seen holds the jobs that this RunDue has fetched.
func (f *Fake) next(ctx context.Context, tenant string, seen map[*record]bool) (func(), error) {
	defer f.lock()()
	if len(f.procs) == 0 {
		return nil, fmt.Errorf("jobs fake: no provider is active: %w", kernel.ErrInactive)
	}
	now := f.now()
	for id, r := range f.jobs {
		if r.State.final() && now.Sub(r.ended) >= retention {
			delete(f.jobs, id)
		}
	}
	f.schedule(now)
	for {
		r := f.due(now, tenant, seen)
		if r == nil {
			return nil, nil
		}
		seen[r] = true
		p := f.procs[r.fetches%len(f.procs)] // the processes take turns, as replicas do
		k := kindOf{r.Plugin, r.Job.Kind}
		_, handled := p.handler(r.Tenant, k)
		if rate := f.rate(r.Tenant, f.classes[k]); handled && rate >= 0 && r.Tenant != "" {
			b := f.buckets[bucketKey{r.Tenant, k}]
			if b == nil {
				b = &jobs.Bucket{}
				f.buckets[bucketKey{r.Tenant, k}] = b
			}
			if wait := b.Take(rate, now); wait > 0 {
				r.Job.RunAt = now.Add(wait)
				continue
			}
		}
		r.fetches++
		if run := f.claim(ctx, p, r); run != nil {
			return run, nil
		}
		r.Job.RunAt = now.Add(unownedSnooze)
	}
}

// schedule inserts the runs of the leader's schedules up to now, one for each minute.
func (f *Fake) schedule(now time.Time) {
	for _, s := range f.procs[0].schedules {
		from := s.since
		if f.led.After(from) {
			from = f.led
		}
		for at := s.cron.Next(from); !at.After(now); at = s.cron.Next(at) {
			s.since = at
			f.insert(f.record(s.key.plugin, s.handle, jobs.Job{Kind: s.spec.Kind, Payload: s.spec.Payload, RunAt: at}))
		}
	}
}

// due returns the first waiting job whose time has come.
// ponytail: a scan of every job for each fetch; an index if a test holds thousands.
func (f *Fake) due(now time.Time, tenant string, seen map[*record]bool) *record {
	var first *record
	for _, r := range f.jobs {
		if r.State != Waiting || r.Job.RunAt.After(now) || seen[r] || tenant != "" && r.Tenant != tenant ||
			slices.ContainsFunc(f.ending, func(s staged) bool { return s.r == r }) {
			continue
		}
		if first == nil || cmp.Or(cmp.Compare(first.Job.Priority, r.Job.Priority),
			r.Job.RunAt.Compare(first.Job.RunAt), cmp.Compare(r.seq, first.seq)) < 0 {
			first = r
		}
	}
	return first
}

// claim marks r as running in p and returns its attempt, or nil when p has no live
// handler of its kind. The attempt holds a lease on the provider and one on the
// registrant until its result is stored, so the release of either waits for it.
func (f *Fake) claim(ctx context.Context, p *process, r *record) func() {
	reg, ok := p.handler(r.Tenant, kindOf{r.Plugin, r.Job.Kind})
	if !ok {
		return nil
	}
	leaveProvider, ok := p.c.Enter()
	if !ok {
		return nil
	}
	leaveRegistrant, ok := reg.c.Enter()
	if !ok {
		leaveProvider()
		return nil
	}
	hctx, stop := context.WithCancel(tenants.With(ctx, r.handle))
	r.State, r.by, r.stop, r.cancelled, r.snoozed = Running, p, stop, false, nil
	job := r.Job
	job.Payload = slices.Clone(job.Payload)
	return func() {
		defer leaveProvider()
		defer leaveRegistrant()
		defer stop()
		defer context.AfterFunc(p.c.Std(), stop)()
		defer context.AfterFunc(reg.c.Std(), stop)()
		err := errors.New("jobs fake: the handler did not return")
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("jobs fake: the handler panicked: %v", v)
			}
			revoked := ctx.Err() != nil || p.c.Std().Err() != nil || reg.c.Std().Err() != nil
			f.settle(r, err, revoked)
		}()
		err = reg.fn(hctx, job)
	}
}

// settle stores the result of an attempt. A record that was purged meanwhile is in no
// map, and what is stored in it is lost with it.
func (f *Fake) settle(r *record, err error, revoked bool) {
	defer f.lock()()
	now := f.now()
	end := func(s State) { r.State, r.ended = s, now }
	again := func(at time.Time) { r.State, r.Job.RunAt = Waiting, at }
	after, snoozed := jobs.Snoozed(err)
	switch {
	case r.cancelled && (err != nil || r.snoozed != nil):
		end(Cancelled)
	case r.snoozed != nil:
		again(*r.snoozed)
	case snoozed:
		again(now.Add(after))
	case err == nil:
		r.Attempts++
		end(Completed)
	case revoked:
		again(now)
	default:
		if r.Attempts++; r.Attempts >= r.Job.MaxAttempts {
			end(Discarded)
			return
		}
		n := time.Duration(r.Attempts) // the backoff is at most a day
		again(now.Add(min(n*n*n*n, 86400) * time.Second))
	}
}

// record makes the record of a new job.
func (f *Fake) record(plugin string, h tenants.Handle, j jobs.Job) *record {
	f.seq++
	j.ID, j.Payload = fmt.Sprintf("job-%d", f.seq), slices.Clone(j.Payload)
	if j.RunAt.IsZero() {
		j.RunAt = f.now()
	}
	if j.MaxAttempts == 0 {
		j.MaxAttempts = defaultAttempts
	}
	return &record{Held: Held{Job: j, Plugin: plugin, Tenant: h.Tenant(), State: Waiting}, handle: h, seq: f.seq}
}

func (r *record) sameKey(o *record) bool {
	return r.Job.Unique != "" && r.Job.Unique == o.Job.Unique && r.Job.Kind == o.Job.Kind && r.Plugin == o.Plugin && r.Tenant == o.Tenant
}

// insert stores r and returns its id, or the id of the job that is not final and has its
// unique key. A database makes the second of two open transactions with one key wait for
// the first; here both get an id, and at the second commit both ids name the first job.
func (f *Fake) insert(r *record) string {
	id := r.Job.ID
	if o := f.holder(r); o != nil && !r.State.final() { // its own transaction may have cancelled r
		r = o
	}
	f.jobs[id] = r
	return r.Job.ID
}

// holder returns the stored job that is not final and has the unique key of r.
func (f *Fake) holder(r *record) *record {
	for _, o := range f.jobs {
		if r.sameKey(o) && !o.State.final() {
			return o
		}
	}
	return nil
}

type view struct {
	f      *Fake
	p      *process
	caller *kernel.Context
}

var _ jobs.Jobs = (*view)(nil)

func (v *view) enter() (func(), error) {
	leave, ok := v.p.c.Enter()
	if !ok {
		return nil, fmt.Errorf("jobs fake after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// plugin returns the id of the calling plugin, and an error when kind is not "" and the
// plugin does not declare it.
func (v *view) plugin(kind string) (string, error) {
	entry, _ := kernel.EntryOf(v.caller)
	v.f.mu.Lock()
	table, id := v.f.modules, v.f.entries[entry]
	if id == "" {
		id = fmt.Sprintf("caller-%d", len(v.f.entries)+1)
		v.f.entries[entry] = id
	}
	v.f.mu.Unlock()
	if table == nil {
		return id, nil
	}
	origin, _ := loader.OriginScope.From(v.caller)
	info, ok := table.Lookup(entry, origin)
	if !ok {
		return "", fmt.Errorf("%w: the caller is not in the module table", jobs.ErrKindUndeclared)
	}
	for _, e := range info.Durable.Entries {
		if m, _ := e.(map[string]any); m["kind"] == "jobKind" && m["name"] == kind {
			class, _ := m["class"].(string)
			defer v.f.lock()()
			v.f.classes[kindOf{info.ID, kind}] = durable.QueueClass(class)
			return info.ID, nil
		}
	}
	if kind != "" {
		return "", fmt.Errorf("%w: %s declares no kind %q", jobs.ErrKindUndeclared, info.ID, kind)
	}
	return info.ID, nil
}

// tenantOf returns the handle of ctx, or the zero one for a caller that injects platformSql:
// its work with no handle is the platform's.
func (v *view) tenantOf(ctx context.Context) (tenants.Handle, error) {
	h, err := handleOf(ctx)
	if errors.Is(err, jobs.ErrTenantRequired) && v.platform() {
		return h, ctx.Err()
	}
	return h, err
}

func (v *view) platform() (injects bool) {
	v.f.mu.Lock()
	table := v.f.modules
	v.f.mu.Unlock()
	if table != nil {
		entry, _ := kernel.EntryOf(v.caller)
		origin, _ := loader.OriginScope.From(v.caller)
		info, _ := table.Lookup(entry, origin)
		return slices.Contains(info.Inject, sql.PlatformKey.Name())
	}
	defer func() { injects = recover() == nil }() // the kernel panics for a key that the caller does not declare
	sql.PlatformKey.Of(v.caller)
	return true
}

// admit checks an enqueue and returns the id of the calling plugin.
func (v *view) admit(job jobs.Job) (string, error) {
	if err := job.Validate(); err != nil {
		return "", err
	}
	return v.plugin(job.Kind)
}

func (v *view) Enqueue(ctx context.Context, job jobs.Job) (string, error) {
	v.f.Add(ctx, "Enqueue", job.Payload)
	leave, err := v.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	h, err := handleOf(ctx)
	if err != nil {
		return "", err
	}
	plugin, err := v.admit(job)
	if err != nil {
		return "", err
	}
	defer v.f.lock()()
	return v.f.insert(v.f.record(plugin, h, job)), nil
}

func (v *view) EnqueueTx(tx sql.Tx, job jobs.Job) (string, error) {
	leave, err := v.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if tx == nil {
		return "", fmt.Errorf("%w: EnqueueTx needs a transaction", jobs.ErrInvalidSpec)
	}
	h := tx.Tenant()
	if !sql.OfPlatform(tx) { // the platform has no tenant to record
		v.f.AddFor(h, "EnqueueTx", job.Payload)
		if h.Tenant() == "" {
			return "", fmt.Errorf("EnqueueTx in a transaction with no tenant: %w", jobs.ErrRule4)
		}
	}
	plugin, err := v.admit(job)
	if err != nil {
		return "", err
	}
	f := v.f
	defer f.lock()()
	r := f.record(plugin, h, job)
	for _, s := range f.staged {
		if s.tx == tx && r.sameKey(s.r) && !s.r.State.final() {
			return s.r.Job.ID, nil
		}
	}
	if o := f.holder(r); o != nil && !slices.Contains(f.ending, staged{tx, o}) {
		return o.Job.ID, nil
	}
	f.stage(&f.staged, tx, r, func() { f.insert(r) })
	return r.Job.ID, nil
}

// stage keeps r in list while tx is open, and runs commit, with f locked, when tx commits.
func (f *Fake) stage(list *[]staged, tx sql.Tx, r *record, commit func()) {
	*list = append(*list, staged{tx, r})
	drop := func() {
		*list = slices.DeleteFunc(*list, func(s staged) bool { return s == staged{tx, r} })
	}
	tx.AfterCommit(func() {
		defer f.lock()()
		drop()
		commit()
	})
	tx.OnRollback(func() {
		defer f.lock()()
		drop()
	})
}

func (v *view) Handle(c *kernel.Context, kind string, h jobs.Handler) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if kind == "" {
		return jobs.ErrKindRequired
	}
	if h == nil {
		return fmt.Errorf("%w: nil handler", jobs.ErrInvalidSpec)
	}
	plugin, err := v.plugin(kind)
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.caller)
	k := owned{tree.Tenant(), kindOf{plugin, kind}}
	return c.Effect("jobs:"+kind, func() (kernel.Disposer, error) {
		defer v.f.lock()()
		if _, taken := v.p.handlers[k]; taken {
			return nil, fmt.Errorf("%w: %s", jobs.ErrKindTaken, kind)
		}
		v.p.handlers[k] = registration{c, h}
		return func(context.Context) error {
			defer v.f.lock()()
			delete(v.p.handlers, k)
			return nil
		}, nil
	})
}

func (v *view) Schedule(c *kernel.Context, ctx context.Context, s jobs.Schedule) error {
	v.record(ctx, "Schedule", s.Payload)
	h, err := v.tenantOf(ctx)
	leave, gone := v.enter()
	if gone != nil {
		return gone
	}
	defer leave()
	if errors.Is(err, jobs.ErrTenantRequired) {
		return fmt.Errorf("a periodic schedule with no tenant: %w", jobs.ErrRule4)
	} else if err != nil {
		return err
	}
	cron, err := s.Parse()
	if err != nil {
		return err
	}
	plugin, err := v.plugin(s.Kind)
	if err != nil {
		return err
	}
	s.Payload = slices.Clone(s.Payload)
	reg := &schedule{key: scheduleKey{h.Tenant(), plugin, s.ID}, handle: h, spec: s, cron: cron}
	return c.Effect("jobs schedule "+s.ID, func() (kernel.Disposer, error) {
		defer v.f.lock()()
		if slices.ContainsFunc(v.p.schedules, func(o *schedule) bool { return o.key == reg.key }) {
			return nil, fmt.Errorf("%w: %s", jobs.ErrScheduleTaken, s.ID)
		}
		reg.since = v.f.now()
		v.p.schedules = append(v.p.schedules, reg)
		return func(context.Context) error {
			defer v.f.lock()()
			v.p.schedules = slices.DeleteFunc(v.p.schedules, func(o *schedule) bool { return o == reg })
			return nil
		}, nil
	})
}

// record keeps the call, but one that the platform makes for itself, also as its row leaves.
func (v *view) record(ctx context.Context, method string, data ...[]byte) {
	if h, err := v.tenantOf(ctx); h.Tenant() != "" || errors.Is(err, jobs.ErrTenantRequired) {
		v.f.Add(ctx, method, data...)
	}
}

// own runs fn on the caller's job id that is not final, with f locked.
func (v *view) own(ctx context.Context, id string, fn func(*record) error) error {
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
	defer v.f.lock()()
	r, err := v.find(plugin, h.Tenant(), id)
	if err != nil {
		return err
	}
	return fn(r)
}

func (v *view) Limit(ctx context.Context, class durable.QueueClass, rate jobs.Rate) error {
	v.f.Add(ctx, "Limit")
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
	defer v.f.lock()()
	if v.f.rates[limitKey{h.Tenant(), class}] = rate; rate == jobs.DefaultRate {
		delete(v.f.rates, limitKey{h.Tenant(), class})
	}
	return nil
}

// find returns the job id of a plugin and a tenant that is not final. f is locked.
func (v *view) find(plugin, tenant, id string) (*record, error) {
	r := v.f.jobs[id]
	if r == nil || r.State.final() || r.Plugin != plugin || r.Tenant != tenant {
		return nil, fmt.Errorf("%w: %s", jobs.ErrNotFound, id)
	}
	return r, nil
}

func (v *view) Cancel(ctx context.Context, id string) error {
	v.record(ctx, "Cancel")
	return v.own(ctx, id, v.cancel)
}

func (v *view) cancel(r *record) error {
	if r.State == Running {
		r.cancelled = true
		r.stop()
		return nil
	}
	r.State, r.ended = Cancelled, v.f.now()
	return nil
}

func (v *view) CancelTx(tx sql.Tx, id string) error {
	if tx == nil {
		return fmt.Errorf("%w: CancelTx needs a transaction", jobs.ErrInvalidSpec)
	}
	if h := tx.Tenant(); !sql.OfPlatform(tx) { // the platform has no tenant to record
		v.f.AddFor(h, "CancelTx")
		if h.Tenant() == "" {
			return fmt.Errorf("CancelTx in a transaction with no tenant: %w", jobs.ErrRule4)
		}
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
	f := v.f
	defer f.lock()()
	for _, s := range f.staged {
		if s.tx == tx && s.r.Job.ID == id && s.r.Plugin == plugin && !s.r.State.final() {
			return v.cancel(s.r)
		}
	}
	r, err := v.find(plugin, tx.Tenant().Tenant(), id)
	if err != nil {
		return err
	}
	if slices.Contains(f.ending, staged{tx, r}) {
		return fmt.Errorf("%w: %s", jobs.ErrNotFound, id)
	}
	end := func() {
		if !r.State.final() { // it may have ended meanwhile
			_ = v.cancel(r)
		}
	}
	if r.State == Running {
		tx.AfterCommit(func() { defer f.lock()(); end() })
		return nil
	}
	f.stage(&f.ending, tx, r, end)
	return nil
}

func (v *view) Snooze(ctx context.Context, id string, until time.Time) error {
	v.record(ctx, "Snooze")
	return v.own(ctx, id, func(r *record) error {
		switch {
		case r.State != Running:
			r.Job.RunAt = until
		case r.by != v.p:
			return fmt.Errorf("%w: %s", jobs.ErrRunning, id)
		default:
			r.snoozed = &until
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
	defer v.f.lock()()
	return len(v.f.procs) > 0 && v.f.procs[0] == v.p, ctx.Err()
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.f.Drained(ctx) }
