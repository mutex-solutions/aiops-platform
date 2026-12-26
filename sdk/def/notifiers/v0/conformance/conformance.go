// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the notifiers definition (07-c4-plugin-sdk.md section 8.2).
// The obligations half is what a notifier owes: a message that is sent again is delivered once, it
// stands where its reply belongs, one person's message reaches that person, and what the notifier
// reports that it can do is true. The guard half is what the dispatcher owes, the real one and the
// fake: no identifier leaves unscrubbed, a listener changes nothing but whether and when a notice
// goes, and nothing at all holds a page back.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, definitions and the fakes of notifiers, pii and tenants only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber    *kernel.Fiber
	site     *Site
	messages func() []Message
}

// Site is what stands around a dispatcher under test.
type Site struct {
	// Tenants is the fake of tenants that the root holds, which the dispatcher asks. The pii of
	// the root knows the identifiers of the fake of pii, and its composition has a committed
	// generation with no row.
	Tenants *tenantsfake.Fake
	// Elapse lets each digest window end and each delay run out, and returns once what was due is
	// sent or has failed.
	Elapse func(t *testing.T)
}

// Dispatcher names the fiber of a dispatcher under test, which provides notifiers.Key: Run runs
// the guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// Contribution names the fiber of a notifier under test, mounted on a root where nothing provides
// notifiers.Key: Run runs the obligations half on it and mounts the fake as its dispatcher.
// messages, of which there is one or none, returns what is there now at the far end of the
// notifier, in the order of arrival. The test of a notifier gives it. plugin check cannot look
// there, and without it the cases judge what Send returns alone.
func Contribution(f *kernel.Fiber, messages ...func() []Message) Subject {
	s := Subject{fiber: f}
	if len(messages) > 0 {
		s.messages = messages[0]
	}
	return s
}

// Message is a message at the far end of a notifier, as its test reads it there: the request that
// a webhook got, the mail in a mailbox.
type Message struct {
	ID    string // the id that Send returned for it
	To    string // the address of the person it is for, "" for the notifier's own destination
	Under string // the ID of the message that it stands under, "" for one that stands alone
	Text  string // all that its reader sees, with an action by its Kind, Name and Ref
}

// Mount mounts the implementation under test on a root of its own and returns it with the root
// (ADR-059 decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

// Obligations are the ids of the cases of the obligations half, in the order Run runs them.
var Obligations = ids(obligations)

func ids(cs []check) (out []string) {
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of its own;
// the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if s.site == nil {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "notifiers", deftest.Half(s.site != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "notifiers/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

// notice is a notice with every part of its content, and page the same for one person.
func notice(target, key string) notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: target, Pillar: "incident", IncidentKey: "service:billing",
		Severity: "P1", DedupeKey: key, Title: "title of " + key, Body: "body of " + key,
		Fields:  []notifiers.Field{{Name: "region", Value: "north of " + key}},
		Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}, {Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: "i-1"}}}
}

func page(target, key, address string) notifiers.Notification {
	n := notice(target, key)
	n.Class, n.Kind, n.Recipient = notifiers.Page, "step-1", &notifiers.Recipient{Subject: "alice", Address: address}
	return n
}

var obligations = []check{
	{"notifiers/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, notifiers.Label(e.name)) {
			e.fail("the notifier's fiber does not hold the registration %q in its ledger: %v", notifiers.Label(e.name), labels)
		}
		if e.class == "" {
			e.fail("the notifier receives no class")
		}
	}},
	{"notifiers/send", func(e *env) {
		n := e.plain("k1")
		id := e.sends("acme", n)
		if got, ok := e.messages(1); ok {
			to := "" // a notice goes to the notifier's own destination
			if n.Recipient != nil {
				to = n.Recipient.Address
			}
			if got[0].ID != id || got[0].Under != "" || got[0].To != to {
				e.fail("Send returned the id %q and the message is %+v; want that id, alone, for %q", id, got[0], to)
			}
			e.holds(got[0], n)
		}
	}},
	{"notifiers/resend", func(e *env) {
		first := e.sends("acme", e.plain("k1"))
		if again := e.sends("acme", e.plain("k1")); again != first {
			e.fail("a Send with the same dedupe key returns the id %q, and the first returned %q", again, first)
		}
		e.messages(1)
		if other := e.sends("acme", e.plain("k2")); other == first {
			e.fail("two messages have the one id %q", other)
		}
		e.messages(2)
	}},
	{"notifiers/resend-at-once", func(e *env) {
		// Two workers may hold one message, and each key is one message then too.
		const workers = 8
		ids := make([]string, workers)
		var wg sync.WaitGroup
		for i := range ids {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(as(e.t, "acme"), time.Minute)
				defer cancel()
				ids[i], _ = e.n.Send(ctx, e.plain("k1"))
			})
		}
		wg.Wait()
		if slices.Sort(ids); ids[0] == "" || ids[0] != ids[workers-1] {
			e.fail("%d Sends with one dedupe key at once return the ids %q, want one", workers, ids)
		}
		e.messages(1)
	}},
	{"notifiers/tenants", func(e *env) {
		// One key in two tenants is two messages, and each has its own content.
		a, b := e.plain("k1"), e.plain("k1")
		a.Title, b.Title = "of acme", "of globex"
		ia, ib := e.sends("acme", a), e.sends("globex", b)
		if got, ok := e.messages(2); ia == ib || ok && (got[0].ID != ia || got[1].ID != ib || strings.Contains(got[0].Text, "globex") || !strings.Contains(got[1].Text, "of globex")) {
			e.fail("one dedupe key in two tenants gives the ids %q and %q and the messages %+v; want one of each tenant", ia, ib, got)
		}
	}},
	{"notifiers/disabled", func(e *env) {
		e.rec.Disable("", "globex")
		n := e.plain("k1")
		if _, err := e.rec.Notify(as(e.t, "globex"), n); err == nil {
			e.fail("a notifier that is disabled for globex is notified for it")
		}
		e.messages(0)
		if _, err := e.rec.Notify(as(e.t, "acme"), n); err != nil {
			e.fail("the notifier is enabled for acme, and Notify = %v", err)
		}
		e.messages(1)
	}},
	{"notifiers/capabilities", func(e *env) {
		if a, b := e.n.Capabilities(), e.n.Capabilities(); a != b {
			e.fail("Capabilities = %+v and then %+v", a, b)
		}
	}},
	{"notifiers/threads", func(e *env) {
		if !e.n.Capabilities().Threads {
			return // it reports none, and the dispatcher asks for none
		}
		first := e.sends("acme", e.plain("k1"))
		n := e.plain("k2")
		n.ReplyTo = first
		id := e.sends("acme", n)
		if got, ok := e.messages(2); id == first || ok && (got[1].ID != id || got[1].Under != first) {
			e.fail("the notifier reports Threads, and a reply to %q is %+v", first, got)
		}
	}},
	{"notifiers/updates", func(e *env) {
		if !e.n.Capabilities().Updates {
			return
		}
		old := e.plain("k1")
		first := e.sends("acme", old)
		n := e.plain("k2")
		n.ReplyTo, n.Update = first, true
		id := e.sends("acme", n)
		got, ok := e.messages(1)
		if id != first || ok && (got[0].ID != first || strings.Contains(got[0].Text, old.Title)) {
			e.fail("the notifier reports Updates, and an update of %q returns %q and leaves %+v; want that message with the new content", first, id, got)
		}
		if ok {
			e.holds(got[0], n)
		}
	}},
	{"notifiers/actions", func(e *env) {
		if !e.n.Capabilities().Actions {
			return
		}
		n := e.plain("k1")
		n.Actions = notice(e.name, "k1").Actions
		e.sends("acme", n)
		for _, a := range n.Actions {
			if got, ok := e.messages(1); ok && (!strings.Contains(got[0].Text, string(a.Kind)) || !strings.Contains(got[0].Text, a.Name) || !strings.Contains(got[0].Text, a.Ref)) {
				e.fail("the notifier reports Actions, and the message %+v does not show %+v", got[0], a)
			}
		}
	}},
	{"notifiers/direct", func(e *env) {
		if !e.n.Capabilities().Direct {
			return
		}
		to := []string{"alice@example.com", "bob@example.com"}
		for i, address := range to {
			n := page(e.name, "k"+address, address)
			n.Actions = nil
			id := e.sends("acme", n)
			if got, ok := e.messages(i + 1); ok {
				if got[i].ID != id || got[i].To != address {
					e.fail("the notifier reports Direct, and a page to %s is %+v", address, got[i])
				}
				e.holds(got[i], n)
			}
		}
	}},
	{"notifiers/ended", func(e *env) {
		ctx, cancel := context.WithTimeout(as(e.t, "acme"), time.Minute)
		cancel()
		if id, err := e.n.Send(ctx, e.plain("k1")); id != "" || !errors.Is(err, context.Canceled) {
			e.fail("Send under an ended context = %q, %v; want context.Canceled", id, err)
		}
		e.messages(0)
	}},
	{"notifiers/release", func(e *env) {
		e.dispose(e.s.fiber)
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived the notifier's fiber", got)
		}
		ctx, cancel := context.WithTimeout(as(e.t, "acme"), time.Minute)
		defer cancel()
		if id, err := e.n.Send(ctx, e.plain("k1")); id != "" || !errors.Is(err, kernel.ErrInactive) {
			e.fail("Send after the notifier's fiber was disposed = %q, %v; want kernel.ErrInactive", id, err)
		}
		e.messages(0)
	}},
}

// env is what one case runs on.
type env struct {
	t    *testing.T
	id   string
	root *kernel.Root
	s    Subject
	reg  notifiers.Registry // the guard half
	rec  *fake.Fake         // the obligations half: the dispatcher that the suite mounted
	n    notifiers.Notifier // the obligations half: the notifier, and the name it has
	name string
	// class is one that the notifier receives, a notice where it takes one, and "" for none.
	class notifiers.Class
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

// plain is a notification with no action of a class that the notifier receives.
func (e *env) plain(key string) notifiers.Notification {
	n := notice(e.name, key)
	if e.class == notifiers.Page {
		n = page(e.name, key, "alice@example.com")
	} else if e.class != "" {
		n.Class = e.class
	}
	n.Actions = nil
	return n
}

// receives returns the class for e.class.
func (e *env) receives() (first notifiers.Class) {
	e.t.Helper()
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/router", Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			for _, class := range notifiers.Classes() {
				if names, _ := notifiers.Key.Of(c).Targets(as(e.t, "acme"), class); first == "" && len(names) > 0 {
					first = class
				}
			}
			return nil
		}}))
	return first
}

func (e *env) sends(tenant string, n notifiers.Notification) string {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(as(e.t, tenant), time.Minute)
	defer cancel()
	id, err := e.n.Send(ctx, n)
	if err != nil || id == "" {
		e.fail("Send = %q, %v; want the id of the message", id, err)
	}
	return id
}

// messages returns what is at the far end and fails the case unless it is want messages. ok is
// false where the subject has no view of the far end.
func (e *env) messages(want int) (got []Message, ok bool) {
	e.t.Helper()
	if e.s.messages == nil {
		return nil, false
	}
	if got = e.s.messages(); len(got) != want {
		e.fail("%d messages are at the far end, want %d: %+v", len(got), want, got)
	}
	return got, true
}

// holds fails the case unless the reader of m sees the content of n.
func (e *env) holds(m Message, n notifiers.Notification) {
	e.t.Helper()
	for _, part := range []string{n.Title, n.Body, n.Fields[0].Name, n.Fields[0].Value, n.IncidentKey} {
		if !strings.Contains(m.Text, part) {
			e.fail("the message %+v does not show %q", m, part)
		}
	}
}

// obligation mounts the fake under the notifier and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.s.fiber, "the notifier")
	names := rec.Inventory()
	if len(names) != 1 {
		e.fail("the notifier registered %v, want one name", names)
	}
	e.rec, e.name = rec, names[0]
	e.n, _ = rec.Contribution(e.name)
	e.class = e.receives()
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.s.fiber, "the dispatcher")
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/probe", Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error { e.reg = notifiers.Key.Of(c); return nil }}))
}

func (e *env) active(f *kernel.Fiber, what string) {
	e.t.Helper()
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", what, st, err)
	}
}

func (e *env) settle() {
	e.t.Helper()
	if err := e.root.Settle(e.t.Context()); err != nil {
		e.fail("the kernel did not settle: %v", err)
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
