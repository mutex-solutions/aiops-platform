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
	"strings"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// push is what one payload says of one scope.
type push struct {
	signals.Snapshot
	complete bool
	found    []signals.Stored
}

// received is the subscriber of signal.received. What it does it does again to no effect, so an
// event that comes twice is harmless.
func (r *row) received(ctx context.Context, e events.Event) error {
	var said signals.Received
	if err := json.Unmarshal(e.Payload, &said); err != nil {
		return fmt.Errorf("compliance: the event %s does not read: %w", e.ID, err)
	}
	if said.Findings == 0 && !said.Snapshot {
		return nil
	}
	g, err := r.signals.Group(ctx, said.Group)
	if errors.Is(err, signals.ErrUnknown) {
		r.log.WarnContext(ctx, "a push of findings is older than what is kept of it, and is left out", "tenant", tenantOf(ctx), "group", said.Group)
		return nil
	}
	if err != nil {
		return err
	}
	return r.in(ctx, func(tx sql.Tx) error {
		for _, p := range pushes(g) {
			if err := r.push(ctx, tx, p); err != nil {
				return err
			}
		}
		_, err := r.jobs.EnqueueTx(tx, jobs.Job{Kind: kindEvaluate, Unique: kindEvaluate})
		return err
	})
}

// pushes returns what g says by scope. A payload of findings that names no listing says nothing of
// what it leaves out, and is one of each scope that it has a finding in.
func pushes(g signals.Group) []push {
	if g.Snapshot != nil {
		return []push{{*g.Snapshot, g.CompleteSnapshot, g.Signals}}
	}
	at := map[[3]string]int{}
	var out []push
	for _, s := range g.Signals {
		if s.Kind != signals.Finding || s.Finding == nil {
			continue
		}
		base, _, _ := strings.Cut(s.Finding.Resource, "/")
		key := [3]string{cmp.Or(s.Canonical["cluster"], s.Labels["cluster"]), cmp.Or(s.Labels["scanner"], g.Row), cmp.Or(base, "_cluster")}
		i, there := at[key]
		if !there {
			i = len(out)
			at[key] = i
			out = append(out, push{Snapshot: signals.Snapshot{Cluster: key[0], Scanner: key[1], Scope: key[2], TakenAt: g.Received}})
		}
		out[i].found = append(out[i].found, s)
	}
	return out
}

// push writes what p says into the findings of its tenant.
func (r *row) push(ctx context.Context, tx sql.Tx, p push) error {
	// The clock of a cluster may be ahead, and a push from the future would hide the next ones.
	taken := p.TakenAt.UTC().Truncate(time.Microsecond)
	if now := r.clk.Now().UTC().Truncate(time.Microsecond); taken.After(now) {
		taken = now
	}
	last, err := sql.Exec(ctx, tx, getListing, ofScope{p.Cluster, p.Scanner, p.Scope})
	if err != nil && !errors.Is(err, sql.ErrNotFound) {
		return err
	}
	if taken.Before(last.Taken) {
		r.late.Record(ctx, 1)
		return nil
	}
	next := listingRow{Cluster: p.Cluster, Scanner: p.Scanner, Scope: p.Scope, Taken: taken, Listed: last.Listed, Passed: "{}"}
	if p.Scope == signals.IndexScope {
		if p.complete {
			next.Listed = &taken
			if err := r.index(ctx, tx, p, taken); err != nil {
				return err
			}
		}
		_, err := sql.Exec(ctx, tx, putListing, next)
		return err
	}
	passed, err := r.scope(ctx, tx, p, taken)
	if err != nil {
		return err
	}
	if !p.complete && last.Passed != "" { // a part of the scope says nothing against the rest
		before := map[string]int{}
		if err := json.Unmarshal([]byte(last.Passed), &before); err != nil {
			return err
		}
		maps.Copy(before, passed)
		passed = before
	}
	text, err := json.Marshal(passed)
	if err != nil {
		return err
	}
	next.Passed = string(text)
	_, err = sql.Exec(ctx, tx, putListing, next)
	return err
}

// scope opens and closes the findings of a scope by what p says of them, and returns how many
// resources pass each rule of a control.
func (r *row) scope(ctx context.Context, tx sql.Tx, p push, taken time.Time) (map[string]int, error) {
	base, _, _ := strings.Cut(p.Scope, "/")
	open := map[string]findingRow{} // and what is excepted
	for _, state := range []string{isOpen, isExcepted} {
		if err := every(ctx, tx, openInBase, inBase{state, p.Cluster, p.Scanner, base, ""}, func(l findingRow) inBase { return inBase{state, p.Cluster, p.Scanner, base, l.ID} },
			func(f findingRow) error { open[f.ID] = f; return nil }); err != nil {
			return nil, err
		}
	}
	passed, there := map[string]int{}, map[string]bool{}
	for _, s := range p.found {
		if s.Finding == nil {
			continue
		}
		x := *s.Finding
		id := digest(p.Cluster, p.Scanner, x.Rule, x.Resource)
		there[id] = true
		f, was := open[id]
		if x.Result == "pass" {
			if of, known := r.cat.Rule(p.Scanner, x.Rule); known {
				passed[of]++
			}
		}
		if was && taken.Before(f.Seen) {
			continue
		}
		result := x.Result
		if result == "skip" && x.Excepted && !was {
			result = "excepted" // the scanner names the exception, and nobody has to have seen a failure
		}
		switch result {
		case "pass", "skip":
			if was && (x.Result == "pass" || f.State == isOpen) {
				reason := map[string]compliance.Reason{"pass": compliance.Fixed, "skip": compliance.Skipped}[x.Result]
				f.Scope = p.Scope
				if err := r.close(ctx, tx, f, reason, taken); err != nil {
					return nil, err
				}
			}
			if !was || x.Result == "pass" || f.State == isOpen {
				continue
			}
		case "error": // nobody knows: what was open stays, and nothing opens
			if !was {
				continue
			}
		default:
			if !was || f.State != isOpen {
				before, err := sql.Exec(ctx, tx, getFinding, ofID{id})
				if err != nil && !errors.Is(err, sql.ErrNotFound) {
					return nil, err
				}
				if err == nil && taken.Before(before.Seen) {
					continue
				}
				f = findingRow{ID: id, Cluster: p.Cluster, Scanner: p.Scanner, Rule: x.Rule, Resource: x.Resource, Entity: about(p.Cluster, x.Resource), State: isOpen, Opened: taken}
			}
			f.Says, f.Severity = r.cat.Text(p.Scanner, x.Rule, x.Message), severity(x.Severity)
			if result == "excepted" {
				f.State, f.Reason, f.Closed = isExcepted, string(compliance.Skipped), &taken
			}
		}
		f.Control, f.Base, f.Scope, f.Seen = r.cat.Of(p.Scanner, x.Rule), base, p.Scope, taken
		if _, err := sql.Exec(ctx, tx, putFinding, f); err != nil {
			return nil, err
		}
	}
	if !p.complete {
		return passed, nil
	}
	for _, id := range slices.Sorted(maps.Keys(open)) {
		if f := open[id]; f.Scope == p.Scope && !there[id] {
			if err := r.close(ctx, tx, f, compliance.Gone, taken); err != nil {
				return nil, err
			}
		}
	}
	return passed, nil
}

// index closes the findings of the scopes that a complete index does not name, and forgets those
// scopes (ADR-018 decision 5). What a later push said stays. The payloads of one run are read in any
// order: where the index names another scope for the same resources, the whole of a part or a part of
// the whole, and that one was not listed since, its push is on its way and says what became of them.
func (r *row) index(ctx context.Context, tx sql.Tx, p push, taken time.Time) error {
	named := map[string]bool{signals.IndexScope: true}
	of := map[string][]string{} // the scopes by what they are a part of
	for _, s := range p.Scopes {
		named[s] = true
		base, _, _ := strings.Cut(s, "/")
		of[base] = append(of[base], s)
	}
	var over []ofScope
	listed := map[string]time.Time{}
	if err := every(ctx, tx, ofOneSource, ofSource{p.Cluster, p.Scanner, ""}, func(l listingRow) ofSource { return ofSource{p.Cluster, p.Scanner, l.Scope} },
		func(l listingRow) error {
			listed[l.Scope] = l.Taken
			if !named[l.Scope] && !taken.Before(l.Taken) {
				over = append(over, ofScope{l.Cluster, l.Scanner, l.Scope})
			}
			return nil
		}); err != nil {
		return err
	}
	var left []findingRow
	for _, state := range []string{isOpen, isExcepted} {
		if err := every(ctx, tx, openOfSource, ofScanner{state, p.Cluster, p.Scanner, ""}, func(l findingRow) ofScanner { return ofScanner{state, p.Cluster, p.Scanner, l.ID} },
			func(f findingRow) error {
				coming := slices.ContainsFunc(of[f.Base], func(s string) bool { return !listed[s].After(f.Seen) })
				if !named[f.Scope] && !taken.Before(f.Seen) && !coming {
					left = append(left, f)
				}
				return nil
			}); err != nil {
			return err
		}
	}
	for _, f := range left {
		if err := r.close(ctx, tx, f, compliance.Gone, taken); err != nil {
			return err
		}
	}
	for _, s := range over {
		if _, err := sql.Exec(ctx, tx, dropListing, s); err != nil {
			return err
		}
	}
	return nil
}

func (r *row) close(ctx context.Context, tx sql.Tx, f findingRow, why compliance.Reason, at time.Time) error {
	f.State, f.Reason, f.Closed, f.Seen = isClosed, string(why), &at, at
	if why == compliance.Skipped {
		f.State = isExcepted
	}
	_, err := sql.Exec(ctx, tx, putFinding, f)
	return err
}

// about is the entity that a resource is, "<namespace>/<kind>/<name>": a namespace, a node or a
// workload, and the cluster for what is none of them.
func about(cluster, resource string) string {
	part := strings.SplitN(resource, "/", 3)
	ref, err := entity.New(entity.Cluster, cluster)
	if len(part) == 3 {
		var more entity.Ref
		var merr error
		switch {
		case part[0] != "":
			more, merr = entity.New(entity.Workload, cluster, part[0], part[1], part[2])
		case part[1] == "Namespace":
			more, merr = entity.New(entity.Namespace, cluster, part[2])
		case part[1] == "Node":
			more, merr = entity.New(entity.Host, "k8s", cluster, part[2])
		default:
			more, merr = ref, err
		}
		if merr == nil {
			ref, err = more, nil
		}
	}
	if err != nil {
		return ""
	}
	return ref.String()
}
