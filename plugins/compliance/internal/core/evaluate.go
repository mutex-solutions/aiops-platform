// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/compliance/internal/catalogue"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// evaluate is the one job of a tenant that has findings. It is never done: it waits for
// Config.Evaluate and runs again, so no two evaluations of a tenant go on at once, and none is lost
// with a process. A failure is said and tried again with the next run, since a job whose attempts
// are used up would be gone. While a signature cannot be read nothing is counted: the last score stays.
func (r *row) evaluate(ctx context.Context, _ jobs.Job) error {
	err := r.settle(ctx)
	if err == nil {
		err = errors.Join(r.count(ctx), r.tell(ctx))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		r.log.WarnContext(ctx, "an evaluation of the controls did not end, and is tried again", "tenant", tenantOf(ctx), "error", err)
	}
	return jobs.SnoozeFor(r.cfg.Evaluate)
}

// tally is what one cluster says of one rule.
type tally struct{ passed, open, excepted int }

// count reads the findings against the catalogue, and writes the result of each control and the
// score of the day.
func (r *row) count(ctx context.Context) error {
	return r.in(ctx, func(tx sql.Tx) error {
		if err := r.load(ctx, tx); err != nil {
			return err
		}
		taken, err := r.accepted(ctx, tx)
		if err != nil {
			return err
		}
		// By control, cluster and rule. A finding whose risk is accepted counts beside the score and
		// is no evidence either way.
		by := map[string]map[string]map[string]*tally{}
		of := func(control, cluster, rule string) *tally {
			if by[control] == nil {
				by[control] = map[string]map[string]*tally{}
			}
			if by[control][cluster] == nil {
				by[control][cluster] = map[string]*tally{}
			}
			if by[control][cluster][rule] == nil {
				by[control][cluster][rule] = &tally{}
			}
			return by[control][cluster][rule]
		}
		open, beside, out := map[string]int{}, map[string]int{}, 0
		listings, err := sql.ExecList(ctx, tx, allListings, none{})
		if err != nil {
			return err
		}
		for _, l := range listings {
			var passed map[string]int
			if err := json.Unmarshal([]byte(l.Passed), &passed); err != nil {
				return fmt.Errorf("compliance: the listing of %s does not read: %w", l.Scope, err)
			}
			for rule, n := range passed {
				if control := r.cat.ByRule(rule); control != "" {
					of(control, l.Cluster, rule).passed += n
				}
			}
		}
		if err := every(ctx, tx, openFindings, inState{isOpen, ""}, func(l findingRow) inState { return inState{isOpen, l.ID} }, func(f findingRow) error {
			control := r.cat.Of(f.Scanner, f.Rule)
			if taken[f.ID] {
				out++
				beside[control]++
				return nil
			}
			if control != "" {
				rule, _ := r.cat.Rule(f.Scanner, f.Rule)
				of(control, f.Cluster, rule).open++
				open[control]++
			}
			return nil
		}); err != nil {
			return err
		}
		if err := every(ctx, tx, openFindings, inState{isExcepted, ""}, func(l findingRow) inState { return inState{isExcepted, l.ID} }, func(f findingRow) error {
			control := r.cat.Of(f.Scanner, f.Rule)
			if taken[f.ID] { // the decision was signed before, and still holds
				out++
				beside[control]++
			} else if control != "" {
				rule, _ := r.cat.Rule(f.Scanner, f.Rule)
				of(control, f.Cluster, rule).excepted++
			}
			return nil
		}); err != nil {
			return err
		}
		if len(listings) == 0 && out == 0 && len(open) == 0 {
			return nil // nobody has pushed yet, or all is gone: the last score stays
		}
		now := r.clk.Now().UTC().Truncate(time.Microsecond)
		rows, err := sql.ExecList(ctx, tx, listResults, none{})
		if err != nil {
			return err
		}
		before := map[string]resultRow{}
		for _, x := range rows {
			before[x.Control] = x
		}
		day := snapshotRow{Day: now.Format(time.DateOnly), Version: int32(r.cat.Version), Accepted: int32(out), Taken: now}
		for _, c := range r.cat.Controls {
			next := resultRow{Control: c.ID, Version: int32(r.cat.Version), State: string(judge(c, by[c.ID])), Open: int32(open[c.ID]), Accepted: int32(beside[c.ID]), Since: now, Evaluated: now, Incident: before[c.ID].Incident}
			if was, there := before[c.ID]; there && was.State == next.State {
				next.Since = was.Since
			}
			switch compliance.State(next.State) {
			case compliance.Passed:
				day.Passed++
				day.Evaluated++
			case compliance.Failed:
				day.Evaluated++
			}
			if _, err := sql.Exec(ctx, tx, putResult, next); err != nil {
				return err
			}
		}
		_, err = sql.Exec(ctx, tx, putSnapshot, day)
		return err
	})
}

// judge says what a control came to: failed when it fails in one cluster. In a cluster each rule
// that gave evidence has to have no open finding, or one of them where the mode is any. A finding that
// somebody excepted in the scanner is no fix, so its rule passes nothing for as long as that stands:
// a control that nothing else holds back is not evaluated. Neither is one that nothing gave evidence
// for, or that has left the catalogue.
func judge(c catalogue.Control, clusters map[string]map[string]*tally) compliance.State {
	if len(clusters) == 0 || c.Retired > 0 {
		return compliance.NotEvaluated
	}
	out := compliance.Passed
	for _, rules := range clusters {
		failing, excepted, clean := 0, 0, 0
		for _, t := range rules {
			switch {
			case t.open > 0:
				failing++
			case t.excepted > 0:
				excepted++
			default:
				clean++
			}
		}
		if c.Mode == catalogue.Any && clean > 0 {
			continue
		}
		if failing > 0 {
			return compliance.Failed
		}
		if excepted > 0 {
			out = compliance.NotEvaluated
		}
	}
	return out
}

// load writes the catalogue into the table control, once for each version, for who reads the tables.
func (r *row) load(ctx context.Context, tx sql.Tx) error {
	n, err := sql.Exec(ctx, tx, countControls, ofVersion{int32(r.cat.Version)})
	if err != nil || int(n) == len(r.cat.Controls) {
		return err
	}
	for _, c := range r.cat.Controls {
		doc, err := json.Marshal(c.Shown())
		if err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putControl, controlRow{int32(r.cat.Version), c.ID, c.Title, string(doc)}); err != nil {
			return err
		}
	}
	return nil
}

// tell opens the incident of each control that fails and has none, and resolves that of each one
// that fails no more. With no provider of incidents it waits. An incident that a person resolves
// while the control fails is not opened again before the control passed: who does not want to fix it
// accepts the risk.
func (r *row) tell(ctx context.Context) error {
	provider := r.incidents.Load()
	if provider == nil {
		return nil
	}
	var rows []resultRow
	worst := map[string]string{}
	if err := r.in(ctx, func(tx sql.Tx) (err error) {
		if rows, err = sql.ExecList(ctx, tx, listResults, none{}); err != nil {
			return err
		}
		if !slices.ContainsFunc(rows, func(x resultRow) bool { return x.Incident == "" && x.State == string(compliance.Failed) }) {
			return nil
		}
		taken, err := r.accepted(ctx, tx)
		if err != nil {
			return err
		}
		return every(ctx, tx, openFindings, inState{isOpen, ""}, func(l findingRow) inState { return inState{isOpen, l.ID} }, func(f findingRow) error {
			if c := r.cat.Of(f.Scanner, f.Rule); c != "" && !taken[f.ID] && rank(f.Severity) < rank(worst[c]) {
				worst[c] = f.Severity
			}
			return nil
		})
	}); err != nil {
		return err
	}
	var errs []error
	for _, x := range rows {
		failed := x.State == string(compliance.Failed)
		if failed == (x.Incident != "") {
			continue
		}
		key, err := compliance.Ref(x.Control)
		if err == nil && failed {
			c, _ := r.cat.Control(x.Control)
			priority, basis := priorityOf(worst[x.Control])
			x.Incident, err = (*provider).Open(ctx, incidents.Opening{Key: key, Pillar: "compliance", Title: "Control " + c.ID + " fails: " + c.Title,
				Summary: fmt.Sprintf("%s Open findings: %d. %s", c.Statement, x.Open, c.Fix), Priority: priority, Basis: basis})
		} else if err == nil {
			why := "every resource that failed it passes now, is gone or was excepted"
			if x.Accepted > 0 {
				why = "the risk of what still fails it is accepted"
			}
			err = (*provider).Resolve(ctx, key, "Control "+x.Control+": "+why)
			x.Incident = ""
		}
		if err == nil {
			err = r.in(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, putResult, x); return err })
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("compliance: the incident of %s: %w", x.Control, err))
		}
	}
	return errors.Join(errs...)
}

// rank orders the severities, the worst first, with "" at the end.
func rank(s string) int {
	if i := slices.Index(severities(), s); i >= 0 {
		return i
	}
	return len(severities())
}

// priorityOf is the priority of an incident by the worst severity that a scanner gave a finding of
// it: no rule of ours stands behind a finding, so there is no signal_type (05-c3-pillars.md section
// 5.2). A posture is no outage, so none is P1.
func priorityOf(worst string) (priority, basis string) {
	return cmp.Or(map[string]string{"critical": "P2", "high": "P3", "medium": "P3"}[worst], "P4"), "the worst severity of its findings: " + cmp.Or(worst, "none")
}

// accepted returns the findings whose risk is accepted now, by a decision that somebody signed.
func (r *row) accepted(ctx context.Context, tx sql.Tx) (map[string]bool, error) {
	all, err := r.standing(ctx, tx)
	out := map[string]bool{}
	now := r.clk.Now()
	for _, d := range all {
		if d.Holds(now) {
			out[d.Finding] = true
		}
	}
	return out, err
}

// standing returns every decision that may still hold or wait, by its id.
func (r *row) standing(ctx context.Context, tx sql.Tx) (map[string]compliance.Decision, error) {
	out := map[string]compliance.Decision{}
	from := stamp(r.clk.Now().Add(-compliance.MaxTerm))
	return out, every(ctx, tx, stepsThatFollow, afterKey{from}, func(l decisionRow) afterKey { return afterKey{l.Key} }, func(s decisionRow) error {
		d, err := s.decision()
		// The steps come in any order: the one that settles counts.
		if was, there := out[s.ID]; err == nil && (!there || was.Standing == compliance.Requested) {
			out[s.ID] = d
		}
		return err
	})
}

// sorted returns the values of m by their keys.
func sorted[V any](m map[string]V) (out []V) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, m[k])
	}
	return out
}
