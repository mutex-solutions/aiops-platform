// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	askAgain   = 10 * time.Second // the first wait of a change whose approval was not asked for
	watchEvery = 20 * time.Second // between two looks at an open call
	roundAfter = 5 * time.Second  // the first wait between two rounds of checks
)

// check is one registration.
type check struct {
	verifiers.Verifier
	question verifiers.Question
}

// registry is what the row provides under verifiers.
type registry struct{ r *row }

func (g registry) Register(c *kernel.Context, name string, q verifiers.Question, v verifiers.Verifier) error {
	if err := verifiers.Check(q, v); err != nil {
		return err
	}
	return c.Effect(verifiers.Label(name), func() (kernel.Disposer, error) { return g.r.table.Add(c, name, check{v, q}) })
}

func (g registry) Inventory() []verifiers.Registration { return g.r.table.Inventory() }

// decided hears of each vote. The event only says that there is something to read: the ticket is read
// again, so one that was told late, or twice, changes nothing.
func (r *row) decided(ctx context.Context, e events.Event) error {
	var said approval.Event
	if json.Unmarshal(e.Payload, &said) != nil || said.ApprovalID == "" || said.State == approval.Open {
		return nil
	}
	t, err := r.approval.Get(ctx, said.ApprovalID)
	if errors.Is(err, approval.ErrUnknown) {
		return nil
	}
	if err != nil {
		return err
	}
	return r.settle(ctx, t)
}

// of reads what a job is for, and the change as it is now. ok is false for one with nothing to do.
func (r *row) of(ctx context.Context, j jobs.Job) (w work, c held, ok bool, err error) {
	if json.Unmarshal(j.Payload, &w) != nil {
		return w, c, false, nil
	}
	if c, err = r.get(ctx, w.Change); errors.Is(err, changes.ErrUnknown) {
		return w, c, false, nil
	}
	return w, c, err == nil, err
}

// asks has a change wait on an approval, and tries that for an hour at most: a listener of the gate
// that is away and a tier table that does not hold refuse the request itself, and another person may
// have a ticket open for the same plan.
func (r *row) asks(ctx context.Context, j jobs.Job) error {
	w, c, ok, err := r.of(ctx, j)
	if !ok || !slices.Contains([]changes.State{changes.Planned, changes.PendingApproval, changes.Denied}, c.State) {
		return err
	}
	if err = r.ask(ctx, w.Change); err == nil || ctx.Err() != nil || errors.Is(err, kernel.ErrInactive) {
		return err
	}
	waited := r.now().Sub(c.Updated)
	r.log.Warn("the approval of a change cannot be asked for", "change", c.ID, "for", waited.Round(time.Second), "error", err)
	if waited < askFor {
		return jobs.SnoozeFor(min(max(waited, askAgain), time.Minute))
	}
	return r.write(ctx, func(u *unit) error {
		c, err := u.hold(w.Change)
		if err != nil || !c.unasked() {
			return err
		}
		if c.State == changes.Planned {
			if err := u.move(&c, changes.PendingApproval, "", ""); err != nil {
				return err
			}
		}
		return u.move(&c, changes.Expired, "nobody could be asked for its approval", "")
	})
}

// watches ends the call that has no report once none can come: its token and the longest call are
// over, or the process that signed the token, and alone takes its report, is gone.
//
// ponytail: a process that cannot write for a minute counts as gone, though it lives. The change is
// then uncertain, and a person looks: nothing is applied twice.
func (r *row) watches(ctx context.Context, j jobs.Job) error {
	w, c, ok, err := r.of(ctx, j)
	if !ok || c.State != changes.Applying || c.token != w.Token {
		return err
	}
	now, end := r.now(), c.ends.Add(longest)
	if now.Before(end) && (r.open.live(w.Token) || now.Before(c.seen.Add(silent))) {
		return jobs.SnoozeFor(min(watchEvery, end.Sub(now)))
	}
	return r.gone(ctx, c.ID, w.Token)
}

// verifies makes one round of checks on an applied change. The first is at once, and the wait before
// the next is as long as the change has been applied by then, so it doubles, until the window ends.
func (r *row) verifies(ctx context.Context, j jobs.Job) error {
	w, c, ok, err := r.of(ctx, j)
	if !ok {
		return err
	}
	if c.State == changes.Applied {
		if err := r.write(ctx, func(u *unit) (err error) {
			if c, err = u.hold(w.Change); err != nil || c.State != changes.Applied {
				return err
			}
			return u.move(&c, changes.Verifying, "", "")
		}); err != nil {
			return err
		}
	}
	if c.State != changes.Verifying {
		return nil
	}
	window, since := cmp.Or(c.Plan.Window, r.cfg.VerifyWindow), r.now().Sub(c.Applied)
	last := since >= window
	if err := r.trees(ctx); err != nil && since < 2*window { // the tree may bring verifiers of the tenant
		r.log.Warn("the checks on a change wait for the rows of its tenant", "change", c.ID, "error", err)
		return jobs.SnoozeFor(roundAfter)
	}
	v, reason, ok := r.round(ctx, c.Change, last)
	if err := cmp.Or(ctx.Err(), r.act.Std().Err()); err != nil {
		return err // what was cut says nothing of the change
	}
	if !ok {
		return jobs.SnoozeFor(min(max(since, roundAfter), window-since))
	}
	return r.write(ctx, func(u *unit) error {
		c, err := u.hold(w.Change)
		if err != nil || c.State != changes.Verifying {
			return err
		}
		if v == changes.VerdictFailed {
			if later, err := u.superseded(c); err != nil {
				return err
			} else if later {
				return u.conclude(&c, changes.VerdictUncertain, changes.Superseded)
			}
		}
		return u.conclude(&c, v, reason)
	})
}

// round asks the verifiers of the condition and, in the last round, where that is not gone, those of
// the write.
func (r *row) round(ctx context.Context, c changes.Change, last bool) (v changes.Verdict, reason string, ok bool) {
	var said []verifiers.Answer
	for _, q := range []verifiers.Question{verifiers.Condition, verifiers.Write} {
		for _, e := range r.table.All(ctx) {
			if e.Value.question == q {
				said = append(said, verifiers.Answer{Question: q, Finding: r.finds(ctx, e, c)})
			}
		}
		if v, reason, ok = verifiers.Judge(said, q == verifiers.Write); ok || !last {
			break
		}
	}
	return v, reason, ok
}

// finds asks one verifier. One that fails, that the guard cuts or withholds, or that answers another
// question could not look. The call ends soon after the fiber of the verifier or this one begins to unload.
func (r *row) finds(ctx context.Context, e tenants.Entry[check], c changes.Change) verifiers.Finding {
	h, _ := tenants.FromContext(ctx)
	found := verifiers.Unreadable
	held, stop := guard.While(ctx, e.Std, r.act.Std())
	defer stop()
	err := r.guard.Do(held, h.Tenant(), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) error {
		f, err := e.Value.Verify(ctx, c.Clone())
		if err == nil && e.Value.question.Admits(f) {
			found = f
		}
		return err
	}, "verifier", e.Name)
	if err != nil && ctx.Err() == nil {
		r.log.Warn("a check on a change could not look", "change", c.ID, "verifier", e.Name, "error", err)
	}
	if ctx.Err() == nil && r.act.Std().Err() == nil { // what was cut says nothing
		r.checked.Record(ctx, 1, string(e.Value.question), string(found))
	}
	return found
}
