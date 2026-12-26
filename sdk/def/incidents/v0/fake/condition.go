// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"slices"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

func (v view) Open(ctx context.Context, o incidents.Opening) (id string, err error) {
	err = v.ask(ctx, "Open", o.Key.String(), func(tenant string) error {
		if err := o.Check(); err != nil {
			return err
		}
		in := v.f.with(tenant, o.Key)
		if in == nil {
			in = v.f.opens(tenant, incidents.Record{Incident: incidents.Incident{Key: o.Key}, Title: o.Title, Summary: o.Summary, Pillar: o.Pillar, Basis: o.Basis, Policy: correlator.Policy(o.Key)}, "")
			in.Opening = o
		}
		if i := in.member(condition(o.Key)); i < 0 {
			in.joins(incidents.Alert{Fingerprint: condition(o.Key), Name: o.Title, Firing: true, Joined: time.Now(), Seen: time.Now()})
		} else if !in.Members[i].Firing {
			in.Members[i].Firing = true
			in.Firing++
		}
		in.Priority = correlator.Higher(in.Priority, o.Priority)
		id = in.ID
		return nil
	})
	return id, err
}

func (v view) Resolve(ctx context.Context, key entity.Ref, reason string) error {
	return v.ask(ctx, "Resolve", key.String(), func(tenant string) error {
		in := v.f.with(tenant, key)
		if in == nil {
			return nil
		}
		if i := in.member(condition(key)); i >= 0 && in.Members[i].Firing {
			in.Reason, in.Members[i].Firing = reason, false
			if in.Firing--; in.Firing == 0 {
				in.ends(incidents.Resolved, incidents.TopicResolved, "", reason)
			}
		}
		return nil
	})
}

// condition is the fingerprint of the alert that stands for the condition of key.
func condition(key entity.Ref) string { return "condition/" + key.String() }

// with is the open incident that has the condition of key, or else the one on key. The caller holds the
// lock.
func (f *Fake) with(tenant string, key entity.Ref) *Kept {
	if in := f.find(tenant, func(k *Kept) bool { return k.member(condition(key)) >= 0 }); in != nil {
		return in
	}
	return f.find(tenant, func(k *Kept) bool { return k.Key == key })
}

// member is the place of the alert in Members, -1 for none.
func (k *Kept) member(fingerprint string) int {
	return slices.IndexFunc(k.Members, func(a incidents.Alert) bool { return a.Fingerprint == fingerprint })
}
