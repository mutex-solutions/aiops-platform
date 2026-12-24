// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the compliance definition (07-c4-plugin-sdk.md section
// 8.1). It has two controls and four rules of a scanner that does not exist: two that are evidence
// for a control, of which one may not be shown, and one of no control. A test says what the scanner
// found with Fail and Pass, signs a decision with Sign and moves the clock with Advance. What the
// fake keeps outlives an activation. It imports the standard library, sdk/kernel, sdk/entity and
// definitions only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The rules of the scanner Scanner.
const (
	Scanner = "sample"
	Known   = "root-user"  // of the control workload-01, and its text may be shown
	Quiet   = "host-disk"  // of the control workload-02, and its text may not
	Foreign = "house-rule" // of no control
)

var catalogue = []compliance.Control{
	{ID: "workload-01", Title: "Nothing runs as root", Statement: "Each container has a user.", Why: "Root is one fault away from the node.", Fix: "Name a user.", Sources: []string{"sample 1"}},
	{ID: "workload-02", Title: "Nothing mounts the node", Statement: "No pod mounts its node.", Why: "The node has the data of others.", Fix: "Take a volume.", Sources: []string{"sample 1"}},
}

var controlOf = map[string]string{Known: "workload-01", Quiet: "workload-02"}

// Fake keeps the findings and the decisions of every tenant.
type Fake struct {
	calllog.Log

	mu        sync.Mutex
	skew      time.Duration
	n         int
	findings  map[string][]compliance.Finding
	passed    map[[2]string]map[string]bool // by tenant and rule: the resources that pass
	decisions map[string][]compliance.Decision
}

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{findings: map[string][]compliance.Finding{}, passed: map[[2]string]map[string]bool{}, decisions: map[string][]compliance.Decision{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/compliance-fake", Provides: []kernel.AnyKey{compliance.Key},
		Apply: func(c *kernel.Context, _ any) error { return compliance.Key.Provide(c, view{f, c}) }})
}

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

// Now is the clock of the fake, and Advance moves it.
func (f *Fake) Now() time.Time          { f.mu.Lock(); defer f.mu.Unlock(); return f.now() }
func (f *Fake) Advance(d time.Duration) { f.mu.Lock(); defer f.mu.Unlock(); f.skew += d }

func (f *Fake) now() time.Time { return time.Now().Add(f.skew).UTC() }

func (f *Fake) at(tenant, rule, resource string) int {
	return slices.IndexFunc(f.findings[tenant], func(x compliance.Finding) bool { return x.Rule == rule && x.Resource == resource })
}

// Fail has the scanner say that the resource fails the rule, and Pass that it passes.
func (f *Fake) Fail(tenant, rule, resource string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.passed[[2]string{tenant, rule}], resource)
	x := compliance.Finding{Cluster: "prod", Scanner: Scanner, Rule: rule, Control: controlOf[rule], Title: compliance.NoControl, Resource: resource, Severity: "medium", Open: true, Opened: f.now(), Seen: f.now()}
	for _, c := range catalogue {
		if c.ID == x.Control {
			x.Title = c.Title
		}
	}
	if rule == Known {
		x.Text = "the scanner says why"
	}
	if part := strings.SplitN(resource, "/", 3); len(part) == 3 {
		x.Entity, _ = entity.New(entity.Workload, "prod", part[0], part[1], part[2])
	}
	if i := f.at(tenant, rule, resource); i >= 0 {
		x.ID = f.findings[tenant][i].ID
		f.findings[tenant][i] = x
		return
	}
	f.n++
	x.ID = fmt.Sprintf("finding-%04d", f.n)
	f.findings[tenant] = append(f.findings[tenant], x)
}

// Pass is described at Fail.
func (f *Fake) Pass(tenant, rule, resource string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := [2]string{tenant, rule}
	if f.passed[key] == nil {
		f.passed[key] = map[string]bool{}
	}
	f.passed[key][resource] = true
	if i := f.at(tenant, rule, resource); i >= 0 {
		x := &f.findings[tenant][i]
		x.Open, x.Reason, x.Closed = false, compliance.Fixed, f.now()
	}
}

// Sign has another person sign the decision whose ticket is given, or refuse it.
func (f *Fake) Sign(tenant, ticket string, yes bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.decisions[tenant] {
		if d := &f.decisions[tenant][i]; d.Approval == ticket && d.Standing == compliance.Requested {
			d.Standing, d.Settled = compliance.Refused, f.now()
			if yes {
				d.Standing, d.SignedBy = compliance.Signed, []string{"fake#signer"}
			}
			return nil
		}
	}
	return errors.New("no decision waits for the ticket")
}

type view struct {
	f *Fake
	c *kernel.Context
}

// in runs fn for the tenant of ctx with the lock held.
func (v view) in(ctx context.Context, method string, fn func(tenant string) error) error {
	v.f.AddTenant(ctx, method)
	leave, ok := v.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return fn(h.Tenant())
}

func (v view) accepted(tenant, finding string) bool {
	return slices.ContainsFunc(v.f.decisions[tenant], func(d compliance.Decision) bool { return d.Finding == finding && d.Holds(v.f.now()) })
}

func (v view) results(tenant string) (out []compliance.Result) {
	for _, c := range catalogue {
		r := compliance.Result{Control: c, State: compliance.NotEvaluated}
		for rule, of := range controlOf {
			if of == c.ID && len(v.f.passed[[2]string{tenant, rule}]) > 0 {
				r.State = compliance.Passed
			}
		}
		for _, x := range v.f.findings[tenant] {
			switch {
			case x.Control != c.ID || !x.Open:
			case v.accepted(tenant, x.ID):
				r.Accepted++
			default:
				r.Open++
				r.State = compliance.Failed
			}
		}
		out = append(out, r)
	}
	return out
}

func (v view) score(tenant string) compliance.Score {
	s := compliance.Score{Name: compliance.NameOf(1), Version: 1}
	said := len(v.f.findings[tenant]) > 0
	for at := range v.f.passed {
		said = said || at[0] == tenant
	}
	if !said {
		return s
	}
	s.At = v.f.now()
	s.Day = s.At.Format(time.DateOnly)
	for _, r := range v.results(tenant) {
		if r.State == compliance.Passed {
			s.Passed++
		}
		if r.State != compliance.NotEvaluated {
			s.Evaluated++
		}
	}
	for _, x := range v.f.findings[tenant] {
		if x.Open && v.accepted(tenant, x.ID) {
			s.Accepted++
		}
	}
	return s
}

func (v view) Score(ctx context.Context) (s compliance.Score, err error) {
	err = v.in(ctx, "Score", func(tenant string) error { s = v.score(tenant); return nil })
	return s, err
}

func (v view) Trend(ctx context.Context, _ int) (out []compliance.Score, err error) {
	err = v.in(ctx, "Trend", func(tenant string) error {
		if s := v.score(tenant); s.Day != "" {
			out = []compliance.Score{s}
		}
		return nil
	})
	return out, err
}

func (v view) Controls(ctx context.Context) (out []compliance.Result, err error) {
	err = v.in(ctx, "Controls", func(tenant string) error { out = v.results(tenant); return nil })
	return out, err
}

func (v view) Control(ctx context.Context, id string) (r compliance.Result, err error) {
	err = v.in(ctx, "Control", func(tenant string) error {
		for _, x := range v.results(tenant) {
			if x.ID == id {
				r = x
				return nil
			}
		}
		return compliance.ErrUnknown
	})
	return r, err
}

func (v view) Findings(ctx context.Context, f compliance.Filter) (out []compliance.Finding, err error) {
	err = v.in(ctx, "Findings", func(tenant string) error {
		for _, x := range v.f.findings[tenant] {
			if len(out) < f.Page() && x.ID > f.After && (f.Control == "" || f.Control == x.Control) && (f.Cluster == "" || f.Cluster == x.Cluster) && (!f.Open || x.Open) {
				x.Accepted = v.accepted(tenant, x.ID)
				out = append(out, x)
			}
		}
		return nil
	})
	return out, err
}

func (v view) Finding(ctx context.Context, id string) (f compliance.Finding, err error) {
	err = v.in(ctx, "Finding", func(tenant string) error {
		for _, x := range v.f.findings[tenant] {
			if x.ID == id {
				f = x
				f.Accepted = v.accepted(tenant, id)
				return nil
			}
		}
		return compliance.ErrUnknown
	})
	return f, err
}

func (v view) Request(ctx context.Context, by identities.Caller, r compliance.RiskRequest) (d compliance.Decision, err error) {
	err = v.in(ctx, "Request", func(tenant string) error {
		r.Expires = r.Expires.UTC().Truncate(time.Second)
		if err := errors.Join(compliance.CheckCaller(tenant, by), r.Check(v.f.now())); err != nil {
			return err
		}
		i := slices.IndexFunc(v.f.findings[tenant], func(x compliance.Finding) bool { return x.ID == r.Finding })
		if i < 0 {
			return compliance.ErrUnknown
		}
		if !v.f.findings[tenant][i].Open {
			return fmt.Errorf("%w: the finding is closed", compliance.ErrRequest)
		}
		for _, x := range v.f.decisions[tenant] {
			if x.RiskRequest == r && x.Requester == by.Subject() && x.Standing == compliance.Requested {
				d = x
				return nil
			}
		}
		v.f.n++
		d = compliance.Decision{ID: fmt.Sprintf("decision-%04d", v.f.n), RiskRequest: r, Requester: by.Subject(), Approval: fmt.Sprintf("ticket-%d", v.f.n), Standing: compliance.Requested, Asked: v.f.now()}
		v.f.decisions[tenant] = append(v.f.decisions[tenant], d)
		return nil
	})
	return d, err
}

func (v view) Decisions(ctx context.Context, finding string) (out []compliance.Decision, err error) {
	err = v.in(ctx, "Decisions", func(tenant string) error {
		for _, d := range slices.Backward(v.f.decisions[tenant]) {
			if finding == "" || d.Finding == finding {
				out = append(out, d)
			}
		}
		return nil
	})
	return out, err
}
