// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var errNone = errors.New("pager: there is no such page")

// Pager is a provider for tests, which rings nobody. It has a list of people for each policy, one for
// each step, and it goes to the next one when the test says that the time of the step is over. It has no
// clock and no schedule.
type Pager struct {
	name     string
	policies map[string][]string

	mu     sync.Mutex
	target string
	fail   error
	lost   error               // of Page, which pages all the same
	pages  map[[2]string]*rung // by tenant and incident
	beats  map[string]int      // by tenant
}

type rung struct {
	ref     string
	steps   []string
	at      int // the step
	asked   int // how often Page came
	status  oncallproviders.PageStatus
	request oncallproviders.PageRequest
}

// NewPager returns a pager and the plugin that registers it under name. With monitor it has a monitor of
// its own, and is a Heartbeater.
func NewPager(name string, monitor bool, policies map[string][]string) (*Pager, kernel.Plugin) {
	p := &Pager{name: name, policies: policies, pages: map[[2]string]*rung{}, beats: map[string]int{}}
	return p, kernel.Define(kernel.Plugin{ID: "aiops/pager-fake-" + name, Inject: []kernel.Dep{kernel.Need(oncallproviders.Key)}, Apply: func(c *kernel.Context, _ any) error {
		var x oncallproviders.Provider = pager{p, c}
		if monitor {
			x = beating{pager{p, c}}
		}
		return oncallproviders.Key.Of(c).Register(c, name, x)
	}})
}

// Fail makes each call fail with err, until Fail(nil).
func (p *Pager) Fail(err error) { p.mu.Lock(); defer p.mu.Unlock(); p.fail = err }

// Lose has Page make the page and fail with err, as one whose answer is lost, until Lose(nil).
func (p *Pager) Lose(err error) { p.mu.Lock(); defer p.mu.Unlock(); p.lost = err }

// Forget drops the page, as a clean-up of the pager does.
func (p *Pager) Forget(tenant, incident string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pages[[2]string{tenant, incident}] = nil
}

// Aim sets the heartbeat target that the pager returns.
func (p *Pager) Aim(url string) { p.mu.Lock(); defer p.mu.Unlock(); p.target = url }

// Rang returns whom the pager asked about the incident, in order.
func (p *Pager) Rang(tenant, incident string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.pages[[2]string{tenant, incident}]; r != nil {
		return slices.Clone(r.steps[:min(r.at+1, len(r.steps))])
	}
	return nil
}

// Asked returns what the pager was asked for and how often, over all calls of Page for the incident.
func (p *Pager) Asked(tenant, incident string) (oncallproviders.PageRequest, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.pages[[2]string{tenant, incident}]; r != nil {
		return r.request, r.asked
	}
	return oncallproviders.PageRequest{}, 0
}

// Beats returns how often the monitor of the tenant was beaten.
func (p *Pager) Beats(tenant string) int { p.mu.Lock(); defer p.mu.Unlock(); return p.beats[tenant] }

// Lapse says that the time of the step is over with nobody answering: the pager asks the next person,
// and after the last one nobody any more.
func (p *Pager) Lapse(tenant, incident string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.pages[[2]string{tenant, incident}]
	if r == nil || r.status.State != oncallproviders.PageOpen {
		return
	}
	r.at++
	r.status.Unanswered = r.at >= len(r.steps)
}

// Answer acknowledges the page with the pager itself.
func (p *Pager) Answer(tenant, incident, by string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.pages[[2]string{tenant, incident}]; r != nil && r.status.State == oncallproviders.PageOpen {
		r.status = oncallproviders.PageStatus{State: oncallproviders.PageAcked, By: by}
	}
}

// pager is the contribution of one activation.
type pager struct {
	p *Pager
	c *kernel.Context
}

func (x pager) do(ctx context.Context, fn func(tenant string) error) error {
	leave, ok := x.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	if x.p.fail != nil {
		return x.p.fail
	}
	return fn(h.Tenant())
}

func (x pager) WhoIsOnCall(ctx context.Context, req *oncallproviders.WhoRequest) (out *oncallproviders.OnCall, err error) {
	err = x.do(ctx, func(string) error {
		steps, ok := x.p.policies[req.Policy]
		if !ok {
			return oncallproviders.ErrUnknownPolicy
		}
		out = &oncallproviders.OnCall{}
		for _, s := range steps {
			out.Responders = append(out.Responders, oncallproviders.Responder{Subject: s, Name: s})
		}
		return nil
	})
	return out, err
}

func (x pager) Page(ctx context.Context, req *oncallproviders.PageRequest) (out *oncallproviders.PageRef, err error) {
	err = x.do(ctx, func(tenant string) error {
		steps, ok := x.p.policies[req.Policy]
		if !ok {
			return oncallproviders.ErrUnknownPolicy
		}
		at := [2]string{tenant, req.IncidentID}
		if x.p.pages[at] == nil {
			x.p.pages[at] = &rung{ref: fmt.Sprintf("%s-%d", x.p.name, len(x.p.pages)+1), steps: steps, request: *req, status: oncallproviders.PageStatus{State: oncallproviders.PageOpen}}
		}
		x.p.pages[at].asked++
		if x.p.lost != nil {
			return x.p.lost
		}
		out = &oncallproviders.PageRef{IncidentID: req.IncidentID, Ref: x.p.pages[at].ref}
		return nil
	})
	return out, err
}

// on runs fn on a page of the tenant.
func (x pager) on(ctx context.Context, ref oncallproviders.PageRef, fn func(*rung)) error {
	return x.do(ctx, func(tenant string) error {
		r, had := x.p.pages[[2]string{tenant, ref.IncidentID}]
		switch {
		case r == nil && ref.Ref == "":
			return nil
		case r == nil && had:
			return oncallproviders.ErrGone
		case r == nil || r.ref != ref.Ref && ref.Ref != "":
			return errNone
		}
		fn(r)
		return nil
	})
}

func (x pager) Ack(ctx context.Context, req *oncallproviders.PageAction) error {
	return x.on(ctx, req.Page, func(r *rung) {
		if r.status.State == oncallproviders.PageOpen {
			r.status = oncallproviders.PageStatus{State: oncallproviders.PageAcked, By: req.By}
		}
	})
}

func (x pager) Resolve(ctx context.Context, req *oncallproviders.PageAction) error {
	return x.on(ctx, req.Page, func(r *rung) { r.status = oncallproviders.PageStatus{State: oncallproviders.PageResolved} })
}

func (x pager) Status(ctx context.Context, ref *oncallproviders.PageRef) (out *oncallproviders.PageStatus, err error) {
	if ref.Ref == "" {
		return nil, errNone
	}
	err = x.on(ctx, *ref, func(r *rung) { s := r.status; out = &s })
	return out, err
}

// beating is a pager with a monitor.
type beating struct{ pager }

func (x beating) Heartbeat(ctx context.Context) (out *oncallproviders.HeartbeatTarget, err error) {
	err = x.do(ctx, func(tenant string) error {
		x.p.beats[tenant]++
		out = &oncallproviders.HeartbeatTarget{URL: x.p.target}
		return nil
	})
	return out, err
}
