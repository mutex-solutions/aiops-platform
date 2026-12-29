// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Question is one that reached the agent of a pillar.
type Question struct{ Tenant, Pillar, Subject, Actor, Text string }

// Site is what stands around a dispatcher under test.
type Site struct {
	// Tenants is the fake of tenants that the root holds, which the dispatcher asks. The identities of the
	// root are the fake too, and its pii knows the identifiers of the fake of pii.
	Tenants *tenantsfake.Fake
	// Settle runs what waits, and what waits after that, until nothing is due. It returns once each has
	// ended or failed.
	Settle func(t *testing.T)
	// Waiting returns how many envelopes are kept and have not run.
	Waiting func() int
	// Questions returns what reached the agents, in order.
	Questions func() []Question
	// Answer sets what every agent answers from now on.
	Answer func(text string)
}

// Dispatcher names the fiber of a dispatcher under test, which provides both keys: Run runs the guard half
// on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// The people of the guard half, by their id in the chat service. Each has an account under that name but
// for the stranger, whom nobody knows.
const (
	alice    = "alice"    // verified, an operator and an approver
	bob      = "bob"      // the same, and not verified
	victor   = "victor"   // verified, who may look and no more
	olga     = "olga"     // an operator in globex and nobody in acme
	stranger = "stranger" // with no link
)

func subject(person string) string {
	return identities.Claim{Issuer: identitiesfake.Issuer, Subject: person}.PlatformSubject()
}

// guard waits for the dispatcher, reads the registries, and gives the site its people: a verifier that
// knows the sender of an envelope by Registry.Sender alone, as the row of a surface's links does.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.s.fiber, "the dispatcher")
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/probe", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(chatsurfaces.CommandsKey)},
		Apply: func(c *kernel.Context, _ any) error {
			e.reg, e.cmds = chatsurfaces.Key.Of(c), chatsurfaces.CommandsKey.Of(c)
			return nil
		}}))
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/people", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return identities.Key.Of(c).Register(c, "people", people{chatsurfaces.Key.Of(c)})
		}}))
	for _, p := range []string{alice, bob} {
		e.s.site.Tenants.Bind("acme", subject(p), tenants.Operator)
		e.s.site.Tenants.Bind("acme", subject(p), tenants.Approver)
	}
	e.s.site.Tenants.Bind("acme", subject(victor), tenants.Viewer)
	e.s.site.Tenants.Bind("globex", subject(olga), tenants.Operator)
	e.s.site.Tenants.Bind("globex", subject(alice), tenants.Operator)
}

type people struct{ chat chatsurfaces.Registry }

func (p people) Mine(ctx context.Context, _ *http.Request) bool {
	_, ok := p.chat.Sender(ctx)
	return ok
}

func (p people) Verify(ctx context.Context, _ *http.Request) (identities.Claim, error) {
	s, _ := p.chat.Sender(ctx)
	h, _ := tenants.FromContext(ctx)
	switch s.Person.ID {
	case stranger:
		return identities.Claim{}, identities.ErrNotMine
	case olga:
		return identities.Claim{Tenant: "globex", Issuer: identitiesfake.Issuer, Subject: olga, Verified: true}, nil
	}
	return identities.Claim{Tenant: h.Tenant(), Issuer: identitiesfake.Issuer, Subject: s.Person.ID, Verified: s.Person.ID != bob}, nil
}

// room is a chat service with its surface. Its installations are "of-<tenant>".
type room struct {
	// do runs before each Post, on when it resolves a tenant, and starts in place of the wait of Serve.
	do     func(context.Context) error
	on     func(context.Context, *chatsurfaces.InboundEnvelope, chatsurfaces.As) (string, error)
	starts func(context.Context) error
	links  string // the row that has its links

	mu       sync.Mutex
	out      chatsurfaces.EnvelopeSink
	posts    []posted
	threads  map[string]*chatsurfaces.Session
	states   []chatsurfaces.Thread // each SetSession
	records  []record
	linked   map[string]chatsurfaces.Link
	serving  chan struct{}
	finished chan struct{}
}

type posted struct {
	tenant string
	ref    chatsurfaces.MessageRef
	m      chatsurfaces.OutboundMessage
	update bool
}

type record struct {
	tenant string
	chatsurfaces.Interaction
}

func (r *room) lock() func() { r.mu.Lock(); return r.mu.Unlock }

func (r *room) Serve(ctx context.Context, out chatsurfaces.EnvelopeSink) error {
	unlock := r.lock()
	r.out = out
	unlock()
	close(r.serving)
	defer close(r.finished)
	if r.starts != nil {
		return r.starts(ctx)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (r *room) ResolveTenant(ctx context.Context, in *chatsurfaces.InboundEnvelope, as chatsurfaces.As) (string, error) {
	if r.on != nil {
		return r.on(ctx, in, as)
	}
	tenant, ok := strings.CutPrefix(in.At.Installation, "of-")
	if !ok {
		return "", chatsurfaces.ErrDropped
	}
	return tenant, nil
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

func (r *room) Post(ctx context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	if r.do != nil {
		if err := r.do(ctx); err != nil {
			return nil, err
		}
	}
	defer r.lock()()
	ref := chatsurfaces.MessageRef{At: m.At, ID: fmt.Sprint("m-", len(r.posts)+1)}
	r.posts = append(r.posts, posted{tenantOf(ctx), ref, *m, false})
	return &ref, nil
}

func (r *room) UpdateMessage(ctx context.Context, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	defer r.lock()()
	r.posts = append(r.posts, posted{tenantOf(ctx), *ref, *m, true})
	return nil
}

func (r *room) thread(ctx context.Context, at chatsurfaces.Place) *chatsurfaces.Session {
	key := fmt.Sprint(tenantOf(ctx), at)
	if r.threads[key] == nil {
		r.threads[key] = &chatsurfaces.Session{Installation: "incident"}
	}
	return r.threads[key]
}

func (r *room) Session(ctx context.Context, at chatsurfaces.Place, _ string) (*chatsurfaces.Session, error) {
	defer r.lock()()
	s := *r.thread(ctx, at)
	return &s, nil
}

func (r *room) SetSession(ctx context.Context, at chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	defer r.lock()()
	r.states = append(r.states, t)
	s := r.thread(ctx, at)
	for _, f := range []struct{ to, from *string }{{&s.Pillar, &t.Pillar}, {&s.Subject, &t.Subject}, {&s.Run, &t.Run}, {&s.Title, &t.Title}, {(*string)(&s.State), (*string)(&t.State)}} {
		if *f.from != "" {
			*f.to = *f.from
		}
	}
	return nil
}

func (r *room) Record(ctx context.Context, i *chatsurfaces.Interaction) error {
	defer r.lock()()
	r.records = slices.DeleteFunc(r.records, func(o record) bool { return o.tenant == tenantOf(ctx) && o.Key == i.Key })
	r.records = append(r.records, record{tenantOf(ctx), *i})
	return nil
}

// ties are the links of a room.
type ties struct{ r *room }

func (l ties) Link(_ context.Context, installation, person string) (*chatsurfaces.Link, error) {
	defer l.r.lock()()
	if l, ok := l.r.linked[installation+"/"+person]; ok {
		return &l, nil
	}
	return nil, chatsurfaces.ErrNotLinked
}

func (l ties) SetLink(_ context.Context, installation, person string, v chatsurfaces.Link) error {
	defer l.r.lock()()
	if held, ok := l.r.linked[installation+"/"+person]; ok && held.Verified && !v.Verified {
		return chatsurfaces.ErrLinked
	}
	for at, held := range l.r.linked {
		if at == installation+"/"+person || !strings.HasPrefix(at, installation+"/") || held.Issuer != v.Issuer || held.Subject != v.Subject {
			continue
		}
		if held.Verified || !v.Verified {
			return chatsurfaces.ErrLinked
		}
		delete(l.r.linked, at)
	}
	l.r.linked[installation+"/"+person] = v
	return nil
}

func (ties) Mail(context.Context, string, string) (string, error) { return "alice@example.com", nil }

func (ties) Holds(_ context.Context, installation, group string) (bool, error) {
	return installation == "of-acme" && group == "home", nil
}

// files is the plugin of the surface r under name.
func (r *room) files(name string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/surface-" + name, Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			unlock := r.lock()
			r.serving, r.finished = make(chan struct{}), make(chan struct{})
			if r.threads == nil {
				r.threads, r.linked = map[string]*chatsurfaces.Session{}, map[string]chatsurfaces.Link{}
			}
			unlock()
			var o chatsurfaces.Options
			if r.links != "" {
				o = chatsurfaces.Options{Links: ties{r}, LinksTo: r.links}
			}
			return chatsurfaces.Key.Of(c).Register(c, name, o, r)
		}})
}

// opens mounts r as the surface name and waits until it receives.
func (e *env) opens(name string, r *room) (*kernel.Fiber, *room) {
	e.t.Helper()
	f := e.mount(r.files(name))
	select {
	case <-r.serving:
	case <-time.After(10 * time.Second):
		e.fail("nobody has the surface %q serve", name)
	}
	return f, r
}

// adds mounts a command, and counts its runs.
func (e *env) adds(x chatsurfaces.Command) (*kernel.Fiber, *atomic.Int32) {
	e.t.Helper()
	runs, run := &atomic.Int32{}, x.Run
	if x.Summary == "" {
		x.Summary = "a command of the suite"
	}
	x.Run = func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
		runs.Add(1)
		if run == nil {
			return nil, nil
		}
		return run(ctx, inv)
	}
	return e.mount(registers(x)), runs
}

func registers(x chatsurfaces.Command) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/command-" + x.Verb, Inject: []kernel.Dep{kernel.Need(chatsurfaces.CommandsKey)},
		Apply: func(c *kernel.Context, _ any) error { return chatsurfaces.CommandsKey.Of(c).Register(c, x) }})
}

func at(tenant, thread string) chatsurfaces.Place {
	return chatsurfaces.Place{Installation: "of-" + tenant, Channel: "c-1", Thread: thread}
}

func asks(person, key, text string) *chatsurfaces.InboundEnvelope {
	return &chatsurfaces.InboundEnvelope{Key: key, Kind: chatsurfaces.Question, At: at("acme", "t-1"), Person: chatsurfaces.Person{ID: person}, Text: text}
}

func clicks(person, key, verb, ref string) *chatsurfaces.InboundEnvelope {
	return &chatsurfaces.InboundEnvelope{Key: key, Kind: chatsurfaces.Click, At: at("acme", "t-1"), Person: chatsurfaces.Person{ID: person}, Verb: verb, Ref: ref}
}

// sends fails the case unless each envelope is taken.
func (e *env) sends(r *room, in ...*chatsurfaces.InboundEnvelope) {
	e.t.Helper()
	for _, in := range in {
		if err := r.out.Send(e.t.Context(), in); err != nil {
			e.fail("Send of %q = %v", in.Key, err)
		}
	}
}

// settles runs what waits.
func (e *env) settles() { e.t.Helper(); e.s.site.Settle(e.t) }

// questions fails the case unless want questions reached an agent.
func (e *env) questions(want int) []Question {
	e.t.Helper()
	got := e.s.site.Questions()
	if len(got) != want {
		e.fail("%d questions reached an agent, want %d: %+v", len(got), want, got)
	}
	return got
}

// said returns what was posted, and fails the case unless there are want messages.
func (e *env) said(r *room, want int) []posted {
	e.t.Helper()
	defer r.lock()()
	if len(r.posts) != want {
		e.fail("the surface posted %d messages, want %d: %+v", len(r.posts), want, r.posts)
	}
	return slices.Clone(r.posts)
}

// line fails the case unless the surface keeps one line under key, and returns it.
func (e *env) line(r *room, key string) record {
	e.t.Helper()
	defer r.lock()()
	i := slices.IndexFunc(r.records, func(x record) bool { return x.Key == key })
	if i < 0 {
		e.fail("the surface has no line on %q: %+v", key, r.records)
	}
	return r.records[i]
}

// refuses fails the case unless in reaches nobody, and the person alone is told.
func (e *env) refuses(r *room, in *chatsurfaces.InboundEnvelope) {
	e.t.Helper()
	unlock := r.lock()
	before := len(r.posts)
	unlock()
	e.sends(r, in)
	e.settles()
	if m := e.said(r, before+1)[before].m; !slices.Equal(m.Only, []string{in.Person.ID}) || m.Text == "" {
		e.fail("%s is refused with %+v; want a word that this person alone sees", in.Person.ID, m)
	}
	if got := e.line(r, in.Key); got.Outcome != chatsurfaces.Refused {
		e.fail("the line on %q is %+v; want it refused", in.Key, got)
	}
}

// guarded are the cases of the guard that every dispatcher keeps around a contribution.
func guarded() (out []check) {
	for _, c := range deftest.GuardCases {
		out = append(out, check{"chatsurfaces/guard-" + c.Name, func(e *env) {
			names := []string{"a", "b"}
			var calls atomic.Int32
			c.Run(deftest.Guarded{Fail: e.fail, Mount: func(do func(context.Context) error) *kernel.Fiber {
				f, _ := e.opens(names[0], &room{do: do})
				names = names[1:]
				return f
			}, Call: func(ctx context.Context, tenant string, second bool) error {
				_, err := e.reg.Post(tenantsfake.As(ctx, tenant), map[bool]string{false: "a", true: "b"}[second], message(at(tenant, ""), fmt.Sprint("m", calls.Add(1))))
				return err
			}}, e.t.Context())
		}})
	}
	return out
}

var guards = append(guarded(), []check{
	{"chatsurfaces/guard-register", func(e *env) {
		f, _ := e.opens("a", &room{})
		if labels, _ := f.Effects(e.t.Context()); !slices.Contains(labels, chatsurfaces.Label("a")) {
			e.fail("the registration is no effect of its fiber: %v", labels)
		}
		x, _ := e.adds(chatsurfaces.Command{Verb: "status"})
		if labels, _ := x.Effects(e.t.Context()); !slices.Contains(labels, chatsurfaces.CommandLabel("status")) {
			e.fail("the registration of a command is no effect of its fiber: %v", labels)
		}
		run := func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) { return nil, nil }
		none := func(o chatsurfaces.Options, s chatsurfaces.Surface) kernel.Plugin {
			return kernel.Define(kernel.Plugin{ID: "conformance/none", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
				Apply: func(c *kernel.Context, _ any) error { return chatsurfaces.Key.Of(c).Register(c, "none", o, s) }})
		}
		for _, c := range []struct {
			what string
			p    kernel.Plugin
			want error
		}{
			{"a surface with no name", (&room{}).files(""), tenants.ErrName}, {"a name that is taken", (&room{}).files("a"), tenants.ErrName}, {"no surface", none(chatsurfaces.Options{}, nil), chatsurfaces.ErrRegistration},
			{"links that no row may have", none(chatsurfaces.Options{Links: ties{}}, &room{}), chatsurfaces.ErrRegistration}, {"a row for no links", none(chatsurfaces.Options{LinksTo: "linker"}, &room{}), chatsurfaces.ErrRegistration},
			{"a verb that is taken", registers(chatsurfaces.Command{Verb: "status", Summary: "s", Run: run}), tenants.ErrName},
			{"a verb of two words", registers(chatsurfaces.Command{Verb: "two words", Summary: "s", Run: run}), chatsurfaces.ErrRegistration},
			{"a command with nothing to run", registers(chatsurfaces.Command{Verb: "empty", Summary: "s"}), chatsurfaces.ErrRegistration},
		} {
			f := e.root.Plugin(c.p, nil)
			err := f.Await(e.t.Context())
			if st, _ := f.State(e.t.Context()); st != kernel.Failed || !errors.Is(err, c.want) {
				e.fail("the registration of %s = %v, want %v", c.what, err, c.want)
			}
		}
		tree := deftest.Tree(e.t, e.root, "acme").Plugin((&room{}).files("own"), nil)
		if err := tree.Await(e.t.Context()); !errors.Is(err, kernel.ErrScope) {
			e.fail("a surface in the tree of a tenant = %v, want kernel.ErrScope", err)
		}
		if s, c := e.reg.Inventory(), e.cmds.Inventory(); len(s) != 1 || s[0].Name != "a" || len(c) != 1 || c[0].Name != "status" {
			e.fail("after refused registrations there are %+v and %+v; want a and status", s, c)
		}
		if l := e.cmds.List(e.as("acme")); len(l) != 1 || l[0].Verb != "status" || l[0].Run != nil {
			e.fail("the list of commands is %+v; want status, with nothing to run", l)
		}
	}},
	{"chatsurfaces/guard-serve", func(e *env) {
		f, r := e.opens("a", &room{})
		e.dispose(f)
		select {
		case <-r.finished:
		case <-time.After(10 * time.Second):
			e.fail("the surface still serves after its fiber was disposed")
		}
		for what, starts := range map[string]func(context.Context) error{"fails": func(context.Context) error { return deftest.ErrFar }, "ends by itself": func(context.Context) error { return nil }} {
			f := e.root.Plugin((&room{starts: starts}).files("b"), nil)
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
				if st, _ := f.State(e.t.Context()); st == kernel.Failed {
					break
				} else if time.Now().After(end) {
					e.fail("a surface whose Serve %s is %s, want FAILED: nobody would see that it receives nothing", what, st)
				}
			}
			e.dispose(f)
		}
	}},
	{"chatsurfaces/guard-question", func(e *env) {
		_, r := e.opens("a", &room{})
		e.s.site.Answer("the disk is full")
		e.sends(r, asks(alice, "k1", "why is billing slow?"))
		e.settles()
		want := Question{Tenant: "acme", Pillar: "incident", Actor: subject(alice), Text: "why is billing slow?"}
		if got := e.questions(1)[0]; got != want {
			e.fail("the question reaches the agent as %+v, want %+v", got, want)
		}
		got := e.said(r, 1)[0]
		if got.tenant != "acme" || got.m.At != at("acme", "t-1") || got.m.Look != chatsurfaces.Answer || got.m.Pillar != "incident" || got.m.To != alice || !strings.Contains(got.m.Text, "the disk is full") {
			e.fail("the answer is %+v; want it in the conversation, for who asked, from the agent of incident", got)
		}
	}},
	{"chatsurfaces/guard-once", func(e *env) {
		_, r := e.opens("a", &room{})
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() { _ = r.out.Send(e.t.Context(), asks(alice, "k1", "why?")) })
		}
		all.Wait()
		if n := e.s.site.Waiting(); n != 1 {
			e.fail("%d envelopes are kept for one that came 8 times", n)
		}
		e.settles()
		e.sends(r, asks(alice, "k1", "why?")) // it has run
		e.settles()
		e.questions(1)
		e.said(r, 1)
		// The key is of one surface.
		_, b := e.opens("b", &room{})
		e.sends(b, asks(alice, "k1", "why?"))
		e.settles()
		e.questions(2)
	}},
	{"chatsurfaces/guard-durable", func(e *env) {
		_, r := e.opens("a", &room{})
		if e.sends(r, asks(alice, "k1", "why?")); e.s.site.Waiting() != 1 {
			e.fail("Send returns with %d envelopes kept, want 1", e.s.site.Waiting())
		}
		ctx, cancel := context.WithCancel(e.t.Context())
		cancel()
		if err := r.out.Send(ctx, asks(alice, "k2", "why?")); err == nil || errors.Is(err, chatsurfaces.ErrDropped) {
			e.fail("Send under an ended context = %v; want an error that has the service send again", err)
		}
		bad := asks(alice, "k3", " ")
		if err := r.out.Send(e.t.Context(), bad); !errors.Is(err, chatsurfaces.ErrEnvelope) {
			e.fail("Send of a question that asks nothing = %v, want ErrEnvelope", err)
		}
		if n := e.s.site.Waiting(); n != 1 {
			e.fail("%d envelopes are kept after two that were not taken", n)
		}
	}},
	{"chatsurfaces/guard-ack-time", func(e *env) {
		_, r := e.opens("a", &room{on: func(ctx context.Context, _ *chatsurfaces.InboundEnvelope, _ chatsurfaces.As) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}})
		start := time.Now()
		err := r.out.Send(e.t.Context(), asks(alice, "k1", "why?"))
		if took := time.Since(start); err == nil || errors.Is(err, chatsurfaces.ErrDropped) || took > chatsurfaces.AckWithin+400*time.Millisecond {
			e.fail("Send where the tenant is not found out = %v after %s; want an error within %s", err, took, chatsurfaces.AckWithin)
		}
	}},
	{"chatsurfaces/guard-tenant", func(e *env) {
		// A handle is made for the tenant that the surface resolved and for the candidates that it asks for.
		var kept chatsurfaces.As
		says := ""
		_, r := e.opens("a", &room{on: func(ctx context.Context, _ *chatsurfaces.InboundEnvelope, as chatsurfaces.As) (string, error) {
			kept = as
			if t := tenantOf(ctx); t != "" {
				return "", fmt.Errorf("conformance: the surface is asked with the handle of %s", t)
			}
			if in, err := as(ctx, "globex"); err != nil || tenantOf(in) != "globex" {
				return "", fmt.Errorf("conformance: As(globex) = %v", err)
			}
			for _, none := range []string{"", "nobody", tenants.Platform} {
				if _, err := as(ctx, none); !errors.Is(err, chatsurfaces.ErrDropped) {
					return "", fmt.Errorf("conformance: As(%q) = %v", none, err)
				}
			}
			return says, nil
		}})
		says = "acme"
		in := asks(alice, "k1", "why?")
		in.At.Installation = "of-globex" // which names nothing: the surface knows
		e.sends(r, in)
		e.settles()
		if q := e.questions(1)[0]; q.Tenant != "acme" {
			e.fail("the question runs for %s, and the surface resolved acme", q.Tenant)
		}
		if _, err := kept(e.t.Context(), "globex"); err == nil {
			e.fail("a surface makes a handle once its call is over")
		}
		for _, says = range []string{"", "nobody", tenants.Platform} {
			if err := r.out.Send(e.t.Context(), asks(alice, "k-"+says, "why?")); !errors.Is(err, chatsurfaces.ErrDropped) {
				e.fail("Send for the tenant %q = %v, want ErrDropped", says, err)
			}
		}
		says = "globex"
		e.s.site.Tenants.Disable("", "globex")
		if err := r.out.Send(e.t.Context(), asks(alice, "k2", "why?")); !errors.Is(err, chatsurfaces.ErrDropped) {
			e.fail("Send for a tenant that the surface is disabled for = %v, want ErrDropped", err)
		}
		if _, err := e.reg.Post(e.as("globex"), "a", message(at("globex", ""), "m1")); !errors.Is(err, tenants.ErrDisabled) {
			e.fail("Post for a tenant that the surface is disabled for = %v, want tenants.ErrDisabled", err)
		}
		e.settles()
		e.questions(1)
	}},
	{"chatsurfaces/guard-scrub", func(e *env) {
		seeds := slices.Sorted(maps.Keys(piifake.Seeds()))
		seeded := func(s string) string {
			for _, seed := range seeds {
				s += " Bearer " + seed
			}
			return s
		}
		_, r := e.opens("a", &room{})
		e.adds(chatsurfaces.Command{Verb: "status", Run: func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Text: seeded("reply")}}, nil
		}})
		e.adds(chatsurfaces.Command{Verb: "deny", Run: func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			return nil, &chatsurfaces.Refusal{Text: seeded("refusal")}
		}})
		e.s.site.Answer(seeded("answer"))
		m := message(at("acme", ""), "m1")
		m.Title, m.Text, m.Fields[0].Value = seeded("title"), seeded("text"), seeded("value")
		given := m.Clone()
		ref, err := e.reg.Post(e.as("acme"), "a", m)
		if err == nil {
			err = errors.Join(e.reg.UpdateMessage(e.as("acme"), "a", ref, m), e.reg.SetSession(e.as("acme"), "a", at("acme", "t-9"), alice, chatsurfaces.Thread{Title: seeded("name")}))
		}
		if err != nil || m.Text != given.Text || m.Fields[0] != given.Fields[0] {
			e.fail("Post, UpdateMessage and SetSession = %v, or they changed what their caller holds", err)
		}
		e.sends(r, asks(alice, "k1", seeded("question")), clicks(alice, "k2", "status", "i-1"), clicks(alice, "k3", "deny", "i-1"))
		e.settles()
		e.questions(1)
		heard := fmt.Sprintf("%+v", e.said(r, 5))
		defer r.lock()()
		heard += fmt.Sprintf("%+v %+v", r.states, r.records)
		for _, word := range []string{"title", "text", "value", "name", "reply", "refusal", "answer"} {
			if !strings.Contains(heard, word) {
				e.fail("the surface never got the %s", word)
			}
		}
		for _, seed := range seeds {
			if strings.Contains(heard, seed) {
				e.fail("the surface got the identifier %q", seed)
			}
		}
	}},
	{"chatsurfaces/guard-post", func(e *env) {
		_, r := e.opens("a", &room{do: func(context.Context) error { time.Sleep(5 * time.Millisecond); return nil }})
		refs := make([]chatsurfaces.MessageRef, 8)
		var all sync.WaitGroup
		for i := range refs {
			all.Go(func() {
				if ref, err := e.reg.Post(e.as("acme"), "a", message(at("acme", ""), "m1")); err == nil {
					refs[i] = *ref
				}
			})
		}
		all.Wait()
		if refs[0].ID == "" || slices.ContainsFunc(refs, func(r chatsurfaces.MessageRef) bool { return r != refs[0] }) {
			e.fail("one message posted %d times stands at %+v; want one place", len(refs), refs)
		}
		e.said(r, 1)
		if _, err := e.reg.Post(e.as("globex"), "a", message(at("globex", ""), "m1")); err != nil {
			e.fail("Post for globex = %v", err)
		}
		if got := e.said(r, 2); got[0].tenant != "acme" || got[1].tenant != "globex" {
			e.fail("the messages are of %s and %s; want acme and globex", got[0].tenant, got[1].tenant)
		}
		for what, c := range map[string]struct {
			tenant, surface string
			m               *chatsurfaces.OutboundMessage
			want            error
		}{
			"with no handle": {"", "a", message(at("acme", ""), "m2"), tenants.ErrNoTenant}, "to a surface that is not there": {"acme", "b", message(at("acme", ""), "m2"), tenants.ErrUnknown},
			"of nothing":  {"acme", "a", &chatsurfaces.OutboundMessage{Key: "m2", Look: chatsurfaces.Notice, At: at("acme", "")}, chatsurfaces.ErrMessage},
			"to no place": {"acme", "a", &chatsurfaces.OutboundMessage{Key: "m2", Look: chatsurfaces.Notice, Text: "x"}, chatsurfaces.ErrMessage},
		} {
			ctx := e.t.Context()
			if c.tenant != "" {
				ctx = e.as(c.tenant)
			}
			if ref, err := e.reg.Post(ctx, c.surface, c.m); ref != nil || !errors.Is(err, c.want) {
				e.fail("Post %s = %+v, %v; want %v", what, ref, err, c.want)
			}
		}
		e.said(r, 2)
	}},
	{"chatsurfaces/guard-later", func(e *env) {
		// A service that puts a message off, and a surface that has no place for one, are well.
		var says atomic.Pointer[error]
		_, r := e.opens("a", &room{do: func(context.Context) error { return *says.Load() }})
		for i, said := range []error{&chatsurfaces.Later{After: time.Second}, chatsurfaces.ErrNoPlace, nil} {
			says.Store(&said)
			for j := range 64 {
				m := message(chatsurfaces.Place{}, fmt.Sprint("m", i, "-", j))
				m.Pillar = "incident"
				ref, err := e.reg.Post(e.as("acme"), "a", m)
				if later := (*chatsurfaces.Later)(nil); i == 0 && (!errors.As(err, &later) || later.After != time.Second) || i > 0 && !errors.Is(err, said) || said == nil && (ref == nil || ref.ID == "") {
					e.fail("message %d, of which the surface says %v = %+v, %v", j+1, said, ref, err)
				}
			}
		}
		if m := e.said(r, 64)[0].m; m.At != (chatsurfaces.Place{}) || m.Pillar != "incident" {
			e.fail("a message with no place reaches the surface for %+v and the pillar %q", m.At, m.Pillar)
		}
	}},
	{"chatsurfaces/guard-who", func(e *env) {
		_, r := e.opens("a", &room{})
		for _, p := range []string{stranger, victor, olga} {
			e.refuses(r, asks(p, "k-"+p, "why?"))
		}
		out := asks(alice, "k-out", "why?")
		out.Person.External = true
		e.refuses(r, out)
		e.questions(0)
		// Bob is not verified, which is enough to ask, and what he may do is read each time.
		e.sends(r, asks(bob, "k-bob", "why?"))
		e.settles()
		e.questions(1)
		e.unbind("acme", subject(bob), tenants.Operator)
		e.refuses(r, asks(bob, "k-bob-2", "why?"))
		e.questions(1)
	}},
	{"chatsurfaces/guard-decides", func(e *env) {
		// No caller who is not verified decides, one click is one vote, and a vote is one of approval.Decide.
		ledger, floor := approvalfake.New()
		e.mount(floor)
		_, r := e.opens("a", &room{})
		var approvals approval.Approval
		var got []chatsurfaces.Invocation
		e.mount(kernel.Define(kernel.Plugin{ID: "conformance/approvals", Inject: []kernel.Dep{kernel.Need(chatsurfaces.CommandsKey), kernel.Need(approval.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				approvals = approval.Key.Of(c)
				return chatsurfaces.CommandsKey.Of(c).Register(c, chatsurfaces.Command{Verb: "approve", Summary: "Approve.", Verified: true,
					Run: func(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
						got = append(got, *inv)
						t, err := approvals.Get(ctx, inv.Ref)
						if err == nil {
							_, err = approvals.Decide(ctx, inv.Ref, inv.By, approval.VoteApprove, t.Digest, inv.Surface, "")
						}
						if errors.Is(err, approval.ErrVoted) || errors.Is(err, approval.ErrClosed) {
							return nil, &chatsurfaces.Refusal{Text: "You have decided."}
						}
						return nil, err
					}})
			}}))
		target, err := entity.New(entity.Workload, "eu-1", "billing", "deployment", "api")
		if err != nil {
			e.t.Fatal(err)
		}
		t, err := approvals.Request(e.as("acme"), approval.Request{Digest: [32]byte{1}, ActionClass: "rollout-restart", Targets: []entity.Ref{target}, Tier: 1, Requester: subject(victor)})
		if err != nil {
			e.t.Fatal(err)
		}
		decisions := func(want int) {
			e.t.Helper()
			if t, err := approvals.Get(e.as("acme"), t.ID); err != nil || len(t.Decisions) != want {
				e.fail("the ticket has the decisions %+v, %v; want %d", t.Decisions, err, want)
			}
		}
		out := clicks(alice, "k-out", "approve", t.ID)
		out.Person.External = true
		for _, in := range []*chatsurfaces.InboundEnvelope{clicks(bob, "k-bob", "approve", t.ID), clicks(stranger, "k-stranger", "approve", t.ID), clicks(olga, "k-olga", "approve", t.ID), out} {
			e.refuses(r, in)
		}
		if decisions(0); len(got) != 0 {
			e.fail("the command ran for somebody who is not verified: %+v", got)
		}
		e.sends(r, clicks(alice, "k1", "approve", t.ID), clicks(alice, "k1", "approve", t.ID))
		e.settles()
		e.sends(r, clicks(alice, "k1", "approve", t.ID))
		e.settles()
		if decisions(1); len(got) != 1 || got[0].By.Subject() != subject(alice) || !got[0].By.Verified() || got[0].Ref != t.ID || got[0].Surface != "a" {
			e.fail("one click runs the command as %+v; want once, by alice, who is verified", got)
		}
		e.refuses(r, clicks(alice, "k2", "approve", t.ID)) // a second click is one more key, and the floor counts people
		decisions(1)
		if n := len(ledger.Tickets("acme")); n != 1 {
			e.fail("there are %d tickets", n)
		}
	}},
	{"chatsurfaces/guard-command", func(e *env) {
		_, r := e.opens("a", &room{})
		_, runs := e.adds(chatsurfaces.Command{Verb: "investigate", Permission: tenants.IncidentsAct, Run: func(_ context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			return &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, Text: "started " + inv.Ref + inv.Text}}, nil
		}})
		e.refuses(r, clicks(victor, "k-victor", "investigate", "i-1"))
		e.refuses(r, clicks(alice, "k-none", "page", "i-1")) // which nobody registered
		typed := &chatsurfaces.InboundEnvelope{Key: "k2", Kind: chatsurfaces.Typed, At: at("acme", "t-1"), Person: chatsurfaces.Person{ID: alice}, Verb: "investigate", Text: "i-2"}
		e.sends(r, clicks(alice, "k1", "investigate", "i-1"), typed)
		e.settles()
		got := e.said(r, 4)[2:]
		if n := runs.Load(); n != 2 || got[0].m.Text == got[1].m.Text || got[0].m.At != at("acme", "t-1") || !strings.HasPrefix(got[0].m.Text, "started i-") {
			e.fail("a click and a typed verb ran the command %d times and gave %+v", n, got)
		}
		if l := e.line(r, "k1"); l.Outcome != chatsurfaces.Done || l.Verb != "investigate" || l.Ref != "i-1" || l.Subject != subject(alice) {
			e.fail("the line on the click is %+v", l)
		}
		e.s.site.Tenants.Disable("", "acme")
		if l := e.cmds.List(e.as("acme")); len(l) != 0 {
			e.fail("the commands of a tenant that the row is disabled for are %+v", l)
		}
	}},
	{"chatsurfaces/guard-unlinked", func(e *env) {
		// A person whom nobody knows starts the command that makes a link, and no other one. A stranger to the
		// installation starts none.
		_, r := e.opens("a", &room{})
		var by []string
		_, runs := e.adds(chatsurfaces.Command{Verb: "link", Unlinked: true, Run: func(_ context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			by = append(by, inv.By.Subject())
			return nil, nil
		}})
		e.adds(chatsurfaces.Command{Verb: "status"})
		e.sends(r, clicks(stranger, "k1", "link", "i-1"), clicks(alice, "k2", "link", "i-1"))
		e.settles()
		if slices.Sort(by); !slices.Equal(by, []string{"", subject(alice)}) {
			e.fail("the command that makes a link ran for %q; want for nobody and for alice", by)
		}
		e.refuses(r, clicks(stranger, "k3", "status", "i-1"))
		out := clicks(stranger, "k4", "link", "i-1")
		out.Person.External = true
		if e.refuses(r, out); runs.Load() != 2 {
			e.fail("a person of another installation started the command that makes a link")
		}
	}},
	{"chatsurfaces/guard-command-fails", func(e *env) {
		_, r := e.opens("a", &room{})
		var keys []string
		_, runs := e.adds(chatsurfaces.Command{Verb: "status", Run: func(_ context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			if keys = append(keys, inv.Key); len(keys) == 1 {
				return nil, deftest.ErrFar
			}
			return nil, nil
		}})
		e.sends(r, clicks(alice, "k1", "status", "i-1"))
		for end := time.Now().Add(20 * time.Second); runs.Load() < 2; e.settles() {
			if time.Now().After(end) {
				e.fail("a command that failed once ran %d times, want it again", runs.Load())
			}
		}
		if e.settles(); runs.Load() != 2 || keys[0] != "k1" || keys[1] != "k1" {
			e.fail("a command that failed once ran under the keys %q; want k1 twice", keys)
		}
	}},
	{"chatsurfaces/guard-ask", func(e *env) {
		// A verb may leave a question for the agent of a pillar, for who may ask.
		_, r := e.opens("a", &room{})
		e.adds(chatsurfaces.Command{Verb: "change", Run: func(_ context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			return &chatsurfaces.Reply{Ask: &chatsurfaces.Asked{Pillar: "change", Text: "what changed?"}}, nil
		}})
		e.sends(r, clicks(alice, "k1", "change", "i-1"))
		e.settles()
		if q := e.questions(1)[0]; q != (Question{Tenant: "acme", Pillar: "change", Actor: subject(alice), Text: "what changed?"}) {
			e.fail("the question of a command is %+v", q)
		}
		e.sends(r, clicks(victor, "k2", "change", "i-1"))
		e.settles()
		e.questions(1)
	}},
	{"chatsurfaces/guard-pillar", func(e *env) {
		_, r := e.opens("a", &room{})
		ask := func(key, named string) string {
			e.t.Helper()
			in := asks(alice, key, "why?")
			in.Pillar = named
			e.sends(r, in)
			e.settles()
			all := e.s.site.Questions()
			if len(all) == 0 {
				e.fail("no question reached an agent")
			}
			return all[len(all)-1].Pillar
		}
		keep := func(do func(*chatsurfaces.Session)) {
			defer r.lock()()
			do(r.thread(e.as("acme"), at("acme", "t-1")))
		}
		for i, c := range []struct {
			named string
			s     chatsurfaces.Session
			want  string
		}{
			{"change", chatsurfaces.Session{Thread: chatsurfaces.Thread{Pillar: "compliance"}, Channel: "incident", Last: "incident", Installation: "incident"}, "change"},
			{"", chatsurfaces.Session{Thread: chatsurfaces.Thread{Pillar: "compliance"}, Channel: "incident", Last: "incident", Installation: "incident"}, "compliance"},
			{"", chatsurfaces.Session{Channel: "change", Last: "compliance", Installation: "incident"}, "change"},
			{"", chatsurfaces.Session{Last: "compliance", Installation: "incident"}, "compliance"},
			{"", chatsurfaces.Session{Installation: "change"}, "change"},
			{"", chatsurfaces.Session{}, "incident"},
		} {
			keep(func(s *chatsurfaces.Session) { *s = c.s })
			if got := ask(fmt.Sprint("k", i), c.named); got != c.want {
				e.fail("with %+v a question that names %q goes to %s, want %s", c.s, c.named, got, c.want)
			}
		}
	}},
	{"chatsurfaces/guard-session", func(e *env) {
		_, r := e.opens("a", &room{})
		e.sends(r, asks(alice, "k1", "why is billing slow?"))
		e.settles()
		defer r.lock()()
		if len(r.states) < 2 || r.states[0].State != chatsurfaces.Processing || r.states[0].Pillar != "incident" || !strings.Contains(r.states[0].Title, "billing") {
			e.fail("the session of a question is set to %+v; want it processing first, with the pillar and a title", r.states)
		}
		if s := r.thread(e.as("acme"), at("acme", "t-1")); s.State != chatsurfaces.Active || s.Run == "" {
			e.fail("after the answer the session is %+v; want it active, with the run", s)
		}
	}},
	{"chatsurfaces/guard-record", func(e *env) {
		_, r := e.opens("a", &room{})
		in := asks(alice, "k1", "why?")
		in.At.Back = "https://chat.example/way-back" // which nobody keeps
		e.sends(r, in)
		e.settles()
		sum := sha256.Sum256([]byte("why?"))
		if l := e.line(r, "k1"); l.tenant != "acme" || l.Kind != chatsurfaces.Question || l.At != at("acme", "t-1") || l.Person != alice || l.Subject != subject(alice) ||
			l.Question != hex.EncodeToString(sum[:]) || l.Outcome != chatsurfaces.Answered || l.Received.IsZero() {
			e.fail("the line on a question is %+v", l)
		}
	}},
	{"chatsurfaces/guard-stop", func(e *env) {
		_, r := e.opens("a", &room{})
		e.sends(r, asks(alice, "k1", "why?"), &chatsurfaces.InboundEnvelope{Key: "k2", Kind: chatsurfaces.Stop, At: at("acme", "t-1"), Person: chatsurfaces.Person{ID: alice}})
		other := asks(alice, "k3", "why there?")
		other.At.Thread = "t-2"
		e.sends(r, other)
		e.settles()
		if q := e.questions(1)[0]; q.Text != "why there?" {
			e.fail("a stop leaves the question %+v; want that of the other conversation alone", q)
		}
	}},
	{"chatsurfaces/guard-sender", func(e *env) {
		_, r := e.opens("a", &room{})
		var got chatsurfaces.Sender
		e.adds(chatsurfaces.Command{Verb: "status", Run: func(ctx context.Context, _ *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
			got, _ = e.reg.Sender(ctx)
			return nil, nil
		}})
		in := clicks(alice, "k1", "status", "i-1")
		e.sends(r, in)
		e.settles()
		if got != (chatsurfaces.Sender{Surface: "a", At: in.At, Person: in.Person}) {
			e.fail("the sender of %+v is %+v", in, got)
		}
		if s, ok := e.reg.Sender(e.as("acme")); ok {
			e.fail("a context that nobody made here has the sender %+v", s)
		}
	}},
	{"chatsurfaces/guard-links", func(e *env) {
		_, r := e.opens("a", &room{links: "linker"})
		e.opens("b", &room{})
		links := func(row, surface string) (l chatsurfaces.Links, err error) {
			f := e.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(kernel.Define(kernel.Plugin{ID: "conformance/" + row, Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
				Apply: func(c *kernel.Context, _ any) error { l, err = chatsurfaces.Key.Of(c).Links(c, surface); return nil }}), nil)
			e.active(f, row)
			return l, err
		}
		for _, at := range [][2]string{{"other", "a"}, {"linker", "b"}} {
			if l, err := links(at[0], at[1]); l != nil || !errors.Is(err, chatsurfaces.ErrLinks) {
				e.fail("the row %s gets the links of %s: %v; want ErrLinks", at[0], at[1], err)
			}
		}
		l, err := links("linker", "a")
		if err != nil {
			e.fail("the row that the surface names gets no links: %v", err)
		}
		if _, err := l.Link(e.as("acme"), "of-acme", alice); !errors.Is(err, chatsurfaces.ErrNotLinked) {
			e.fail("the link of nobody = %v, want ErrNotLinked", err)
		}
		want := chatsurfaces.Link{Issuer: "idp", Subject: alice}
		if err := l.SetLink(e.as("acme"), "of-acme", alice, want); err != nil || r.linked["of-acme/"+alice] != want {
			e.fail("SetLink = %v, and the surface has %+v", err, r.linked)
		}
		if mail, err := l.Mail(e.as("acme"), "of-acme", alice); err != nil || mail != "alice@example.com" {
			e.fail("Mail = %q, %v", mail, err) // it is where a link comes from, and is not scrubbed
		}
		for group, want := range map[string]bool{"home": true, "elsewhere": false} {
			if is, err := l.Holds(e.as("acme"), "of-acme", group); err != nil || is != want {
				e.fail("Holds of %q = %v, %v; want %v", group, is, err, want)
			}
		}
	}},
	{"chatsurfaces/guard-dispose", func(e *env) {
		f, r := e.opens("a", &room{})
		x, _ := e.adds(chatsurfaces.Command{Verb: "status"})
		e.dispose(f)
		e.dispose(x)
		if s, c := e.reg.Inventory(), e.cmds.Inventory(); len(s)+len(c) != 0 {
			e.fail("the registrations %+v and %+v outlived their fibers", s, c)
		}
		if _, err := e.reg.Post(e.as("acme"), "a", message(at("acme", ""), "m1")); err == nil {
			e.fail("Post after the fiber of the surface was disposed gives no error")
		}
		if err := r.out.Send(e.t.Context(), asks(alice, "k1", "why?")); err == nil || errors.Is(err, chatsurfaces.ErrDropped) {
			e.fail("Send after the fiber of the surface was disposed = %v; want an error that has the service send again", err)
		}
	}},
	{"chatsurfaces/guard-release", func(e *env) {
		_, r := e.opens("a", &room{})
		reg, cmds, out := e.reg, e.cmds, r.out
		inactive := func(when string) {
			_, post := reg.Post(e.as("acme"), "a", message(at("acme", ""), "m1"))
			_, session := reg.Session(e.as("acme"), "a", at("acme", ""), alice)
			if send := out.Send(e.t.Context(), asks(alice, "k1", "why?")); !errors.Is(post, kernel.ErrInactive) || !errors.Is(session, kernel.ErrInactive) || !errors.Is(send, kernel.ErrInactive) || len(reg.Inventory())+len(cmds.Inventory())+len(cmds.List(e.as("acme"))) != 0 {
				e.fail("%s: Post = %v, Session = %v, Send = %v; want kernel.ErrInactive, and no registration", when, post, session, send)
			}
		}
		if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		if err := e.root.Settle(e.t.Context()); err != nil {
			e.fail("the kernel did not settle: %v", err)
		}
		e.active(e.s.fiber, "the restarted dispatcher")
		inactive("on the first activation, with the second one ACTIVE")
		<-r.serving
		e.sends(r, asks(alice, "k2", "why?")) // the surface registered again
		e.settles()
		e.questions(1)
		reg, cmds, out = e.reg, e.cmds, r.out
		e.dispose(e.s.fiber)
		inactive("after the dispatcher was disposed")
	}},
	{"chatsurfaces/guard-side-door", func(e *env) {
		if doors := append(deftest.SideDoors[chatsurfaces.Registry](e.reg), deftest.SideDoors[chatsurfaces.Commands](e.cmds)...); len(doors) > 0 {
			e.fail("the provided registries have methods outside their interfaces: %v", doors)
		}
	}},
}...)

// unbind takes a role back.
func (e *env) unbind(tenant, subject string, r tenants.Role) {
	e.t.Helper()
	_, _, dir := deftest.Consume(e.t, e.root, tenants.Key)
	if err := dir.DeleteBinding(e.as(tenant), tenants.Binding{Subject: subject, Role: r}); err != nil {
		e.t.Fatal(err)
	}
}
