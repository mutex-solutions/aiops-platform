// SPDX-License-Identifier: Apache-2.0

package limiter_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	limiter "github.com/mutex-solutions/aiops-platform/plugins/limiter"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

const tenant = "acme"

// user is a mounted consumer of the row.
type user struct {
	t     *testing.T
	fiber *kernel.Fiber
	c     *kernel.Context
	view  def.Limiter
}

// use mounts a consumer whose Apply ends with apply, and waits until it has settled.
func use(t *testing.T, env *conformance.Env, apply func(user) error) user {
	t.Helper()
	u := user{t: t}
	f := env.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/user", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			u.c, u.view = c, def.Key.Of(c)
			if apply != nil {
				return apply(u)
			}
			return nil
		}}), nil)
	_ = f.Await(t.Context())
	u.fiber = f
	return u
}

func (u user) acquire(amount, limit int64) (def.Lease, error) {
	return u.view.Acquire(u.c, tenantsfake.As(u.t.Context(), tenant), def.Request{Name: "slots", Amount: amount, Limit: limit})
}

func (u user) take(amount, limit int64) def.Lease {
	u.t.Helper()
	l, err := u.acquire(amount, limit)
	if err != nil {
		u.t.Fatalf("Acquire of %d of %d = %v", amount, limit, err)
	}
	return l
}

func (u user) refused(amount, limit int64) {
	u.t.Helper()
	if _, err := u.acquire(amount, limit); !errors.Is(err, def.ErrLimit) {
		u.t.Fatalf("Acquire of %d of %d = %v; want ErrLimit", amount, limit, err)
	}
}

// admin reaches the rows of every tenant under the maintenance role of the schema.
type admin struct {
	t   *testing.T
	drv driver.Driver
}

func adminOf(t *testing.T, db *sqlfake.Bundle) admin {
	t.Helper()
	a, root := admin{t: t}, kerneltest.New(t)
	kerneltest.Mount(root, db.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/admin", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { a.drv = driver.DriverKey.Of(c); return nil }}))
	return a
}

// read runs a query of one row.
func (a admin) read(query string, dest ...any) {
	a.t.Helper()
	if err := a.drv.Maintain(a.t.Context(), func(tx sql.Tx) error {
		return a.drv.Pgx(tx).QueryRow(a.t.Context(), query).Scan(dest...)
	}); err != nil {
		a.t.Fatal(err)
	}
}

// state is the units that the tenant is charged with, and the number of its holders.
func (a admin) state() (held, holders int) {
	a.t.Helper()
	a.read("SELECT coalesce(sum(held), 0)::bigint, (SELECT count(*) FROM lease_holder) FROM tenant_lease", &held, &holders)
	return held, holders
}

func (a admin) want(when string, held, holders int) {
	a.t.Helper()
	if gotHeld, gotHolders := a.state(); gotHeld != held || gotHolders != holders {
		a.t.Errorf("%s: %d units are held by %d holders; want %d by %d", when, gotHeld, gotHolders, held, holders)
	}
}

// hold runs a statement in a transaction that stays open until commit, so that every other
// change of the same rows waits, as it does when the database hangs.
func (a admin) hold(statement string) (commit func()) {
	a.t.Helper()
	held, let, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- a.drv.Maintain(context.WithoutCancel(a.t.Context()), func(tx sql.Tx) error {
			_, err := a.drv.Pgx(tx).Exec(a.t.Context(), statement)
			if err == nil {
				close(held)
				<-let
			}
			return err
		})
	}()
	select {
	case <-held:
	case err := <-ended:
		a.t.Fatal(err)
	}
	commit = sync.OnceFunc(func() {
		close(let)
		if err := <-ended; err != nil {
			a.t.Error(err)
		}
	})
	a.t.Cleanup(commit)
	return commit
}

const lockRows = "SELECT 1 FROM tenant_lease FOR UPDATE"

// One request gives back every expired holder, however many there are, and does so also when
// it is refused: otherwise a name whose expired holders fill a batch would stay full for ever.
func TestExpiredHoldersAreAllGivenBack(t *testing.T) {
	db := provision(t)
	dead := replica(t, db)
	peer, rows := dead.Peer(t), adminOf(t, db)
	u, v := use(t, dead, nil), use(t, peer, nil)
	const n = 250
	for range n {
		u.take(1, n+1)
	}
	rows.want("before the term", n, n)
	peer.Advance(term - time.Second)
	v.take(1, n+1)
	peer.Advance(time.Second)
	v.refused(n+1, n+1) // one is alive
	rows.want("after a refused request", 1, 1)
	v.take(n, n+1)
}

// An outage longer than the term leaves holders that look expired and live. The process that
// granted them knows, and takes none of them for a new request.
func TestAHolderOfThisProcessOutlivesAnOutage(t *testing.T) {
	db := provision(t)
	u, rows := use(t, replica(t, db), nil), adminOf(t, db)
	const n = 101 // more than one read of the expired holders returns
	leases := make([]def.Lease, n)
	for i := range leases {
		leases[i] = u.take(1, n)
	}
	rows.hold("UPDATE lease_holder SET expires_at = expires_at - interval '1 day'")()
	u.refused(1, n)
	rows.want("after an outage", n, n)
	for _, l := range leases {
		if err := l.Release(t.Context(), 0); err != nil {
			t.Fatalf("Release of a lease that was held through the outage = %v", err)
		}
	}
	rows.want("after the releases", 0, 0)
}

// A holder that its replica renews between the read of the expired holders and the delete
// keeps its lease.
func TestAHolderRenewedMeanwhileIsNotReaped(t *testing.T) {
	db := provision(t)
	dead := replica(t, db)
	peer, rows := dead.Peer(t), adminOf(t, db)
	u, v := use(t, dead, nil), use(t, peer, nil)
	u.take(1, 1)
	peer.Advance(term)
	commit := rows.hold("UPDATE lease_holder SET expires_at = expires_at + interval '1 day'")
	got := make(chan error, 1)
	go func() { _, err := v.acquire(1, 1); got <- err }()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		var waits bool
		if rows.read("SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted)", &waits); waits {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the request does not wait for the renewal")
		}
	}
	commit()
	if err := <-got; !errors.Is(err, def.ErrLimit) {
		t.Errorf("Acquire beside a renewal = %v; want ErrLimit", err)
	}
	rows.want("after the renewal", 1, 1)
}

// A holder's fiber leaves in time while the database hangs, and its lease ends once the
// database answers again.
func TestAHolderLeavesWhileTheDatabaseHangs(t *testing.T) {
	db := provision(t)
	env, rows := replica(t, db, kerneltest.WithDeadlines(10*time.Second, 10*time.Second, 2*time.Second)), adminOf(t, db)
	u, v := use(t, env, nil), use(t, env, nil)
	for range 3 {
		u.take(1, 3)
	}
	free := rows.hold(lockRows)
	if err := errors.Join(u.fiber.Dispose(t.Context()), u.fiber.Await(t.Context())); err != nil {
		t.Errorf("the fiber of the holder ended with %v", err)
	}
	if st, err := u.fiber.State(t.Context()); err != nil || st != kernel.Disposed {
		t.Errorf("the fiber of the holder is %s, %v; want DISPOSED", st, err)
	}
	free()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if held, holders := rows.state(); held == 0 && holders == 0 {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%d units are held by %d holders after the holder left", held, holders)
		}
	}
	v.take(3, 3)
}

// A release that failed is made again by the row, with the units that it names, and a lease
// that waits for it is not renewed.
func TestAFailedReleaseIsMadeAgain(t *testing.T) {
	db := provision(t)
	env, rows := replica(t, db), adminOf(t, db)
	u := use(t, env, nil)
	l := u.take(5, 10)
	free := rows.hold(lockRows)
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := l.Release(short, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Release while the database hangs = %v; want the end of its context", err)
	}
	rows.want("after the failed release", 5, 1)
	free()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) { // the clock stands still
		if held, holders := rows.state(); held == 2 && holders == 0 {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%d units are held by %d holders after the release, want 2 by none", held, holders)
		}
	}
	if err := l.Release(t.Context(), 2); err != nil {
		t.Errorf("Release of the lease that the row released = %v", err)
	}
	rows.want("after the second release", 2, 0)
}

// A lease whose release an outage kept from the database holds up no request once the
// database is back, whether its term is over by then or not.
func TestALeaseReleasedInAnOutageIsFree(t *testing.T) {
	for _, over := range []bool{false, true} {
		t.Run(fmt.Sprintf("over %t", over), func(t *testing.T) {
			t.Parallel()
			db := provision(t)
			u, rows := use(t, replica(t, db), nil), adminOf(t, db)
			l := u.take(5, 5)
			free := rows.hold(lockRows)
			short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if err := l.Release(short, 2); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Release while the database hangs = %v; want the end of its context", err)
			}
			time.Sleep(term/6 + time.Second) // the try of the worker has failed too
			free()
			if over {
				rows.hold("UPDATE lease_holder SET expires_at = expires_at - interval '1 day'")()
			}
			next := u.take(3, 5)
			rows.want("once the database is back", 5, 1)
			if err := errors.Join(l.Release(t.Context(), 2), next.Release(t.Context(), 0)); err != nil {
				t.Errorf("the releases = %v", err)
			}
			rows.want("after the releases", 2, 0)
		})
	}
}

// A release and a request at the same moment give back once, and the release never learns
// that the request did it.
func TestARequestBesideARelease(t *testing.T) {
	db := provision(t)
	u, rows := use(t, replica(t, db), nil), adminOf(t, db)
	l := u.take(1, 1)
	for i := range 200 {
		released := make(chan error, 1)
		go func() { released <- l.Release(t.Context(), 0) }()
		next, err := u.acquire(1+int64(i%2), 1) // every other one is refused and leaves the name free
		if err != nil && !errors.Is(err, def.ErrLimit) {
			t.Fatal(err)
		}
		if err := <-released; err != nil {
			t.Fatalf("Release beside a request = %v", err)
		}
		if l = next; err != nil {
			l = u.take(1, 1)
		}
	}
	rows.want("after them all", 1, 1)
}

// Apply may take a lease. It ends with the fiber, and also when the Apply fails, where the
// kernel never records its end.
func TestALeaseTakenInApply(t *testing.T) {
	db := provision(t)
	env, rows := replica(t, db), adminOf(t, db)
	take := func(u user) error { _, err := u.acquire(1, 2); return err }
	boom := errors.New("the rest of Apply fails")
	bad := use(t, env, func(u user) error { return errors.Join(take(u), boom) })
	if err := bad.fiber.Await(t.Context()); !errors.Is(err, boom) || errors.Is(err, def.ErrLimit) {
		t.Fatalf("the fiber ended with %v", err)
	}
	env.Advance(term / 3)
	rows.want("after the pass that follows a failed Apply", 0, 0)
	good := use(t, env, take)
	rows.want("with the lease of a row", 1, 1)
	if err := errors.Join(good.fiber.Dispose(t.Context()), good.fiber.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	rows.want("after the row left", 0, 0)
}

// What stays charged though nobody released it is on the chain of the tenant once: the kept
// amount of a holder that left, and that of a process that died. No other end of a lease is.
func TestAKeptAmountThatNobodyReleasedIsAudited(t *testing.T) {
	db := provision(t)
	_, chain := auditfake.New()
	dead, peer := replicaWith(t, db, chain), replicaWith(t, db, chain)
	u, v := use(t, dead, nil), use(t, peer, nil)
	log, ctx := chainOf(t, chain), tenantsfake.As(t.Context(), tenant)
	money := func(u user, name string, amount int64) def.Lease {
		t.Helper()
		l, err := u.view.Acquire(u.c, ctx, def.Request{Name: name, Amount: amount, Limit: 100, Keep: true})
		if err != nil {
			t.Fatalf("Acquire of %d of %q = %v", amount, name, err)
		}
		return l
	}
	charged := func(when string, want ...string) {
		t.Helper()
		var got []string
		for _, e := range recorded(t, log) {
			if len(e.Detail) != 2 || e.Detail["lease"] == "" || e.Actor != "" {
				t.Errorf("the record %+v names no lease, or more than that and the amount", e)
			}
			got = append(got, e.Action+" "+e.Object+" "+e.Detail["amount"])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the chain holds %q, want %q", when, got, want)
		}
	}

	if err := money(u, "money", 3).Release(ctx, 3); err != nil {
		t.Fatal(err)
	}
	u.take(1, 2)
	left := use(t, dead, nil)
	money(left, "money", 4)
	left.take(1, 2)
	if err := errors.Join(left.fiber.Dispose(t.Context()), left.fiber.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	dead.Advance(term / 3) // the pass that ends a lease whose holder left before the kernel had recorded its end
	charged("once a holder left", "lease.charged money 4")

	money(u, "money", 5)
	money(u, "other", 6)
	peer.Advance(term / 3)
	peer.Advance(term)
	v.refused(1, 0)
	charged("before anybody asks for the names of a process that died", "lease.charged money 4")
	money(v, "money", 1)
	money(v, "other", 1)
	money(v, "money", 1)
	charged("once somebody did", "lease.charged money 4", "lease.charged money 5", "lease.charged other 6")
}

// A request that finds the expired holder of a kept amount and cannot write its record leaves
// the holder for the next one.
func TestAnExpiredKeptHolderWaitsForItsRecord(t *testing.T) {
	db := provision(t)
	refuse := &atomic.Bool{}
	_, inner := auditfake.New()
	dead := replicaWith(t, db, inner)
	peer := replicaWith(t, db, refusing(chainOf(t, inner), refuse))
	u, v, rows := use(t, dead, nil), use(t, peer, nil), adminOf(t, db)
	kept := def.Request{Name: "slots", Amount: 2, Limit: 9, Keep: true}
	ctx := tenantsfake.As(t.Context(), tenant)
	if _, err := u.view.Acquire(u.c, ctx, kept); err != nil {
		t.Fatal(err)
	}
	peer.Advance(term)
	refuse.Store(true)
	if _, err := v.acquire(1, 9); !errors.Is(err, errRefused) {
		t.Errorf("Acquire with a chain that takes no record = %v", err)
	}
	rows.want("with no record", 2, 1)
	refuse.Store(false)
	v.take(1, 9)
	rows.want("with the record", 3, 1)
	if n := len(recorded(t, chainOf(t, inner))); n != 1 {
		t.Errorf("the chain holds %d records, want 1", n)
	}
}

var errRefused = errors.New("the chain takes no record")

// chainOf is a view of the chain of p on a root of its own.
func chainOf(t *testing.T, p kernel.Plugin) (v audit.Audit) {
	t.Helper()
	kerneltest.Mount(kerneltest.New(t), p, kernel.Define(kernel.Plugin{ID: "aiops-test/chain", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { v = audit.Key.Of(c); return nil }}))
	return v
}

func recorded(t *testing.T, chain audit.Audit) []audit.Event {
	t.Helper()
	page, err := chain.Export(tenantsfake.As(t.Context(), tenant), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

// refusing provides chain, which takes no record while refuse is set.
func refusing(chain audit.Audit, refuse *atomic.Bool) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/refusing", Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error { return audit.Key.Provide(c, refusingChain{chain, refuse}) }})
}

type refusingChain struct {
	audit.Audit
	refuse *atomic.Bool
}

func (r refusingChain) AppendTx(tx sql.Tx, rec audit.Record) error {
	if r.refuse.Load() {
		return errRefused
	}
	return r.Audit.AppendTx(tx, rec)
}

func TestConfig(t *testing.T) {
	for _, c := range []struct {
		cfg  map[string]any
		want string
	}{
		{nil, "&{1 1m0s}"},
		{map[string]any{"replicas": int64(3), "term": "3s"}, "&{3 3s}"},
		{map[string]any{"replicas": int64(0)}, "invalid config: limiter: replicas must be at least 1"},
		{map[string]any{"term": "2999ms"}, "invalid config: limiter: term must be at least 3s"},
	} {
		got, err := limiter.Plugin.Decode(c.cfg)
		if err != nil {
			got = err
		}
		if fmt.Sprint(got) != c.want {
			t.Errorf("Decode(%v) = %v; want %s", c.cfg, got, c.want)
		}
	}
}
