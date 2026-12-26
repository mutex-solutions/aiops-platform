// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	attempts = 3           // of a run whose harness fails
	killed   = 25          // of its job, which those of a killed process count against
	later    = time.Minute // until a run that cannot start is looked at again
	think    = time.Second // of the listeners of the gate (ADR-066 decision 7)
)

// work is what the job of a run gets.
type work struct {
	Incident string `json:"incident"`
	N        int32  `json:"n"`
}

// ask adds a run to x and the job that does it, for a person or, by nobody, for the policy of the key.
// The graver the incident, the sooner its turn comes, and questions wait behind all of them. The key of
// the job has the number of the run: the row of the incident sees to it that one waits or goes on at a
// time, and a run that is asked for while the last job ends is not lost with it.
func (u *unit) ask(x *incidentRow, by string) (incidents.Run, error) {
	x.Runs++
	run := incidents.Run{ID: harnesses.NewRunID(), State: incidents.RunWaiting, By: by, Asked: u.now}
	payload, err := json.Marshal(work{x.ID, x.Runs})
	if err != nil {
		return run, err
	}
	job, err := u.r.jobs.EnqueueTx(u.tx, jobs.Job{Kind: kindInvestigate, Payload: payload, Unique: fmt.Sprint(x.ID, "/", x.Runs), Priority: turn(x.Priority), MaxAttempts: killed})
	if err != nil {
		return run, err
	}
	doc, err := text(run)
	if err == nil {
		_, err = exec(u, putRun, runRow{Incident: x.ID, N: x.Runs, ID: run.ID, State: string(run.State), Job: job, Doc: doc})
	}
	return run, err
}

// turn is the priority of the runs of an incident, whose jobs and whose place in the queue for a slot go by it.
func turn(priority string) int { return max(map[string]int{"P1": 3, "P2": 2}[priority], 1) }

// goesOn reports whether a run of x goes on. Only the last one can: no run is asked for before it has
// ended.
func (u *unit) goesOn(x *incidentRow) (bool, error) {
	if x.Runs == 0 {
		return false, nil
	}
	v, err := exec(u, getRun, ofRun{x.ID, x.Runs})
	return v.State == string(incidents.RunRunning), err
}

// keep writes run into v.
func (u *unit) keep(v *runRow, run incidents.Run) (err error) {
	if v.Doc, err = text(run); err == nil {
		v.State = string(run.State)
		_, err = exec(u, putRun, *v)
	}
	return err
}

// finish ends run in the state, on the timeline too.
func (u *unit) finish(x *incidentRow, v *runRow, run incidents.Run, to incidents.RunState) error {
	run.State, run.Ended = to, u.now
	says := map[incidents.RunState]string{
		incidents.RunComplete: "The investigation gives an answer", incidents.RunIncomplete: "The investigation gives a part of an answer", incidents.RunFailed: "The investigation failed",
		incidents.RunDenied: "The investigation is denied", incidents.RunCancelled: "The investigation is cancelled"}[to]
	switch {
	case to == incidents.RunIncomplete && run.Text == "":
		says = "The investigation ends with no answer, and with a digest of what it did"
	case run.Failure != "":
		says += ": " + line(run.Failure, 1000)
	}
	if run.StoppedBy != "" && run.StoppedBy != string(harnesses.Done) && to == incidents.RunIncomplete {
		says += fmt.Sprintf(", stopped by %s after %s", run.StoppedBy, many(run.Steps, "step"))
	}
	if len(run.Flags) > 0 {
		says += " (" + strings.Join(run.Flags, ", ") + ")"
	}
	if said := run.Uncovered(); said != "" {
		says += ". " + said
	}
	if err := u.keep(v, run); err != nil {
		return err
	}
	return u.tell(x, incidents.TopicCompleted, incidents.Entry{Text: says, Detail: map[string]string{"run": run.ID, "state": string(to)}},
		func(e *incidents.Event) { e.Run, e.Uncovered = run.ID, run.Uncovered() != "" })
}

// investigator is the part of the row that starts runs, while there are harnesses to run them.
type investigator struct {
	*row
	act    *kernel.Context
	runs   harnesses.Registry
	routes routing.Routing
}

// work is one attempt of the job of a run: the switch, the gate, the claim, the run and its end
// (05-c3-pillars.md section 5.4). It takes no lease of its own.
func (i *investigator) work(ctx context.Context, job jobs.Job) error {
	var w work
	if err := json.Unmarshal(job.Payload, &w); err != nil {
		return err
	}
	x, run, err := i.load(ctx, w)
	if err != nil || x == nil || run.Over() { // purged, or cancelled with the incident
		return err
	}
	// A run that has ended starts nothing: its result is read, whatever a new one would wait for and
	// whose agent would have it now, and what came since it began is counted already.
	rec, err := i.runs.Get(ctx, run.ID)
	if err != nil && !errors.Is(err, harnesses.ErrNotFound) {
		return i.cannot(ctx, w, run, err)
	}
	was, task := run, (*harnesses.Task)(nil)
	claimed := err != nil || rec.Result.StoppedBy == "" || rec.Result.StoppedBy.Again()
	if !claimed {
		task = &rec.Task
	} else {
		if i.switches.On(launch.AgentsPaused) {
			return i.waits(ctx, w, string(harnesses.Paused), later)
		}
		in, err := x.incident()
		if err != nil {
			return err
		}
		switch why, denied, err := i.permits(ctx, in); {
		case errors.Is(err, tenanttrees.ErrNoTree): // the tree of the tenant is away: the job snoozes, and the attempt does not count
			return i.cannot(ctx, w, run, err)
		case err != nil:
			return err
		case denied:
			run.Failure = why
			return i.close(ctx, w, run, incidents.RunDenied)
		case why != "":
			return i.waits(ctx, w, why, later)
		}
		route, err := i.routes.Pillar(ctx, routing.Ask{Hint: x.Pillar})
		if err != nil {
			return err
		}
		var why string
		run, why, err = i.claim(ctx, w)
		switch {
		case err != nil:
			return err
		case run.Over():
			return nil
		case why != "":
			return i.waits(ctx, w, why, later)
		}
		task = &harnesses.Task{Kind: harnesses.Investigate, Agent: route.Pillar, Subject: incidents.Subject(x.ID), Trigger: x.Key, Actor: run.By, Run: run.ID, Priority: turn(x.Priority)}
	}
	res, err := i.play(ctx, w, &run, task)
	if ctx.Err() != nil {
		return ctx.Err() // the row unloads, and the run starts again with its job, or the incident has ended
	}
	if w8 := harnesses.Waits(err, i.clk.Now()); w8 != nil && w8.Why == harnesses.Going {
		if !claimed { // it has ended, and its lease is held yet
			return jobs.SnoozeFor(w8.After)
		}
		return i.elsewhere(ctx, w, was, w8.After)
	} else if w8 != nil {
		return i.waits(ctx, w, strings.TrimPrefix(w8.Error(), "harnesses: "), w8.After)
	}
	if errors.Is(err, harnesses.ErrTask) { // it will never be another one
		run.Failure = err.Error()
		return i.close(ctx, w, run, incidents.RunFailed)
	}
	if err != nil { // no harness was asked, or its result cannot be read now: the run is there
		return i.cannot(ctx, w, run, err)
	}
	return i.ends(ctx, w, run, res)
}

func (i *investigator) cannot(ctx context.Context, w work, run incidents.Run, err error) error {
	i.log.WarnContext(ctx, "an investigation cannot go on now, and is looked at again", "tenant", tenantOf(ctx), "incident", w.Incident, "run", run.ID, "error", err)
	return jobs.SnoozeFor(later)
}

// elsewhere undoes the claim of a run that goes on in another place since an earlier one: what came after
// that one is not in the answer. was is the run as it stood before the claim.
func (i *investigator) elsewhere(ctx context.Context, w work, was incidents.Run, after time.Duration) error {
	if err := i.on(ctx, w, func(u *unit, _ *incidentRow, v *runRow, run incidents.Run) error {
		if was.Started.IsZero() {
			return nil
		}
		run.Started = was.Started
		v.Alerts, v.Changes = v.Alerts+int32(was.AlertsAfter), v.Changes+int32(was.ChangesAfter)
		return u.keep(v, run)
	}); err != nil {
		return err
	}
	return jobs.SnoozeFor(after)
}

func (i *investigator) load(ctx context.Context, w work) (x *incidentRow, run incidents.Run, err error) {
	err = i.write(ctx, func(u *unit) error {
		v, found, err := absent(exec(u, getIncident, ofID{w.Incident}))
		if err != nil || !found {
			return err
		}
		r, err := exec(u, getRun, ofRun{w.Incident, w.N})
		if err != nil {
			return err
		}
		x = &v
		run, err = r.run()
		return err
	})
	return x, run, err
}

// permits asks the gate. A listener that answers a denial ends the run. One that is not there denies
// too, and the run waits for it: a storm-mode that failed stops the runs and loses none.
func (i *investigator) permits(ctx context.Context, in incidents.Incident) (why string, denied bool, err error) {
	if err := i.trees(ctx); err != nil {
		return "", false, err
	}
	to, err := i.dir.Audience(ctx)
	if err != nil {
		return "", false, err
	}
	within, cancel := context.WithTimeout(ctx, think)
	defer cancel()
	d := i.gate.Check(within, to, incidents.Investigation{Incident: in})
	if err := ctx.Err(); err != nil || d.Verdict == incidents.Allow {
		return "", false, err
	}
	for _, v := range d.Votes {
		if v.Verdict == incidents.Deny && v.Err == nil {
			return "the row " + cmp.Or(v.Row, "with no id") + " denies it", true, nil
		}
		var f *gate.Fault
		if errors.As(v.Err, &f) {
			why = "a listener of the gate does not answer"
			if f.Row != "" {
				why = "the row " + f.Row + " is not active"
			}
		}
	}
	return cmp.Or(why, "the gate does not answer"), false, nil
}

// waits records why a run does not start, on the timeline once for each reason, and has its job look
// again.
func (i *investigator) waits(ctx context.Context, w work, why string, after time.Duration) error {
	if err := i.on(ctx, w, func(u *unit, x *incidentRow, v *runRow, run incidents.Run) error {
		if run.State == incidents.RunRunning && x.State == string(incidents.Investigating) {
			x.State = string(incidents.Open)
		}
		if run.Waits != why {
			if _, err := u.line(x, incidents.Entry{Kind: incidents.KindWaiting, Text: "The investigation waits: " + why, Detail: map[string]string{"run": run.ID}}); err != nil {
				return err
			}
		}
		run.State, run.Waits, run.Started = incidents.RunWaiting, why, time.Time{}
		if err := u.keep(v, run); err != nil {
			return err
		}
		return u.settle(x)
	}); err != nil {
		return err
	}
	return jobs.SnoozeFor(after)
}

// on runs fn on the incident and the run of w, where neither has ended, and writes the incident back.
func (i *investigator) on(ctx context.Context, w work, fn func(*unit, *incidentRow, *runRow, incidents.Run) error) error {
	return i.write(ctx, func(u *unit) error {
		x, err := u.hold(w.Incident)
		if err != nil {
			return err
		}
		v, err := exec(u, getRun, ofRun{w.Incident, w.N})
		if err != nil {
			return err
		}
		run, err := v.run()
		if err != nil || run.Over() || !x.Open {
			return err
		}
		if err := fn(u, x, &v, run); err != nil {
			return err
		}
		return u.save(x)
	})
}

// claim takes the incident to investigating. What it counts from now on is not in the answer. A run
// that is over when it returns has ended meanwhile; why says what is in its way.
func (i *investigator) claim(ctx context.Context, w work) (out incidents.Run, why string, err error) {
	out.State = incidents.RunCancelled // what stands where the incident has ended meanwhile
	err = i.on(ctx, w, func(u *unit, x *incidentRow, v *runRow, run incidents.Run) error {
		out = run
		s := incidents.State(x.State)
		switch {
		case s == incidents.Escalated:
			run.Waits, run.Failure = "", "the incident is escalated"
			out.State = incidents.RunCancelled
			return u.finish(x, v, run, incidents.RunCancelled)
		case s != incidents.Investigating && s != incidents.Open:
			why = "the incident is " + strings.ReplaceAll(string(s), "_", " ")
			return nil
		}
		if run.Waits == "" && run.State == incidents.RunWaiting && v.Attempts == 0 {
			by := "by itself"
			if run.By != "" {
				by = "for " + run.By
			}
			if _, err := u.line(x, incidents.Entry{Kind: incidents.KindStarted, Text: "The investigation starts " + by, Detail: map[string]string{"run": run.ID}}); err != nil {
				return err
			}
		}
		x.State = string(incidents.Investigating)
		run.State, run.Started = incidents.RunRunning, u.now
		v.Alerts, v.Changes = 0, 0
		out = run
		return u.keep(v, run)
	})
	return out, why, err
}

// play dispatches the run and meanwhile puts each text that it has for a person on the timeline.
func (i *investigator) play(ctx context.Context, w work, run *incidents.Run, t *harnesses.Task) (*harnesses.Result, error) {
	follow, stop := context.WithCancel(ctx)
	defer stop()
	type end struct {
		rec *harnesses.Record
		err error
	}
	followed, dispatched := make(chan end, 1), make(chan struct{})
	seen := int64(0)
	if err := i.write(ctx, func(u *unit) error {
		v, err := exec(u, getRun, ofRun{w.Incident, w.N})
		seen = v.Step
		return err
	}); err != nil {
		return nil, err
	}
	i.act.Go("the findings of a run", func(context.Context) error { // follow ends with the job, which ends with the row
		rec, err := harnesses.FollowOn(follow, i.runs, t.Run, seen, dispatched, func(s *harnesses.Written) error {
			if s.Message == nil {
				return nil
			}
			return i.finds(follow, w, s)
		})
		followed <- end{rec, err}
		return nil
	})
	res, err := i.runs.Dispatch(ctx, t)
	if err != nil {
		stop()
		<-followed
		return nil, err
	}
	close(dispatched)
	// The steps are all there once the run has ended, and one that another process works ends with the
	// record.
	select {
	case e := <-followed:
		if e.err != nil {
			return nil, e.err
		}
		res = &e.rec.Result
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	run.Steps, err = i.steps(ctx, t.Run)
	return res, err
}

// steps counts those of the last attempt of a run, which has ended.
func (i *investigator) steps(ctx context.Context, id string) (n int, err error) {
	last := 0
	_, err = i.runs.Follow(ctx, id, 0, func(s *harnesses.Written) error {
		if s.Attempt != last {
			last, n = s.Attempt, 0
		}
		if s.ModelCall != nil || s.ToolCall != nil {
			n++
		}
		return nil
	})
	return n, err
}

// finds writes an interim finding, once for each step.
func (i *investigator) finds(ctx context.Context, w work, s *harnesses.Written) error {
	return i.on(ctx, w, func(u *unit, x *incidentRow, v *runRow, run incidents.Run) error {
		if s.Seq <= v.Step {
			return nil
		}
		v.Step = s.Seq
		if _, err := exec(u, putRun, *v); err != nil {
			return err
		}
		return u.tell(x, incidents.TopicFinding, incidents.Entry{Text: s.Message.Text, Detail: map[string]string{"run": run.ID, "step": fmt.Sprint(s.Seq)}},
			func(e *incidents.Event) { e.Run = run.ID })
	})
}

// ends takes the result of a run into the incident. A run that a harness failed starts again, with a
// longer wait each time, and has failed after the third.
func (i *investigator) ends(ctx context.Context, w work, run incidents.Run, res *harnesses.Result) error {
	if res.StoppedBy == harnesses.Failed {
		failed, last := errors.New(cmp.Or(res.Failure, "the harness gave nothing")), false
		if err := i.on(ctx, w, func(u *unit, x *incidentRow, v *runRow, run incidents.Run) error {
			v.Attempts++
			if last = v.Attempts >= attempts; !last {
				_, err := u.line(x, incidents.Entry{Kind: incidents.KindWaiting, Text: "The investigation failed and is tried again: " + line(failed.Error(), 1000), Detail: map[string]string{"run": run.ID}})
				if err != nil {
					return err
				}
			}
			_, err := exec(u, putRun, *v)
			return err
		}); err != nil {
			return err
		}
		if !last {
			return failed
		}
		run.Failure, run.Harness, run.Version, run.Digest = failed.Error(), res.Harness, res.Version, plain(res.Digest, 64<<10)
		return i.close(ctx, w, run, incidents.RunFailed)
	}
	run.Harness, run.Version, run.Instead, run.StoppedBy, run.Failure = res.Harness, res.Version, res.Instead, string(res.StoppedBy), res.Failure
	to := incidents.RunIncomplete
	if res.Answer != nil {
		run.Text = plain(res.Answer.Text, 256<<10)
		if !res.StoppedBy.Partial() {
			to = incidents.RunComplete
		}
	} else {
		run.Digest = plain(res.Digest, 64<<10)
	}
	if c := res.Checked; c != nil {
		run.Flags, run.Contract, run.RCA = slices.Clone(c.Flags), c.Contract, c.Parsed
	}
	if to == incidents.RunIncomplete && !slices.Contains(run.Flags, "incomplete") {
		run.Flags = append(run.Flags, "incomplete") // where the pillar names no checker
	}
	return i.close(ctx, w, run, to)
}

// close writes the end of a run, with its answer as an artifact, and gives the incident back: it is
// open, or it ends, where its alerts have cleared meanwhile. No answer ends an incident by itself.
func (i *investigator) close(ctx context.Context, w work, run incidents.Run, to incidents.RunState) error {
	if err := i.on(ctx, w, func(u *unit, x *incidentRow, v *runRow, was incidents.Run) error {
		run.Waits, run.AlertsAfter, run.ChangesAfter = "", int(v.Alerts), int(v.Changes)
		if run.Instead != "" {
			if _, err := u.line(x, incidents.Entry{Kind: incidents.KindNote, Text: fmt.Sprintf("The harness %s was selected and did not come: %s did the investigation", run.Instead, run.Harness)}); err != nil {
				return err
			}
		}
		if x.State == string(incidents.Investigating) {
			x.State = string(incidents.Open)
		}
		if err := u.finish(x, v, run, to); err != nil {
			return err
		}
		if run.Text != "" || run.Digest != "" {
			run.State = to
			doc, err := text(run)
			if err == nil {
				_, err = exec(u, putArtifact, artifactRow{x.ID, run.ID, "rca", u.now, doc})
			}
			if err != nil {
				return err
			}
		}
		return u.settle(x)
	}); err != nil {
		return err
	}
	i.ended.Record(ctx, 1, string(to))
	return nil
}
