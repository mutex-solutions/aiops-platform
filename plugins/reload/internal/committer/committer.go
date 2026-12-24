// SPDX-License-Identifier: Apache-2.0

// Package committer is the committer half of the reload row (ADR-065 decision 9). On one
// process reload commits, so it holds one PostgreSQL advisory lock for as long as it runs,
// and a second process on the database holds none, commits nothing and is not ready. A
// composition with no enabled provider of platformSql, such as that of cli, needs no lock.
// Beside the lock it writes each verdict to the audit chain of the platform.
package committer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/engine"
	"github.com/mutex-solutions/aiops-platform/plugins/reload/internal/records"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// LockKey is the advisory lock of the committer, "aiops" in ASCII.
const LockKey int64 = 0x61696f7073

const (
	retry     = 2 * time.Second  // between two tries for the lock, and of a record
	holdWait  = 15 * time.Second // how long an operation waits for the lock
	auditWait = 5 * time.Second  // how long an operation waits for its record
	writeWait = 10 * time.Second // the bound of the transaction of one record
)

// Deps is what a Committer reads and calls.
type Deps struct {
	Profile launch.ProfileContext
	Catalog launch.Catalog
	// Tell emits reload/committer.
	Tell func(ctx context.Context, s def.CommitterState) error
	Log  *slog.Logger
}

// Memory holds the records that no audit chain has yet, across the activations of the row.
type Memory struct{ pending []audit.Record }

// appender writes one record to the chain of the platform, in a commit of its own.
type appender func(ctx context.Context, r audit.Record) error

// Committer is the lock and the records of one activation.
type Committer struct {
	Deps
	*Memory // under mu

	mu      sync.Mutex
	append  appender      // nil while no chain serves this process
	lease   sql.Lease     // the last that was taken
	free    error         // why the lock is not held, nil while it is
	late    error         // why a record that an operation waited for is still pending
	changed chan struct{} // closed and replaced by each change
}

// New returns a committer that holds no lock.
func New(d Deps, m *Memory) *Committer {
	k := &Committer{Deps: d, Memory: m, free: errors.New("no row of this process serves platformSql"), changed: make(chan struct{})}
	if len(m.pending) > 0 {
		k.late = errors.New("the activation before this one could not write it")
	}
	return k
}

// Mount starts the committer on c. Neither key is a need of the row, which serves its queue
// where nothing provides them.
func (k *Committer) Mount(c *kernel.Context) {
	c.When([]kernel.Dep{kernel.Need(sql.PlatformKey)}, func(w *kernel.Context) error {
		platform := sql.PlatformKey.Of(w)
		w.Defer("reload lock", func(context.Context) error {
			k.lost(errors.New("the provider of platformSql has left"))
			return nil
		})
		w.Go("reload lock", func(ctx context.Context) error { k.lock(ctx, platform); return nil })
		return nil
	})
	c.When([]kernel.Dep{kernel.Need(sql.PlatformKey), kernel.Need(audit.Key)}, func(w *kernel.Context) error {
		platform, chain := sql.PlatformKey.Of(w), audit.Key.Of(w)
		to := func(ctx context.Context, r audit.Record) error {
			ctx, cancel := context.WithTimeout(ctx, writeWait)
			defer cancel()
			return platform.PlatformTx(ctx, func(tx sql.Tx) error { return chain.AppendTx(tx, r) })
		}
		k.update(func() { k.append = to })
		w.Defer("reload audit", func(context.Context) error { k.update(func() { k.append = nil }); return nil })
		w.Go("reload audit", func(ctx context.Context) error { k.write(ctx, to); return nil })
		return nil
	})
	c.Go("reload committer", func(ctx context.Context) error { k.tell(ctx); return nil })
}

func (k *Committer) update(fn func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fn()
	close(k.changed)
	k.changed = make(chan struct{})
}

func (k *Committer) lost(why error) { k.update(func() { k.free = why }) }

// lock holds the lock until ctx ends, which ends the lease with it, and takes it again after
// it was lost.
func (k *Committer) lock(ctx context.Context, platform sql.Platform) {
	k.lost(errors.New("it is being taken"))
	for ctx.Err() == nil {
		lease, err := platform.Lock(ctx, LockKey)
		if err == nil {
			k.update(func() { k.lease, k.free = lease, nil })
			<-lease.Done()
			k.lost(errors.New("its session ended"))
			continue
		}
		if errors.Is(err, sql.ErrLocked) {
			err = errors.New("another process holds it")
		}
		k.lost(err)
		select {
		case <-ctx.Done():
		case <-time.After(retry):
		}
	}
}

// Refuse is why this process commits no generation now, nil when it may. It asks nobody, since a
// submission waits for nothing: Hold, at the begin of the operation, asks the session.
func (k *Committer) Refuse() error {
	if !def.Composes(k.Profile.Committed(), k.Catalog, sql.PlatformKey) {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return refused(k.free)
}

func refused(why error) error {
	if why == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", def.ErrNotCommitter, why)
}

// Hold returns nil once this process may commit c. It asks the session of the lock, since the
// server frees the lock of a dead one at once and the lease finds that out seconds later. It
// waits a while for the lock, which a generation that restarts its provider takes away for a
// moment.
func (k *Committer) Hold(ctx context.Context, c launch.Composition) error {
	if !def.Composes(c, k.Catalog, sql.PlatformKey) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, holdWait)
	defer cancel()
	for {
		k.mu.Lock()
		lease, free, changed := k.lease, k.free, k.changed
		k.mu.Unlock()
		if free == nil {
			if free = lease.Check(ctx); free == nil {
				return nil
			} // the lease has ended, and lock is about to say so
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return refused(free)
		}
	}
}

// audited reports whether the verdicts on c go to an audit chain: c has both providers.
func (k *Committer) audited(c launch.Composition) bool {
	return def.Composes(c, k.Catalog, audit.Key) && def.Composes(c, k.Catalog, sql.PlatformKey)
}

// state is what reload/committer says now, and what is closed when it may say something else.
func (k *Committer) state() (def.CommitterState, <-chan struct{}) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case k.free != nil:
		return def.CommitterState{Reason: refused(k.free).Error()}, k.changed
	case k.late != nil:
		return def.CommitterState{Held: true, Reason: "reload: the audit chain misses a verdict: " + k.late.Error()}, k.changed
	}
	return def.CommitterState{Held: true}, k.changed
}

func (k *Committer) tell(ctx context.Context) {
	tick := time.NewTicker(retry)
	defer tick.Stop()
	for {
		s, changed := k.state()
		_ = k.Tell(ctx, s) // it fails when the activation ends, and ctx with it
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

// Record has v written to the audit chain of the platform, and waits a while for it. A
// record that does not land undoes no commit: it is tried until it does, in order, and the
// process is not ready meanwhile. A process that ends first loses it. That a generation is
// about to be applied is recorded where it takes the chain away, which holds nothing later.
func (k *Committer) Record(ctx context.Context, v engine.Verdict) {
	is, was := k.audited(v.Composition), k.audited(k.Profile.Committed())
	switch {
	case v.Refused && !was:
		return
	case v.Applying && (is || !was):
		return
	case !is && !was:
		k.drop()
		return
	}
	signed, err := k.Profile.Signed(v.Composition)
	k.await(ctx, records.Of(v, signed, err))
}

// Act has r written as a verdict is, where the committed composition has a chain. What a value
// holds that the chain refuses is replaced.
func (k *Committer) Act(ctx context.Context, r audit.Record) error {
	r.Actor, r.Object, r.Detail = records.Text(r.Actor), records.Text(r.Object), maps.Clone(r.Detail)
	for name, v := range r.Detail {
		r.Detail[name] = records.Text(v)
	}
	if err := r.Check(); err != nil {
		return err
	}
	if k.audited(k.Profile.Committed()) {
		k.await(ctx, r)
	}
	return nil
}

// Loss writes the losses of v, once, and in no case ahead of a record that waits.
func (k *Committer) Loss(ctx context.Context, v engine.Verdict) error {
	k.mu.Lock()
	to, waits := k.append, len(k.pending)
	k.mu.Unlock()
	switch {
	case to == nil:
		return errors.New("no audit chain serves this process")
	case waits > 0:
		return errors.New("the audit chain misses an earlier record")
	case v.Result.Op.Actor == "":
		return errors.New("nobody is named who accepts it")
	}
	return to(ctx, records.Losses(v))
}

func (k *Committer) await(ctx context.Context, r audit.Record) {
	k.update(func() { k.pending = append(k.pending, r) })
	wait := time.NewTimer(auditWait)
	defer wait.Stop()
	for {
		k.mu.Lock()
		done, changed := len(k.pending) == 0 || k.late != nil, k.changed
		k.mu.Unlock()
		if done {
			return
		}
		select {
		case <-changed:
		case <-wait.C:
			k.update(func() {
				if len(k.pending) > 0 {
					k.late = cmp.Or(k.late, errors.New("no row of this process serves audit"))
				}
			})
		case <-ctx.Done():
			return
		}
	}
}

// drop gives up the records that wait for a chain that the committed composition has no more.
func (k *Committer) drop() {
	k.mu.Lock()
	lost := k.pending
	k.mu.Unlock()
	if len(lost) == 0 {
		return
	}
	for _, r := range lost {
		k.Log.Error("the audit chain left before it had this record", "action", r.Action, "generation", r.Object, "digest", r.Detail["digest"], "verdict", r.Detail["verdict"])
	}
	k.update(func() { k.pending, k.late = nil, nil })
}

// write appends the pending records, the oldest first, until ctx ends. A transaction whose
// end it did not hear may leave a record twice.
func (k *Committer) write(ctx context.Context, to appender) {
	for ctx.Err() == nil {
		k.mu.Lock()
		pending, changed := slices.Clone(k.pending), k.changed
		k.mu.Unlock()
		if len(pending) == 0 {
			select {
			case <-ctx.Done():
			case <-changed:
			}
			continue
		}
		err := to(ctx, pending[0])
		switch {
		case err == nil:
			k.update(func() {
				if len(k.pending) > 0 { // else they were dropped meanwhile
					k.pending = k.pending[1:]
				}
				if len(k.pending) == 0 {
					k.late = nil
				}
			})
		case ctx.Err() == nil:
			k.update(func() { k.late = err })
			select {
			case <-ctx.Done():
			case <-time.After(retry):
			}
		}
	}
}
