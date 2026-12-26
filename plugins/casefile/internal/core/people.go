// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// act runs fn for the caller on the incident of the id, and writes the incident back.
func (v view) act(ctx context.Context, by identities.Caller, id string, fn func(u *unit, x *incidentRow, who string) error) error {
	return v.r.write(ctx, func(u *unit) error {
		who, err := incidents.Who(tenantOf(ctx), by)
		if err != nil {
			return err
		}
		x, err := u.hold(id)
		if err != nil {
			return err
		}
		if err := fn(u, x, who); err != nil {
			return err
		}
		return u.save(x)
	})
}

func (x *incidentRow) refuses() error {
	return fmt.Errorf("%w: it is %s, on %s", incidents.ErrState, strings.ReplaceAll(x.State, "_", " "), x.Key)
}

func (v view) Investigate(ctx context.Context, by identities.Caller, id string) (out incidents.Run, err error) {
	err = v.act(ctx, by, id, func(u *unit, x *incidentRow, who string) error {
		if x.Runs > 0 {
			r, err := exec(u, getRun, ofRun{x.ID, x.Runs})
			if err != nil {
				return err
			}
			if last, err := r.run(); err != nil || last.State == incidents.RunWaiting {
				out = last
				return err
			} else if last.State == incidents.RunRunning { // whatever a change made of the incident
				return fmt.Errorf("%w: it is investigated now", incidents.ErrState)
			}
		}
		if x.State != string(incidents.Open) || x.Kind == string(entity.Storm) {
			return x.refuses()
		}
		if out, err = u.ask(x, who); err != nil {
			return err
		}
		_, err := u.line(x, incidents.Entry{Kind: incidents.KindRequested, Actor: who, Text: "A person asks for an investigation", Detail: map[string]string{"run": out.ID}})
		return err
	})
	return out, err
}

func (v view) Close(ctx context.Context, by identities.Caller, id, fix string) error {
	if err := incidents.CheckNote(fix); err != nil {
		return err
	}
	return v.act(ctx, by, id, func(u *unit, x *incidentRow, who string) error {
		if !incidents.State(x.State).To(incidents.Resolved) || x.State == string(incidents.Verifying) {
			return x.refuses()
		}
		if fix != "" {
			if err := u.rate(x, who, incidents.Feedback{Fix: fix}); err != nil {
				return err
			}
		}
		return u.end(x, incidents.Resolved, incidents.Entry{Actor: who, Text: "A person resolves the incident"}, "")
	})
}

func (v view) Rate(ctx context.Context, by identities.Caller, id string, f incidents.Feedback) error {
	return v.act(ctx, by, id, func(u *unit, x *incidentRow, who string) error {
		if err := f.Check(); err != nil {
			return err
		}
		return u.rate(x, who, f)
	})
}

func (u *unit) rate(x *incidentRow, who string, f incidents.Feedback) error {
	says := "A person says what fixed it: " + f.Fix
	if f.Rating != "" {
		says = "A person finds the answer " + string(f.Rating)
		if f.Fix != "" {
			says += ", and says what fixed it: " + f.Fix
		}
	}
	_, err := u.line(x, incidents.Entry{Kind: incidents.KindFeedback, Actor: who, Text: says, Detail: map[string]string{"rating": string(f.Rating), "fix": f.Fix}})
	return err
}

func (v view) Note(ctx context.Context, id, says string) error {
	if err := incidents.CheckNote(says); err != nil {
		return err
	}
	return v.r.write(ctx, func(u *unit) error {
		x, err := u.hold(id)
		if err == nil {
			_, err = u.line(x, incidents.Entry{Kind: incidents.KindNote, Text: says})
		}
		if err == nil {
			err = u.save(x)
		}
		return err
	})
}

// Merge moves the alerts of one incident to another, and takes back what waits for an approval on it: the
// other one offers the actions again (05-c3-pillars.md section 5.3).
//
// ponytail: each alert moves by itself, in one transaction. The merge of a storm of thousands takes
// seconds, and holds up nobody but the two incidents. An operation on many rows when that shows.
func (v view) Merge(ctx context.Context, by identities.Caller, id, into string) error {
	return v.r.write(ctx, func(u *unit) error {
		who, err := incidents.Who(tenantOf(ctx), by)
		if err != nil {
			return err
		}
		first, second := id, into // both keys in one order, whichever incident is given to which
		if second < first {
			first, second = second, first
		}
		rows := map[string]*incidentRow{}
		for _, i := range []string{first, second} {
			x, err := u.hold(i)
			if err != nil {
				return err
			}
			rows[i] = x
		}
		x, to := rows[id], rows[into]
		switch {
		case id == into:
			return fmt.Errorf("%w: it is the same incident", incidents.ErrState)
		case !incidents.State(x.State).To(incidents.Merged):
			return x.refuses()
		case !to.Open:
			return incidents.ErrNotFound
		}
		moved := 0
		for after := ""; ; {
			list, err := sql.ExecList(ctx, u.tx, allAlerts, afterAlert{x.ID, after})
			if err != nil {
				return err
			}
			for _, a := range list {
				after = a.Fingerprint
				if err := u.gives(to, a); err != nil {
					return err
				}
				moved++
			}
			if len(list) < page {
				break
			}
		}
		was := to.Priority
		if to.Priority = correlator.Higher(to.Priority, x.Priority); to.Priority != was {
			to.Basis = x.Basis
		}
		to.Severity, to.Criticality = riser(signals.SeverityWords(), to.Severity, x.Severity), riser(signals.CriticalityWords(), to.Criticality, x.Criticality)
		if err := u.withdraw(x, who, "the incident "+id+" is merged into "+into); err != nil {
			return err
		}
		if err := u.end(x, incidents.Merged, incidents.Entry{Actor: who, Text: "A person merges the incident into " + into}, into); err != nil {
			return err
		}
		uncovered, run, err := u.uncover(to, moved, 0)
		if err == nil {
			err = u.tell(to, incidents.TopicJoined, incidents.Entry{Actor: who, Text: fmt.Sprintf("The incident %s on %s is merged into this one, with %s", id, x.Key, many(moved, "alert")), Detail: map[string]string{"incident": id}},
				func(e *incidents.Event) { e.Was, e.Uncovered, e.Run = was, uncovered, run })
		}
		if err == nil {
			err = u.save(x)
		}
		if err == nil {
			err = u.save(to)
		}
		return err
	})
}

// gives moves an alert to the incident to, which may have it from before.
func (u *unit) gives(to *incidentRow, a alertRow) error {
	was, known, err := absent(exec(u, getAlert, ofAlert{to.ID, a.Fingerprint}))
	if err != nil {
		return err
	}
	one, err := a.alert()
	if err != nil {
		return err
	}
	if !known {
		to.Alerts++
	} else if was.Firing {
		to.Firing--
	}
	if a.Firing {
		to.Firing++
	}
	a.Incident, a.Joined = to.ID, u.now
	if _, err := exec(u, putAlert, a); err != nil {
		return err
	}
	if _, err := exec(u, putHolder, holderRow{a.Fingerprint, to.ID, a.Signal, a.Seen}); err != nil {
		return err
	}
	return u.names(to, one.Entities)
}

// condition is the fingerprint of the alert that stands for a condition which a plugin found by itself.
func condition(key entity.Ref) string { return "condition/" + key.String() }

// with holds the open incident that has the condition of key, which may be one that another was merged
// into, or else the one that is open on key. With neither it holds the key, and returns nil.
func (u *unit) with(key entity.Ref) (*incidentRow, error) {
	place := func() (entity.Ref, error) {
		in, _, err := holding(u.ctx, u.tx, condition(key))
		if in != nil {
			return in.Key, err
		}
		return key, err
	}
	at, err := place()
	if err != nil {
		return nil, err
	}
	k, err := exec(u, holdKey, keyHeld{at.String(), u.now})
	if err != nil {
		return nil, err
	}
	if now, err := place(); err != nil || now != at {
		return nil, cmp.Or(err, errMoved)
	}
	if k.Incident == "" {
		return nil, nil
	}
	x, err := exec(u, holdIncident, held{k.Incident, u.now})
	return &x, err
}

func (v view) Open(ctx context.Context, o incidents.Opening) (id string, err error) {
	if tenantOf(ctx) != "" {
		if err := o.Check(); err != nil {
			return "", err
		}
	}
	err = v.r.write(ctx, func(u *unit) error {
		x, err := u.with(o.Key)
		if err == nil && x == nil {
			x = &incidentRow{Title: line(o.Title, 500), Summary: plain(o.Summary, 4<<10), Pillar: o.Pillar, Priority: o.Priority, Basis: line(o.Basis, 500), Policy: correlator.Policy(o.Key)}
			err = u.insert(o.Key, x)
		}
		if err != nil {
			return err
		}
		id = x.ID
		was, known, err := absent(exec(u, getAlert, ofAlert{x.ID, condition(o.Key)}))
		if err != nil {
			return err
		}
		doc, err := text(incidents.Alert{Name: line(o.Title, 200)})
		if err != nil {
			return err
		}
		if !known {
			was.Joined = u.now
			x.Alerts++
		}
		if !was.Firing {
			x.Firing++
			if _, err := exec(u, putAlert, alertRow{x.ID, condition(o.Key), "", true, was.Joined, u.now, doc}); err != nil {
				return err
			}
			if _, err := exec(u, putHolder, holderRow{condition(o.Key), x.ID, "", u.now}); err != nil {
				return err
			}
		}
		before := x.Priority
		if x.Priority = correlator.Higher(x.Priority, o.Priority); x.Priority != before {
			x.Basis = line(o.Basis, 500)
		}
		switch {
		case x.Events == 0:
			err = u.tell(x, incidents.TopicOpened, incidents.Entry{Rule: correlator.Open, Text: fmt.Sprintf("The incident opens on %s, at the priority %s: %s", x.Key, x.Priority, x.Basis)},
				func(e *incidents.Event) { e.Was = "" })
		case known && was.Firing && x.Priority == before:
			return nil // the condition is there still
		default:
			fresh := 0
			if !known {
				fresh = 1
			}
			uncovered, run, err := u.uncover(x, fresh, 0)
			if err != nil {
				return err
			}
			err = u.tell(x, incidents.TopicJoined, incidents.Entry{Rule: correlator.Join, Text: "The condition is there: " + line(o.Title, 500)}, func(e *incidents.Event) { e.Was, e.Uncovered, e.Run = before, uncovered, run })
			if err != nil {
				return err
			}
		}
		if err == nil {
			err = u.save(x)
		}
		return err
	})
	return id, err
}

func (v view) Resolve(ctx context.Context, key entity.Ref, reason string) error {
	return v.r.write(ctx, func(u *unit) error {
		x, err := u.with(key)
		if err != nil || x == nil {
			return err
		}
		a, known, err := absent(exec(u, getAlert, ofAlert{x.ID, condition(key)}))
		if err != nil || !known || !a.Firing {
			return err
		}
		a.Firing, a.Seen = false, u.now
		x.Firing--
		if _, err := exec(u, putAlert, a); err != nil {
			return err
		}
		if _, err := u.line(x, incidents.Entry{Kind: incidents.KindAlerts, Text: "The condition of " + key.String() + " is over: " + reason}); err != nil {
			return err
		}
		if err := u.settle(x); err != nil {
			return err
		}
		return u.save(x)
	})
}
