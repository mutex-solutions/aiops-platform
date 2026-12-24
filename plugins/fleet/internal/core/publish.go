// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// PutPipeline implements fleet.Fleet. The configurations that it makes to check the revision are
// kept, so an agent finds its own at its next poll.
func (v view) PutPipeline(ctx context.Context, p fleet.Pipeline, validateOnly bool) (fleet.Revision, error) {
	return v.publish(ctx, p, validateOnly, 0)
}

// Restore implements fleet.Fleet. A revision never changes, so it may be read before the place to
// publish is free.
func (v view) Restore(ctx context.Context, pipeline string, number int, validateOnly bool) (out fleet.Revision, err error) {
	var old revision
	if err := v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) (err error) {
		old, err = sql.Exec(ctx, tx, getRevision, ofRevision{pipeline, int64(number)})
		return err
	}); errors.Is(err, sql.ErrNotFound) {
		return out, fmt.Errorf("%w: %d of %q", fleet.ErrNoRevision, number, pipeline)
	} else if err != nil {
		return out, err
	}
	return v.publish(ctx, fleet.Pipeline{Document: []byte(old.Snapshot), Disabled: !old.Enabled}, validateOnly, number)
}

// publish makes p the next revision of its pipeline. It is the revision restored where that is not 0.
func (v view) publish(ctx context.Context, p fleet.Pipeline, validateOnly bool, restored int) (out fleet.Revision, err error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	doc, err := r.templates.Validate(ctx, p.Document)
	if err != nil {
		return out, err
	}
	snapshot, err := json.Marshal(doc)
	if err != nil {
		return out, err
	}
	if doc, err = fleettemplates.ParseDocument(snapshot); err != nil { // as each poll reads it: with its defaults it is longer
		return out, err
	}
	free, err := alone(ctx, r.publishing)
	if err != nil {
		return out, err
	}
	defer free()
	by, _ := identities.FromContext(ctx)
	out = fleet.Revision{Pipeline: doc.Metadata.Name, Document: doc, Disabled: p.Disabled, Author: by.Subject(), At: r.now(), Operation: fleet.Created}
	composer := r.templates.Version(ctx)
	inputs, same := map[string]fleettemplates.Input{}, false
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		now, err := sql.Exec(ctx, tx, getHead, ofID{out.Pipeline})
		there, err := absent(err)
		if err != nil {
			return err
		}
		if there {
			out.Operation = fleet.Updated
			if same = now.Snapshot == string(snapshot) && now.Enabled == !p.Disabled; same {
				out, err = current(ctx, tx, now)
				return err
			}
		}
		if restored > 0 {
			out.Operation = fleet.Restored
		}
		out.Number = int(now.Current) + 1
		next, err := published(ctx, tx)
		if err != nil {
			return err
		}
		next = slices.DeleteFunc(next, func(o fleet.Revision) bool { return o.Pipeline == out.Pipeline })
		if !p.Disabled {
			next = append(next, out)
		}
		if len(next) > fleet.MaxPipelines {
			return fmt.Errorf("%w: more than %d enabled pipelines", fleet.ErrInvalid, fleet.MaxPipelines)
		}
		return inUse(ctx, tx, next, composer, inputs)
	}); err != nil {
		return fleet.Revision{}, err
	}
	if same {
		return out, nil
	}
	if !p.Disabled { // for the host with the most templates, so a document that no agent has yet is checked too
		in := fleettemplates.Input{Tier: fleettemplates.TierA, OS: "linux", Arch: "amd64", Composer: composer,
			Pipelines: []fleettemplates.Selected{{Revision: out.Pipeline, Document: doc}}}
		if _, err := r.compose(ctx, in); err != nil {
			return fleet.Revision{}, fmt.Errorf("%w: on its own: %w", fleet.ErrRefused, err)
		}
		out.Parsed++
	}
	var made []composition
	for _, in := range inputs {
		c, err := r.compose(ctx, in)
		if errors.Is(err, fleettemplates.ErrInput) {
			continue // an agent on a system that has no configuration, whatever is published
		} else if err != nil {
			return fleet.Revision{}, fmt.Errorf("%w: on tier %s of %s: %w", fleet.ErrRefused, in.Tier, in.OS, err)
		}
		made = append(made, c)
	}
	if out.Parsed += len(made); validateOnly {
		return out, nil
	}
	matchers, err := json.Marshal(doc.Metadata.Matchers)
	if err != nil {
		return fleet.Revision{}, err
	}
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		// Another process that published the pipeline meanwhile has the number of this one.
		if _, err := sql.Exec(ctx, tx, addRevision, revision{out.Pipeline, int64(out.Number), string(snapshot), !p.Disabled, out.Operation, out.Author, int64(out.Parsed), out.At}); err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putHead, head{out.Pipeline, "features", string(matchers), int64(doc.Metadata.Priority), !p.Disabled, int64(out.Number), string(snapshot)}); err != nil {
			return err
		}
		for _, c := range made {
			if _, err := sql.Exec(ctx, tx, putComposition, c); err != nil {
				return err
			}
		}
		from := ""
		if restored > 0 {
			from = strconv.Itoa(restored)
		}
		return r.record(ctx, tx, fleet.RevisionMade, out.Pipeline, "revision", strconv.Itoa(out.Number), "enabled", strconv.FormatBool(!p.Disabled), "restored", from)
	}); err != nil {
		return fleet.Revision{}, err
	}
	return out, nil
}

// inUse adds the input of each agent that polled, by its key, where next is published and it is
// not the one that the agent has.
//
// ponytail: a publication reads every agent of the tenant. Keep the inputs in use by key once a
// tenant has so many that it takes too long.
func inUse(ctx context.Context, tx sql.Tx, next []fleet.Revision, composer string, inputs map[string]fleettemplates.Input) error {
	for last := ""; ; {
		page, err := sql.ExecList(ctx, tx, listStatus, ofAgent{last})
		if err != nil {
			return err
		}
		for _, s := range page {
			if s.State == ended || s.LastSeen == nil {
				continue
			}
			local, err := attributes(s.Local)
			if err != nil {
				return err
			}
			given, err := attributes(s.Remote)
			if err != nil {
				return err
			}
			in := fleet.InputOf(next, local, given, composer)
			if key := in.Key(); key != s.Key {
				inputs[key] = in
			}
		}
		if len(page) < fleet.MaxPage {
			return nil
		}
		last = page[len(page)-1].Agent
	}
}

// current returns the current revision of p.
func current(ctx context.Context, tx sql.Tx, p head) (fleet.Revision, error) {
	r, err := sql.Exec(ctx, tx, getRevision, ofRevision{p.ID, p.Current})
	if err != nil {
		return fleet.Revision{}, err
	}
	return r.read()
}

// read returns r as the definition has it.
func (r revision) read() (fleet.Revision, error) {
	doc, err := fleettemplates.ParseDocument([]byte(r.Snapshot))
	if err != nil {
		return fleet.Revision{}, fmt.Errorf("fleet: the pipeline %s: %w", r.Pipeline, err)
	}
	return fleet.Revision{Pipeline: r.Pipeline, Number: int(r.Revision), Document: doc, Disabled: !r.Enabled, Author: r.Author, At: r.CreatedAt.UTC(), Parsed: int(r.Parsed), Operation: r.Operation}, nil
}

// Revisions implements fleet.Fleet.
func (v view) Revisions(ctx context.Context, pipeline string, before, limit int) (out []fleet.Revision, err error) {
	if before < 0 || limit < 1 || limit > fleet.MaxRevisions {
		return nil, fmt.Errorf("%w: %d revisions before %d", fleet.ErrInvalid, limit, before)
	}
	err = v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, getHead, ofID{pipeline}); errors.Is(err, sql.ErrNotFound) {
			return fmt.Errorf("%w: %q was never published", fleet.ErrNoRevision, pipeline)
		} else if err != nil {
			return err
		}
		page, err := sql.ExecList(ctx, tx, listRevisions, ofRevision{pipeline, cmp.Or(int64(before), math.MaxInt64)})
		if err != nil {
			return err
		}
		for _, r := range page[:min(limit, len(page))] {
			one, err := r.read()
			if err != nil {
				return err
			}
			out = append(out, one)
		}
		return nil
	})
	return out, err
}

// Pipelines implements fleet.Fleet.
func (v view) Pipelines(ctx context.Context) (out []fleet.Revision, err error) {
	err = v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		for last := ""; ; {
			page, err := sql.ExecList(ctx, tx, listHeads, ofID{last})
			if err != nil {
				return err
			}
			for _, p := range page {
				one, err := current(ctx, tx, p)
				if err != nil {
					return err
				}
				out = append(out, one)
			}
			if len(page) < batch {
				return nil
			}
			last = page[len(page)-1].ID
		}
	})
	// The order of the database is that of its collation.
	slices.SortFunc(out, func(a, b fleet.Revision) int { return cmp.Compare(a.Pipeline, b.Pipeline) })
	return out, err
}
