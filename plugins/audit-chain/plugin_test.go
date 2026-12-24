// SPDX-License-Identifier: Apache-2.0

package auditchain_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// waiting are the tenants of the jobs that wait, sorted.
func (s *site) waiting() []string {
	out := []string{}
	for _, h := range s.jobs.Held() {
		if h.State == jobsfake.Waiting {
			out = append(out, h.Tenant)
		}
	}
	slices.Sort(out)
	return out
}

// The appends of one interval to one chain make one job, a rollback makes none, and the job
// seals its chain, that of the platform with no handle too. The event of a seal makes no job, so
// a chain comes to rest; an event behind it makes one again, also in the interval of the last.
func TestAppendsOfAnIntervalMakeOneSeal(t *testing.T) {
	s := mount(t)
	var view audit.Audit
	var db sql.DB
	s.Caller(t, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(audit.Key), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error { view, db = audit.Key.Of(c), sql.Key.Of(c); return nil }}))
	if err := s.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	acme, platform := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), audit.Platform)
	record := func(tx sql.Tx) error { return view.AppendTx(tx, audit.Record{Action: "a"}) }
	want := func(when string, jobs ...string) {
		t.Helper()
		if got := s.waiting(); !slices.Equal(got, append([]string{}, jobs...)) {
			t.Errorf("%s: jobs of the tenants %q wait, want %q", when, got, jobs)
		}
	}
	head := func(ctx context.Context, events int, sealed int64) {
		t.Helper()
		page, err := view.Export(ctx, 0, audit.MaxPage)
		if err = errors.Join(err, audit.Verify(page)); err != nil || len(page.Events) != events || page.Head.Seq != sealed {
			t.Errorf("%d events of %q, sealed up to %d, %v; want %d and %d", len(page.Events), page.Tenant, page.Head.Seq, err, events, sealed)
		}
	}
	late := errors.New("the caller gives up")
	if err := db.InTx(acme, func(tx sql.Tx) error { return errors.Join(record(tx), late) }); !errors.Is(err, late) {
		t.Fatal(err)
	}
	want("after a rollback")
	if err := errors.Join(db.InTx(acme, record), view.Append(acme, audit.Record{Action: "b"}), db.InTx(acme, record), s.Platform.InTx(t.Context(), record)); err != nil {
		t.Fatal(err)
	}
	want("after four appends to two chains", "", "acme")
	run := func() {
		t.Helper()
		s.jobs.Advance(2 * time.Minute)
		if _, err := s.jobs.RunDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	head(acme, 3, 0)
	run()
	head(acme, 4, 3)
	head(platform, 2, 1)
	want("after the seals")
	if err := db.InTx(acme, record); err != nil {
		t.Fatal(err)
	}
	want("after an append behind a seal", "acme")
	run()
	head(acme, 6, 5)
	want("at rest")
}

// An append that comes when a seal has committed, and its job has not ended yet, makes a job of
// its own, though it is in the same interval: the one that runs will not see it.
func TestAnAppendBehindASealThatRunsIsSealed(t *testing.T) {
	s := mount(t)
	var view audit.Audit
	s.Caller(t, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { view = audit.Key.Of(c); return nil }}))
	if err := s.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	acme := tenantsfake.As(t.Context(), "acme")
	if err := view.Append(acme, audit.Record{Action: "a"}); err != nil {
		t.Fatal(err)
	}
	s.then = func() {
		if err := view.Append(acme, audit.Record{Action: "b"}); err != nil {
			t.Error(err)
		}
	}
	for range 2 {
		s.jobs.Advance(2 * time.Minute)
		if _, err := s.jobs.RunDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	page, err := view.Export(acme, 0, 10)
	if err = errors.Join(err, audit.Verify(page)); err != nil || len(page.Events) != 4 || page.Head.Seq != 3 {
		t.Errorf("%d events sealed up to %d, %v; want 4 and 3", len(page.Events), page.Head.Seq, err)
	}
}

func TestConfigRefusesAShortInterval(t *testing.T) {
	s := mount(t)
	if err := errors.Join(s.Provider.Dispose(t.Context()), s.Provider.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	f := s.Root.Plugin(auditchain.Plugin, map[string]any{"sealEvery": "10ms"})
	_ = f.Await(t.Context())
	if st, err := f.State(t.Context()); st != kernel.Failed {
		t.Errorf("a row with an interval of 10 ms is %s, %v, want FAILED", st, err)
	}
}
