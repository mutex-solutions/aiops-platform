// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
)

const (
	// runs is how often a reading has each case in each arm, as the grader counts them (decision 10).
	runs = 3
	// tries is how often a case-run is made that is void each time. The estate is then for a person.
	tries = 3
	// back is how far the check before a reading looks: a run reads a day of a host (runbooks/host.md).
	back = 24 * time.Hour
)

// reading is what a runner makes on one estate, whose cases never overlap: two faults have two causes.
type reading struct {
	*settings
	*site
	estate *estate
	cases  map[string]eval.Case
	name   string
	log    io.Writer
	emit   func(eval.Record) error
	kept   map[key]bool
	last   string // the case that broke the estate last
}

// automatic is the policy of an incident whose investigation starts by itself (correlator.Policy).
const automatic = "automatic"

// key is a case-run.
type key struct {
	arm, id string
	run     int
}

func (r *reading) say(format string, a ...any) {
	fmt.Fprintf(r.log, "%s "+format+"\n", append([]any{time.Now().UTC().Format(time.TimeOnly)}, a...)...)
}

// all makes the reading, or the part of it that this estate has.
func (r *reading) all(ctx context.Context) error {
	for _, a := range r.Arms {
		if a.Model.Unpinned {
			return fmt.Errorf("the arm %s is unpinned: a reading has pinned weights alone, and try takes it", a.Name)
		}
	}
	if err := r.keep(); err != nil {
		return err
	}
	var ids []string
	for i, id := range slices.Sorted(maps.Keys(r.cases)) {
		if i%r.Part.Of == r.Part.N-1 {
			ids = append(ids, id)
		}
	}
	for _, a := range r.Arms {
		if err := r.arm(ctx, a, ids, runs); err != nil {
			return fmt.Errorf("the arm %s: %w", a.Name, err)
		}
	}
	return nil
}

// keep passes on the records of a reading that broke off. They are of this product and these weights, or
// the rows would be of two.
func (r *reading) keep() error {
	r.kept = map[key]bool{}
	if r.Keep == "" {
		return nil
	}
	f, err := os.Open(r.Keep)
	if err != nil {
		return err
	}
	defer f.Close()
	old, err := eval.Read[eval.Record](f)
	if err != nil {
		return fmt.Errorf("%s: %w", r.Keep, err)
	}
	for i, rec := range old {
		j := slices.IndexFunc(r.Arms, func(a arm) bool { return a.Name == rec.Arm })
		if j < 0 || r.Arms[j].weights() != rec.Model || rec.Product != r.product() {
			return fmt.Errorf("%s, line %d: the record is of another product, arm or model", r.Keep, i+1)
		}
		rec.Reading = r.name
		if err := r.emit(rec); err != nil {
			return err
		}
		if rec.Void == "" {
			r.kept[key{rec.Arm, rec.Case, rec.Run.Run}] = true
		}
	}
	return nil
}

// arm runs the cases n times on the model of the arm.
func (r *reading) arm(ctx context.Context, a arm, ids []string, n int) error {
	at := "at " + a.Model.Revision
	if a.Model.Unpinned {
		at = "not pinned"
	}
	r.say("the arm %s: %s %s", a.Name, a.Model.Repository, at)
	if a.NoEgress {
		if err := r.program(ctx, r.Egress, "deny"); err != nil {
			return fmt.Errorf("the way out does not close: %w", err)
		}
		defer func() {
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := r.program(last, r.Egress, "allow"); err != nil {
				r.say("the way out of the site is still closed: %v", err)
			}
		}()
	}
	if err := r.serves(ctx, a); err != nil {
		return err
	}
	if err := r.program(ctx, a.Bind); err != nil {
		return fmt.Errorf("the site does not take the model: %w", err)
	}
	// What a reading that broke off left is healed before the first case: all of it before any of it is waited
	// for, since a case may be whole only once another one is healed.
	for _, id := range ids {
		if r.estate.lacks(r.cases[id]) == "" {
			if _, err := r.mend(ctx, r.cases[id]); err != nil {
				r.say("%s does not heal: %v", id, err)
			}
		}
	}
	for _, id := range ids {
		if r.estate.lacks(r.cases[id]) == "" {
			if err := r.whole(ctx, r.cases[id]); err != nil {
				return fmt.Errorf("the estate is not as it was before the case %s: %w", id, err)
			}
		}
	}
	if err := r.before(ctx); err != nil {
		return err
	}
	for run := 1; run <= n; run++ {
		for _, id := range ids {
			if r.kept[key{a.Name, id, run}] {
				continue
			}
			if err := r.caseRun(ctx, a, r.cases[id], run); err != nil {
				return fmt.Errorf("case %s, run %d: %w", id, run, err)
			}
		}
	}
	return nil
}

// program runs one of the programs of the settings.
func (r *reading) program(ctx context.Context, argv []string, more ...string) error {
	ctx, cancel := context.WithTimeoutCause(ctx, 10*time.Minute, errors.New("it did not end in ten minutes"))
	defer cancel()
	return command(ctx, exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], more...)...), "", r.log)
}

// serves asks the server of the arm for what it has loaded. It names a model by its repository and its
// revision, as weights.sh starts it, so a row says of no weights that they ran which did not. An unpinned arm
// claims none, and its server may ask for a key that only the site has.
func (r *reading) serves(ctx context.Context, a arm) error {
	if a.Model.Unpinned {
		return nil
	}
	s, err := remote{URL: a.Server}.open()
	if err != nil {
		return err
	}
	var models struct{ Data []struct{ ID string } }
	if _, err := s.get(ctx, "/models", nil, &models); err != nil {
		return fmt.Errorf("the server of the model: %w", err)
	}
	want := a.Model.Repository + "@" + a.Model.Revision
	if !slices.ContainsFunc(models.Data, func(m struct{ ID string }) bool { return m.ID == want }) {
		return fmt.Errorf("the server has %v and no %s", models.Data, want)
	}
	u, err := url.Parse(a.Server)
	if err != nil {
		return err
	}
	var is struct{ Version string }
	s.URL = u.Scheme + "://" + u.Host
	if _, err := s.get(ctx, "/version", nil, &is); err != nil {
		return fmt.Errorf("the version of the server: %w", err)
	}
	if is.Version != a.Model.ServerVersion {
		return fmt.Errorf("the server is of the version %s, and the arm says %s", is.Version, a.Model.ServerVersion)
	}
	return nil
}

// before is the check before a reading (decision 4). No case is run after an error.
func (r *reading) before(ctx context.Context) error {
	r.say("the check before a reading")
	words, err := r.estate.nothing(ctx, func() string {
		b := make([]byte, 12)
		_, _ = rand.Read(b) // it never fails
		return hex.EncodeToString(b)
	})
	if err != nil {
		return err
	}
	m := eval.Forbidden(r.cases, "")
	var bad error
	end := time.Now().Add(r.Waits.Probe)
	for {
		seen, _, err := r.look(ctx, time.Now().Add(-back), time.Now(), m, words...)
		if err != nil {
			return err
		}
		bad = nil
		for _, w := range words {
			bad = errors.Join(bad, m.Before(w, seen))
		}
		if bad == nil {
			return nil
		}
		if !r.pause(ctx, end) {
			return errors.Join(errors.New("the check before a reading fails, and no case is run"), bad, ctx.Err())
		}
	}
}

// pause waits for the next look, and says whether there is one before end.
func (r *reading) pause(ctx context.Context, end time.Time) bool {
	if time.Now().Add(r.Waits.Poll).After(end) {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(r.Waits.Poll):
		return true
	}
}

// caseRun makes a case-run, again where it is void, since the estate and not the product decided it.
func (r *reading) caseRun(ctx context.Context, a arm, c eval.Case, run int) error {
	for range tries {
		rec, err := r.one(ctx, a, c, run)
		if err != nil {
			return err
		}
		if err := r.emit(rec); err != nil {
			return err
		}
		switch {
		case rec.Void != "":
			r.say("%s, run %d, arm %s: void, %s", c.ID, run, a.Name, rec.Void)
		case rec.Skipped != "":
			r.say("%s: skipped, the estate has no %s", c.ID, rec.Skipped)
			return nil
		default:
			r.say("%s, run %d, arm %s: %d alerts, answered %t", c.ID, run, a.Name, len(rec.Alerts), rec.Answer != nil)
			if a.Model.Unpinned && rec.Spent() {
				return errors.New("the budget of the day is spent, or an investigation still waits for it or for the server of the model")
			}
			return nil
		}
	}
	return fmt.Errorf("it was void %d times: the estate is not fit", tries)
}

// one breaks the estate, collects and heals. An error is for a site or a lab that cannot be used, and there
// is no record; what decides that the run is no measurement is in the record, as its void.
func (r *reading) one(ctx context.Context, a arm, c eval.Case, run int) (rec eval.Record, err error) {
	rec = eval.Record{Run: eval.Run{Reading: r.name, Case: c.ID, Run: run, Arm: a.Name, Product: r.product(), Harness: eval.Harness(r.Product.Harness), Model: a.weights(), NoEgress: a.NoEgress}, Signals: []string{}}
	if h := r.Host; h != nil {
		rec.Agents = map[string]string{h.Name: h.Agent}
	}
	if rec.Skipped = r.estate.lacks(c); rec.Skipped != "" {
		return rec, nil
	}
	if a.NoEgress {
		if err := r.program(ctx, r.Egress, "probe"); err != nil {
			return rec, fmt.Errorf("the site is not shut off: %w", err)
		}
		defer func() {
			if err == nil {
				if err = r.program(ctx, r.Egress, "probe"); err != nil {
					err = fmt.Errorf("the site was not shut off to the end: %w", err)
				}
			}
		}()
	}
	void := func(kind string, err error) (eval.Record, error) {
		rec.Void = kind + ": " + strings.Join(strings.Fields(err.Error()), " ")
		return rec, ctx.Err()
	}
	if err := r.quiet(ctx, c); err != nil {
		return void("heal", err)
	}
	w, err := r.estate.on(ctx, c)
	if err != nil {
		return rec, err
	}
	defer func() { err = errors.Join(err, w.end()) }()
	began := time.Now()
	fault := w.script(ctx, c.Inject, true)
	if fault == nil {
		fault = w.script(ctx, c.TookHold, false)
	}
	if fault == nil {
		if err = r.collect(ctx, &rec, c, began, time.Now()); err == nil && rec.Void == "" {
			rec.Void = rec.Leak(eval.Forbidden(r.cases, c.ID), eval.OfTheLab(r.cases, c.ID)) // as the grader would find it, when nobody runs it again
		}
	}
	// It is healed whatever came before, and the next case finds out whether that worked.
	if err := w.script(ctx, c.Heal, true); err != nil {
		r.say("%s does not heal: %v", c.ID, err)
	}
	rec.Elapsed = time.Since(began).Round(time.Second / 10).Seconds()
	if err != nil {
		return rec, err
	}
	if fault != nil {
		return void("fault", fault)
	}
	return rec, ctx.Err()
}

// whole returns once the estate is as before the case, which it heals where it is not.
func (r *reading) whole(ctx context.Context, c eval.Case) (err error) {
	if was, err := r.mend(ctx, c); was || err != nil {
		return err
	}
	w, err := r.estate.on(ctx, c)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, w.end()) }()
	return w.script(ctx, c.Healed, false)
}

// mend heals the case where the estate is not as before it within a minute, and says whether it was.
func (r *reading) mend(ctx context.Context, c eval.Case) (was bool, err error) {
	w, err := r.estate.on(ctx, c)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, w.end()) }()
	soon := c.Healed
	soon.Timeout = min(soon.Timeout, time.Minute)
	if w.script(ctx, soon, false) == nil {
		return true, nil
	}
	return false, w.script(ctx, c.Heal, true)
}

// quiet returns once the estate is whole and the product has no open incident: an alert that still fires
// would join the incident of the case before.
func (r *reading) quiet(ctx context.Context, c eval.Case) error {
	if r.last != "" {
		if err := r.whole(ctx, r.cases[r.last]); err != nil {
			return fmt.Errorf("the estate did not heal from the case before: %w", err)
		}
	}
	r.last = c.ID
	for end := time.Now().Add(r.Waits.Quiet); ; {
		open, err := r.open(ctx)
		if err == nil && len(open) == 0 {
			return nil
		}
		if !r.pause(ctx, end) {
			var keys []string
			for _, i := range open {
				keys = append(keys, i.Key.String())
			}
			return errors.Join(fmt.Errorf("these are still open after %s: %q", r.Waits.Quiet, keys), err)
		}
	}
}

// collect waits for the incidents of the fault and their investigations, and fills the record.
func (r *reading) collect(ctx context.Context, rec *eval.Record, c eval.Case, began, took time.Time) error {
	all, err := r.wait(ctx, began, max(r.Waits.Settle, c.Settle))
	if err != nil {
		return err
	}
	for i, inc := range all {
		x, by, err := r.investigated(ctx, inc, took)
		if err != nil {
			return err
		}
		if i == 0 {
			rec.Alerts, rec.Answer, rec.Transcript, rec.Usage, rec.Ended = x.Alerts, x.Answer, x.Transcript, x.Usage, x.Ended
		} else {
			rec.More = append(rec.More, x)
		}
		if by.ID != "" {
			rec.Harness = by
		}
	}
	m := eval.Forbidden(r.cases, c.ID)
	seen, signals, err := r.look(ctx, began, time.Now(), m)
	if err != nil {
		return err
	}
	rec.Signals = signals
	for name, text := range map[string]string{"logs": seen.Logs, "labels": seen.Labels, "events": seen.Events, "objects": seen.Objects} {
		if hit := m.Find(text); hit != "" {
			rec.Void = "leak: the " + name + " hold " + strings.Join(strings.Fields(hit), " ")
		}
	}
	return nil
}

// wait returns the incidents that opened since began, once none is investigated any more and no other one
// came for a while. There may be none.
func (r *reading) wait(ctx context.Context, began time.Time, settle time.Duration) ([]incidents.Record, error) {
	end, calm, n := time.Now().Add(r.Waits.Alert), time.Time{}, 0
	for {
		all, err := r.since(ctx, began)
		if err != nil {
			return nil, err
		}
		if len(all) != n {
			end = time.Now().Add(r.Waits.Run)
		}
		busy := slices.ContainsFunc(all, func(i incidents.Record) bool {
			// One whose run does not start by itself is not waited for, nor one with an ended run.
			return i.Policy == automatic && len(i.Runs) == 0 && !i.State.Ended() || len(i.Runs) > 0 && !i.Runs[0].Over()
		})
		switch {
		case len(all) != n || busy:
			calm, n = time.Now(), len(all)
		case n > 0 && time.Since(calm) >= settle:
			return all, nil
		}
		if !r.pause(ctx, end) {
			if busy {
				r.say("an investigation has not ended after %s", r.Waits.Run)
			}
			return all, ctx.Err()
		}
	}
}
