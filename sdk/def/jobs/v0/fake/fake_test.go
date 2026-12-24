// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func consume(t *testing.T) (*fake.Fake, *kernel.Root, *kernel.Context, jobs.Jobs) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, c, v := deftest.Consume(t, root, jobs.Key)
	return f, root, c, v
}

func due(t *testing.T, f *fake.Fake, want int) {
	t.Helper()
	if n, err := f.RunDue(t.Context()); err != nil || n != want {
		t.Fatalf("RunDue = %d, %v; want %d attempts", n, err, want)
	}
}

func states(f *fake.Fake) []fake.State {
	var out []fake.State
	for _, h := range f.Held() {
		out = append(out, h.State)
	}
	return out
}

// The clock is the test's: a backoff, the attempts and the retention take no time.
func TestStatesAttemptsAndRetention(t *testing.T) {
	f, _, c, v := consume(t)
	a := tenantsfake.As(t.Context(), "tenant-a")
	if err := v.Handle(c, "work", func(_ context.Context, j jobs.Job) error {
		if len(j.Payload) > 0 {
			return errors.New(string(j.Payload))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range []jobs.Job{{Kind: "work"}, {Kind: "work", Payload: []byte("boom"), MaxAttempts: 3}, {Kind: "work", RunAt: f.Now().Add(time.Hour)}} {
		id, err := v.Enqueue(a, j)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := v.Cancel(a, ids[2]); err != nil {
		t.Fatal(err)
	}
	due(t, f, 2)
	due(t, f, 0) // the backoff
	if got := f.Held()[1]; got.State != fake.Waiting || got.Attempts != 1 || got.Job.ID != ids[1] || got.Tenant != "tenant-a" {
		t.Fatalf("after one failed attempt the job is %+v", got)
	}
	f.Advance(time.Second)
	due(t, f, 1)
	f.Advance(15 * time.Second)
	due(t, f, 0) // the second backoff is longer
	f.Advance(time.Second)
	due(t, f, 1)
	if got, want := states(f), []fake.State{fake.Completed, fake.Discarded, fake.Cancelled}; !slices.Equal(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
	f.Advance(24 * time.Hour)
	due(t, f, 0)
	if ok, err := f.Drained(t.Context()); err != nil || !ok {
		t.Fatalf("Drained after the retention = %v, %v; held %v", ok, err, f.Held())
	}
}

// A schedule gives a run for each minute that passed, with the leader's clock, and none
// for a time in which no provider was there.
func TestScheduleFollowsTheClock(t *testing.T) {
	start := time.Date(2026, 12, 21, 10, 59, 30, 0, time.UTC)
	f, p := fake.NewWith(func() time.Time { return start })
	root := kerneltest.New(t)
	provider := root.Plugin(p, nil)
	deftest.Active(t, provider)
	a := tenantsfake.As(t.Context(), "tenant-a")
	var at []string
	register := func() {
		_, c, v := deftest.Consume(t, root, jobs.Key)
		if err := errors.Join(v.Schedule(c, a, jobs.Schedule{ID: "nightly", Kind: "work", Cron: "*/2 11 * * *"}),
			v.Handle(c, "work", func(_ context.Context, j jobs.Job) error { at = append(at, j.RunAt.Format("15:04")); return nil })); err != nil {
			t.Fatal(err)
		}
	}
	register()
	if got, want := f.Inventory(), []string{"handler work", "schedule nightly"}; !slices.Equal(got, want) {
		t.Fatalf("Inventory = %v, want %v", got, want)
	}
	f.Advance(5 * time.Minute) // 11:04:30
	due(t, f, 3)
	deftest.Dispose(t, root, provider)
	if len(f.Inventory()) != 0 {
		t.Fatalf("Inventory after the provider left = %v", f.Inventory())
	}
	if _, err := f.RunDue(t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Fatalf("RunDue with no provider = %v", err)
	}
	f.Advance(5 * time.Minute) // 11:09:30
	deftest.Active(t, root.Plugin(p, nil))
	register()
	f.Advance(time.Minute)
	due(t, f, 1)
	if want := []string{"11:00", "11:02", "11:04", "11:10"}; !slices.Equal(at, want) {
		t.Fatalf("runs at %v, want %v", at, want)
	}
}

type tx struct {
	tenant          tenants.Handle
	after, rollback []func()
}

func (t *tx) Tenant() tenants.Handle { return t.tenant }
func (t *tx) AfterCommit(fn func())  { t.after = append(t.after, fn) }
func (t *tx) OnRollback(fn func())   { t.rollback = append(t.rollback, fn) }

// Two open transactions write one unique key. The second to commit adds no job, and the
// id that it was given names the job of the first.
func TestOneKeyInTwoOpenTransactions(t *testing.T) {
	f, _, _, v := consume(t)
	a := tenantsfake.As(t.Context(), "tenant-a")
	h, _ := tenants.FromContext(a)
	first, second := &tx{tenant: h}, &tx{tenant: h}
	j := jobs.Job{Kind: "work", Unique: "u"}
	id1, err1 := v.EnqueueTx(first, j)
	id2, err2 := v.EnqueueTx(second, j)
	if err1 != nil || err2 != nil || id1 == id2 || len(f.Held()) != 0 {
		t.Fatalf("EnqueueTx = %s, %v and %s, %v; held %v before a commit", id1, err1, id2, err2, f.Held())
	}
	first.after[0]()
	second.after[0]()
	if held := f.Held(); len(held) != 1 || held[0].Job.ID != id1 {
		t.Fatalf("held %v, want the job %s alone", held, id1)
	}
	if err := v.Cancel(a, id2); err != nil {
		t.Fatalf("Cancel by the second id = %v", err)
	}
	if err := v.Cancel(a, id1); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatalf("Cancel by both ids = %v, want ErrNotFound for the second", err)
	}
}

func TestReconcileRefusesWhatItDoesNotKnow(t *testing.T) {
	f, _, _, _ := consume(t)
	if err := f.Reconcile(t.Context(), durable.OpCreate, "aiops-test/any"); err != nil {
		t.Errorf("create = %v", err)
	}
	if err := f.Reconcile(tenantsfake.As(t.Context(), "tenant-a"), "drop", "aiops-test/any"); err == nil {
		t.Error("an unknown operation was accepted")
	}
}
