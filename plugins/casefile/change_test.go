// SPDX-License-Identifier: Apache-2.0

package casefile_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/casefile"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	routingfake "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// A change that ends while a run goes on gives the incident back to that run, and no second one starts
// beside it (ADR-030 decision 21): one that is denied meanwhile, and one that was applied before the
// incident opened and gets its verdict now. The run then ends as any other does.
func TestAChangeThatEndsWhileARunGoesOn(t *testing.T) {
	const web = "workload:prod/shop/Deployment/web"
	for name, c := range map[string]struct{ before, during func(*site, changes.Change) }{
		"denied": {func(*site, changes.Change) {}, func(s *site, c changes.Change) {
			s.tells(approval.TopicRequested, c)
			if got := s.on(cart); got.State != incidents.AwaitingApproval {
				s.Errorf("while the change waits the incident is %s", got.State)
			}
			must(s, s.ledger.Deny("acme", c.ID))
			s.ends(c, approval.Denied)
		}},
		"applied before the incident opened": {func(s *site, c changes.Change) {
			must(s, s.ledger.Approve("acme", c.ID))
			s.applies(c.ID)
		}, func(s *site, c changes.Change) {
			must(s, s.ledger.Conclude("acme", c.ID, changes.VerdictStillPresent, ""))
			s.tells(changes.TopicVerdict, s.ledger.Changes("acme")[0])
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			ch, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: "scale", Target: ref(t, web), Tier: 1, Rollback: "scale back"})
			must(t, err)
			c.before(s, ch)
			s.sends("acme", s.alert(cart, "a", func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, web)} }))
			in := s.on(cart)
			s.register(func(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
				if s.dispatched() == 1 {
					c.during(s, ch)
					if got := s.get(in.ID); got.State != incidents.Investigating || got.Runs[0].State != incidents.RunRunning {
						t.Errorf("after the change the incident is %s, and its run %s", got.State, got.Runs[0].State)
					}
					if run, err := s.inc.Investigate(s.as("acme"), amy, in.ID); !errors.Is(err, incidents.ErrState) {
						t.Errorf("a second run is accepted while one goes on: %+v, %v", run, err)
					}
				}
				step := *answer("It is the disk.", harnesses.Done)
				step.Run = req.Run.ID
				return out.Send(&step)
			})
			s.works()
			s.later(time.Hour)
			if got := s.get(in.ID); got.State != incidents.Open || got.Change != "" || len(got.Runs) != 1 || got.Runs[0].State != incidents.RunComplete {
				t.Errorf("in the end the incident is %s, follows %q, and its runs are %+v; the timeline is\n%s", got.State, got.Change, got.Runs, strings.Join(s.lines(in.ID), "\n"))
			}
		})
	}
}

// A change that an executor refused is denied before anybody was asked for it. The timeline of the incident says why, and
// the incident stays as it was.
func TestTheTimelineSaysWhyAChangeIsRefused(t *testing.T) {
	const web, why = "workload:prod/shop/Deployment/web", "the Recreate strategy stops all pods before replacing them"
	s := newSite(t)
	s.sends("acme", s.alert(cart, "a", func(a *signals.Stored) { a.Entities = []entity.Ref{ref(t, web)} }))
	in := s.on(cart)
	c, err := s.changes().Propose(s.as("acme"), amy, changes.Plan{Executor: "kubernetes", Action: "rollout-restart", Target: ref(t, web), Tier: 1, Rollback: changes.Noop})
	must(t, err)
	must(t, s.changes().Withdraw(s.as("acme"), c.ID, "", why))
	s.tells(changes.TopicVerdict, s.ledger.Changes("acme")[0])
	if got, lines := s.get(in.ID), strings.Join(s.lines(in.ID), "\n"); got.State != in.State || got.Change != "" || !strings.Contains(lines, "rollout-restart of "+web+", is denied: "+why) {
		t.Errorf("the incident was %s and is %s, follows %q, and its timeline is\n%s", in.State, got.State, got.Change, lines)
	}
}

// kept is a provider of harnesses that keeps the result of a run: a Dispatch does what the test says
// until there is one.
type kept struct {
	ended
	calls    int // of Dispatch, one after another
	dispatch func(k *kept) error
	away     int // how often Follow fails
	leased   int // how often a run that has ended is said to go on yet

	mu  sync.Mutex
	rec harnesses.Record
}

// ends is the end of the run, in this place or another.
func (k *kept) ends() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.rec.Result = k.res
}

// begins is the start of another attempt, with the result that it is to have.
func (k *kept) begins(res harnesses.Result) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.res, k.rec.Result = res, harnesses.Result{}
}

func (k *kept) by() harnesses.StoppedBy {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.rec.Result.StoppedBy
}

func (k *kept) Get(_ context.Context, run string) (*harnesses.Record, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.calls == 0 {
		return nil, harnesses.ErrNotFound
	}
	rec := k.rec
	rec.Task.Run, rec.Result.Run = run, run
	return &rec, nil
}

func (k *kept) Dispatch(_ context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	k.mu.Lock()
	k.calls++
	k.mu.Unlock()
	if by := k.by(); by == "" || by == harnesses.Failed { // one that has ended starts nothing
		if err := k.dispatch(k); err != nil {
			return nil, err
		}
		k.ends()
	} else if k.leased > 0 {
		k.leased--
		return nil, &harnesses.Wait{Why: harnesses.Going, After: time.Second}
	}
	res := k.res
	res.Run = t.Run
	return &res, nil
}

func (k *kept) Follow(ctx context.Context, run string, _ int64, _ func(*harnesses.Written) error) (*harnesses.Record, error) {
	if k.away > 0 {
		k.away--
		return nil, errors.New("the store is away")
	}
	for k.by() == "" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return k.Get(ctx, run)
}

// keeps has k provide the harnesses.
func (s *site) keeps(k *kept) {
	s.Helper()
	must(s, s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/kept", Provides: []kernel.AnyKey{harnesses.Key}, Apply: func(a *kernel.Context, _ any) error {
		return harnesses.Key.Provide(a, harnesses.Registry(k))
	}}), nil).Await(s.Context()))
	must(s, s.root.Settle(s.Context()))
}

// The marker counts from the start of the run that gave the answer, at whichever attempt of the job the
// answer is read (ADR-030 decisions 14 and 18).
func TestTheMarkerOfAnAnswerThatIsReadLater(t *testing.T) {
	joins := func(s *site, name string) { s.sends("acme", s.alert(cart, name)) }
	for name, c := range map[string]struct {
		away     int
		dispatch func(*site) func(*kept) error
		later    func(*site, *kept) // before the last attempt
		want     int
		leased   int
	}{
		"its end cannot be read": {1, func(s *site) func(*kept) error {
			return func(*kept) error { joins(s, "during"); return nil }
		}, func(*site, *kept) {}, 1, 0},
		"and the agents are paused then": {1, func(s *site) func(*kept) error {
			return func(*kept) error { joins(s, "during"); s.paused.Store(true); return nil }
		}, func(*site, *kept) {}, 1, 0},
		"it has ended, and its lease is held yet": {1, func(s *site) func(*kept) error {
			return func(*kept) error { joins(s, "during"); return nil }
		}, func(*site, *kept) {}, 1, 1},
		"it goes on in another place": {0, func(s *site) func(*kept) error {
			return func(k *kept) error {
				if k.calls == 1 {
					joins(s, "during")
					return errors.New("the connection is lost")
				}
				return &harnesses.Wait{Why: harnesses.Going, After: time.Minute}
			}
		}, func(s *site, k *kept) { joins(s, "meanwhile"); k.ends() }, 2, 0},
		"its process died, and it began again": {0, func(s *site) func(*kept) error {
			return func(k *kept) error {
				if k.calls == 1 {
					joins(s, "during")
					return errors.New("the process is gone")
				}
				return nil
			}
		}, func(*site, *kept) {}, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.unloads("harnesses")
			s.sends("acme", s.alert(cart, "a"))
			in := s.on(cart)
			k := &kept{ended: ended{res: harnesses.Result{StoppedBy: harnesses.Done, Harness: "one", Answer: &harnesses.Answer{Text: "It is the disk."}}}, away: c.away, leased: c.leased, dispatch: c.dispatch(s)}
			s.keeps(k)
			s.works()
			s.later(time.Minute)
			c.later(s, k)
			s.later(time.Minute)
			want := ""
			if c.want > 0 {
				want = fmt.Sprint(c.want, " alert", map[bool]string{true: "s"}[c.want > 1], " and 0 changes arrived after this analysis started and are not accounted for.")
			}
			got := s.get(in.ID)
			if run := got.Runs[0]; got.State != incidents.Open || run.State != incidents.RunComplete || run.Uncovered() != want || run.Started.IsZero() || s.says(in.ID, "The investigation starts") != 1 {
				t.Errorf("after %d dispatches the incident is %s, its run %+v with the marker %q, want %q; the timeline is\n%s", k.calls, got.State, run, run.Uncovered(), want, strings.Join(s.lines(in.ID), "\n"))
			}
		})
	}
}

// The answer of a run that starts again is that of its last attempt, though who follows the run finds the end
// of the one before.
func TestARunThatFailsTwice(t *testing.T) {
	s := newSite(t)
	s.unloads("harnesses")
	s.sends("acme", s.alert(cart, "a"))
	in := s.on(cart)
	s.keeps(&kept{dispatch: func(k *kept) error {
		time.Sleep(50 * time.Millisecond) // the follower has looked
		res := harnesses.Result{StoppedBy: harnesses.Failed, Failure: "the far end does not answer"}
		if k.calls == 3 {
			res = harnesses.Result{StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "It is the disk."}}
		}
		k.begins(res)
		return nil
	}})
	s.works()
	s.later(time.Minute)
	s.later(time.Minute)
	if run := s.get(in.ID).Runs[0]; run.State != incidents.RunComplete || run.Text != "It is the disk." {
		t.Errorf("the run is %+v; the timeline is\n%s", run, strings.Join(s.lines(in.ID), "\n"))
	}
}

// A reload of the row, or of one that its runs need, cuts a run off while its harness works. The run begins
// again and has its answer.
func TestARunThatAReloadCuts(t *testing.T) {
	for name, reload := range map[string]func(*site){
		"of the row": func(s *site) {
			must(s, s.fiber.Dispose(s.Context()))
			must(s, s.fiber.Await(s.Context())) // the handlers of its jobs have left
			s.fiber = s.root.Plugin(casefile.Plugin, nil)
			must(s, s.fiber.Await(s.Context()))
		},
		"of the router": func(s *site) {
			s.unloads("routing")
			_, p := routingfake.New()
			must(s, s.root.Plugin(p, nil).Await(s.Context()))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.sends("acme", s.alert(cart, "a"))
			in := s.on(cart)
			entered := make(chan struct{})
			var asked atomic.Int64
			s.register(func(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
				if asked.Add(1) == 1 {
					close(entered)
					<-ctx.Done()
					return ctx.Err()
				}
				step := *answer("It is the disk.", harnesses.Done)
				step.Run = req.Run.ID
				return out.Send(&step)
			})
			worked := make(chan error, 1)
			go func() { _, err := s.jobs.RunDue(s.Context()); worked <- err }()
			<-entered
			reload(s)
			must(t, s.root.Settle(t.Context()))
			must(t, <-worked)
			s.later(time.Minute)
			got := s.get(in.ID)
			if len(got.Runs) != 1 || got.State != incidents.Open || got.Runs[0].State != incidents.RunComplete || got.Runs[0].Text != "It is the disk." || s.says(in.ID, "The investigation starts") != 1 {
				t.Errorf("after the reload the incident is %s, and its runs are %+v; the timeline is\n%s", got.State, got.Runs, strings.Join(s.lines(in.ID), "\n"))
			}
		})
	}
}

// A condition goes where its incident is merged to, as an alert does, and keeps its own end there.
func TestAConditionOfAMergedIncident(t *testing.T) {
	s := newSite(t)
	acme := s.as("acme")
	opens := func(control string) string {
		t.Helper()
		id, err := s.inc.Open(acme, incidents.Opening{Key: ref(t, control), Pillar: "compliance", Title: control + " fails", Priority: "P3", Basis: "a finding"})
		must(t, err)
		s.settles()
		return id
	}
	is := func(id, what string, state incidents.State, firing int) {
		t.Helper()
		s.settles()
		if got := s.get(id); got.State != state || got.Firing != firing {
			t.Errorf("%s the incident is %s, and %d of %d fire; want %s and %d; the timeline is\n%s", what, got.State, got.Firing, got.Total, state, firing, strings.Join(s.lines(id), "\n"))
		}
	}
	s.sends("acme", s.alert(cart, "a"))
	service, one, two := s.on(cart).ID, opens("control:one"), opens("control:two")
	must(t, s.inc.Merge(acme, amy, one, two))
	is(two, "after the merge", incidents.Open, 2)
	must(t, s.inc.Resolve(acme, ref(t, "control:two"), "it passes"))
	is(two, "while the merged control fails", incidents.Open, 1)
	if id := opens("control:one"); id != two {
		t.Errorf("the control that is with %s opens %s", two, id)
	}
	must(t, s.inc.Merge(acme, amy, two, service))
	is(service, "after the second merge", incidents.Open, 2)
	must(t, s.inc.Resolve(acme, ref(t, "control:one"), "it passes"))
	is(service, "once the control passes", incidents.Open, 1)
	if id := opens("control:one"); id != service { // where an alert that fires again is too
		t.Errorf("the control that fails again opens %s, want %s, which had it", id, service)
	}
	must(t, s.inc.Resolve(acme, ref(t, "control:one"), "it passes"))
	s.sends("acme", s.alert(cart, "a", over))
	is(service, "once all is over", incidents.Resolved, 0)
	if id := opens("control:one"); id == service || id == one {
		t.Errorf("the control that fails later has the incident %s, which has ended", id)
	}
}
