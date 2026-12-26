// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// scheduleID names a schedule of the site (03-c3-kernel.md section 8.2). One of the platform
// has the tenant "".
type scheduleID struct{ Tenant, Plugin, ID string }

// schedule is one registration of this process. Every process that registers a schedule
// adds it to its client, and the client that leads makes its runs.
type schedule struct {
	id      scheduleID
	kind    kind
	cron    jobs.Cron
	payload []byte
	handle  rivertype.PeriodicJobHandle // in the client of now
}

func (v *view) Schedule(c *kernel.Context, ctx context.Context, s jobs.Schedule) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	tenant, err := v.tenantOf(ctx)
	if errors.Is(err, jobs.ErrTenantRequired) {
		return fmt.Errorf("a periodic schedule with no tenant: %w", jobs.ErrRule4)
	} else if err != nil {
		return err
	}
	cron, err := s.Parse()
	if err != nil {
		return err
	}
	k, err := v.r.kindOf(v.c, s.Kind)
	if err != nil {
		return err
	}
	r, sc := v.r, &schedule{id: scheduleID{tenant, k.plugin, s.ID}, kind: k, cron: cron, payload: slices.Clone(s.Payload)}
	return c.Effect("jobs schedule "+s.ID, func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.schedules[sc.id] != nil {
			return nil, fmt.Errorf("%w: %s", jobs.ErrScheduleTaken, s.ID)
		}
		if r.client != nil {
			if err := sc.add(r.client.PeriodicJobs()); err != nil {
				return nil, err
			}
		}
		r.schedules[sc.id] = sc
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.schedules, sc.id)
			if r.client != nil {
				r.client.PeriodicJobs().Remove(sc.handle)
			}
			return nil
		}, nil
	})
}

// run is what the leader inserts for a minute. It carries the stamp of the tenant that the
// schedule was registered under, and is unique in its minute, so that a new leader makes no
// run a second time.
func (s *schedule) run() (river.JobArgs, *river.InsertOpts) {
	args := envelope{kind: s.kind.river, Key: &key{Tenant: s.id.Tenant, Schedule: []byte(s.id.ID)}, Payload: s.payload}
	opts := &river.InsertOpts{Queue: queueOf(s.kind.class, s.id.Tenant), Priority: priority(0), Metadata: s.kind.stamp(s.id.Tenant),
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
	return args, opts
}

// add gives the schedule to a client.
func (s *schedule) add(to *river.PeriodicJobBundle) (err error) {
	name, _ := json.Marshal(s.id) // three strings always marshal
	sum := sha256.Sum256(name)
	s.handle, err = to.AddSafely(river.NewPeriodicJob(s.cron, s.run,
		&river.PeriodicJobOpts{ID: hex.EncodeToString(sum[:])}))
	return err
}
