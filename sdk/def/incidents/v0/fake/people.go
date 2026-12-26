// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// of runs fn on the incident of the id, one that has ended too.
func (v view) of(ctx context.Context, method, id, data string, fn func(string, *Kept) error) error {
	return v.ask(ctx, method, id+data, func(tenant string) error {
		i := slices.IndexFunc(v.f.kept[tenant], func(k *Kept) bool { return k.ID == id })
		if i < 0 {
			return incidents.ErrNotFound
		}
		return fn(tenant, v.f.kept[tenant][i])
	})
}

func (v view) Get(ctx context.Context, id string) (r incidents.Record, err error) {
	err = v.of(ctx, "Get", id, "", func(_ string, k *Kept) error {
		r = k.Record
		r.Members, r.Runs, r.Feedback = slices.Clone(k.Members), slices.Clone(k.Runs), slices.Clone(k.Feedback)
		slices.Reverse(r.Members)
		for _, a := range r.Members {
			for _, e := range a.Entities {
				if !slices.Contains(r.Entities, e) {
					r.Entities = append(r.Entities, e)
				}
			}
		}
		slices.SortFunc(r.Entities, func(a, b entity.Ref) int { return cmp.Compare(a.String(), b.String()) })
		return nil
	})
	return r, err
}

func (v view) List(ctx context.Context, f incidents.Filter) (out []incidents.Record, err error) {
	err = v.ask(ctx, "List", f.After, func(tenant string) error {
		all := slices.Clone(v.f.kept[tenant])
		slices.Reverse(all)
		if i := slices.IndexFunc(all, func(k *Kept) bool { return k.ID == f.After }); i >= 0 {
			all = all[i+1:]
		}
		for _, k := range all {
			if len(out) < f.Page() && (!f.Open || !k.State.Ended()) && (f.State == "" || k.State == f.State) {
				r := k.Record
				r.Members, r.Entities, r.Runs, r.Feedback = nil, nil, nil, nil
				out = append(out, r)
			}
		}
		return nil
	})
	return out, err
}

func (v view) Timeline(ctx context.Context, id string, after int) (out []incidents.Entry, err error) {
	err = v.of(ctx, "Timeline", id, "", func(_ string, k *Kept) error {
		out = slices.Clone(k.Lines[min(max(after, 0), len(k.Lines)):])
		if len(out) > 1000 {
			out = out[:1000]
		}
		return nil
	})
	return out, err
}

func (v view) Note(ctx context.Context, id, text string) error {
	return v.of(ctx, "Note", id, text, func(_ string, k *Kept) error {
		if err := incidents.CheckNote(text); err != nil {
			return err
		}
		k.line(incidents.KindNote, "", "", text)
		return nil
	})
}

func (v view) Investigate(ctx context.Context, by identities.Caller, id string) (out incidents.Run, err error) {
	err = v.of(ctx, "Investigate", id, "", func(tenant string, k *Kept) error {
		who, err := incidents.Who(tenant, by)
		if err != nil {
			return err
		}
		if len(k.Runs) > 0 && k.Runs[0].State == incidents.RunWaiting {
			out = k.Runs[0]
			return nil
		}
		if k.State != incidents.Open || k.Key.Kind() == entity.Storm {
			return fmt.Errorf("%w: it is %s, on %s", incidents.ErrState, k.State, k.Key)
		}
		out = incidents.Run{ID: fmt.Sprintf("%s-run-%d", k.ID, len(k.Runs)+1), State: incidents.RunWaiting, By: who, Asked: time.Now()}
		k.Runs = append([]incidents.Run{out}, k.Runs...)
		k.line(incidents.KindRequested, who, "", "An investigation is asked for")
		return nil
	})
	return out, err
}

// act runs fn for the caller on an open incident on which no write is under way.
func (v view) act(ctx context.Context, method, id, data string, by identities.Caller, to incidents.State, fn func(tenant, who string, k *Kept) error) error {
	return v.of(ctx, method, id, data, func(tenant string, k *Kept) error {
		who, err := incidents.Who(tenant, by)
		if err != nil {
			return err
		}
		if !k.State.To(to) {
			return fmt.Errorf("%w: it is %s", incidents.ErrState, k.State)
		}
		return fn(tenant, who, k)
	})
}

func (v view) Close(ctx context.Context, by identities.Caller, id, fix string) error {
	return v.act(ctx, "Close", id, fix, by, incidents.Resolved, func(_, who string, k *Kept) error {
		if err := incidents.CheckNote(fix); err != nil {
			return err
		}
		if fix != "" {
			k.rates(who, incidents.Feedback{Fix: fix})
		}
		k.ends(incidents.Resolved, incidents.TopicResolved, who, "A person resolves the incident")
		return nil
	})
}

func (v view) Merge(ctx context.Context, by identities.Caller, id, into string) error {
	return v.act(ctx, "Merge", id, into, by, incidents.Merged, func(tenant, who string, k *Kept) error {
		to := v.f.find(tenant, func(o *Kept) bool { return o.ID == into })
		if to == nil {
			return incidents.ErrNotFound
		}
		if to == k {
			return fmt.Errorf("%w: it is the same incident", incidents.ErrState)
		}
		for _, a := range k.Members {
			if to.joins(a); !a.Firing {
				to.Firing--
			}
		}
		to.Priority = min(to.Priority, k.Priority)
		k.Into = into
		k.ends(incidents.Merged, incidents.TopicMerged, who, "A person merges the incident into "+into)
		to.line(incidents.TopicJoined, who, "", "The incident "+id+" is merged into this one")
		return nil
	})
}

func (v view) Rate(ctx context.Context, by identities.Caller, id string, f incidents.Feedback) error {
	return v.of(ctx, "Rate", id, f.Fix, func(tenant string, k *Kept) error {
		who, err := incidents.Who(tenant, by)
		if err != nil {
			return err
		}
		if err := f.Check(); err != nil {
			return err
		}
		k.rates(who, f)
		return nil
	})
}

func (k *Kept) rates(who string, f incidents.Feedback) {
	f.By, f.At = who, time.Now()
	k.Feedback = append(slices.DeleteFunc(k.Feedback, func(o incidents.Feedback) bool { return o.By == who }), f)
	k.line(incidents.KindFeedback, who, "", string(f.Rating)+" "+f.Fix)
}
