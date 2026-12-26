// SPDX-License-Identifier: Apache-2.0

// Package limiter is the provider of the limiter definition (03-c3-kernel.md:108 and §8.2;
// ADR-064 decision 15). A lease is a row of the schema limiter, taken with the guarded update
// of decision 20, so no two callers of any replica take the last unit. The row says until
// when it lives, and the replica that granted it renews it, so the lease of a process that was
// killed is given back. The buckets of a rate are in the memory of the replica.
//
// An amount that stays charged though nobody said what of it was used is on the audit chain of
// the tenant, in the commit that ends its lease.
package limiter

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/limiter/internal/bucket"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/limiter"

// Config is the row config.
type Config struct {
	// Replicas is how many processes serve the same rates: each serves that part of a rate.
	// ponytail: an operator value until composer reports the replicas at S4b.
	Replicas int64 `json:"replicas" default:"1"`
	// Term is how long a lease outlives a process that was killed. A replica renews its
	// leases every third of it, so the clocks of two replicas may differ by less than two
	// thirds.
	Term time.Duration `json:"term" default:"1m"`
}

// minTerm keeps the renewals a second apart.
const minTerm = 3 * time.Second

// migration is version 1 of the schema limiter. ceiling is the bound of a give-back, which
// always holds, so a release is accepted after the limit was lowered.
// ponytail: a name keeps its row of tenant_lease for good, so a daily budget adds one a day
// for each tenant; a sweep under the maintenance role when that count matters.
const migration = `CREATE TABLE tenant_lease (
	tenant_id text NOT NULL,
	name text NOT NULL,
	held bigint NOT NULL DEFAULT 0 CHECK (held >= 0),
	bound bigint NOT NULL CHECK (bound >= 0),
	ceiling bigint NOT NULL DEFAULT 9223372036854775807,
	PRIMARY KEY (tenant_id, name)
);
CREATE TABLE lease_holder (
	tenant_id text NOT NULL,
	id text NOT NULL,
	name text NOT NULL,
	amount bigint NOT NULL CHECK (amount > 0),
	keep boolean NOT NULL,
	expires_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX lease_holder_expiry ON lease_holder (tenant_id, name, expires_at);`

type (
	none  struct{}
	bound struct {
		Name  string `sql:"name"`
		Bound int64  `sql:"bound"`
	}
	charge struct {
		Name string `sql:"name"`
		Held int64  `sql:"held"`
	}
	holder struct {
		ID        string    `sql:"id"`
		Name      string    `sql:"name"`
		Amount    int64     `sql:"amount"`
		Keep      bool      `sql:"keep"`
		ExpiresAt time.Time `sql:"expires_at"`
	}
	holderID struct {
		ID string `sql:"id"`
	}
	expiry struct {
		ID        string    `sql:"id"`
		ExpiresAt time.Time `sql:"expires_at"`
	}
	until struct {
		Name      string    `sql:"name"`
		ExpiresAt time.Time `sql:"expires_at"`
	}
)

// expiredBatch is how many expired holders one read returns.
const expiredBatch = 100

var (
	setBound = sql.Upsert[bound, none]("set_bound", "tenant_lease", []string{"name"})
	take     = sql.GuardedUpdate[charge, charge]("take", "tenant_lease", []string{"name"}, sql.Guard{Column: "held", Bound: "bound"})
	give     = sql.GuardedUpdate[charge, charge]("give", "tenant_lease", []string{"name"}, sql.Guard{Column: "held", Bound: "ceiling"})
	hold     = sql.Insert[holder, none]("hold", "lease_holder")
	renew    = sql.Update[expiry, none]("renew", "lease_holder", []string{"id"}, []string{"expires_at"})
	drop     = sql.Delete[holderID, none]("drop", "lease_holder", []string{"id"})
	// reap names the time that expired returned, so a holder that was renewed since stays.
	reap    = sql.Delete[expiry, none]("reap", "lease_holder", []string{"id", "expires_at"})
	expired = sql.List[until, holder]("expired", "lease_holder",
		[]sql.Filter{{Column: "name", Op: sql.FilterEqual}, {Column: "expires_at", Op: sql.FilterLessOrEqual}},
		[]sql.Order{{Column: "expires_at"}}, expiredBatch)
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	// tenants by the convention of every stateful row (03-c3-kernel.md section 1): what a tenant
	// may have is in the request, so the row asks the directory nothing.
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(tenants.Key), kernel.Need(audit.Key), kernel.Need(clock.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{limiter.Key},
	Durable: sd.Spec{Schema: &sd.Schema{
		Version:    1,
		Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: migration}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{setBound, take, give, hold, renew, drop, reap, expired}},
	}},
	Validate: func(cfg *Config) error {
		if cfg.Replicas < 1 {
			return errors.New("limiter: replicas must be at least 1")
		}
		if cfg.Term < minTerm {
			return fmt.Errorf("limiter: term must be at least %s", minTerm)
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := &row{act: c, db: sql.Key.Of(c), audit: audit.Key.Of(c), clk: clock.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), term: cfg.Term,
			buckets: &bucket.Set{Replicas: cfg.Replicas}, wake: make(chan struct{}, 1), live: map[string]*lease{},
			leases: metrics.For(c).Counter("aiops_limiter_lease_total", "The leases that were asked for.", "outcome")}
		c.Go("limiter leases", r.run)
		return limiter.Key.Provide(c, view{r})
	},
})

type row struct {
	act     *kernel.Context
	db      sql.DB
	audit   audit.Audit
	clk     clock.Clock
	log     *slog.Logger
	term    time.Duration
	buckets *bucket.Set
	wake    chan struct{} // one slot: the end of a lease was asked for
	leases  metrics.Instrument

	mu   sync.Mutex
	live map[string]*lease // granted by this activation and not over, by id
}

type view struct{ r *row }

func (r *row) enter(ctx context.Context) (func(), error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("limiter after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (v view) Allow(ctx context.Context, name string, rate limiter.Rate, n int64) (bool, error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	if err := rate.Validate(name, n); err != nil {
		return false, err
	}
	h, _ := tenants.FromContext(ctx)
	return v.r.buckets.Allow(bucket.Key{Tenant: h.Tenant(), Name: name}, v.r.clk.Now(), rate, n), nil
}

// Acquire commits the lease and then records its end as an effect of c's fiber: an end that
// came before the commit would find nothing to give back. The kernel may refuse the effect of
// a fiber that quiesces meanwhile, and then nobody had the lease. When the process dies in
// between, the term ends the lease.
func (v view) Acquire(c *kernel.Context, ctx context.Context, req limiter.Request) (granted limiter.Lease, err error) {
	r := v.r
	defer func() {
		outcome := "granted"
		if errors.Is(err, limiter.ErrLimit) {
			outcome = "refused"
		} else if err != nil {
			outcome = "error"
		}
		r.leases.Record(ctx, 1, outcome)
	}()
	leave, err := r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := req.Validate(); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return nil, limiter.ErrTenantRequired
	}
	stay, ok := c.Enter()
	if !ok {
		return nil, errors.Join(kernel.ErrInactiveEffect, kernel.ErrInactive)
	}
	defer stay()
	l := &lease{r: r, tenant: h, id: rand.Text(), req: req, turn: make(chan struct{}, 1), over: make(chan struct{})}
	if err := r.grant(ctx, l); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.live[l.id] = l
	r.mu.Unlock()
	scope, err := c.RequestEffectScope("limiter lease", func(es *kernel.EffectScope) error { return es.Defer("limiter lease", l.leave) })
	if err != nil {
		return nil, errors.Join(err, l.Release(ctx, 0)) // the worker tries again after an error
	}
	r.mu.Lock()
	l.scope = scope
	r.mu.Unlock()
	return l, nil
}

// grant is the transaction of Acquire. The upsert locks the row of the name, so every other
// change of its holders waits, but a renewal. The expired holders go whether the lease is
// granted or not: a refusal commits too.
func (r *row) grant(ctx context.Context, l *lease) error {
	refused := false
	err := r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, setBound, bound{l.req.Name, l.req.Limit}); err != nil {
			return err
		}
		if err := r.giveAsked(ctx, tx, l); err != nil {
			return err
		}
		now := r.clk.Now()
		if err := r.reapExpired(ctx, tx, l.req.Name, now); err != nil {
			return err
		}
		if refused = l.req.Amount > l.req.Limit; refused { // and may not even add up
			return nil
		}
		_, err := sql.Exec(ctx, tx, take, charge{l.req.Name, l.req.Amount})
		if refused = errors.Is(err, sql.ErrGuardNotHeld); refused {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = sql.Exec(ctx, tx, hold, holder{l.id, l.req.Name, l.req.Amount, l.req.Keep, now.Add(r.term)})
		return err
	})
	if err == nil && refused {
		return limiter.ErrLimit
	}
	return err
}

// giveAsked ends the leases of the name of l that this activation granted and whose end was
// asked for, as an outage kept it from the database: the request need not wait for the
// next pass of the worker. An end that runs meanwhile waits for the row of the name, which
// grant holds, and then finds no holder.
func (r *row) giveAsked(ctx context.Context, tx sql.Tx, l *lease) error {
	asked := map[*lease]ending{}
	r.mu.Lock()
	for _, o := range r.live {
		if o.used != nil && o.req.Name == l.req.Name && o.tenant.Tenant() == l.tenant.Tenant() {
			asked[o] = o.ending()
		}
	}
	r.mu.Unlock()
	for o, e := range asked {
		_, err := sql.Exec(ctx, tx, drop, holderID{o.id})
		if errors.Is(err, sql.ErrNotFound) {
			continue // it ended meanwhile, or another replica reaped it
		}
		if err == nil {
			err = e.give(ctx, tx, o)
		}
		if err != nil {
			return err
		}
		given := func(v bool) { r.mu.Lock(); o.given = v; r.mu.Unlock() }
		given(true) // before the commit lets a waiting end go on
		tx.OnRollback(func() { given(false) })
		tx.AfterCommit(func() { o.finish(nil) })
	}
	return nil
}

// reapExpired drops every holder of name that nothing renewed until now and gives back what
// it held, but for a kept one, whose amount stays charged. One that this activation granted
// and that is not over is alive, though an outage kept it from being renewed: it is renewed
// here.
func (r *row) reapExpired(ctx context.Context, tx sql.Tx, name string, now time.Time) error {
	for {
		rows, err := sql.ExecList(ctx, tx, expired, until{name, now})
		if err != nil {
			return err
		}
		for _, h := range rows {
			r.mu.Lock()
			alive := r.live[h.ID] != nil
			r.mu.Unlock()
			if alive {
				if _, err := sql.Exec(ctx, tx, renew, expiry{h.ID, now.Add(r.term)}); err != nil && !errors.Is(err, sql.ErrNotFound) {
					return err
				}
				continue
			}
			_, err := sql.Exec(ctx, tx, reap, expiry{h.ID, h.ExpiresAt})
			if errors.Is(err, sql.ErrNotFound) {
				continue // its replica renewed it since the read
			}
			if err == nil && h.Keep {
				err = r.charged(tx, h.ID, name, h.Amount)
			} else if err == nil {
				_, err = sql.Exec(ctx, tx, give, charge{name, -h.Amount})
			}
			if err != nil {
				return err
			}
		}
		if len(rows) < expiredBatch {
			return nil
		}
	}
}

// charged appends the record of an amount that stays charged for nobody.
func (r *row) charged(tx sql.Tx, id, name string, amount int64) error {
	return r.audit.AppendTx(tx, audit.Record{Action: "lease.charged", Object: name,
		Detail: map[string]string{"lease": id, "amount": strconv.FormatInt(amount, 10)}})
}

// ending is how a lease ends: what is given back, below 0, and whether its holder left with no
// word of what a kept amount was used for.
type ending struct {
	back int64
	lost bool
}

// ending is that of a lease whose end was asked for. r.mu is held.
func (l *lease) ending() ending { return ending{*l.used - l.req.Amount, l.lost} }

func (e ending) give(ctx context.Context, tx sql.Tx, l *lease) error {
	if _, err := sql.Exec(ctx, tx, give, charge{l.req.Name, e.back}); err != nil || !e.lost {
		return err
	}
	return l.r.charged(tx, l.id, l.req.Name, l.req.Amount)
}

// lease is a granted lease of this activation.
type lease struct {
	r      *row
	tenant tenants.Handle
	id     string
	req    limiter.Request
	turn   chan struct{} // held by the one transaction that ends the lease
	over   chan struct{} // closed once the lease has ended

	// Under r.mu.
	scope *kernel.EffectHandle
	used  *int64 // what stays charged, once the end is asked for
	lost  bool   // nobody released it, and the whole of a kept amount stays charged
	given bool   // a request has ended it, or is about to commit that
	err   error  // of a Release once the lease is over
}

func (l *lease) Release(ctx context.Context, used int64) error {
	leave, ok := l.r.act.Enter() // a context that has ended still asks for the end
	if !ok {
		return fmt.Errorf("limiter after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if used < 0 || used > l.req.Amount {
		return fmt.Errorf("%w: %d used of %d", limiter.ErrRequest, used, l.req.Amount)
	}
	l.r.mu.Lock()
	l.used, l.lost = &used, false
	l.r.mu.Unlock()
	err := l.end(ctx)
	if err != nil && !errors.Is(err, limiter.ErrEnded) {
		l.r.poke()
	}
	return err
}

// poke has the worker end the leases whose end was asked for now.
func (r *row) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// leave is the end of the holder's fiber. The worker ends the lease and leave waits for it,
// for half of what is left of the dispose deadline at most, so that a database that does not
// answer never makes the kernel give the fiber up as leaked. When this row has quiesced too,
// its transactions are refused, and the term ends the lease.
func (l *lease) leave(ctx context.Context) error {
	l.r.mu.Lock()
	if l.used == nil {
		l.abandon()
	}
	l.r.mu.Unlock()
	l.r.poke()
	if at, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(at)/2)
		defer cancel()
	}
	select {
	case <-l.over:
	case <-ctx.Done():
	case <-l.r.act.Std().Done():
	}
	return nil
}

// abandon asks for the end of a lease that nobody released. r.mu is held.
func (l *lease) abandon() {
	l.used, l.lost = new(int64), l.req.Keep
	if l.req.Keep {
		l.used = &l.req.Amount
	}
}

// end ends the lease with what stays charged. It locks the row of the name first, as grant
// does, and gives back only what a holder that is still there holds. After a commit whose answer was lost the
// next end finds no holder and returns ErrEnded.
func (l *lease) end(ctx context.Context) error {
	select {
	case l.turn <- struct{}{}:
		defer func() { <-l.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-l.over:
		return l.err
	default:
	}
	l.r.mu.Lock()
	e := l.ending()
	l.r.mu.Unlock()
	err := l.r.db.InTx(tenants.With(ctx, l.tenant), func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, give, charge{l.req.Name, 0}); err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, drop, holderID{l.id}); err != nil {
			return err
		}
		return e.give(ctx, tx, l)
	})
	if errors.Is(err, sql.ErrNotFound) || errors.Is(err, sql.ErrGuardNotHeld) {
		err = limiter.ErrEnded
		l.r.mu.Lock()
		if l.given {
			err = nil
		}
		l.r.mu.Unlock()
	}
	if err == nil || err == limiter.ErrEnded {
		l.finish(err)
	}
	return err
}

// finish records that the lease is over, once.
func (l *lease) finish(err error) {
	l.r.mu.Lock()
	if l.r.live[l.id] == nil {
		l.r.mu.Unlock()
		return
	}
	delete(l.r.live, l.id)
	l.err = err
	scope := l.scope
	l.r.mu.Unlock()
	close(l.over)
	if scope != nil {
		_ = scope.RequestWithdraw()
	}
}

// run ends the leases whose holder left and renews the others every third of the term, until
// the row unloads.
func (r *row) run(ctx context.Context) error {
	for {
		t, err := r.clk.After(r.act, r.term/3)
		if err != nil { // the clock unloads, and this row with it
			<-ctx.Done()
			return nil
		}
		for due := false; !due; {
			select {
			case <-ctx.Done():
				return nil
			case <-r.wake:
			case <-t.C():
				due = true
			}
			r.pass(ctx, due)
		}
	}
}

// pass ends every lease whose end was asked for and is not over, and with due it first renews
// the others. One transaction serves one lease, so no two passes wait for each other's rows,
// and each half has a bound, so an end that waits for a lock never keeps the row from the
// next renewals.
// ponytail: they run one by one; in parallel when a replica holds thousands.
func (r *row) pass(ctx context.Context, due bool) {
	var ending, held []*lease
	r.mu.Lock()
	for _, l := range r.live {
		if due && l.used == nil && l.scope != nil && sealed(l.scope) {
			l.abandon()
		}
		if l.used != nil {
			ending = append(ending, l)
		} else if due {
			held = append(held, l)
		}
	}
	r.mu.Unlock()
	failed, first := 0, error(nil)
	each := func(ls []*lease, budget time.Duration, call func(*lease, context.Context) error) {
		all, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		for _, l := range ls {
			if err := call(l, all); err != nil && ctx.Err() == nil {
				if failed++; first == nil {
					first = err
				}
			}
		}
	}
	each(held, r.term/3, (*lease).renew)
	each(ending, r.term/6, (*lease).end)
	if failed > 0 {
		r.log.Warn("leases were not renewed or given back; the next pass tries again", "leases", failed, "error", first)
	}
}

// renew moves the end of the lease a term away. A holder that is gone was reaped by another
// replica, which cannot know that this one lives when an outage lasts longer than the term.
func (l *lease) renew(ctx context.Context) error {
	err := l.r.db.InTx(tenants.With(ctx, l.tenant), func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, renew, expiry{l.id, l.r.clk.Now().Add(l.r.term)})
		return err
	})
	if !errors.Is(err, sql.ErrNotFound) {
		return err
	}
	l.r.mu.Lock()
	asked := l.used != nil
	l.r.mu.Unlock()
	if asked {
		return nil // a Release ended it meanwhile
	}
	l.finish(limiter.ErrEnded)
	return fmt.Errorf("%w: %d of %q", limiter.ErrEnded, l.req.Amount, l.req.Name)
}

// sealed reports whether the kernel sealed the scope h without running its setup: the fiber
// of the holder quiesced first, so the end of the lease was never recorded.
func sealed(h *kernel.EffectHandle) bool {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	return errors.Is(h.AwaitSetup(ended), kernel.ErrInactiveEffect)
}
