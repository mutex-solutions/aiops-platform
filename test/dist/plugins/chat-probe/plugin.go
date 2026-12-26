// SPDX-License-Identifier: Apache-2.0

// Package chatprobe is the test-distribution contribution to chatSurfaces and chatCommands: a surface that
// receives nothing and keeps what it is given in memory, and the command probe, which says its text again.
package chatprobe

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, Name the name of the surface and Verb that of the command.
const (
	ID   = "aiops-test/chat-probe"
	Name = "probe"
	Verb = "probe"
)

// Config is the row config, which has none.
type Config struct{}

// Plugin is the test plugin.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey)},
	Registers: []kernel.AnyKey{chatsurfaces.Key, chatsurfaces.CommandsKey},
	Apply: func(c *kernel.Context, _ *Config) error {
		p := &probe{c: c, threads: map[string]chatsurfaces.Thread{}}
		return errors.Join(chatsurfaces.Key.Of(c).Register(c, Name, chatsurfaces.Options{}, p),
			chatsurfaces.CommandsKey.Of(c).Register(c, chatsurfaces.Command{Verb: Verb, Args: "<text>", Summary: "Say the text again.", Run: p.run}))
	},
})

type probe struct {
	c *kernel.Context

	mu      sync.Mutex
	posts   int
	threads map[string]chatsurfaces.Thread
}

// enter takes the lease of a call and the lock.
func (p *probe) enter(ctx context.Context) (func(), error) {
	leave, ok := p.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	p.mu.Lock()
	return func() { p.mu.Unlock(); leave() }, nil
}

func (*probe) Serve(ctx context.Context, _ chatsurfaces.EnvelopeSink) error {
	<-ctx.Done()
	return ctx.Err()
}

func (*probe) ResolveTenant(context.Context, *chatsurfaces.InboundEnvelope, chatsurfaces.As) (string, error) {
	return "", chatsurfaces.ErrDropped
}

func (p *probe) Post(ctx context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	p.posts++
	return &chatsurfaces.MessageRef{At: m.At, ID: fmt.Sprint("m-", p.posts)}, nil
}

func (p *probe) UpdateMessage(ctx context.Context, _ *chatsurfaces.MessageRef, _ *chatsurfaces.OutboundMessage) error {
	leave, err := p.enter(ctx)
	if err == nil {
		leave()
	}
	return err
}

func key(ctx context.Context, at chatsurfaces.Place) string {
	h, _ := tenants.FromContext(ctx)
	return fmt.Sprintf("%s %q", h.Tenant(), at)
}

func (p *probe) Session(ctx context.Context, at chatsurfaces.Place, _ string) (*chatsurfaces.Session, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return &chatsurfaces.Session{Thread: p.threads[key(ctx, at)]}, nil
}

func (p *probe) SetSession(ctx context.Context, at chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	leave, err := p.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	was := p.threads[key(ctx, at)]
	p.threads[key(ctx, at)] = chatsurfaces.Thread{State: cmp.Or(t.State, was.State), Pillar: cmp.Or(t.Pillar, was.Pillar), Subject: cmp.Or(t.Subject, was.Subject), Run: cmp.Or(t.Run, was.Run), Title: cmp.Or(t.Title, was.Title)}
	return nil
}

func (*probe) Record(ctx context.Context, _ *chatsurfaces.Interaction) error { return ctx.Err() }

func (p *probe) run(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Text: "probe: " + inv.Text}}, nil
}
