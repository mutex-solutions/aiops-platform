// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the chatsurfaces definition (06-c3-chatops-oncall.md section 1.3;
// 07-c4-plugin-sdk.md section 8.2). The obligations half is what a contribution owes: a surface gives out
// what its service sent in the one form, names the tenant from what it keeps of the installation, and
// acknowledges only what is durable; a command says what it needs. The guard half is what the dispatcher
// owes, the real one and the fake: an envelope runs once, for the tenant that its surface resolved, nothing
// leaves unscrubbed, and nobody who is not verified decides. It runs on synthetic envelopes and names no
// chat service.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports the
// standard library, sdk/kernel, definitions and their fakes only.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	site  *Site
	far   *Far
}

// Contribution names the fiber of a surface or of commands under test, mounted on a root where nothing
// provides the two keys: Run runs the obligations half on it and mounts the fake as its dispatcher. far, of
// which there is one or none, is the chat service behind a surface. The test of a surface gives it: plugin
// check cannot look there, and without it the cases judge what the methods return alone.
func Contribution(f *kernel.Fiber, far ...Far) Subject {
	s := Subject{fiber: f}
	if len(far) > 0 {
		s.far = &far[0]
	}
	return s
}

// Far is the chat service of a surface under test, as its test plays it, with one installation of acme and
// one of globex.
type Far struct {
	// At returns a conversation in the installation of a tenant, another one for each thread.
	At func(tenant, thread string) chatsurfaces.Place
	// Bound is the place that the surface binds to the pillar incident for a tenant. It binds none to the
	// pillar compliance.
	Bound func(tenant string) chatsurfaces.Place
	// Deliver has the service send what in says, in the form of the service, and returns how the surface
	// acknowledged it. With forged it comes from somebody else than the service.
	Deliver func(t *testing.T, in chatsurfaces.InboundEnvelope, forged bool) Ack
	// Messages returns what is there now, in the order of arrival.
	Messages func() []Message
}

// Ack is how a surface answers its service.
type Ack struct {
	OK      bool // the service takes it for delivered
	NoRetry bool // and hears that it need not send it again
}

// Message is a message as its reader sees it.
type Message struct {
	Ref  chatsurfaces.MessageRef
	Text string   // all of it, with each action by its label
	Only []string // who alone sees it, none for everybody
}

// Mount mounts the implementation under test on a root of its own and returns it with the root (ADR-059
// decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own; the
// first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if s.site == nil {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "chatsurfaces", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "chatsurfaces/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

// ofSurface runs do for a contribution that has a surface.
func ofSurface(do func(e *env)) func(e *env) {
	return func(e *env) {
		if e.surface != nil {
			do(e)
		}
	}
}

// withFar is ofSurface for one whose service the test plays.
func withFar(do func(e *env, far *Far)) func(e *env) {
	return ofSurface(func(e *env) {
		if e.s.far != nil {
			do(e, e.s.far)
		}
	})
}

var obligations = []check{
	{"chatsurfaces/register", func(e *env) {
		labels, _ := e.s.fiber.Effects(e.t.Context())
		for _, l := range e.labels {
			if !slices.Contains(labels, l) {
				e.fail("the fiber of the contribution does not hold the registration %q in its ledger: %v", l, labels)
			}
		}
	}},
	{"chatsurfaces/commands", func(e *env) {
		for _, x := range e.commands {
			if err := x.Check(); err != nil {
				e.fail("the command %q: %v", x.Verb, err)
			}
		}
	}},
	{"chatsurfaces/envelope", withFar(func(e *env, far *Far) {
		// What a person did arrives in the one form, for the tenant of the installation.
		for i, in := range Samples(far.At("acme", "t1")) {
			if ack := far.Deliver(e.t, in, false); !ack.OK {
				e.fail("a genuine envelope of the kind %s is not acknowledged", in.Kind)
			}
			got := e.rec.Taken()
			if len(got) != i+1 {
				e.fail("after %d envelopes the dispatcher has %d", i+1, len(got))
			}
			last := got[i]
			if last.Envelope.Key == "" || last.Tenant != "acme" {
				e.fail("an envelope of the kind %s arrives with the key %q for the tenant %q; want a key, and acme", in.Kind, last.Envelope.Key, last.Tenant)
			}
			in.Key, last.Envelope.Key = "", ""
			if !reflect.DeepEqual(last.Envelope, in) {
				e.fail("an envelope arrives as %+v, want %+v", last.Envelope, in)
			}
		}
	})},
	{"chatsurfaces/again", withFar(func(e *env, far *Far) {
		in := Samples(far.At("acme", "t1"))[0]
		far.Deliver(e.t, in, false)
		if ack := far.Deliver(e.t, in, false); !ack.OK || len(e.rec.Taken()) != 1 {
			e.fail("an envelope that the service sends again is %+v and there are %d; want it acknowledged, under the key that it had", ack, len(e.rec.Taken()))
		}
		in.Key = "another"
		if far.Deliver(e.t, in, false); len(e.rec.Taken()) != 2 {
			e.fail("two things that happened have one key")
		}
	})},
	{"chatsurfaces/tenants", withFar(func(e *env, far *Far) {
		for i, tenant := range []string{"acme", "globex"} {
			far.Deliver(e.t, Samples(far.At(tenant, "t1"))[0], false)
			if got := e.rec.Taken(); len(got) != i+1 || got[i].Tenant != tenant {
				e.fail("an envelope of the installation of %s arrives as %+v", tenant, got)
			}
		}
	})},
	{"chatsurfaces/unknown-installation", withFar(func(e *env, far *Far) {
		in := Samples(far.At("acme", "t1"))[0]
		in.At.Installation = "gone"
		if ack := far.Deliver(e.t, in, false); !ack.OK || !ack.NoRetry || len(e.rec.Taken()) != 0 {
			e.fail("an envelope of an installation that is not known gets %+v and %d are taken; want it acknowledged for good and dropped", ack, len(e.rec.Taken()))
		}
	})},
	{"chatsurfaces/forged", withFar(func(e *env, far *Far) {
		if ack := far.Deliver(e.t, Samples(far.At("acme", "t1"))[0], true); ack.OK || len(e.rec.Taken()) != 0 {
			e.fail("an envelope that is not of the service gets %+v and %d are taken", ack, len(e.rec.Taken()))
		}
	})},
	{"chatsurfaces/ack-after-insert", withFar(func(e *env, far *Far) {
		in := Samples(far.At("acme", "t1"))[0]
		e.rec.Refuse(errors.New("conformance: the store is away"))
		start := time.Now()
		if ack := far.Deliver(e.t, in, false); ack.OK {
			e.fail("the surface acknowledges an envelope that is not durable")
		}
		if took := time.Since(start); took > 3*time.Second {
			e.fail("the surface answers its service after %s", took)
		}
		e.rec.Refuse(nil)
		if ack := far.Deliver(e.t, in, false); !ack.OK || len(e.rec.Taken()) != 1 {
			e.fail("the envelope that comes again gets %+v and %d are taken", ack, len(e.rec.Taken()))
		}
	})},
	{"chatsurfaces/external", withFar(func(e *env, far *Far) {
		in := Samples(far.At("acme", "t1"))[2]
		in.Person.External = true
		far.Deliver(e.t, in, false)
		if got := e.rec.Taken(); len(got) > 1 || len(got) == 1 && !got[0].Envelope.Person.External {
			e.fail("the click of a person of another installation arrives as %+v; want it marked, or dropped", got)
		}
	})},
	{"chatsurfaces/post", withFar(func(e *env, far *Far) {
		m := message(far.At("acme", "t1"), "m1")
		ref, err := e.surface.Post(e.as("acme"), m)
		if err != nil || ref == nil || ref.ID == "" {
			e.fail("Post = %+v, %v; want where the message stands", ref, err)
		}
		got := far.Messages()
		if len(got) != 1 || got[0].Ref != *ref || len(got[0].Only) != 0 {
			e.fail("a message at %+v is %+v", ref, got)
		}
		e.shows(got[0], m)
		only := message(far.At("acme", "t1"), "m2")
		only.Only = []string{"u-1"}
		if _, err := e.surface.Post(e.as("acme"), only); err != nil || !slices.Equal(far.Messages()[1].Only, only.Only) {
			e.fail("a message for one person: %v, and the service has %+v", err, far.Messages())
		}
	})},
	{"chatsurfaces/bound", withFar(func(e *env, far *Far) {
		// A message with no place goes where the surface binds the pillar for the tenant.
		for i, tenant := range []string{"acme", "globex"} {
			m := message(chatsurfaces.Place{}, "m1")
			m.Pillar = "incident"
			ref, err := e.surface.Post(e.as(tenant), m)
			if got := far.Messages(); err != nil || ref.At != far.Bound(tenant) || len(got) != i+1 || got[i].Ref != *ref {
				e.fail("a message for the pillar incident of %s stands at %+v, %v; want it at %+v", tenant, ref, err, far.Bound(tenant))
			}
		}
		m := message(chatsurfaces.Place{}, "m2")
		m.Pillar = "compliance"
		if ref, err := e.surface.Post(e.as("acme"), m); !errors.Is(err, chatsurfaces.ErrNoPlace) {
			e.fail("a message for a pillar that is bound to no place = %+v, %v; want ErrNoPlace", ref, err)
		}
		// One that somebody kept a place for goes nowhere, once the place is of another tenant.
		before := len(far.Messages())
		for tenant, other := range map[string]string{"acme": "globex", "globex": "acme"} {
			if ref, err := e.surface.Post(e.as(tenant), message(far.Bound(other), "m3")); !errors.Is(err, chatsurfaces.ErrNoPlace) || len(far.Messages()) != before {
				e.fail("a message of %s to the place of %s = %+v, %v; want ErrNoPlace", tenant, other, ref, err)
			}
		}
	})},
	{"chatsurfaces/update", withFar(func(e *env, far *Far) {
		old, next := message(far.At("acme", "t1"), "m1"), message(far.At("acme", "t1"), "m2")
		ref, err := e.surface.Post(e.as("acme"), old)
		if err == nil {
			err = e.surface.UpdateMessage(e.as("acme"), ref, next)
		}
		got := far.Messages()
		if err != nil || len(got) != 1 || strings.Contains(got[0].Text, old.Text) {
			e.fail("an update: %v, and the service has %+v; want the one message with the new text", err, got)
		}
		e.shows(got[0], next)
	})},
	{"chatsurfaces/session", ofSurface(func(e *env) {
		at, other := e.place("acme", "t1"), e.place("acme", "t2")
		ctx := e.as("acme")
		if s, err := e.surface.Session(ctx, at, "u-1"); err != nil || s == nil || s.Pillar+s.Run+s.Subject != "" {
			e.fail("the session of a conversation that nobody kept is %+v, %v", s, err)
		}
		set := func(t chatsurfaces.Thread) {
			if err := e.surface.SetSession(ctx, at, "u-1", t); err != nil {
				e.fail("SetSession(%+v) = %v", t, err)
			}
		}
		set(chatsurfaces.Thread{State: chatsurfaces.Processing, Pillar: "change", Title: "why"})
		set(chatsurfaces.Thread{State: chatsurfaces.Active, Run: "run-1"})
		if s, err := e.surface.Session(ctx, at, "u-1"); err != nil || s.Pillar != "change" || s.Run != "run-1" || s.State != chatsurfaces.Active {
			e.fail("the session is %+v, %v; want what was set, and what was left out as it was", s, err)
		}
		if s, err := e.surface.Session(ctx, other, "u-1"); err != nil || s.Pillar+s.Run != "" {
			e.fail("the session of another conversation is %+v, %v", s, err)
		}
		if s, err := e.surface.Session(e.as("globex"), at, "u-1"); err == nil && s != nil && s.Pillar+s.Run != "" {
			e.fail("globex reads the session of acme: %+v", s)
		}
	})},
	{"chatsurfaces/record", ofSurface(func(e *env) {
		for _, o := range []chatsurfaces.Outcome{chatsurfaces.Failed, chatsurfaces.Answered} {
			if err := e.surface.Record(e.as("acme"), &chatsurfaces.Interaction{Key: "k1", Kind: chatsurfaces.Question, At: e.place("acme", "t1"), Person: "u-1", Outcome: o, Received: time.Now()}); err != nil {
				e.fail("a line that is kept under one key again: %v", err)
			}
		}
	})},
	{"chatsurfaces/links", ofSurface(func(e *env) {
		l := e.links
		if l == nil {
			return // its people have no account of the site
		}
		a, b := e.place("acme", "").Installation, e.place("globex", "").Installation
		if _, err := l.Link(e.as("acme"), a, "u-1"); !errors.Is(err, chatsurfaces.ErrNotLinked) {
			e.fail("the link of a person who has none = %v, want ErrNotLinked", err)
		}
		want := chatsurfaces.Link{Issuer: "idp", Subject: "alice", Verified: true}
		if is, err := l.Holds(e.as("acme"), a, "conformance-elsewhere"); err != nil || is {
			e.fail("a workspace that nobody knows is one of the installation: %v, %v", is, err)
		}
		if err := l.SetLink(e.as("acme"), a, "u-1", want); err != nil {
			e.fail("SetLink = %v", err)
		}
		if got, err := l.Link(e.as("acme"), a, "u-1"); err != nil || *got != want {
			e.fail("Link = %+v, %v; want %+v", got, err, want)
		}
		unverified := chatsurfaces.Link{Issuer: "idp", Subject: "alice"}
		if err := l.SetLink(e.as("acme"), a, "u-1", unverified); !errors.Is(err, chatsurfaces.ErrLinked) {
			e.fail("an unverified link over a verified one of the same person: %v, want ErrLinked", err)
		}
		if got, err := l.Link(e.as("acme"), a, "u-1"); err != nil || *got != want {
			e.fail("the verified link is %+v, %v; want %+v", got, err, want)
		}
		again := chatsurfaces.Link{Issuer: "idp", Subject: "alice", Verified: true}
		if err := l.SetLink(e.as("acme"), a, "u-1", again); err != nil {
			e.fail("a sign-in over a verified link: %v", err)
		}
		if got, err := l.Link(e.as("acme"), a, "u-1"); err != nil || *got != again {
			e.fail("after a sign-in the link is %+v, %v; want %+v", got, err, again)
		}
		if err := l.SetLink(e.as("acme"), a, "u-2", want); !errors.Is(err, chatsurfaces.ErrLinked) {
			e.fail("the account that a person proved to have is given to another one: %v, want ErrLinked", err)
		}
		old, proved := chatsurfaces.Link{Issuer: "idp", Subject: "bob"}, chatsurfaces.Link{Issuer: "idp", Subject: "bob", Verified: true}
		if err := errors.Join(l.SetLink(e.as("acme"), a, "u-3", old), l.SetLink(e.as("acme"), a, "u-4", proved)); err != nil {
			e.fail("a verified link in place of one of another person that is not: %v", err)
		}
		if got, err := l.Link(e.as("acme"), a, "u-3"); !errors.Is(err, chatsurfaces.ErrNotLinked) {
			e.fail("the person whose link gave way has %+v, %v; want ErrNotLinked", got, err)
		}
		if got, err := l.Link(e.as("globex"), b, "u-1"); a != b && !errors.Is(err, chatsurfaces.ErrNotLinked) {
			e.fail("the same id in another installation has the link %+v, %v", got, err)
		}
	})},
	{"chatsurfaces/ended", ofSurface(func(e *env) {
		ctx, cancel := context.WithCancel(e.as("acme"))
		cancel()
		if ref, err := e.surface.Post(ctx, message(e.place("acme", "t1"), "m1")); !errors.Is(err, context.Canceled) {
			e.fail("Post under an ended context = %+v, %v; want context.Canceled", ref, err)
		}
	})},
	{"chatsurfaces/release", func(e *env) {
		e.dispose(e.s.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the fiber of the contribution", got)
		}
		if e.surface != nil {
			if ref, err := e.surface.Post(e.as("acme"), message(e.place("acme", "t1"), "m1")); !errors.Is(err, kernel.ErrInactive) {
				e.fail("Post after the fiber was disposed = %+v, %v; want kernel.ErrInactive", ref, err)
			}
		}
		for _, x := range e.commands {
			if _, err := x.Run(e.as("acme"), &chatsurfaces.Invocation{Key: "k1", Surface: "s", Kind: chatsurfaces.Typed, Verb: x.Verb, By: identitiesfake.Caller("acme", "alice", true)}); !errors.Is(err, kernel.ErrInactive) {
				e.fail("the command %q after the fiber was disposed = %v, want kernel.ErrInactive", x.Verb, err)
			}
		}
	}},
}

// Samples returns one envelope of each kind at a place.
func Samples(at chatsurfaces.Place) []chatsurfaces.InboundEnvelope {
	p := chatsurfaces.Person{ID: "u-1"}
	return []chatsurfaces.InboundEnvelope{
		{Key: "k-question", Kind: chatsurfaces.Question, At: at, Person: p, Pillar: "change", Text: "why is billing slow?"},
		{Key: "k-typed", Kind: chatsurfaces.Typed, At: at, Person: p, Verb: "status", Text: "of billing"},
		{Key: "k-click", Kind: chatsurfaces.Click, At: at, Person: p, Verb: "approve", Ref: "a-1", Message: &chatsurfaces.MessageRef{At: at, ID: "m-1"}},
		{Key: "k-stop", Kind: chatsurfaces.Stop, At: at, Person: p},
	}
}

func message(at chatsurfaces.Place, key string) *chatsurfaces.OutboundMessage {
	return &chatsurfaces.OutboundMessage{Key: key, At: at, Look: chatsurfaces.Notice, Title: "title of " + key, Text: "text of " + key,
		Fields: []chatsurfaces.Field{{Name: "region", Value: "north of " + key}}, Actions: []chatsurfaces.Action{{Verb: "investigate", Ref: "i-1", Label: "Investigate"}}}
}

// env is what one case runs on.
type env struct {
	t    *testing.T
	id   string
	root *kernel.Root
	s    Subject

	// Of the obligations half: the dispatcher that the suite mounted, and what the subject registered.
	rec      *fake.Fake
	surface  chatsurfaces.Surface
	links    chatsurfaces.Links
	commands []chatsurfaces.Command
	labels   []string

	// Of the guard half.
	reg  chatsurfaces.Registry
	cmds chatsurfaces.Commands
}

func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.t.Context(), tenant) }

// place is a conversation of the far end, or one with ids of the suite where there is no view of it.
func (e *env) place(tenant, thread string) chatsurfaces.Place {
	if e.s.far != nil {
		return e.s.far.At(tenant, thread)
	}
	return chatsurfaces.Place{Installation: "of-" + tenant, Channel: "c-1", Thread: thread}
}

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) shows(got Message, m *chatsurfaces.OutboundMessage) {
	e.t.Helper()
	for _, part := range []string{m.Title, m.Text, m.Fields[0].Name, m.Fields[0].Value, m.Actions[0].Label} {
		if !strings.Contains(got.Text, part) {
			e.fail("the message %+v does not show %q", got, part)
		}
	}
}

// obligation mounts the fake under the contribution and reads what it registered.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.rec = rec
	e.mount(p)
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
	}
	e.active(e.s.fiber, "the contribution")
	for _, name := range rec.Inventory() {
		if x, ok := rec.Command(name); ok {
			e.commands = append(e.commands, x)
			e.labels = append(e.labels, chatsurfaces.CommandLabel(name))
		} else if s, links, ok := rec.Surface(name); ok && e.surface == nil {
			e.surface, e.links = s, links
			e.labels = append(e.labels, chatsurfaces.Label(name))
		}
	}
	if len(e.labels) == 0 {
		e.fail("the contribution registered no surface and no command")
	}
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

// mount mounts p and fails the case unless it is ACTIVE.
func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	e.active(f, p.ID)
	return f
}

// dispose disposes f and waits until it is.
func (e *env) dispose(f *kernel.Fiber) {
	e.t.Helper()
	deftest.Dispose(e.t, e.root, f)
}
