// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pm "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

func actID(n int) string { return fmt.Sprintf("%064x", n) }

func (u *user) installForm(n int) pm.Ask {
	return pm.Ask{ID: actID(n), Do: pm.Install, Spec: u.Spec, Digest: u.Digest}
}

func (u *user) start(ctx context.Context, form pm.Ask) pm.Act {
	u.Helper()
	a, err := u.Start(ctx, form)
	if err != nil || a.ID != form.ID || len(a.Stages) == 0 || a.Stages[0].Name != pm.StageAsked || a.At.IsZero() {
		u.Fatalf("Start(%s, %s) = %+v, %v; want an act with its first stage", form.ID, form.Do, a, err)
	}
	return a
}

func (u *user) waitAct(id string, ready func(pm.Act) bool) pm.Act {
	u.Helper()
	ctx, cancel := context.WithTimeout(u.asks(), 10*time.Second)
	defer cancel()
	for {
		a, err := u.Act(ctx, id)
		if err != nil {
			u.Fatalf("Act(%s) = %+v, %v", id, a, err)
		}
		if ready(a) {
			return a
		}
		select {
		case <-ctx.Done():
			u.Fatalf("Act(%s) did not reach the expected state: %+v", id, a)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (u *user) ended(id, state string) pm.Act {
	u.Helper()
	a := u.waitAct(id, func(a pm.Act) bool { return a.End != "" })
	if a.End != state || a.Ended.Before(a.At) {
		u.Fatalf("Act(%s) ended as %+v, want %s", id, a, state)
	}
	return a
}

func (u *user) progress() {
	r, err := u.Review(u.asks(), u.Spec, "")
	if err != nil || r.ID != u.ID || r.Digest != u.Digest || len(r.Stops) != 0 || len(u.Queue.Submissions()) != 0 || len(u.Records()) != 0 {
		u.Fatalf("Review = %+v, %v; want %s at %s without a submission or audit row", r, err, u.ID, u.Digest)
	}
	u.Queue.Next = &reload.Result{Status: reload.Running, Stage: reload.StageApply}
	ctx, cancel := context.WithCancel(u.asks())
	defer cancel()
	form := u.installForm(1)
	a := u.start(ctx, form)
	cancel()
	if a.By != Ann.Subject() || a.End != "" {
		u.Fatalf("Start answered %+v; want a pending act of %s", a, Ann.Subject())
	}
	if b := u.start(u.asks(), form); !b.At.Equal(a.At) || b.By != a.By {
		u.Errorf("the same form returned %+v, want the record of %+v", b, a)
	}
	u.waitAct(form.ID, func(a pm.Act) bool {
		return slices.ContainsFunc(a.Stages, func(s pm.Stage) bool { return s.Name == operations.StageSubmitted }) && len(u.Queue.Submissions()) == 1
	})
	u.Queue.Finish(1, reload.Result{Status: reload.Passed})
	a = u.ended(form.ID, pm.EndPassed)
	want := []string{pm.StageAsked, operations.StageFetched, operations.StageVerified, operations.StageFits, operations.StageWritten, operations.StageSubmitted}
	var names []string
	at := a.At
	for _, s := range a.Stages {
		names = append(names, s.Name)
		if s.At.Before(at) || s.At.After(a.Ended) {
			u.Errorf("stage %s outside the order of %+v", s.Name, a)
		}
		at = s.At
	}
	if !slices.Equal(names, want) || len(u.Queue.Submissions()) != 1 {
		u.Errorf("stages %q and submissions %+v; want stages %q and one submission", names, u.Queue.Submissions(), want)
	}
	u.recorded(1)
	u.left(1, pm.Install, u.ID, pm.EndPassed, true)
	if r := u.Records()[0]; r.Detail["act"] != form.ID {
		u.Errorf("audit row %+v, want act %s", r, form.ID)
	}
}

func (u *user) refusals() {
	form := u.installForm(1)
	form.Digest = "sha256:" + actID(0)
	u.start(u.asks(), form)
	a := u.ended(form.ID, pm.EndRefused)
	if a.Cause == "" || a.Undo != "" || a.By != Ann.Subject() {
		u.Errorf("a refused install: %+v", a)
	}
	u.recorded(1)
	if records := u.Records(); len(records) != 1 || records[0].Detail["act"] != form.ID || records[0].Actor != Ann.Subject() ||
		records[0].Action != pm.Install || records[0].Detail["outcome"] != pm.EndRefused {
		u.Errorf("audit rows %+v, want one refused install of act %s by %s", records, form.ID, Ann.Subject())
	}
	u.told(pm.Install, a.Target, pm.EndRefused, false)
	if _, err := u.Start(u.asks(), u.installForm(1)); !errors.Is(err, operations.ErrUsage) {
		u.Errorf("a different request of the same id: %v, want ErrUsage", err)
	}
	u.start(u.asks(), pm.Ask{ID: actID(2), Do: pm.Enable, Rows: []string{IdentityRow}})
	if b := u.ended(actID(2), pm.EndRefused); b.Cause != wire.CauseTwoPeople {
		u.Errorf("enabling an identity row = %+v; want cause %s", b, wire.CauseTwoPeople)
	}
	u.recorded(2)
	if len(u.Queue.Submissions()) != 0 || len(u.Records()) != 2 {
		u.Errorf("refusals submitted or wrote more than one audit row each: %+v, %+v", u.Queue.Submissions(), u.Records())
	}
}

func (u *user) undo() {
	form := u.installForm(1)
	u.start(u.asks(), form)
	if a := u.ended(form.ID, pm.EndPassed); a.Undo != pm.Remove {
		u.Fatalf("installed act %+v should offer removal", a)
	}
	by := identitiesfake.Caller("default", "bob", true)
	_, _, dir := deftest.Consume(u.T, u.Root, tenants.Key)
	if err := dir.PutPlatformUser(u.Context(), tenants.PlatformUser{Subject: by.Subject(), Role: tenants.PlatformAdmin}); err != nil {
		u.Fatal(err)
	}
	ctx := identities.With(u.asks(), by)
	if _, err := u.Start(ctx, form); !errors.Is(err, operations.ErrUsage) {
		u.Errorf("same id from another person: %v; want ErrUsage", err)
	}
	u.start(ctx, pm.Ask{ID: actID(2), Undoes: form.ID})
	b := u.ended(actID(2), pm.EndPassed)
	a := u.ended(form.ID, pm.EndPassed)
	if b.Do != pm.Remove || b.By != by.Subject() || b.Undoes != a.ID || a.Undone != b.ID || a.Undo != "" || b.Undo != "" {
		u.Errorf("undo links or offer: the install %+v and its removal %+v", a, b)
	}
	u.start(u.asks(), pm.Ask{ID: actID(3), Undoes: form.ID})
	u.ended(actID(3), pm.EndRefused)
	if n := len(u.Queue.Submissions()); n != 2 {
		u.Errorf("%d submissions, want one install and one removal", n)
	}
}

func (u *user) pages() {
	for n := 1; n <= 51; n++ {
		u.start(u.asks(), pm.Ask{ID: actID(n), Do: pm.Remove, Target: "acme/missing"})
	}
	p, err := u.Acts(u.asks(), "")
	if err != nil || len(p.Acts) != 50 || p.Next == "" {
		u.Fatalf("first page: %d acts, cursor %q, %v; want 50 and a cursor", len(p.Acts), p.Next, err)
	}
	for i, a := range p.Acts {
		if a.ID != actID(51-i) {
			u.Errorf("first-page act %d: %s, want %s", i, a.ID, actID(51-i))
		}
	}
	q, err := u.Acts(u.asks(), p.Next)
	if err != nil || len(q.Acts) != 1 || q.Acts[0].ID != actID(1) || q.Next != "" {
		u.Errorf("last page = %+v, %v; want only %s and no cursor", q, err, actID(1))
	}
	if _, err := u.Act(u.asks(), actID(52)); !errors.Is(err, pm.ErrNoAct) {
		u.Errorf("unknown act: %v, want ErrNoAct", err)
	}
	u.ended(actID(51), pm.EndRefused)
}
