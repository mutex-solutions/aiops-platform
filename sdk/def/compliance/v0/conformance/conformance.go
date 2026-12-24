// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the compliance definition (07-c4-plugin-sdk.md section 8.2):
// the score counts the controls that something gave evidence for, a text of a scanner is shown for a
// known rule alone, and a risk that one person asked for and another signed leaves the score until
// it expires. The package imports the standard library, sdk/kernel, definitions and the fakes of
// identities and tenants only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is what stands around the provider under test: a scanner, a person who signs, and the clock.
// When a function of it returns, the provider has taken in what it did.
type Site struct {
	// Fail has the scanner say that a resource, "<namespace>/<kind>/<name>", fails the rule, and
	// Pass that it passes. What it said of other resources stands.
	Fail, Pass func(tenant, rule, resource string)
	// Sign has another person than the requester sign the ticket of a decision, or refuse it.
	Sign    func(tenant, ticket string, yes bool) error
	Advance func(time.Duration)
	Now     func() time.Time
	// Known is a rule of a control whose text may be shown, Quiet one of another control whose text
	// may not, and Foreign one of no control.
	Known, Quiet, Foreign string
}

// Mount mounts the implementation under test on a root of its own and returns its fiber, its site
// and the root. Run calls it once per case.
type Mount func(t *testing.T) (*kernel.Fiber, Site, *kernel.Root)

type env struct {
	*testing.T
	Site
	c     compliance.Compliance
	fiber *kernel.Fiber
	root  *kernel.Root
}

const web, db = "shop/Deployment/web", "shop/StatefulSet/db"

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "compliance", "obligations", "guard")
	for name, run := range map[string]func(e *env){"score": score, "shown": shown, "pages": pages, "risk": risk, "tenants": twoTenants, "refusals": refusals} {
		rec.Run(t, name, func(t *testing.T) {
			f, s, root := mount(t)
			if err := root.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			deftest.Active(t, f)
			_, _, c := deftest.Consume(t, root, compliance.Key)
			run(&env{T: t, Site: s, c: c, fiber: f, root: root})
		})
	}
}

func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.Context(), tenant) }

func ann(tenant string) identities.Caller { return identitiesfake.Caller(tenant, "ann", true) }

// counts fails unless the score of the tenant is passed of evaluated, with accepted beside it.
func (e *env) counts(when, tenant string, passed, evaluated, accepted int) compliance.Score {
	e.Helper()
	s, err := e.c.Score(e.as(tenant))
	if err != nil || s.Passed != passed || s.Evaluated != evaluated || s.Accepted != accepted || s.Name != compliance.NameOf(s.Version) || s.Version < 1 {
		e.Fatalf("compliance: %s the score is %+v, %v; want %d of %d, %d accepted, by the name of the catalogue", when, s, err, passed, evaluated, accepted)
	}
	return s
}

func (e *env) find(tenant string, f compliance.Filter) []compliance.Finding {
	e.Helper()
	out, err := e.c.Findings(e.as(tenant), f)
	if err != nil {
		e.Fatalf("compliance: Findings(%+v): %v", f, err)
	}
	return out
}

func score(e *env) {
	if s := e.counts("with no scanner", "acme", 0, 0, 0); !s.At.IsZero() {
		e.Errorf("compliance/score: a score that nobody counted has the time %s", s.At)
	}
	e.Fail("acme", e.Known, web)
	e.counts("with one resource that fails", "acme", 0, 1, 0)
	e.Pass("acme", e.Known, db)
	e.counts("with one that fails and one that passes", "acme", 0, 1, 0)
	control := e.find("acme", compliance.Filter{})[0].Control
	r, err := e.c.Control(e.as("acme"), control)
	if err != nil || r.State != compliance.Failed || r.Open != 1 || r.ID != control || r.Title == "" || len(r.Sources) == 0 {
		e.Errorf("compliance/score: the control is %+v, %v; want it failed by one finding", r, err)
	}
	e.Fail("acme", e.Foreign, web)
	e.counts("with a rule of no control", "acme", 0, 1, 0)
	e.Pass("acme", e.Known, web)
	e.counts("once each passes", "acme", 1, 1, 0)
	f := e.find("acme", compliance.Filter{Control: control})
	if len(f) != 1 || f[0].Open || f[0].Reason != compliance.Fixed || f[0].Closed.IsZero() {
		e.Errorf("compliance/score: the finding is %+v; want it closed as fixed", f)
	}
	all, err := e.c.Controls(e.as("acme"))
	if err != nil || !slices.IsSortedFunc(all, func(a, b compliance.Result) int { return strings.Compare(a.ID, b.ID) }) || !slices.ContainsFunc(all, func(r compliance.Result) bool { return r.State == compliance.NotEvaluated }) {
		e.Errorf("compliance/score: the controls are %+v, %v; want them sorted, with those that nothing evaluates", all, err)
	}
	if days, err := e.c.Trend(e.as("acme"), 7); err != nil || len(days) != 1 || days[0].Passed != 1 || days[0].Day == "" {
		e.Errorf("compliance/score: the trend is %+v, %v; want the day", days, err)
	}
}

func shown(e *env) {
	for _, rule := range []string{e.Known, e.Quiet, e.Foreign} {
		e.Fail("acme", rule, web)
	}
	seen := 0
	for _, f := range e.find("acme", compliance.Filter{}) {
		one, err := e.c.Finding(e.as("acme"), f.ID)
		if err != nil || one != f {
			e.Errorf("compliance/shown: Finding gives %+v, %v, and Findings %+v", one, err, f)
		}
		seen++
		control := compliance.Result{}
		if f.Control != "" {
			if control, err = e.c.Control(e.as("acme"), f.Control); err != nil {
				e.Error(err)
			}
		}
		switch f.Rule {
		case e.Known:
			if f.Text == "" || f.Title != control.Title {
				e.Errorf("compliance/shown: a finding of a known rule is %+v; want its text under the title %q", f, control.Title)
			}
		case e.Quiet:
			if f.Text != "" || f.Title != control.Title || f.Title == "" {
				e.Errorf("compliance/shown: a finding whose text may not be shown is %+v; want the title %q alone", f, control.Title)
			}
		case e.Foreign:
			if f.Text != "" || f.Control != "" || f.Title != compliance.NoControl {
				e.Errorf("compliance/shown: a finding of an unknown rule is %+v; want %q alone", f, compliance.NoControl)
			}
		}
	}
	if seen != 3 {
		e.Errorf("compliance/shown: %d findings are there, want 3", seen)
	}
}

func pages(e *env) {
	for _, name := range []string{"a", "b", "c"} {
		e.Fail("acme", e.Known, "shop/Deployment/"+name)
	}
	e.Fail("acme", e.Quiet, web)
	e.Pass("acme", e.Known, "shop/Deployment/b")
	var ids []string
	for f := (compliance.Filter{Limit: 3}); ; f.After = ids[len(ids)-1] {
		got := e.find("acme", f)
		for _, x := range got {
			ids = append(ids, x.ID)
		}
		if len(got) < 3 {
			break
		}
	}
	if len(ids) != 4 || !slices.IsSorted(ids) || len(slices.Compact(slices.Clone(ids))) != 4 {
		e.Errorf("compliance/pages: the pages hold %v; want four findings, each once and in order", ids)
	}
	first := e.find("acme", compliance.Filter{Limit: 1})[0]
	for want, f := range map[int]compliance.Filter{3: {Open: true}, 0: {Cluster: "nowhere"}} {
		if got := e.find("acme", f); len(got) != want {
			e.Errorf("compliance/pages: %+v names %d findings, want %d", f, len(got), want)
		}
	}
	if got := e.find("acme", compliance.Filter{Cluster: first.Cluster}); len(got) != 4 {
		e.Errorf("compliance/pages: the cluster has %d findings, want 4", len(got))
	}
}

func risk(e *env) {
	acme := e.as("acme")
	e.Fail("acme", e.Known, web)
	f := e.find("acme", compliance.Filter{})[0]
	q := compliance.RiskRequest{Finding: f.ID, Risk: compliance.Accept, Reason: "it goes next week", Expires: e.Now().Add(48 * time.Hour)}
	d, err := e.c.Request(acme, ann("acme"), q)
	if err != nil || d.Standing != compliance.Requested || d.Requester != ann("acme").Subject() || d.Approval == "" {
		e.Fatalf("compliance/risk: Request: %+v, %v", d, err)
	}
	if again, err := e.c.Request(acme, ann("acme"), q); err != nil || again.ID != d.ID {
		e.Errorf("compliance/risk: the same request is %+v, %v; want the decision %s", again, err, d.ID)
	}
	e.counts("while nobody signed", "acme", 0, 1, 0)
	if err := e.Sign("acme", d.Approval, true); err != nil {
		e.Fatal(err)
	}
	e.counts("with the risk accepted", "acme", 0, 0, 1)
	if got, err := e.c.Finding(acme, f.ID); err != nil || !got.Accepted || !got.Open {
		e.Errorf("compliance/risk: the finding is %+v, %v; want it open and accepted", got, err)
	}
	list, err := e.c.Decisions(acme, f.ID)
	if err != nil || len(list) != 1 || list[0].Standing != compliance.Signed || len(list[0].SignedBy) == 0 || slices.Contains(list[0].SignedBy, d.Requester) || list[0].Settled.IsZero() {
		e.Errorf("compliance/risk: the decisions are %+v, %v; want one that another person signed", list, err)
	}
	e.Advance(49 * time.Hour)
	e.Fail("acme", e.Known, web) // the scanner goes on
	e.counts("once the decision expired", "acme", 0, 1, 0)
	for _, x := range []struct {
		risk compliance.Risk
		yes  bool
		want compliance.Standing
	}{{compliance.Accept, false, compliance.Refused}, {compliance.Mitigate, true, compliance.Signed}} {
		d, err := e.c.Request(acme, ann("acme"), compliance.RiskRequest{Finding: f.ID, Risk: x.risk, Reason: "for a while", Expires: e.Now().Add(time.Hour)})
		if err != nil {
			e.Fatal(err)
		}
		if err := e.Sign("acme", d.Approval, x.yes); err != nil {
			e.Fatal(err)
		}
		e.counts("after a decision that accepts nothing", "acme", 0, 1, 0)
		if list, err := e.c.Decisions(acme, ""); err != nil || len(list) == 0 || list[0].ID != d.ID || list[0].Standing != x.want {
			e.Errorf("compliance/risk: the newest decision is %+v, %v; want %s as %s", list, err, d.ID, x.want)
		}
	}
}

func twoTenants(e *env) {
	e.Fail("acme", e.Known, web)
	f := e.find("acme", compliance.Filter{})[0]
	e.counts("of another tenant", "globex", 0, 0, 0)
	if got := e.find("globex", compliance.Filter{}); len(got) != 0 {
		e.Errorf("compliance/tenants: another tenant sees %+v", got)
	}
	if _, err := e.c.Finding(e.as("globex"), f.ID); !errors.Is(err, compliance.ErrUnknown) {
		e.Errorf("compliance/tenants: the finding of another tenant: %v, want ErrUnknown", err)
	}
	q := compliance.RiskRequest{Finding: f.ID, Risk: compliance.Accept, Reason: "mine now", Expires: e.Now().Add(time.Hour)}
	if _, err := e.c.Request(e.as("globex"), ann("globex"), q); !errors.Is(err, compliance.ErrUnknown) {
		e.Errorf("compliance/tenants: a decision on the finding of another tenant: %v, want ErrUnknown", err)
	}
}

func refusals(e *env) {
	acme := e.as("acme")
	e.Fail("acme", e.Known, web)
	f := e.find("acme", compliance.Filter{})[0]
	q := compliance.RiskRequest{Finding: f.ID, Risk: compliance.Accept, Reason: "it goes next week", Expires: e.Now().Add(time.Hour)}
	for what, by := range map[string]identities.Caller{"nobody": {}, "a caller of another tenant": ann("globex"), "a caller who is not verified": identitiesfake.Caller("acme", "ann", false)} {
		if _, err := e.c.Request(acme, by, q); !errors.Is(err, compliance.ErrCaller) {
			e.Errorf("compliance/refusals: a request of %s: %v, want ErrCaller", what, err)
		}
	}
	over := q
	over.Expires = e.Now().Add(-time.Hour)
	if _, err := e.c.Request(acme, ann("acme"), over); !errors.Is(err, compliance.ErrRequest) {
		e.Errorf("compliance/refusals: a request that is over: %v, want ErrRequest", err)
	}
	if _, err := e.c.Control(acme, "workload-99"); !errors.Is(err, compliance.ErrUnknown) {
		e.Errorf("compliance/refusals: a control that is not there: %v, want ErrUnknown", err)
	}
	e.Pass("acme", e.Known, web)
	if _, err := e.c.Request(acme, ann("acme"), q); !errors.Is(err, compliance.ErrRequest) {
		e.Errorf("compliance/refusals: a decision on a closed finding: %v, want ErrRequest", err)
	}
	each := func(ctx context.Context, want error, when string) {
		e.Helper()
		calls := map[string]func() error{
			"Score":     func() error { _, err := e.c.Score(ctx); return err },
			"Trend":     func() error { _, err := e.c.Trend(ctx, 1); return err },
			"Controls":  func() error { _, err := e.c.Controls(ctx); return err },
			"Control":   func() error { _, err := e.c.Control(ctx, "workload-01"); return err },
			"Findings":  func() error { _, err := e.c.Findings(ctx, compliance.Filter{}); return err },
			"Finding":   func() error { _, err := e.c.Finding(ctx, f.ID); return err },
			"Request":   func() error { _, err := e.c.Request(ctx, ann("acme"), q); return err },
			"Decisions": func() error { _, err := e.c.Decisions(ctx, ""); return err },
		}
		for name, call := range calls {
			if err := call(); !errors.Is(err, want) {
				e.Errorf("compliance/refusals: %s %s: %v, want %v", name, when, err, want)
			}
		}
	}
	each(e.Context(), tenants.ErrNoTenant, "with no handle")
	deftest.Dispose(e.T, e.root, e.fiber)
	each(acme, kernel.ErrInactive, "after the provider was disposed")
}
