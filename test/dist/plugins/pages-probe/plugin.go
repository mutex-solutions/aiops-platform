// SPDX-License-Identifier: Apache-2.0

// Package pagesprobe is the on-call provider of the test distribution: it asks the one person of its
// config, by one notification of the class page, and keeps the page in memory. It has no schedule and no
// step after the first (ADR-055 part 2: no provider ships in 0.1.0).
package pagesprobe

import (
	"context"
	"errors"
	"sync"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, Name what the provider registers under, and Policy its one policy.
const (
	ID     = "aiops-test/pages-probe"
	Name   = "probe"
	Policy = "one-person"
)

// Config is the row config.
type Config struct {
	Target  string `json:"target" default:"webhook"` // the notifier
	Address string `json:"address"`                  // of the one person
}

// person is who is on call, always.
const person = "probe#oncall"

// Plugin is the test provider.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(oncallproviders.Key), kernel.Need(notifiers.Key)},
	Registers: []kernel.AnyKey{oncallproviders.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		return oncallproviders.Key.Of(c).Register(c, Name, &probe{act: c, cfg: *cfg, sends: notifiers.Key.Of(c), pages: map[string]oncallproviders.PageStatus{}})
	},
})

type probe struct {
	act   *kernel.Context
	cfg   Config
	sends notifiers.Registry

	mu    sync.Mutex
	pages map[string]oncallproviders.PageStatus // by tenant and incident
}

var errUnknown = errors.New("pages-probe: there is no such page")

func (p *probe) enter(ctx context.Context) (tenant string, leave func(), err error) {
	leave, ok := p.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if err := ctx.Err(); err != nil {
		leave()
		return "", nil, err
	}
	return h.Tenant(), leave, nil
}

func (p *probe) WhoIsOnCall(ctx context.Context, req *oncallproviders.WhoRequest) (*oncallproviders.OnCall, error) {
	_, leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if req.Policy != Policy {
		return nil, oncallproviders.ErrUnknownPolicy
	}
	return &oncallproviders.OnCall{Responders: []oncallproviders.Responder{{Subject: person}}}, nil
}

func (p *probe) Page(ctx context.Context, req *oncallproviders.PageRequest) (*oncallproviders.PageRef, error) {
	tenant, leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if req.Policy != Policy {
		return nil, oncallproviders.ErrUnknownPolicy
	}
	// The dedupe key makes it one message, also after a restart that forgets the page.
	if _, err := p.sends.Notify(ctx, notifiers.Notification{Class: notifiers.Page, Kind: "step-1", Target: p.cfg.Target, Recipient: &notifiers.Recipient{Subject: person, Address: p.cfg.Address},
		IncidentKey: req.Key, Severity: req.Priority, DedupeKey: "page/" + req.IncidentID, Title: req.Title}); err != nil {
		return nil, err
	}
	p.set(tenant, req.IncidentID, oncallproviders.PageStatus{State: oncallproviders.PageOpen}, false)
	return &oncallproviders.PageRef{IncidentID: req.IncidentID, Ref: tenant + "/" + req.IncidentID}, nil
}

func (p *probe) set(tenant, incident string, s oncallproviders.PageStatus, over bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := tenant + " " + incident
	if was, there := p.pages[at]; !there || over && was.State != oncallproviders.PageResolved {
		p.pages[at] = s
	}
}

func (p *probe) ends(ctx context.Context, ref oncallproviders.PageRef, s oncallproviders.PageStatus) error {
	tenant, leave, err := p.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	p.mu.Lock()
	_, there := p.pages[tenant+" "+ref.IncidentID]
	p.mu.Unlock()
	switch {
	case ref.Ref == "" && !there:
		return nil
	case ref.Ref != "" && ref.Ref != tenant+"/"+ref.IncidentID:
		return errUnknown
	}
	p.set(tenant, ref.IncidentID, s, true)
	return nil
}

func (p *probe) Ack(ctx context.Context, req *oncallproviders.PageAction) error {
	return p.ends(ctx, req.Page, oncallproviders.PageStatus{State: oncallproviders.PageAcked, By: req.By})
}

func (p *probe) Resolve(ctx context.Context, req *oncallproviders.PageAction) error {
	return p.ends(ctx, req.Page, oncallproviders.PageStatus{State: oncallproviders.PageResolved})
}

func (p *probe) Status(ctx context.Context, ref *oncallproviders.PageRef) (*oncallproviders.PageStatus, error) {
	tenant, leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if ref.Ref != tenant+"/"+ref.IncidentID {
		return nil, errUnknown
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s, there := p.pages[tenant+" "+ref.IncidentID]
	if !there { // of a process before this one, which nobody acknowledged as far as this one knows
		s.State = oncallproviders.PageOpen
	}
	return &s, nil
}
