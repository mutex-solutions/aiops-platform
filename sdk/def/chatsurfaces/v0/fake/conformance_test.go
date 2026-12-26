// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/chat has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		_, ip := identitiesfake.New()
		f, p := fake.NewOnSite()
		kerneltest.Mount(root, tp, ip)
		ran := 0
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf,
			Settle: func(t *testing.T) {
				if err := f.Work(t.Context()); err != nil {
					t.Log(err)
				} else {
					ran = len(f.Taken())
				}
			},
			Waiting: func() int { return len(f.Taken()) - ran },
			Questions: func() (out []conformance.Question) {
				for _, q := range f.Questions() {
					out = append(out, conformance.Question(q))
				}
				return out
			},
			Answer: func(text string) { f.Answers(func(fake.Question) string { return text }) },
		}), root
	})
}

// pigeon is a surface on a chat service in memory, whose installations are nests, and post is a line of
// that service.
type pigeon struct {
	c *kernel.Context

	mu       sync.Mutex
	out      chatsurfaces.EnvelopeSink
	posts    []conformance.Message
	sessions map[string]chatsurfaces.Session
	links    map[string]chatsurfaces.Link
}

// letter is what the service sends: its form of an envelope, with a seal.
type letter struct {
	Seal string
	What chatsurfaces.InboundEnvelope
}

func (p *pigeon) lock() func() { p.mu.Lock(); return p.mu.Unlock }

func (p *pigeon) Serve(ctx context.Context, out chatsurfaces.EnvelopeSink) error {
	unlock := p.lock()
	p.out = out
	unlock()
	<-ctx.Done()
	return ctx.Err()
}

func (p *pigeon) enter(ctx context.Context) (func(), error) {
	leave, ok := p.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (p *pigeon) ResolveTenant(_ context.Context, in *chatsurfaces.InboundEnvelope, _ chatsurfaces.As) (string, error) {
	for _, tenant := range []string{"acme", "globex"} {
		if in.At.Installation == "nest-of-"+tenant {
			return tenant, nil
		}
	}
	return "", chatsurfaces.ErrDropped
}

func (p *pigeon) Post(ctx context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	leave, err := p.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	defer p.lock()()
	at := m.At
	if h, _ := tenants.FromContext(ctx); at.Channel == "" && m.Pillar != "incident" || strings.HasPrefix(at.Installation, "nest-of-") && at.Installation != "nest-of-"+h.Tenant() {
		return nil, chatsurfaces.ErrNoPlace
	} else if at.Channel == "" {
		at = bound(h.Tenant())
	}
	ref := chatsurfaces.MessageRef{At: at, ID: fmt.Sprint(len(p.posts) + 1)}
	p.posts = append(p.posts, conformance.Message{Ref: ref, Text: fmt.Sprint(m.Title, "\n", m.Text, "\n", m.Fields, m.Actions), Only: m.Only})
	return &ref, nil
}

func (p *pigeon) UpdateMessage(ctx context.Context, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	leave, err := p.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	defer p.lock()()
	i := slices.IndexFunc(p.posts, func(x conformance.Message) bool { return x.Ref == *ref })
	if i < 0 {
		return errors.New("no such letter")
	}
	p.posts[i].Text = fmt.Sprint(m.Title, "\n", m.Text, "\n", m.Fields, m.Actions)
	return nil
}

// bound is the place of the pillar incident.
func bound(tenant string) chatsurfaces.Place {
	return chatsurfaces.Place{Installation: "nest-of-" + tenant, Channel: "incidents"}
}

func key(ctx context.Context, at chatsurfaces.Place) string {
	h, _ := tenants.FromContext(ctx)
	return fmt.Sprint(h.Tenant(), at)
}

func (p *pigeon) Session(ctx context.Context, at chatsurfaces.Place, _ string) (*chatsurfaces.Session, error) {
	defer p.lock()()
	s := p.sessions[key(ctx, at)]
	return &s, nil
}

func (p *pigeon) SetSession(ctx context.Context, at chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	defer p.lock()()
	s := p.sessions[key(ctx, at)]
	s.Thread = chatsurfaces.Thread{State: cmp.Or(t.State, s.State), Pillar: cmp.Or(t.Pillar, s.Pillar), Subject: cmp.Or(t.Subject, s.Subject), Run: cmp.Or(t.Run, s.Run), Title: cmp.Or(t.Title, s.Title)}
	p.sessions[key(ctx, at)] = s
	return nil
}

func (p *pigeon) Record(context.Context, *chatsurfaces.Interaction) error { return nil }

// rings are the links of the pigeons.
type rings struct{ p *pigeon }

func (r rings) Link(_ context.Context, installation, person string) (*chatsurfaces.Link, error) {
	p := r.p
	defer p.lock()()
	if l, ok := p.links[installation+person]; ok {
		return &l, nil
	}
	return nil, chatsurfaces.ErrNotLinked
}

func (r rings) SetLink(_ context.Context, installation, person string, l chatsurfaces.Link) error {
	p := r.p
	defer p.lock()()
	if held, ok := p.links[installation+person]; ok && held.Verified && !l.Verified {
		return chatsurfaces.ErrLinked
	}
	for at, held := range p.links {
		if at == installation+person || !strings.HasPrefix(at, installation) || held.Issuer != l.Issuer || held.Subject != l.Subject {
			continue
		}
		if held.Verified || !l.Verified {
			return chatsurfaces.ErrLinked
		}
		delete(p.links, at)
	}
	p.links[installation+person] = l
	return nil
}

func (rings) Mail(context.Context, string, string) (string, error) { return "", nil }

func (rings) Holds(_ context.Context, installation, group string) (bool, error) {
	return group == "loft-of-"+installation, nil
}

// brings takes a letter of the service.
func (p *pigeon) brings(ctx context.Context, raw []byte) conformance.Ack {
	var l letter
	if err := json.Unmarshal(raw, &l); err != nil || l.Seal != "of the pigeons" {
		return conformance.Ack{}
	}
	var out chatsurfaces.EnvelopeSink
	for out == nil { // it serves soon
		unlock := p.lock()
		out = p.out
		unlock()
		time.Sleep(time.Millisecond)
	}
	err := out.Send(ctx, &l.What)
	return conformance.Ack{OK: err == nil || errors.Is(err, chatsurfaces.ErrDropped), NoRetry: errors.Is(err, chatsurfaces.ErrDropped)}
}

// A surface with a command passes the obligations half under the fake.
func TestObligations(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		p := &pigeon{sessions: map[string]chatsurfaces.Session{}, links: map[string]chatsurfaces.Link{}}
		f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/pigeon", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey)},
			Apply: func(c *kernel.Context, _ any) error {
				p.c = c
				return errors.Join(chatsurfaces.Key.Of(c).Register(c, "pigeon", chatsurfaces.Options{Links: rings{p}, LinksTo: "rings"}, p),
					chatsurfaces.CommandsKey.Of(c).Register(c, chatsurfaces.Command{Verb: "coo", Summary: "Coo.", Run: func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
						leave, err := p.enter(ctx)
						if err != nil {
							return nil, err
						}
						defer leave()
						return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Text: "coo " + inv.Text}}, nil
					}}))
			}}), nil)
		return conformance.Contribution(f, conformance.Far{
			At: func(tenant, thread string) chatsurfaces.Place {
				return chatsurfaces.Place{Installation: "nest-of-" + tenant, Channel: "roof", Thread: thread}
			},
			Bound: bound,
			Deliver: func(t *testing.T, in chatsurfaces.InboundEnvelope, forged bool) conformance.Ack {
				l := letter{Seal: "of the pigeons", What: in}
				if forged {
					l.Seal = "of a hawk"
				}
				raw, err := json.Marshal(l)
				if err != nil {
					t.Fatal(err)
				}
				return p.brings(t.Context(), raw)
			},
			Messages: func() []conformance.Message { defer p.lock()(); return slices.Clone(p.posts) },
		}), root
	})
}

// The fake alone: who the people are is what a test says.
func TestAlone(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	pig := &pigeon{sessions: map[string]chatsurfaces.Session{}, links: map[string]chatsurfaces.Link{}}
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/pigeon", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			pig.c = c
			return chatsurfaces.Key.Of(c).Register(c, "pigeon", chatsurfaces.Options{}, pig)
		}}))
	f.Know("p-1", identitiesfake.Caller("acme", "alice", true), tenants.ChatAsk)
	f.Answers(func(q fake.Question) string { return "to " + q.Text })
	ctx := tenantsfake.As(t.Context(), "acme")
	for i, who := range []string{"p-1", "p-2"} {
		if err := f.Take(ctx, "pigeon", chatsurfaces.InboundEnvelope{Key: fmt.Sprint(i), Kind: chatsurfaces.Question, At: chatsurfaces.Place{Installation: "n", Channel: "c"}, Person: chatsurfaces.Person{ID: who}, Text: "why?"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Work(ctx); err != nil {
		t.Fatal(err)
	}
	if q := f.Questions(); len(q) != 1 || q[0].Actor != "fake#alice" || q[0].Text != "why?" {
		t.Errorf("the questions are %+v, want the one of alice", q)
	}
	if len(pig.posts) != 2 || pig.posts[1].Only == nil {
		t.Errorf("the messages are %+v, want the answer and a refusal", pig.posts)
	}
	if got := f.Inventory(); !slices.Equal(got, []string{"pigeon"}) {
		t.Errorf("Inventory = %v", got)
	}
	if err := f.Drive(ctx); err != nil {
		t.Error(err)
	}
}
