// SPDX-License-Identifier: Apache-2.0

// Package vault is the provider behind plugins/credential-lease: this file holds the row and what a
// consumer of its two keys calls, and store.go what it remembers of a lease, which is never the
// credential.
package vault

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	Guard Guard `json:"guard"`
}

// Guard bounds the calls of a mechanism for each row and tenant. The calls that end a credential have
// a cap and a breaker of their own, so that a mechanism which makes none still ends those it made.
type Guard struct {
	// Deadline bounds one call, and InFlight how many run at once.
	Deadline time.Duration `json:"deadline" default:"15s"`
	InFlight int           `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once
	// each Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

// Validate refuses a guard that lets no call through.
func Validate(cfg *Config) error {
	if g := cfg.Guard; g.Deadline <= 0 || g.Rest <= 0 || g.InFlight < 1 || g.BreakAfter < 1 {
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

type row struct {
	act          *kernel.Context
	log          *slog.Logger
	ledger       changes.Changes
	db           sql.DB
	audit        audit.Audit
	jobs         jobs.Jobs
	clock        clock.Clock
	trees        func(context.Context) error
	table        *tenants.Table[credentials.Mechanism]
	writes, ends *guard.Guard

	mu   sync.Mutex
	busy map[string]string // the calls for which a mechanism is being asked now, and for which token
}

// Apply provides credentials and leases.
func Apply(c *kernel.Context, cfg *Config) error {
	log, clk := kernel.LoggerKey.Of(c).For(c), clock.Key.Of(c)
	guarded := func(what string) *guard.Guard {
		return guard.New(guard.Limits{Deadline: cfg.Guard.Deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest},
			clk.Now, log.With("registry", credentials.MechanismKey.Name(), "calls", what))
	}
	r := &row{act: c, log: log, ledger: changes.Key.Of(c), db: sql.Key.Of(c), audit: audit.Key.Of(c), jobs: jobs.Key.Of(c), clock: clk, trees: tenanttrees.Follow(c),
		table:  tenants.NewTable[credentials.Mechanism](c, credentials.MechanismKey, tenants.Key.Of(c), composition.Key.Of(c)),
		writes: guarded("write"), ends: guarded("end"), busy: map[string]string{}}
	if err := r.jobs.Handle(c, SweepKind, r.sweep); err != nil {
		return err
	}
	if err := credentials.Key.Provide(c, leases{r}); err != nil {
		return err
	}
	return credentials.MechanismKey.Provide(c, registry{r})
}

func (r *row) now() time.Time { return r.clock.Now().UTC().Truncate(time.Microsecond) }

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

func (r *row) enter(ctx context.Context) (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return func() {}, fmt.Errorf("credential-lease after release: %w", kernel.ErrInactive)
	}
	if tenantOf(ctx) == "" {
		return leave, tenants.ErrNoTenant
	}
	return leave, ctx.Err()
}

// key is what the row knows a token by. The ledger takes a token in one spelling alone, so two keys
// are two tokens.
func key(t changes.ChangeToken) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// takes marks a call of the tenant as one for which a mechanism is asked now, for token, until done.
// ok is false where that is so already, and by is then the token of it. A mechanism knows a credential
// by the change and the call alone, which every token of a change that was approved again shares.
//
// ponytail: another process is not kept out. An End that it has in flight, of a token before this one,
// may reach the far end after the Write. A lock of the row in the database would hold a connection for
// as long as a mechanism takes: take one when several processes serve the role worker of a tenant.
func (r *row) takes(ctx context.Context, change string, rollback bool, token string) (done func(), by string, ok bool) {
	of := fmt.Sprintf("%s/%s/%t", tenantOf(ctx), change, rollback)
	r.mu.Lock()
	defer r.mu.Unlock()
	if by, busy := r.busy[of]; busy {
		return nil, by, false
	}
	r.busy[of] = token
	return func() { r.mu.Lock(); defer r.mu.Unlock(); delete(r.busy, of) }, token, true
}

// call has the mechanism for the target of c do something under g. It ends soon after the fiber of the
// mechanism or this one begins to unload.
func (r *row) call(ctx context.Context, g *guard.Guard, c changes.Claims, do func(context.Context, credentials.Mechanism) error) error {
	err := r.trees(ctx)
	if err != nil {
		return err
	}
	e, err := r.table.Lookup(ctx, string(changes.KindOf(c.Target)))
	if errors.Is(err, tenants.ErrUnknown) || errors.Is(err, tenants.ErrDisabled) || errors.Is(err, tenants.ErrNotMounted) {
		return fmt.Errorf("%w: %w", credentials.ErrNoMechanism, err)
	}
	if err != nil { // the directory says nothing of the row now
		return err
	}
	held, stop := guard.While(ctx, e.Std, r.act.Std())
	defer stop()
	return g.Do(held, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) error { return do(ctx, e.Value) }, "change", c.ChangeID)
}

// finish has the mechanism end what it made for the token, and writes that it did. What it may have
// made is ended too: a mechanism was asked, and its answer may never have come. The caller took the
// call, so the row that is read here stays as it is.
func (r *row) finish(ctx context.Context, token string) error {
	x, there, err := r.find(ctx, token)
	if err != nil || !there || x.Ended {
		return err
	}
	c, err := x.claims()
	if err != nil {
		return err
	}
	if err := r.call(ctx, r.ends, c, func(ctx context.Context, m credentials.Mechanism) error { return m.End(ctx, c) }); err != nil {
		return err
	}
	return r.ended(ctx, x)
}

// leases is what the row provides under credentials.
type leases struct{ r *row }

func (l leases) Write(ctx context.Context, t changes.ChangeToken) (out credentials.Lease, err error) {
	r := l.r
	leave, err := r.enter(ctx)
	defer leave()
	if err != nil {
		return out, err
	}
	c, err := r.ledger.Check(ctx, t)
	if err != nil {
		return out, err
	}
	token := key(t)
	done, by, ok := r.takes(ctx, c.ChangeID, c.Rollback, token)
	switch {
	case !ok && by == token:
		return out, credentials.ErrLeased
	case !ok:
		return out, errBusy
	}
	defer done()
	if _, there, err := r.find(ctx, token); err != nil || there {
		return out, cmp.Or(err, credentials.ErrLeased)
	}
	// What is left of a call before this one would else end this credential for its own.
	if err := r.clears(ctx, c); err != nil {
		return out, fmt.Errorf("credential-lease: the credential of the call before does not end: %w", err)
	}
	var ours error // of the store, which says nothing of the row of the mechanism
	err = r.call(ctx, r.writes, c, func(ctx context.Context, m credentials.Mechanism) error {
		if ours = r.asks(ctx, token, c); ours != nil {
			return nil
		}
		got, err := m.Write(ctx, c)
		if err == nil && !got.Valid(r.clock.Now()) {
			err = errors.New("credential-lease: the mechanism gives no lease that holds")
		}
		if err == nil {
			out = got.Until(c.Expires)
		}
		return err
	})
	if ours != nil {
		if _, there, _ := r.find(ctx, token); there { // another process was faster
			ours = credentials.ErrLeased
		}
	}
	if err = cmp.Or(err, ours); err != nil {
		return credentials.Lease{}, err
	}
	return out, nil
}

// errBusy is the answer to an End that comes while its Write still runs, whose lease the sweep ends, and
// to a Write that comes while the credential of the call before is ended.
var errBusy = errors.New("credential-lease: the mechanism is still asked for a lease of this call")

// soon is the time to bring a sweep forward in, whatever the caller of End has left. A dispatcher that
// unloads waits for it.
const soon = time.Second

func (l leases) End(ctx context.Context, t changes.ChangeToken) error {
	r := l.r
	leave, err := r.enter(ctx)
	defer leave()
	if err != nil {
		return err
	}
	x, there, err := r.find(ctx, key(t))
	if err != nil || !there {
		return err
	}
	done, _, ok := r.takes(ctx, x.ChangeID, x.Rollback, x.Token)
	if !ok {
		return errBusy
	}
	defer done()
	if err = r.finish(ctx, x.Token); err != nil {
		// The job of the lease is due when its token ends. Now it is not to wait, least of all where a
		// far end that hangs took the time of the caller.
		within, cancel := context.WithTimeout(context.WithoutCancel(ctx), soon)
		defer cancel()
		if later := r.jobs.Snooze(within, x.Job, r.now().Add(sweepAgain)); later != nil {
			r.log.Warn("a lease that did not end lasts until its token does", "change", x.ChangeID, "error", later)
		}
	}
	return err
}

// registry is what the row provides under leases.
type registry struct{ r *row }

func (g registry) Register(c *kernel.Context, kind changes.TargetKind, m credentials.Mechanism) error {
	if err := credentials.Check(kind, m); err != nil {
		return err
	}
	return c.Effect(credentials.Label(kind), func() (kernel.Disposer, error) { return g.r.table.Add(c, string(kind), m) })
}

func (g registry) Inventory() []credentials.Registration { return g.r.table.Inventory() }
