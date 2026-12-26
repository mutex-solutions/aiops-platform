// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"slices"
	"strings"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// view is what the row serves: the methods of incidents.Incidents and no other.
type view struct{ r *row }

func (v view) Holding(ctx context.Context, fingerprint string) (out incidents.Incident, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		in, _, err := holding(ctx, tx, fingerprint)
		if err == nil && in == nil {
			err = incidents.ErrNotFound
		}
		if err == nil {
			out = *in
		}
		return err
	})
	return out, err
}

func (v view) On(ctx context.Context, key entity.Ref) (out incidents.Incident, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		k, _, err := absent(sql.Exec(ctx, tx, getKey, ofKey{key.String()}))
		if err == nil && k.Incident == "" {
			err = incidents.ErrNotFound
		}
		if err == nil {
			out = incidents.Incident{ID: k.Incident, Key: key}
		}
		return err
	})
	return out, err
}

func (v view) CountOpen(ctx context.Context, kind entity.Kind) (n int, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		c, err := sql.Exec(ctx, tx, countKind, ofKind{string(kind), true})
		n = int(c)
		return err
	})
	return n, err
}

// Behind reads the incidents that follow the change, or followed it: those that it touched while they
// were open (stands). An id of a signal, which is in the same column, is none of a change.
func (v view) Behind(ctx context.Context, changeID string) (out []incidents.Alert, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		out = nil
		rows, err := sql.ExecList(ctx, tx, withRef, ofRef{plain(changeID, 100)})
		if err == nil && (len(rows) == 0 || strings.HasPrefix(changeID, "signal:")) {
			err = incidents.ErrNotFound
		}
		if err != nil {
			return err
		}
		seen := map[[2]string]bool{{}: true} // the alert of a condition has neither
		for _, c := range rows {
			x, err := has(ctx, tx, c.Incident)
			for err == nil && x.Into != "" { // the other one has its alerts
				x, err = has(ctx, tx, x.Into)
			}
			if err != nil {
				return err
			}
			for after := ""; ; {
				list, err := sql.ExecList(ctx, tx, allAlerts, afterAlert{x.ID, after})
				if err != nil {
					return err
				}
				for _, r := range list {
					after = r.Fingerprint
					a, err := r.alert()
					if err != nil {
						return err
					}
					if of := [2]string{a.Row, a.SourceID}; !seen[of] {
						seen[of] = true
						out = append(out, a)
					}
				}
				if len(list) < page {
					break
				}
			}
		}
		return nil
	})
	return out, err
}

// has reports an incident that the tenant does not have, or of an id that is none.
func has(ctx context.Context, tx sql.Tx, id string) (incidentRow, error) {
	x, found, err := absent(sql.Exec(ctx, tx, getIncident, ofID{plain(id, 100)}))
	if err == nil && !found {
		err = incidents.ErrNotFound
	}
	return x, err
}

func (v view) Get(ctx context.Context, id string) (out incidents.Record, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		x, err := has(ctx, tx, id)
		if err != nil {
			return err
		}
		if out, err = x.record(); err != nil {
			return err
		}
		alerts, err := sql.ExecList(ctx, tx, lastAlerts, ofIncident{id})
		if err != nil {
			return err
		}
		for _, r := range alerts {
			a, err := r.alert()
			if err != nil {
				return err
			}
			out.Members = append(out.Members, a)
			for _, e := range a.Entities {
				if !slices.Contains(out.Entities, e) {
					out.Entities = append(out.Entities, e)
				}
			}
		}
		slices.SortFunc(out.Entities, func(a, b entity.Ref) int { return cmp.Compare(a.String(), b.String()) })
		runs, err := sql.ExecList(ctx, tx, listRuns, ofIncident{id})
		if err != nil {
			return err
		}
		for _, r := range runs {
			run, err := r.run()
			if err != nil {
				return err
			}
			out.Runs = append(out.Runs, run)
		}
		said, err := sql.ExecList(ctx, tx, linesOfA, linesOf{id, incidents.KindFeedback})
		if err != nil {
			return err
		}
		heard := map[string]bool{}
		for _, l := range said { // the last of a person comes first
			e, err := l.entry()
			if err != nil {
				return err
			}
			if !heard[e.Actor] {
				heard[e.Actor] = true
				out.Feedback = append(out.Feedback, incidents.Feedback{By: e.Actor, At: e.At, Rating: incidents.Rating(e.Detail["rating"]), Fix: e.Detail["fix"]})
			}
		}
		return nil
	})
	if err != nil {
		return incidents.Record{}, err
	}
	return out, nil
}

func (v view) List(ctx context.Context, f incidents.Filter) (out []incidents.Record, err error) {
	at := cmp.Or(plain(f.After, 100), newest)
	err = v.r.in(ctx, func(tx sql.Tx) error {
		for {
			var rows []incidentRow
			var err error
			switch {
			case f.State != "":
				rows, err = sql.ExecList(ctx, tx, listInState, beforeInState{at, string(f.State)})
			case f.Open:
				rows, err = sql.ExecList(ctx, tx, listOpen, beforeOpen{at, true})
			default:
				rows, err = sql.ExecList(ctx, tx, listAll, before{at})
			}
			if err != nil {
				return err
			}
			for _, x := range rows {
				at = x.ID
				if f.Open && !x.Open {
					continue
				}
				r, err := x.record()
				if err != nil {
					return err
				}
				if out = append(out, r); len(out) == f.Page() {
					return nil
				}
			}
			if len(rows) < page {
				return nil
			}
		}
	})
	return out, err
}

func (v view) Timeline(ctx context.Context, id string, after int) (out []incidents.Entry, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		if _, err := has(ctx, tx, id); err != nil {
			return err
		}
		rows, err := sql.ExecList(ctx, tx, listLines, afterLine{id, int32(min(max(after, 0), 1<<30))})
		for _, l := range rows {
			e, err := l.entry()
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return err
	})
	return out, err
}
