// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	manager "github.com/mutex-solutions/aiops-platform/plugins/plugin-manager"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func formID(n int) string { return fmt.Sprintf("%064x", n) }

func actEnd(t *testing.T, s *site, m def.Manager, ctx context.Context, id string) def.Act {
	t.Helper()
	var a def.Act
	s.until("the end of act "+id, func() bool {
		var err error
		a, err = m.Act(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return a.End != ""
	})
	return a
}

type actRecorder struct {
	operations.Operations
	reviews  requests[operations.ReviewRequest]
	installs requests[operations.InstallRequest]
	enables  requests[operations.RowRequest]
	disables requests[operations.RowRequest]
}

type requests[T any] struct {
	mu   sync.Mutex
	seen []T
}

func (r *requests[T]) add(q T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, q)
}

func (r *requests[T]) last(t *testing.T, n int) T {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if got := len(r.seen); got != n {
		t.Fatalf("the library got %d requests, want %d", got, n)
	}
	return r.seen[n-1]
}

func (r *actRecorder) Review(ctx context.Context, q operations.ReviewRequest) (operations.Review, error) {
	r.reviews.add(q)
	return r.Operations.Review(ctx, q)
}

func (r *actRecorder) Install(ctx context.Context, q operations.InstallRequest) (operations.Change, error) {
	r.installs.add(q)
	return r.Operations.Install(ctx, q)
}

func (r *actRecorder) Enable(ctx context.Context, q operations.RowRequest) (operations.Change, error) {
	r.enables.add(q)
	return r.Operations.Enable(ctx, q)
}

func (r *actRecorder) Disable(ctx context.Context, q operations.RowRequest) (operations.Change, error) {
	r.disables.add(q)
	return r.Operations.Disable(ctx, q)
}

func TestActLibraryGetsTheProcessAndReviewedDigest(t *testing.T) {
	patches := []string{"/site/first,part.yaml", "/site/second part.yaml"}
	const trust, index = "/site/trust.yaml", "catalogue"
	s := newActSite(t, map[string]string{"patch": strings.Join(patches, "\n"), "trust": trust}, "operations")
	s.publish(s.lib)
	s.lib.mu.Lock()
	s.lib.enabled[conformance.Row] = false
	s.lib.mu.Unlock()
	r := &actRecorder{Operations: s.lib}
	kerneltest.Mount(s.root, provides("aiops-test/act-recorder", operations.Key, operations.Operations(r)))
	m, ctx := s.manager(), as(t.Context(), "ann")
	v, err := m.Review(ctx, s.spec, index)
	if err != nil || v.ID != artifact || v.Digest != s.digest {
		t.Fatalf("Review = %+v, %v; want %s at %s", v, err, artifact, s.digest)
	}
	check := func(c operations.Caller) {
		t.Helper()
		if c.Trust != trust || !slices.Equal(c.Patches, patches) || c.Dial == nil || c.Env != nil {
			t.Errorf("library Caller = %+v; want ordered patches, trust and the dialer, with no environment", c)
		}
	}
	q := r.reviews.last(t, 1)
	check(q.Caller)
	if q.Home != s.home || q.Profile != "dev" || q.Spec != s.spec || q.Index != index || q.Reload != nil {
		t.Errorf("library Review = %+v; want the running profile and requested spec/index", q)
	}
	form := def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Index: index, Digest: v.Digest}
	if _, err := m.Start(ctx, form); err != nil {
		t.Fatal(err)
	}
	if a := actEnd(t, s, m, ctx, form.ID); a.End != def.EndPassed {
		t.Fatalf("the install ended as %+v", a)
	}
	i := r.installs.last(t, 1)
	check(i.Caller)
	if i.Home != s.home || i.Profile != "dev" || i.Spec != s.spec || i.Index != index || i.Digest != v.Digest || i.Incoming != "" ||
		i.Reload == nil || i.Stage == nil || !i.Person || i.Actor != conformance.Ann.Subject() {
		t.Errorf("library Install = %+v; want the reviewed digest, stage reporting, queue, and Ann as a person", i)
	}
	rows := []string{conformance.Row, conformance.OffRow}
	form = def.Ask{ID: formID(2), Do: def.Enable, Rows: rows}
	if _, err := m.Start(ctx, form); err != nil {
		t.Fatal(err)
	}
	if a := actEnd(t, s, m, ctx, form.ID); a.End != def.EndPassed {
		t.Fatalf("the switch ended as %+v", a)
	}
	rq := r.enables.last(t, 1)
	if got := append([]string{rq.Row}, rq.More...); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(rows))) ||
		len(s.queue.Submissions()) != 2 {
		t.Errorf("library Enable got %q with %d total submissions; want both rows in one generation",
			got, len(s.queue.Submissions()))
	}
}

func TestOnlyTheHostVerifierIsNotAPerson(t *testing.T) {
	host := identitiesfake.SiteOperator()
	named := identitiesfake.CallerOf("default", identities.Claim{Issuer: "aiops-site:0123", Subject: "site-operator", Verified: true})
	if named.Subject() != host.Subject() {
		t.Fatal("the fixture must present the same subject with different verifiers")
	}
	for _, tc := range []struct {
		name   string
		who    identities.Caller
		person bool
	}{{"host verifier", host, false}, {"same subject from another verifier", named, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newActSite(t, nil, "operations")
			r := &actRecorder{Operations: s.lib}
			kerneltest.Mount(s.root, provides("aiops-test/act-recorder", operations.Key, operations.Operations(r)))
			s.must(s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: named.Subject(), Role: tenants.PlatformAdmin}))
			m, ctx := s.manager(), identities.With(tenantsfake.As(t.Context(), "default"), tc.who)
			if _, err := m.Disable(ctx, conformance.Row, nil); err != nil {
				t.Fatal(err)
			}
			if q := r.disables.last(t, 1); q.Person != tc.person || q.Actor != host.Subject() {
				t.Errorf("legacy Disable carried Person=%t, Actor=%q; want %t, %q", q.Person, q.Actor, tc.person, host.Subject())
			}
			form := def.Ask{ID: formID(1), Do: def.Enable, Rows: []string{conformance.OffRow}}
			if _, err := m.Start(ctx, form); err != nil {
				t.Fatal(err)
			}
			if a := actEnd(t, s, m, ctx, form.ID); a.End != def.EndPassed {
				t.Fatalf("the switch ended as %+v", a)
			}
			if q := r.enables.last(t, 1); q.Person != tc.person || q.Actor != host.Subject() {
				t.Errorf("act Enable carried Person=%t, Actor=%q; want %t, %q", q.Person, q.Actor, tc.person, host.Subject())
			}
		})
	}
}

func TestNoLibraryWriteWithoutTheActRecord(t *testing.T) {
	s := newSite(t)
	m, ctx := s.manager(), as(t.Context(), "ann")
	if _, err := m.Start(ctx, def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Digest: s.digest}); err == nil {
		t.Fatal("Start took an act without a store")
	}
	if n := len(s.queue.Submissions()); n != 0 || len(s.chain.records()) != 0 {
		t.Errorf("an act without its own record reached the queue or audit chain: %d submissions, records %v", n, s.chain.records())
	}
	if _, err := m.Install(ctx, def.InstallRequest{Spec: s.spec}, nil); err != nil {
		t.Errorf("legacy Install should still use the library and its queue: %v", err)
	}
}

func TestARefusalBeforeTheLibraryHasAnActAndAuditRow(t *testing.T) {
	s := newActSite(t, nil)
	m, ctx := s.manager(), as(t.Context(), "ann")
	for n, spec := range []string{"/path/to/layout", "aiops-chatops-slack"} {
		form := def.Ask{ID: formID(n + 1), Do: def.Install, Spec: spec, Digest: s.digest}
		if _, err := m.Start(ctx, form); err != nil {
			t.Fatal(err)
		}
		a := actEnd(t, s, m, ctx, form.ID)
		if a.End != def.EndRefused || a.By != conformance.Ann.Subject() || len(a.Stages) != 1 || a.Spec != "" {
			t.Errorf("the act was recorded as %+v, want a refusal before fetching", a)
		}
		rows := s.chain.records()
		if len(rows) != n+1 || rows[n].Action != def.Install || rows[n].Actor != a.By || rows[n].Detail["outcome"] != def.EndRefused || rows[n].Detail["act"] != a.ID {
			t.Errorf("the audit chain holds %+v, want a refusal by %s for %s", rows, a.By, a.ID)
		}
	}
	if _, err := m.Start(ctx, def.Ask{ID: formID(3), Do: "other"}); !errors.Is(err, operations.ErrUsage) {
		t.Errorf("an unknown form: %v, want ErrUsage", err)
	}
	if _, err := m.Act(ctx, formID(3)); !errors.Is(err, def.ErrNoAct) {
		t.Errorf("an unknown form left an act: %v", err)
	}
	if len(s.queue.Submissions()) != 0 || len(s.chain.records()) != 2 {
		t.Error("a refusal reached the queue or the unknown form was audited")
	}
}

func TestOCIUserinfoDoesNotEnterAnAnswerOrAuditRecord(t *testing.T) {
	s := newActSite(t, nil)
	m, ctx := s.manager(), as(t.Context(), "ann")
	const marker = "userinfo-fixture"
	const spec = "oci://" + marker + ":" + marker + "@registry.example/plugin:1"
	_, inspectErr := m.Inspect(ctx, spec, "")
	_, installErr := m.Install(ctx, def.InstallRequest{Spec: spec}, nil)
	for _, err := range []error{inspectErr, installErr} {
		if !errors.Is(err, operations.ErrUsage) || strings.Contains(err.Error(), marker) {
			t.Fatal("the reference did not receive a refusal without userinfo")
		}
	}
	q := def.Ask{ID: formID(1), Do: def.Install, Spec: spec, Digest: s.digest}
	if _, err := m.Start(ctx, q); err != nil {
		t.Fatal("the refusal was not recorded")
	}
	if a := actEnd(t, s, m, ctx, q.ID); a.End != def.EndRefused || a.Spec != "" || strings.Contains(a.Says, marker) {
		t.Error("a refused act kept userinfo")
	}
	if rows := s.chain.records(); len(rows) != 2 || strings.Contains(fmt.Sprint(rows), marker) {
		t.Error("the audit chain did not record two refusals without userinfo")
	}
}

type panickingLibrary struct{ operations.Operations }

func (panickingLibrary) Install(_ context.Context, q operations.InstallRequest) (operations.Change, error) {
	q.Stage(operations.StageFetched)
	panic("unexpected failure after fetching")
}

func TestAPanicEndsTheActWithoutStoppingTheManager(t *testing.T) {
	s := newActSite(t, nil, "operations")
	s.publish(s.lib)
	kerneltest.Mount(s.root, provides("aiops-test/panicking-library", operations.Key, operations.Operations(panickingLibrary{s.lib})))
	m, ctx := s.manager(), as(t.Context(), "ann")
	form := def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Digest: s.digest}
	_, err := m.Start(ctx, form)
	s.must(err)
	a := actEnd(t, s, m, ctx, form.ID)
	if a.End != def.EndUnknown || len(a.Stages) != 2 || a.Stages[1].Name != operations.StageFetched || a.Says == "" {
		t.Errorf("the act ended as %+v, want an unknown end after fetching", a)
	}
	if _, err := m.List(ctx); err != nil {
		t.Errorf("the manager stopped with the act: %v", err)
	}
}

func TestActSurvivesActivationButNotProcessRestart(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		process   bool
	}{{"another activation", def.EndUndone, false}, {"another process", def.EndInterrupted, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newActSite(t, nil)
			m, ctx := s.manager(), as(t.Context(), "ann")
			s.queue.Next = &reload.Result{Status: reload.Running, Stage: reload.StageApply}
			form := def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Digest: s.digest}
			first, err := m.Start(ctx, form)
			s.must(err)
			submitted := func(stage def.Stage) bool { return stage.Name == operations.StageSubmitted }
			s.until("the submitted stage", func() bool {
				a, err := m.Act(ctx, form.ID)
				s.must(err)
				return slices.ContainsFunc(a.Stages, submitted)
			})
			s.must(errors.Join(s.row.Dispose(t.Context()), s.row.Await(t.Context())))
			if tc.process {
				s.plugin = manager.New() // loses the journal of the previous process
			}
			s.row = s.root.Plugin(s.plugin, nil)
			m = s.manager()
			if !tc.process {
				s.queue.Finish(1, reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict})
			}
			a := actEnd(t, s, m, ctx, form.ID)
			if a.End != tc.end || a.By != first.By || !a.At.Equal(first.At) || a.Undo != "" || !slices.ContainsFunc(a.Stages, submitted) {
				t.Errorf("the restart has %+v; want the same act with its stages and end %s", a, tc.end)
			}
			again, err := m.Start(ctx, form)
			if err != nil || again.End != tc.end || len(s.queue.Submissions()) != 1 {
				t.Errorf("the same form after restart returned %+v, %v, with submissions %+v; want no replay", again, err, s.queue.Submissions())
			}
			if !tc.process && !slices.Contains(s.ops.Calls(), "Settle") {
				t.Errorf("the next activation never asked the library to settle the files: %v", s.ops.Calls())
			}
		})
	}
}

func TestActReportsTheGenerationOutcome(t *testing.T) {
	for _, tc := range []struct {
		status reload.Status
		want   string
	}{
		{reload.RolledBack, def.EndUndone},
		{reload.Rejected, def.EndUndone},
		{reload.RollbackFailed, def.EndUnknown},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			s := newActSite(t, nil)
			m, ctx := s.manager(), as(t.Context(), "ann")
			s.queue.Next = &reload.Result{Status: tc.status, Err: reload.ErrVerdict}
			form := def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Digest: s.digest}
			_, err := m.Start(ctx, form)
			s.must(err)
			a := actEnd(t, s, m, ctx, form.ID)
			if a.End != tc.want || a.Undo != "" || len(s.queue.Submissions()) != 1 {
				t.Errorf("act %+v with submissions %v; want end %s, no undo, and one submission", a, s.queue.Submissions(), tc.want)
			}
			restored := slices.ContainsFunc(a.Stages, func(stage def.Stage) bool { return stage.Name == operations.StageRestored })
			if restored != (tc.want == def.EndUndone) {
				t.Errorf("stages %+v do not match end %s", a.Stages, tc.want)
			}
		})
	}
}
