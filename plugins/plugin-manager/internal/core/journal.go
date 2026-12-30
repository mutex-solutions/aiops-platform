// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The bounds of an audit row: how long an operation waits for its own, how long one transaction may
// take, and the pause before the next try.
const (
	auditWait = 5 * time.Second
	writeWait = 5 * time.Second
	retry     = time.Second
)

// Outcomes of an operation that no result and no error of the library names.
const (
	outcomePurged      = "purged"
	outcomeUnchanged   = "unchanged"    // there was nothing to write
	outcomeNotShown    = "not-shown"    // passed, and a later layer overrides the change
	outcomeNotApproved = "not-approved" // the purge waits for its approval, or nobody can give it
	outcomeLocked      = "locked"
	outcomeFailed      = "failed"
)

// entry is one operation that ended: its audit row, and its event where it completed.
type entry struct {
	record audit.Record
	change def.Change
	end    string
	emit   bool
	// awaits says that the operation of the queue ended nowhere yet: its generation restarted the
	// row before the verdict. The next activation waits for it, and has the library settle the files.
	awaits  bool
	from    context.Context // carries the actor and request values over a restart
	onChain chan struct{}   // closed once the row is
	audited bool
	durable bool // the end is still to be written, even with its audit row late
	act     *activity
}

// Journal keeps the entries whose audit row is not written, in their order, over the activations of
// the row, as the committer keeps its verdicts (ADR-065 decision 9). A process that ends first
// loses them.
type Journal struct {
	mu      sync.Mutex
	entries []*entry
	late    error         // why the first of them is still there
	wake    chan struct{} // closed and replaced by each change
	// open are the operations of the queue whose method has not returned, so that the library may still
	// restore the files of one that has its verdict.
	open map[reload.ID]bool
	live map[string]bool // acts accepted by this process, even across an activation
	turn chan struct{}   // site checks for an undo and its change share one turn
}

// NewJournal returns an empty one.
func NewJournal() *Journal {
	return &Journal{wake: make(chan struct{}), open: map[reload.ID]bool{}, live: map[string]bool{}, turn: make(chan struct{}, 1)}
}

func (j *Journal) knows(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.live[id]
}

func (j *Journal) update(fn func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fn()
	close(j.wake)
	j.wake = make(chan struct{})
}

// add appends e and waits a while until its row is on the chain. The operation is done either way:
// what does not land is tried until it does, and add then says why it is late.
func (j *Journal) add(ctx context.Context, e entry) error {
	e.onChain = make(chan struct{})
	j.update(func() { j.entries = append(j.entries, &e) })
	if e.awaits {
		return nil
	}
	wait := time.NewTimer(auditWait)
	defer wait.Stop()
	select {
	case <-e.onChain:
		return nil
	case <-ctx.Done():
	case <-wait.C:
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.late != nil {
		return j.late
	}
	return errors.New("the row unloads, or an entry before it waits")
}

// settled waits until no operation is left whose end this process has yet to hear, and whose files
// the next one would build on, and until the method of the operation id has returned, 0 for none.
func (j *Journal) settled(ctx context.Context, id reload.ID) error {
	for {
		j.mu.Lock()
		open, wake := j.open[id] || slices.ContainsFunc(j.entries, func(e *entry) bool { return e.awaits }), j.wake
		j.mu.Unlock()
		if !open {
			return nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// actsSettled waits for any end that an undo might otherwise read as still open.
func (j *Journal) actsSettled(ctx context.Context) error {
	for {
		j.mu.Lock()
		pending, wake := slices.ContainsFunc(j.entries, func(e *entry) bool { return e.durable }), j.wake
		j.mu.Unlock()
		if !pending {
			return nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// write appends the entries to the chain of the platform, the oldest first, until ctx ends, and
// says of each that completed that something changed. One transaction holds one row. A transaction
// whose end it did not hear may leave a row twice.
func (m *manager) write(ctx context.Context, changed kernel.EventDispatcher[def.Change]) {
	j := m.journal
	for ctx.Err() == nil {
		j.mu.Lock()
		var e *entry
		if len(j.entries) > 0 {
			e = j.entries[0]
		}
		wake := j.wake
		j.mu.Unlock()
		if e == nil {
			select {
			case <-ctx.Done():
			case <-wake:
			}
			continue
		}
		if e.awaits && !m.settle(ctx, e) {
			continue
		}
		var err error
		if !e.audited {
			bound, cancel := context.WithTimeout(ctx, writeWait)
			err = m.platform.PlatformTx(bound, func(tx sql.Tx) error { return m.chain.AppendTx(tx, e.record) })
			cancel()
			e.audited = err == nil
			if e.audited && e.emit {
				// A listener's failure is contained. The rows of installed artifacts have their own audience.
				for _, to := range []kernel.Audience{kernel.Unscoped, m.rows.Artifacts()} {
					if err := changed.Emit(ctx, to, e.change); err != nil {
						if e.change.Operation == def.Configure {
							m.log.Warn("plugin-manager/changed was not emitted", "operation", e.change.Operation, "id", e.change.ID)
						} else {
							m.log.Warn("plugin-manager/changed was not emitted", "error", err)
						}
					}
				}
			}
		}
		if e.act != nil {
			if late := m.finishAct(ctx, e.act.record, e.act.left); late == nil {
				j.update(func() {
					delete(j.live, e.act.record.ID)
					e.act, e.durable = nil, false
				})
			} else {
				err = errors.Join(err, late)
				if ctx.Err() == nil {
					m.log.Warn("the end of an act is late", "act", e.act.record.ID, "error", late)
				}
			}
		}
		if err != nil {
			j.mu.Lock()
			j.late = err
			j.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-time.After(retry):
			}
			continue
		}
		j.update(func() { j.entries, j.late = j.entries[1:], nil })
		close(e.onChain)
	}
}

// settle hears how the operation of e ended and has the library restore the files or keep them
// (ADR-062 decision 11). It reports false where ctx ended first.
func (m *manager) settle(ctx context.Context, e *entry) bool {
	if e.from != nil {
		ctx = carried{ctx, e.from}
	}
	r, verdict := m.queue.Await(ctx, e.change.ID)
	if ctx.Err() != nil {
		return false
	}
	var ch operations.Change
	var err error
	if e.act != nil {
		ch, err = m.settlingAct(ctx, e.act, e.change.ID)
	} else {
		caller := m.callerFor(ctx)
		caller.Reload = m.queue
		ch, err = m.ops.Settle(ctx, operations.SettleRequest{Caller: caller, Home: m.home, ID: e.change.ID})
	}
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		if e.change.Operation == def.Configure {
			m.log.Error("the files of an operation were not settled", "operation", e.change.Operation, "id", e.change.ID)
		} else {
			m.log.Error("the files of an operation were not settled", "operation", e.change.Operation, "id", e.change.ID, "error", err)
		}
	}
	if e.change.Operation != def.Configure {
		for _, n := range ch.Notes {
			m.log.Warn("the files of an operation that restarted the plugin manager were settled", "operation", e.change.Operation, "target", e.change.Target, "note", n)
		}
	}
	outcome, end := operations.VerdictUnknown, def.EndUnknown
	if verdict == nil {
		result := wire.EncodeResult(r)
		if e.act != nil {
			prior := e.act.change
			if ch.Artifact.ID == "" {
				ch.Artifact = prior.Artifact
			}
			if ch.Unit.Command == "" {
				ch.Unit = prior.Unit
			}
		}
		ch.Result = &result
		if err == nil {
			if r.Status != reload.Passed {
				err = errors.Join(operations.ErrSubmission, r.Err)
			}
			outcome, end = outcomeOf(ch, err)
		}
	}
	if e.act != nil {
		e.act.record.Cause, e.act.record.Says = "", ""
		m.finishActivity(ctx, e.act, ch, errors.Join(verdict, err), end)
		if ctx.Err() != nil {
			return false
		}
	}
	m.journal.update(func() {
		e.awaits, e.emit = false, outcome == string(reload.Passed) || outcome == operations.VerdictUnknown
		if e.change.Operation == def.Configure {
			e.emit = end == def.EndPassed
		}
		e.change.Outcome, e.record.Detail["outcome"] = outcome, outcome
		if verdict == nil && r.Generation != 0 && e.change.Operation != def.Configure {
			e.record.Detail["composition"] = "sha256:" + ch.Result.Digest
		}
	})
	return true
}

// ended is the entry of an operation that submits, which did ch and returned err. Its row holds ids,
// digests and words of the platform alone (audit.Record).
func ended(command, target string, ch operations.Change, err error) entry {
	if ch.Artifact.ID != "" {
		target = ch.Artifact.ID
	}
	outcome, end := outcomeOf(ch, err)
	e := entry{change: def.Change{Operation: command, Target: target, Outcome: outcome, Digest: ch.Artifact.Digest}, end: end}
	detail := map[string]string{"outcome": e.change.Outcome}
	if e.change.Digest != "" {
		detail["digest"] = e.change.Digest
	}
	if r := ch.Result; r != nil {
		e.change.ID = r.ID
		detail["composition"] = "sha256:" + r.Digest
	} else if n := len(ch.IDs); n > 0 {
		e.change.ID = ch.IDs[n-1]
	}
	if e.change.ID != 0 {
		detail["operation"] = strconv.FormatUint(uint64(e.change.ID), 10)
	}
	e.record = audit.Record{Action: command, Object: target, Detail: detail}
	// What the library has written it has kept: a restore leaves nothing written.
	e.emit = err == nil || len(ch.Written) > 0
	e.awaits = unheard(ch, err)
	return e
}

// unheard reports whether the queue took the operation and its end was not heard.
func unheard(ch operations.Change, err error) bool {
	return errors.Is(err, operations.ErrSubmission) && ch.Result == nil && ch.Error == nil && len(ch.IDs) > 0 && !strings.Contains(err.Error(), operations.NoFinalResult)
}

// outcomeOf keeps the audit vocabulary and gives each of its cases the end shown for an act.
func outcomeOf(ch operations.Change, err error) (auditOutcome, actEnd string) {
	is := func(target error) bool { return errors.Is(err, target) }
	switch {
	case is(operations.ErrLayer):
		return def.EndRefused, def.EndGit
	case ch.Result == nil && ch.Last == reload.Passed && err == nil:
		return string(reload.Passed), def.EndPassed
	case err == nil && ch.Result == nil && ch.Outcome != "":
		return outcomeUnchanged, def.EndUnknown
	case err == nil && ch.Result == nil:
		return outcomeUnchanged, def.EndPassed
	case is(operations.ErrNotStopped):
		return operations.UnitNotStopped, def.EndPassed
	case err == nil, is(operations.ErrSubmission) && ch.Result != nil && ch.Result.Status != reload.Passed:
		switch status := ch.Result.Status; status {
		case reload.Passed:
			return string(status), def.EndPassed
		case reload.Rejected, reload.RolledBack:
			return string(status), def.EndUndone
		default:
			return string(status), def.EndUnknown
		}
	case is(operations.ErrSubmission) && ch.Result != nil:
		return outcomeNotShown, def.EndGit
	case is(operations.ErrSubmission) && ch.Error == nil && len(ch.IDs) == 0: // nothing to write, and the process overrides it
		return outcomeNotShown, def.EndGit
	case unheard(ch, err):
		return operations.VerdictUnknown, def.EndUnknown
	case is(operations.ErrSubmission) && ch.Error == nil:
		return operations.NoFinalResult, def.EndUnknown
	case is(def.ErrApproval):
		return outcomeNotApproved, def.EndRefused
	case is(operations.ErrNotPurged):
		return wire.CauseNotPurged, def.EndUnknown
	case is(operations.ErrRebuildRequired):
		return wire.CauseRebuild, def.EndRefused
	case is(operations.ErrLocked):
		return outcomeLocked, def.EndRefused
	case is(operations.ErrSubmission), is(operations.ErrRefused), is(operations.ErrUsage), is(def.ErrSecretsWriteDenied):
		return operations.SubmitRefused, def.EndRefused
	case is(context.Canceled):
		return outcomeFailed, def.EndInterrupted
	}
	return outcomeFailed, def.EndUnknown
}

// following is the queue as the library gets it for one operation: the journal has the ids of what
// it submits until done.
type following struct {
	reload.Reload
	j   *Journal
	ids []reload.ID
	// state is how often the operation was submitted, or left where its caller left before it was.
	state atomic.Int32
}

const left = -1

// leave reports whether the caller left an operation that was not submitted, which then never is.
func (f *following) leave() bool { return f.state.CompareAndSwap(0, left) }

func (f *following) Submit(ctx context.Context, op reload.Op) (reload.ID, error) {
	if !f.state.CompareAndSwap(0, 1) {
		if f.state.Load() == left {
			return 0, context.Canceled
		}
		f.state.Add(1) // which left does not change any more
	}
	id, err := f.Reload.Submit(ctx, op)
	if err == nil {
		f.ids = append(f.ids, id)
		f.j.update(func() { f.j.open[id] = true })
	}
	return id, err
}

func (f *following) done() {
	f.j.update(func() {
		for _, id := range f.ids {
			delete(f.j.open, id)
		}
	})
}
