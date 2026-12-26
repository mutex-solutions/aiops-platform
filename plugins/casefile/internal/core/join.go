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

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// errMoved reports an alert that went to another incident between two looks. The event comes again.
var errMoved = errors.New("casefile: an alert went to another incident meanwhile")

// received applies the signals of one payload: its alerts, each key in a transaction of its own, and
// then its changes. The outbox delivers the events of a tenant one after another. One that comes again
// finds each alert with the time that it was seen, and does nothing.
func (r *row) received(ctx context.Context, reg signals.Registry, e events.Event) error {
	var said signals.Received
	if err := json.Unmarshal(e.Payload, &said); err != nil {
		return fmt.Errorf("casefile: the event %s does not read: %w", e.ID, err)
	}
	if said.Alerts+said.Changes == 0 {
		return nil
	}
	g, err := reg.Group(ctx, said.Group)
	if errors.Is(err, signals.ErrUnknown) {
		return nil // it is older than any payload that is kept
	}
	if err != nil {
		return err
	}
	for i, s := range g.Signals {
		if g.Signals[i], err = latest(ctx, reg, s); err != nil {
			return err
		}
	}
	keys, by, err := r.sort(ctx, g.Signals)
	if err != nil {
		return err
	}
	for _, key := range keys {
		told := false // and not an event that came again, or alerts that say nothing new
		if err := r.write(ctx, func(u *unit) error { err := u.join(key, by[key]); told = len(u.said) > 0; return err }); err != nil {
			return fmt.Errorf("casefile: the alerts on %s: %w", key, err)
		}
		if told {
			r.placed.Record(ctx, r.clk.Now().Sub(g.Received).Seconds())
		}
	}
	for _, s := range g.Signals {
		if s.Kind == signals.Change {
			if err := r.landed(ctx, s); err != nil {
				return fmt.Errorf("casefile: the change %s: %w", s.ID, err)
			}
		}
	}
	return nil
}

// latest is the alert s as its sender told of it last. The jobs of a row that was away run in any order,
// so the end of an alert may be stored and told of before its beginning, and an incident that opens after
// its alert has ended is ended by nothing (ADR-026, the addition of 2026-12-24). An end holds against a
// later beginning of the same key: the two times are of the clocks of two processes, and a sender that
// fires anew has another key, or repeats itself.
//
// ponytail: one query for each alert. A payload of thousands asks once with all their ids, when
// signals has that.
func latest(ctx context.Context, reg signals.Registry, s signals.Stored) (signals.Stored, error) {
	if s.Kind != signals.Alert {
		return s, nil
	}
	last, err := reg.Latest(ctx, s.Row, s.SourceID)
	if errors.Is(err, signals.ErrUnknown) || err == nil && (last.Kind != signals.Alert || !last.Seen.After(s.Seen) || s.State == signals.Resolved && last.IdempotencyKey == s.IdempotencyKey) {
		return s, nil
	}
	return last, err
}

// sort puts the alerts under the keys of the incidents that they go to: that of the open incident that
// has the alert, whatever its placement says, and else the one that correlate gave. An alert that is
// over and that no open incident has goes to none.
func (r *row) sort(ctx context.Context, all []signals.Stored) (keys []entity.Ref, by map[entity.Ref][]signals.Stored, err error) {
	by = map[entity.Ref][]signals.Stored{}
	at := map[string]int{} // of an alert, which a payload may have twice: over, and fired anew
	alerts := make([]signals.Stored, 0, len(all))
	for _, s := range all {
		if s.Kind != signals.Alert || s.Placement.Key == (entity.Ref{}) {
			continue
		}
		if i, twice := at[s.Placement.Fingerprint]; !twice {
			at[s.Placement.Fingerprint] = len(alerts)
			alerts = append(alerts, s)
		} else if s.State == signals.Firing {
			alerts[i] = s
		}
	}
	err = r.in(ctx, func(tx sql.Tx) error {
		for _, s := range alerts {
			key := s.Placement.Key
			in, seen, err := holding(ctx, tx, s.Placement.Fingerprint)
			switch {
			case err != nil:
				return err
			case in != nil:
				key = in.Key
			case s.State == signals.Resolved || seen.has(s):
				continue
			}
			if by[key] == nil {
				keys = append(keys, key)
			}
			by[key] = append(by[key], s)
		}
		return nil
	})
	return keys, by, err
}

// holding returns the open incident that has the alert, and where it was seen last, each nil for none.
func holding(ctx context.Context, tx sql.Tx, fingerprint string) (*incidents.Incident, *holderRow, error) {
	h, found, err := absent(sql.Exec(ctx, tx, getHolder, ofFingerprint{fingerprint}))
	if err != nil || !found {
		return nil, nil, err
	}
	x, found, err := absent(sql.Exec(ctx, tx, getIncident, ofID{h.Incident}))
	if err != nil || !found || !x.Open {
		return nil, &h, err
	}
	in, err := x.incident()
	return &in, &h, err
}

// has reports whether s was applied already. The events of a tenant come in their order, and one that
// comes again is the last one, so another signal of the alert is always news: the times of two processes
// say nothing about that.
func (h *holderRow) has(s signals.Stored) bool {
	return h != nil && s.ID == h.Signal && !s.Seen.After(h.Seen)
}

// join applies the alerts of one payload to the open incident on key, and opens one where there is
// none: the placement of an alert is what correlate said before the payload was stored, and the row of
// the key says what is there now.
func (u *unit) join(key entity.Ref, list []signals.Stored) error {
	k, err := exec(u, holdKey, keyHeld{key.String(), u.now})
	if err != nil {
		return err
	}
	var x *incidentRow
	if k.Incident != "" {
		v, err := exec(u, holdIncident, held{k.Incident, u.now})
		if err != nil {
			return err
		}
		x = &v
	}
	var fresh, cleared, again []signals.Stored
	var top signals.Stored // the alert with the highest priority of those that fire
	for _, s := range list {
		in, seen, err := holding(u.ctx, u.tx, s.Placement.Fingerprint)
		if err != nil {
			return err
		}
		if in != nil && in.Key != key {
			return errMoved
		}
		if seen.has(s) || in == nil && s.State == signals.Resolved {
			continue
		}
		if s.State == signals.Firing && (top.ID == "" || correlator.Higher(top.Placement.Priority, s.Placement.Priority) != top.Placement.Priority) {
			top = s
		}
		if x == nil {
			if x, err = u.open(key, s); err != nil {
				return err
			}
		}
		was, known, err := absent(exec(u, getAlert, ofAlert{x.ID, s.Placement.Fingerprint}))
		if err != nil {
			return err
		}
		firing := s.State == signals.Firing
		switch {
		case !known:
			fresh = append(fresh, s)
			x.Alerts++
			x.Firing++
			was.Joined = u.now
			if err := u.names(x, incidents.EntitiesOf(s)); err != nil {
				return err
			}
		case was.Firing && !firing:
			cleared = append(cleared, s)
			x.Firing--
		case !was.Firing && firing:
			again = append(again, s)
			x.Firing++
		}
		doc, err := text(incidents.Alert{Row: s.Row, SourceID: s.SourceID, Name: nameOf(s), RuleID: s.RuleID, Severity: s.Severity, Entities: incidents.EntitiesOf(s)})
		if err == nil {
			_, err = exec(u, putAlert, alertRow{x.ID, s.Placement.Fingerprint, s.ID, firing, was.Joined, s.Seen.UTC(), doc})
		}
		if err == nil {
			_, err = exec(u, putHolder, holderRow{s.Placement.Fingerprint, x.ID, s.ID, s.Seen.UTC()})
		}
		if err != nil {
			return err
		}
		x.Severity, x.Criticality = riser(signals.SeverityWords(), x.Severity, s.Severity), riser(signals.CriticalityWords(), x.Criticality, s.Criticality)
	}
	if x == nil {
		return nil
	}
	return u.tellOf(x, fresh, cleared, again, top)
}

// riser is the higher of two words of a list that has the highest first.
func riser(words []string, a, b string) string {
	i, j := slices.Index(words, a), slices.Index(words, b)
	if j < 0 || i >= 0 && i <= j {
		return a
	}
	return b
}

// tellOf writes what the alerts of one payload did to x: that it opened or that they joined it, with
// the rule that says so, which of them cleared or fire again, and a priority that rose.
func (u *unit) tellOf(x *incidentRow, fresh, cleared, again []signals.Stored, top signals.Stored) error {
	was, opened := x.Priority, x.Events == 0
	if p := correlator.Higher(x.Priority, top.Placement.Priority); p != x.Priority {
		x.Priority, x.Basis = p, line(top.Placement.Basis, 500)
	}
	rule := func(own string, s signals.Stored) string { // a storm and an overflow keep their rule
		if slices.Contains([]string{correlator.Open, correlator.Join, correlator.Refresh, correlator.Ended}, s.Placement.Rule) {
			return own
		}
		return cmp.Or(s.Placement.Rule, own)
	}
	uncovered, run, err := u.uncover(x, len(fresh), 0)
	if err != nil {
		return err
	}
	event := func(e *incidents.Event) { e.Was, e.Uncovered, e.Run = was, uncovered, run }
	switch {
	case opened:
		by := rule(correlator.Open, fresh[0])
		err = u.tell(x, incidents.TopicOpened, incidents.Entry{Rule: by, Text: fmt.Sprintf("The incident opens on %s with %s, at the priority %s: %s", x.Key, count(fresh), x.Priority, x.Basis), Detail: ids(fresh)}, func(e *incidents.Event) { e.Was = "" })
		if err == nil && x.Policy == "automatic" {
			_, err = u.ask(x, "")
		}
	case len(fresh) > 0 || x.Priority != was:
		l := incidents.Entry{Rule: correlator.Refresh, Text: "An alert of the incident is graver than before"}
		if len(fresh) > 0 {
			by := rule(correlator.Join, fresh[0])
			l = incidents.Entry{Rule: by, Text: "The rule " + by + " brings " + count(fresh), Detail: ids(fresh)}
		}
		err = u.tell(x, incidents.TopicJoined, l, event)
	}
	for _, l := range []struct {
		what string
		of   []signals.Stored
	}{{" cleared", cleared}, {" fires again", again}} {
		if err == nil && len(l.of) > 0 {
			_, err = u.line(x, incidents.Entry{Kind: incidents.KindAlerts, Rule: correlator.Refresh, Text: count(l.of) + l.what, Detail: ids(l.of)})
		}
	}
	if err == nil && !opened && x.Priority != was {
		_, err = u.line(x, incidents.Entry{Kind: incidents.KindPriority, Rule: correlator.Refresh, Text: fmt.Sprintf("The priority rises from %s to %s: %s", was, x.Priority, x.Basis)})
	}
	if err == nil {
		err = u.settle(x)
	}
	if err == nil {
		err = u.save(x)
	}
	return err
}

// uncover counts what came after the start of the last run, and reports whether its answer is
// uncovered from now on, with the id of the run (ADR-030 decision 14).
func (u *unit) uncover(x *incidentRow, alerts, changes int) (first bool, id string, err error) {
	if x.Runs == 0 || alerts+changes == 0 {
		return false, "", nil
	}
	v, err := exec(u, getRun, ofRun{x.ID, x.Runs})
	if err != nil {
		return false, "", err
	}
	run, err := v.run()
	if err != nil || run.Started.IsZero() {
		return false, "", err
	}
	had := run.Uncovered() != ""
	v.Alerts += int32(alerts)
	v.Changes += int32(changes)
	run.AlertsAfter, run.ChangesAfter = int(v.Alerts), int(v.Changes)
	_, err = exec(u, putRun, v)
	return !had && run.Uncovered() != "", run.ID, err
}

// open inserts an incident on key, which the unit holds, for its first alert.
func (u *unit) open(key entity.Ref, s signals.Stored) (*incidentRow, error) {
	name, title := nameOf(s), ""
	switch {
	case key.Kind() == entity.Storm && key.Parts()[0] == string(entity.Unmapped):
		title = "More alerts that name no service and no entity than incidents are kept for"
	case key.Kind() == entity.Storm:
		title = "A storm of alerts since " + strings.Join(key.Parts(), " ")
	case key.Kind() == entity.Unmapped:
		title = name + ", which names no service and no entity"
	default:
		title = name + " on " + key.String()
	}
	x := incidentRow{Title: line(title, 500), Summary: plain(cmp.Or(s.Annotations["summary"], s.Annotations["description"]), 4<<10), Pillar: line(cmp.Or(s.Pillar, "incident"), 200),
		Priority: cmp.Or(s.Placement.Priority, "P4"), Basis: line(s.Placement.Basis, 500), Policy: cmp.Or(s.Placement.Policy, correlator.Policy(key))}
	return &x, u.insert(key, &x)
}

func (u *unit) insert(key entity.Ref, x *incidentRow) error {
	x.ID, x.Key, x.Kind, x.Open, x.State, x.Opened, x.Updated, x.Held = newID(u.now), key.String(), string(key.Kind()), true, string(incidents.Open), u.now, u.now, u.now
	_, err := exec(u, addIncident, *x)
	if err == nil {
		_, err = exec(u, setKey, keyRow{x.Key, x.ID})
	}
	return err
}

func nameOf(s signals.Stored) string {
	return line(cmp.Or(s.Labels["alertname"], s.Annotations["summary"], s.RuleID, "An alert of "+s.Row), 200)
}

// count says how many alerts there are and names the first of them.
func count(list []signals.Stored) string {
	var names []string
	for _, s := range list {
		if n := nameOf(s); !slices.Contains(names, n) && len(names) < 5 {
			names = append(names, n)
		}
	}
	if len(list) == 1 {
		return "the alert " + names[0]
	}
	return fmt.Sprintf("%d alerts (%s)", len(list), strings.Join(names, ", "))
}

// ids is the detail of a line on alerts: the ids of the signals, of the first twenty.
func ids(list []signals.Stored) map[string]string {
	var of []string
	for _, s := range list[:min(len(list), 20)] {
		of = append(of, s.ID)
	}
	return map[string]string{"alerts": fmt.Sprint(len(list)), "signals": strings.Join(of, " ")}
}
