// SPDX-License-Identifier: Apache-2.0

// Package core is the durable leader behind plugins/durable: leader.go holds the
// activation and its leadership, expand.go what a mounted row adds, registry.go the tables
// of the ledger, settle.go the end of an operation, purge.go the reconcilers and the purge,
// external.go the steps that a plugin performs outside the platform, owned.go the namespaces that belong to a definition, and declarations.go what a manifest
// declares.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	driver "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops/durable"

// LeaderLockKey is the advisory lock key of the durable leader on platformSql.
const LeaderLockKey int64 = 0x64757261626c65

// The pauses of the leadership: between two tries of work that failed, doubled each time
// from the first to the last, and between two tries of a lock that another process holds,
// which is how long a standby may leave the site without a leader.
const (
	firstPause   = time.Second
	lastPause    = 30 * time.Second
	standbyPause = 5 * time.Second
)

// errLater ends the part of the work that somebody waits for: the loop goes on with it.
var errLater = errors.New("it takes longer than bootWait of the durable row, and the leader goes on with it")

// errYield ends a try of the loop or the first pass of a term that an operation, a purge or a
// row would wait for.
var errYield = errors.New("an operation or a purge came before it was made, and the leader goes on with it")

type activation struct {
	act       *kernel.Context
	prefix    string // of every role of the site
	log       *slog.Logger
	platform  sql.Platform
	migration driver.MigrationSQL
	modules   launch.ModuleTable
	schemas   launch.ModuleSchemas
	recheck   launch.AvailabilityRecheck
	mint      tenants.Mint
	comp      composition.Reader
	runs      metrics.Instrument // of migrations, by outcome (ADR-064 decision 18)
	memory    *Memory
	wait      time.Duration // how long the start of a row waits for a pass
	until     time.Time     // when that ends for the rows of this start
	wake      chan struct{} // a listener left work that has to be tried again
	hurry     atomic.Bool   // it was not tried yet, or not to its end
	terms     chan *term    // each one that watch ends with its lease

	mu       sync.Mutex
	now      *term // nil while this process does not lead
	kinds    map[sd.Kind]sd.Reconciler
	needed   map[sd.Kind]map[string]bool // the scopes of the rows seen mounted
	created  map[sd.Kind]map[string]bool
	createMu sync.Mutex
	trying   context.CancelCauseFunc       // ends the try of the loop, or the first pass of a term, that runs; nil without one
	at       composition.Row               // the row that the pass which runs is at
	met      map[launch.MountedModule]bool // the modules of the rows that a pass of this term was at
	yields   int                           // operations that begin or end and purges that wait for reconcile or have it: no try starts

	// reconcile holds one token, which serialises the expansion, the end of an operation and
	// a purge, and guards the rest. Unlike a mutex, a wait for it can end with a context.
	reconcile chan struct{}
	slowBy    time.Time                     // when that operation has no more time for the rows that it did not bring
	idle      string                        // why no term runs, for the rows that wait for one
	stuck     bool                          // and it is no other leader: the row of this one says so too
	unsettled bool                          // what is attached does not follow the committed generation yet
	expanded  map[unit]bool                 // what is made for the rows, by plugin and scope
	made      map[launch.MountedModule]bool // the modules of the rows that a pass came to the end of
	schemata  map[string]bool               // the plugins whose roles and schema are made
	faults    map[string]fault              // by row, why it waits
	op        *flight
}

// flight is the operation in flight. The activations of the row share it, since the
// operation may restart the row itself, as those of restart-policy do (ADR-059 decision 19).
type flight struct {
	mu        sync.Mutex
	operating bool                         // a reload is in flight, whose verdict waits for its rows
	open      bool                         // the same, or one ended with its candidate neither committed nor restored
	slow      map[string]bool              // the rows that were slow when it began, or for a leader that came later; nil when none runs
	declared  map[string]launch.ModuleInfo // what each row declared when it began, which an upgrade of the row changes; nil when none runs
	candidate map[string]bool              // the scopes that became active since it began, over its terms
	undone    map[string]bool              // those of candidates that were restored, until they are detached
}

// Flights holds a flight for each launcher run on one plugin value, by its Booted.
type Flights struct{ byRun sync.Map }

// term is one leadership: the lease, and the contexts of the work done under it, which carry
// the lease and end with it.
type term struct {
	lease sql.Lease
	ctx   context.Context // the one of the whole term

	mu    sync.Mutex
	over  bool
	works map[int]context.CancelFunc
	next  int
}

// within returns ctx with the lease, ended with the term as well, and the function that
// gives it back.
func (t *term) within(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(driver.WithLease(ctx, t.lease))
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over {
		cancel()
	}
	n := t.next
	t.next++
	t.works[n] = cancel
	return ctx, func() {
		cancel()
		t.mu.Lock()
		defer t.mu.Unlock()
		delete(t.works, n)
	}
}

func (t *term) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.over = true
	for _, cancel := range t.works {
		cancel()
	}
}

// unit is a plugin in one scope. The scope is the artifact whose group holds the row, and
// the plugin id otherwise (ADR-064 decision 26).
type unit struct {
	plugin, scope string
	kinds         [3]bool // kv, blob, secrets: an artifact of remote code may change them with no restart
}

// durableView is what one consumer of durable gets, with the module that resolved it.
type durableView struct {
	a      *activation
	entry  kernel.Entry
	origin string
}

var _ sd.Durable = durableView{}

func (v durableView) Declare(c *kernel.Context, kind sd.Kind, r sd.Reconciler) error {
	return v.a.declare(c, v.entry, v.origin, kind, r)
}

func (v durableView) Performed(ctx context.Context, op sd.Operation, names ...string) error {
	return v.a.performed(ctx, v.entry, v.origin, op, names)
}

// purgeView exposes only durable.Purge (no side door).
type purgeView struct{ a *activation }

var _ sd.Purge = purgeView{}

func (v purgeView) Purge(ctx context.Context, scope, tenant string) ([]sd.Dropped, error) {
	return v.a.Purge(ctx, scope, tenant)
}

func (v purgeView) Cleared(ctx context.Context, scope, tenant, by string, names ...string) error {
	return v.a.cleared(ctx, scope, tenant, by, names)
}

// Apply provides durable and durablePurge on c, which are available while this process
// leads. The first try to lead is part of it, with the rows that are made within wait: a
// process that finds the lock held stands by and is ACTIVE, and one that cannot reach the
// database fails until the process has booted, so that a boot that needs durable stops
// (ADR-064 decision 9, the note on leadership). After that it is ACTIVE and names itself
// among the rows that wait, by which reload fails an operation that took the leader away.
func Apply(c *kernel.Context, rolePrefix string, wait time.Duration, mem *Memory, flights *Flights) error {
	a := &activation{act: c, prefix: rolePrefix, log: kernel.LoggerKey.Of(c).For(c),
		platform: sql.PlatformKey.Of(c), migration: driver.MigrationKey.Of(c),
		modules: launch.ModuleTableKey.Of(c), schemas: launch.ModuleSchemasKey.Of(c), recheck: launch.AvailabilityRecheckKey.Of(c),
		mint: tenants.MintKey.Of(c), comp: composition.Key.Of(c), memory: mem,
		runs: metrics.For(c).Counter("aiops_durable_migration_total", "The runs of the migrations of a schema or of the namespace of a definition, by how they ended.", "outcome"),
		wait: wait, until: time.Now().Add(wait),
		wake: make(chan struct{}, 1), terms: make(chan *term), reconcile: make(chan struct{}, 1),
		kinds: map[sd.Kind]sd.Reconciler{}, idle: "durable: this process does not lead yet", stuck: true}
	booted := launch.ReadyKey.Of(c).Booted()
	op, _ := flights.byRun.LoadOrStore(booted, &flight{candidate: map[string]bool{}, undone: map[string]bool{}})
	a.op = op.(*flight)
	c.Defer("durable leadership", func(ctx context.Context) error {
		if t := a.stepDown(); t != nil {
			if err := t.lease.Release(ctx); err != nil && !errors.Is(err, kernel.ErrInactive) {
				return err
			}
		}
		return nil
	})
	c.Go("durable terms", func(ctx context.Context) error { a.watch(ctx); return nil })
	// Before the first term reads what is mounted, so that no row is missed in between.
	loader.EntryInit.On(c, kernel.DefaultStage, func(ctx context.Context, _ loader.EntryInitArgs) (any, error) {
		a.adopted(ctx)
		return nil, nil
	})
	reload.Operation.On(c, kernel.DefaultStage, func(ctx context.Context, op reload.Result) (any, error) {
		a.operation(ctx, op)
		return nil, nil
	})
	available := kernel.Available(func(*kernel.Context) bool { return a.leads() != nil })
	if err := sd.Key.ProvideFor(c, func(caller *kernel.Context) sd.Durable {
		entry, _ := kernel.EntryOf(caller)
		origin, _ := loader.OriginScope.From(caller)
		return durableView{a, entry, origin}
	}, available); err != nil {
		return err
	}
	// Not withheld without a term: a purge is refused then with the reason.
	if err := sd.PurgeKey.Provide(c, purgeView{a}); err != nil {
		return err
	}
	var late <-chan time.Time
	select {
	case <-booted:
		late = time.After(wait) // the database may be away and not say so
		a.must()
		a.tell() // before anybody judges a row that is ACTIVE by then
		a.unlock()
	default:
	}
	first := make(chan error, 1)
	c.Go("durable leadership", func(ctx context.Context) error { a.run(ctx, first); return nil })
	select {
	case err := <-first:
		if err == nil || errors.Is(err, sql.ErrLocked) {
			return nil
		}
		if late == nil {
			return fmt.Errorf("durable: %w", err)
		}
		a.log.Warn("durable: this process cannot lead yet", "error", err)
	case <-late:
		// The first pass of a term takes as long in an operation as the rows that it brought,
		// or until loadDeadline ends this start. Before the lock is held nothing has the token.
		if a.op.inFlight() && a.lock(c.Std()) == nil {
			a.unlock()
		}
	case <-c.Std().Done():
	}
	return c.Std().Err()
}

func (a *activation) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case a.reconcile <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *activation) unlock() { <-a.reconcile }

// must is lock for work that nobody can give up.
func (a *activation) must() { a.reconcile <- struct{}{} }

// leads returns the term of this process, nil once its lease has ended.
func (a *activation) leads() *term {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.now != nil {
		select {
		case <-a.now.lease.Done():
			return nil
		default:
		}
	}
	return a.now
}

func (a *activation) stepDown() *term {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.now
	if a.now = nil; t != nil {
		t.end()
	}
	return t
}

// lead begins a term: it takes the lock, reads the registry afresh, settles what is
// attached and makes what the mounted rows declare. What takes longer than its share of
// a.wait or fails is left to the loop: it holds up neither the keys nor the other rows. lead
// answers sql.ErrLocked while another process leads.
func (a *activation) lead(ctx context.Context) (err error) {
	start := time.Now()
	lease, err := a.platform.Lock(ctx, LeaderLockKey) // not under a.reconcile, which the loader waits for
	if err != nil {
		err = fmt.Errorf("leadership lock: %w", err)
		a.stand(err)
		return err
	}
	t := &term{lease: lease, works: map[int]context.CancelFunc{}}
	t.ctx, _ = t.within(ctx)
	select {
	case a.terms <- t:
	case <-ctx.Done():
	}
	defer func() {
		if err != nil {
			if t.ctx.Err() != nil && ctx.Err() == nil {
				err = fmt.Errorf("%w: the session of the leader ended: %w", kernel.ErrInactive, err)
			}
			t.end()
			_ = lease.Release(context.WithoutCancel(ctx))
			a.stand(err)
		}
	}()
	a.must()
	defer a.unlock()
	a.unsettled, a.slowBy = true, time.Time{}
	a.expanded, a.schemata, a.faults, a.made = map[unit]bool{}, map[string]bool{}, map[string]fault{}, map[launch.MountedModule]bool{}
	a.mu.Lock()
	a.needed, a.created, a.met = map[sd.Kind]map[string]bool{}, map[sd.Kind]map[string]bool{}, map[launch.MountedModule]bool{}
	a.mu.Unlock()
	if err := a.openRegistry(t.ctx); err != nil {
		return err
	}
	a.stuck = false
	a.tell()
	// The lock may have waited for the last migration of another leader, and leaves the rows
	// half of the time at least.
	by := start.Add(a.wait)
	if least := time.Now().Add(a.wait / 2); by.Before(least) {
		by = least
	}
	// interrupt ends the pass for whoever waits for the token now or later.
	pass, end := context.WithCancelCause(t.ctx)
	defer end(nil)
	a.mu.Lock()
	if a.trying = end; a.yields != 0 {
		end(errYield)
	}
	a.mu.Unlock()
	defer a.setTrying(nil)
	if a.op.inFlight() {
		by = time.Time{} // its verdict waits for the rows that it brings, to its end
	} else {
		var cancel context.CancelFunc
		pass, cancel = context.WithDeadlineCause(pass, by, errLater)
		defer cancel()
	}
	if err := errors.Join(a.settle(pass), a.expandMounted(pass, by)); t.ctx.Err() != nil || errors.Is(err, kernel.ErrInactive) {
		return fmt.Errorf("mounted rows: %w", errors.Join(err, t.ctx.Err()))
	} else if err != nil {
		a.unsettled = true
		a.log.Warn("durable: the registry does not follow the composition yet", "error", err)
	}
	a.mu.Lock()
	a.now = t
	a.mu.Unlock()
	a.idle = "durable: the session of the leader ended"
	a.tell()
	if a.left() && pass.Err() != nil {
		a.poke(true)
	}
	a.log.Info("durable: this process leads")
	return nil
}

// watch ends the context of each term with its lease: no statement of a leader waits longer
// for an answer than it leads.
func (a *activation) watch(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-a.terms:
			select {
			case <-t.lease.Done():
			case <-t.ctx.Done():
			}
			t.end()
		}
	}
}

// stand records why this process does not lead, for each row that needs a leader.
func (a *activation) stand(why error) {
	a.must()
	defer a.unlock()
	a.idle, a.stuck = "durable: this process does not lead: "+why.Error(), !errors.Is(why, sql.ErrLocked)
	if !a.stuck {
		a.idle = "durable: another process leads, and makes what the plugin declares"
	}
	a.tell()
}

// run holds the leadership until ctx ends, and gives first the outcome of its first try. It
// takes it again after it was lost, tries again what an outage left undone, and never fails
// the row: restart-policy gives up on a row that fails, and a database may be away for longer.
func (a *activation) run(ctx context.Context, first chan<- error) {
	err := a.lead(ctx)
	first <- err
	if err == nil {
		a.notify() // Apply may have returned without it
	}
	var due time.Time // of the next try, zero after each one; a wake may bring it forward and never puts it off
	for pause := firstPause; ctx.Err() == nil; {
		var lost <-chan struct{}
		var again <-chan time.Time
		a.mu.Lock()
		t := a.now // also one whose lease has ended, which is lost below
		a.mu.Unlock()
		if t == nil || a.pending() {
			next := time.Now().Add(pause)
			if t == nil && errors.Is(err, sql.ErrLocked) {
				next = time.Now().Add(standbyPause)
			}
			if due.IsZero() || next.Before(due) {
				due = next
			}
			again = time.After(time.Until(due))
		} else {
			due = time.Time{}
		}
		if t != nil {
			lost = t.lease.Done()
		}
		select {
		case <-ctx.Done():
		case <-lost:
			pause, due, err = firstPause, time.Time{}, errors.New("the session of the leader ended")
			a.log.Warn("durable: this process leads no more, and tries to lead again")
			a.stepDown()
			a.stand(err)
			a.notify()
		case <-a.wake:
			pause = firstPause
			if a.hurry.Swap(false) {
				a.try(ctx)
				due = time.Time{}
			}
		case <-again:
			pause, due = min(2*pause, lastPause), time.Time{}
			if t != nil {
				a.try(ctx)
				continue
			}
			if err = a.lead(ctx); err == nil {
				pause = firstPause
				a.notify()
			} else if !errors.Is(err, sql.ErrLocked) && ctx.Err() == nil {
				a.log.Warn("durable: this process cannot lead yet", "error", err)
			}
		}
	}
}

// notify has the kernel ask again whether durable is available.
func (a *activation) notify() {
	if err := a.recheck.Recheck(sd.Key); err != nil && !errors.Is(err, kernel.ErrInactive) {
		a.log.Error("durable: the consumers are not told of the leadership", "error", err)
	}
}

// adopted expands the rows for a listener of the loader. A reload waits for all of it, since
// its verdict does. Any other mount belongs to the start of a group, which has a deadline of
// its own: it waits as long as the start of this row may, and the loop does the rest. It
// waits for no row that has left the tree, as those of a candidate have when a rollback
// mounts a row. Outside an operation a row that no pass was at ends the try of the loop, whose
// next one comes to it first.
func (a *activation) adopted(ctx context.Context) {
	operating := a.op.inFlight()
	a.mu.Lock()
	at, end, leads, met := a.at, a.trying, a.now != nil, maps.Clone(a.met)
	a.mu.Unlock()
	rows, refs := a.comp.Mounted(composition.ScopeProcess), a.schemas.Mounted()
	late := leads && !operating && slices.ContainsFunc(rows, func(row composition.Row) bool {
		ref, ok := refs[row.ID]
		return ok && !met[ref]
	})
	if end != nil && at.ID != "" && (late || !holds(rows, at)) {
		end(errYield)
	}
	var by time.Time
	if !operating {
		by = a.until
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadlineCause(ctx, by, errLater)
		defer cancel()
	}
	a.heard(ctx, func(ctx context.Context) error { return a.expandMounted(ctx, by) })
}

// heard is follow for a listener, and has the loop try again soon what it left undone, and
// go on now with what it had no time for.
func (a *activation) heard(ctx context.Context, work func(context.Context) error) {
	if left, err := a.follow(ctx, work); left || err != nil {
		a.poke(ctx.Err() != nil)
	}
}

func (a *activation) poke(now bool) {
	if now {
		a.hurry.Store(true)
	}
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// follow runs work with the token of reconcile within the term of now, and does nothing
// without one but name the rows that wait. ctx ends the wait and the work as well. left says
// that time alone may mend what is left.
func (a *activation) follow(ctx context.Context, work func(context.Context) error) (left bool, err error) {
	if err := a.lock(ctx); err != nil {
		return true, err
	}
	defer a.unlock()
	return a.led(ctx, work)
}

// led is follow for who has the token.
func (a *activation) led(ctx context.Context, work func(context.Context) error) (left bool, err error) {
	t := a.leads()
	if t == nil {
		a.tell()
		return false, nil
	}
	ctx, stop := t.within(ctx)
	defer stop()
	if err = work(ctx); err != nil {
		a.unsettled = true
		a.log.Error("durable: the registry does not follow the composition yet", "error", err)
	}
	a.tell()
	return a.left(), err
}

// pending is left for the loop.
func (a *activation) pending() bool {
	a.must()
	defer a.unlock()
	return a.left()
}

func (a *activation) left() bool {
	for _, f := range a.faults {
		if f.Retry {
			return true
		}
	}
	return a.unsettled
}

// interrupt ends the try of the loop or the first pass of a term that runs, and has the loop
// start none until the function that it returns is called, once. The loop goes on then with
// what was left. An operation that has begun and a purge call it before they give back the
// token, since it ends the first pass of a term that begins before that call.
func (a *activation) interrupt() (resume func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.yields++
	if a.trying != nil {
		a.trying(errYield)
	}
	return func() {
		a.mu.Lock()
		a.yields--
		a.mu.Unlock()
		a.poke(false)
	}
}

// try is one try of the loop. An operation that begins ends it, and the loop starts another
// once that operation has been told which rows were slow before it. A purge ends it too.
func (a *activation) try(ctx context.Context) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a.mu.Lock()
	if a.yields != 0 {
		a.mu.Unlock()
		a.hurry.Store(true)
		return
	}
	a.trying = cancel
	a.mu.Unlock()
	defer a.setTrying(nil)
	_, _ = a.follow(ctx, func(ctx context.Context) error {
		err := a.retry(ctx)
		if errors.Is(context.Cause(ctx), errYield) {
			a.unsettled, err = true, nil
			a.hurry.Store(true)
		}
		return err
	})
}

func (a *activation) setTrying(end context.CancelCauseFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.trying = end
}

// retry tries again what failed for a reason that says nothing of the row. A refused row
// waits for the next change of the composition.
func (a *activation) retry(ctx context.Context) error {
	return errors.Join(a.settle(ctx), a.expand(ctx, time.Time{}, true))
}

// tell gives the launcher the reason of each row that waits: its fault, or without a term
// the reason that there is none, which is also that of this row when it could not lead.
func (a *activation) tell() {
	why := map[string]string{}
	if a.leads() != nil {
		for id, f := range a.faults {
			why[id] = "durable: " + f.Err.Error()
		}
	} else {
		for id, ref := range a.schemas.Mounted() {
			info, ok := a.modules.Lookup(ref.Entry, ref.Origin)
			if ok && info.ID == ID && a.stuck || ok && info.ID != ID && (len(info.Durable.Entries) != 0 || slices.Contains(info.Inject, driver.DriverKey.Name())) {
				why[id] = a.idle
			}
		}
	}
	if err := a.schemas.Waits(why); err != nil && !errors.Is(err, kernel.ErrInactive) {
		a.log.Error("durable: the launcher does not know why rows wait", "error", err)
	}
}
