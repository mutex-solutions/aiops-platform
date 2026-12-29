// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// alice is an address that is an identifier, which a recipient keeps.
const alice = "bob@example.org"

var (
	all    = notifiers.Capabilities{Threads: true, Updates: true, Actions: true, Direct: true}
	every  = notifiers.Options{Receives: notifiers.Classes()}
	errOut = errors.New("conformance: the far end does not answer")
)

// guarded are the cases of the guard that every dispatcher keeps around a contribution. They send
// pages, which no window and no pace holds back.
func guarded() (out []check) {
	for _, c := range deftest.GuardCases {
		out = append(out, check{"notifiers/guard-" + c.Name, func(e *env) {
			names := []string{"a", "b"}
			var calls atomic.Int32
			c.Run(deftest.Guarded{Fail: e.fail, Mount: func(do func(context.Context) error) *kernel.Fiber {
				f, _ := e.does(names[0], func(ctx context.Context, _ notifiers.Notification) error { return do(ctx) })
				names = names[1:]
				return f
			}, Call: func(ctx context.Context, tenant string, second bool) error {
				_, err := e.reg.Notify(tenantsfake.As(ctx, tenant), page(map[bool]string{false: "a", true: "b"}[second], fmt.Sprint("p", calls.Add(1)), alice))
				return err
			}}, e.t.Context())
		}})
	}
	return out
}

var guards = append(guarded(), []check{
	{"notifiers/guard-register", func(e *env) {
		fa, _ := e.adds("a", all, every)
		fb, _ := e.adds("b", all, every)
		la, _ := fa.Effects(e.t.Context())
		lb, _ := fb.Effects(e.t.Context())
		if !slices.Contains(la, notifiers.Label("a")) || slices.Contains(la, notifiers.Label("b")) || !slices.Contains(lb, notifiers.Label("b")) {
			e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
		}
		for _, c := range []struct {
			name string
			o    notifiers.Options
			n    notifiers.Notifier
			want error
		}{
			{"", every, &sink{}, tenants.ErrName}, {"a", every, &sink{}, tenants.ErrName}, {"none", every, nil, notifiers.ErrOptions},
			{"plural", notifiers.Options{Receives: []notifiers.Class{"pages"}}, &sink{}, notifiers.ErrOptions},
			{"twice", notifiers.Options{Receives: []notifiers.Class{notifiers.Page, notifiers.Page}}, &sink{}, notifiers.ErrOptions},
		} {
			f := e.root.Plugin(files(c.name, c.o, c.n), nil)
			err := f.Await(e.t.Context())
			if st, _ := f.State(e.t.Context()); st != kernel.Failed || !errors.Is(err, c.want) {
				e.fail("Register(%q, %v) = %v, want %v", c.name, c.o, err, c.want)
			}
		}
		if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
			e.fail("after refused registrations Inventory = %v, want a and b", got)
		}
	}},
	{"notifiers/guard-scrub", func(e *env) {
		_, s := e.adds("a", all, every)
		seeds := slices.Sorted(maps.Keys(piifake.Seeds()))
		var heard atomic.Value
		heard.Store("")
		e.listens(func(_ context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			heard.Store(r.IncidentKey)
			return notifiers.Allow, nil
		})
		for i, class := range notifiers.Classes() {
			n := notice("a", fmt.Sprint("k", i))
			if class == notifiers.Page {
				n = page("a", fmt.Sprint("k", i), alice)
			}
			n.Class, n.IncidentKey = class, fmt.Sprintf("host:ext/%d/203.0.113.77", i) // a label that a sender gives
			n.Title, n.Body = "", ""
			for _, seed := range seeds {
				// A token is one behind its scheme.
				n.Title += " Authorization: Bearer " + seed
				n.Body += "\nBearer " + seed
				n.Fields = append(n.Fields, notifiers.Field{Name: "from", Value: "Bearer " + seed + " now"})
			}
			given := n.Clone()
			if _, err := e.reg.Notify(as(e.t, "acme"), n); err != nil {
				e.fail("Notify of class %s = %v", class, err)
			}
			if !reflect.DeepEqual(n, given) {
				e.fail("Notify changed what its caller holds")
			}
			got := e.got(s, i+1)[i]
			for _, seed := range seeds {
				values := ""
				for _, f := range got.n.Fields {
					values += f.Value + "\n"
				}
				if strings.Contains(got.n.Title+got.n.Body+values+got.n.IncidentKey, seed) {
					e.fail("a notification of class %s leaves with the identifier %q", class, seed)
				}
				if strings.Contains(heard.Load().(string), seed) {
					e.fail("a listener hears the identifier %q in the incident key", seed)
				}
			}
			if !strings.HasPrefix(got.n.IncidentKey, fmt.Sprintf("host:ext/%d/", i)) {
				e.fail("the scrub leaves the incident key %q; want what stands around the identifier as it was", got.n.IncidentKey)
			}
			if last := got.n.Fields[len(got.n.Fields)-1]; last.Name != "from" || !strings.HasPrefix(last.Value, "Bearer ") || !strings.HasSuffix(last.Value, " now") {
				e.fail("the scrub leaves the field %+v; want what stands around the identifier as it was", last)
			}
			if class == notifiers.Page && (got.n.Recipient == nil || *got.n.Recipient != *n.Recipient) {
				e.fail("a page to %+v leaves for %+v; want its recipient as it was", *n.Recipient, got.n.Recipient)
			}
		}
	}},
	{"notifiers/guard-content", func(e *env) {
		// A listener that does what it can to a notice changes nothing of it.
		_, s := e.adds("a", all, every)
		e.listens(func(_ context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			r.Target, r.Severity, r.IncidentKey = "b", "P4", "service:other"
			return notifiers.Allow, nil
		})
		_, other := e.adds("b", all, every)
		n := notice("a", "k1")
		id := e.notifies("acme", n)
		if got := e.got(s, 1)[0]; got.tenant != "acme" || !reflect.DeepEqual(got.n, n) || id != got.id {
			e.fail("Notify of %+v = %q, and the notifier got %+v for %s and answered %q", n, id, got.n, got.tenant, got.id)
		}
		e.got(other, 0)
	}},
	{"notifiers/guard-request", func(e *env) {
		e.adds("a", all, every)
		var asked atomic.Value
		e.listens(func(ctx context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			h, _ := tenants.FromContext(ctx)
			asked.Store([]string{h.Tenant(), r.Target, r.Severity, r.IncidentKey})
			return notifiers.Allow, nil
		})
		n := notice("a", "k1")
		e.notifies("acme", n)
		if got, want := asked.Load(), []string{"acme", "a", n.Severity, n.IncidentKey}; !reflect.DeepEqual(got, want) {
			e.fail("the listener was asked with %q, want %q", got, want)
		}
	}},
	{"notifiers/guard-verdicts", func(e *env) {
		_, s := e.adds("a", all, every)
		var verdict atomic.Value
		verdict.Store(notifiers.Drop)
		e.listens(func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			if v := verdict.Load().(notifiers.SendVerdict); v != "" {
				return v, nil
			}
			return notifiers.Allow, errOut
		})
		e.holdsBack("that a listener drops", notice("a", "dropped"))
		verdict.Store(notifiers.SendVerdict(""))
		e.holdsBack("on which a listener fails", notice("a", "failed"))
		verdict.Store(notifiers.Delay)
		late := notice("a", "delayed")
		late.IncidentKey = "host:ext/203.0.113.77"
		e.holdsBack("that a listener delays", late)
		e.got(s, 0)
		verdict.Store(notifiers.Allow)
		e.s.site.Elapse(e.t)
		if got := e.got(s, 1)[0]; got.n.Title != late.Title || got.tenant != "acme" {
			e.fail("after the delay the notifier got %+v for %s, want %q alone: what is dropped stays dropped", got.n, got.tenant, late.Title)
		}
		late.DedupeKey = "after it"
		e.holdsBack("of the incident of a delayed one, in the window that this one opened", late)
	}},
	{"notifiers/guard-page", func(e *env) {
		// A page goes at once, each time, in an open window and past a listener that drops all.
		_, s := e.adds("a", all, every)
		e.notifies("acme", notice("a", "opens the window"))
		var asked atomic.Int32
		e.listens(func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			asked.Add(1)
			return notifiers.Drop, nil
		})
		const pages = 8
		for i := range pages {
			n := page("a", fmt.Sprint("p", i), alice)
			start := time.Now()
			id := e.notifies("acme", n)
			if got := e.got(s, i+2)[i+1]; got.id != id || got.n.Title != n.Title || got.n.Class != notifiers.Page {
				e.fail("page %d is %+v with the id %q, want %q", i+1, got.n, got.id, id)
			} else if wait := got.at.Sub(start); wait > time.Second {
				e.fail("page %d was held back for %s", i+1, wait)
			}
		}
		if n := asked.Load(); n != 0 {
			e.fail("the gate was asked %d times about a page", n)
		}
	}},
	{"notifiers/guard-digest", func(e *env) {
		_, s := e.adds("a", all, every)
		first := e.notifies("acme", notice("a", "k1"))
		if first == "" {
			e.fail("the first notice of an incident is held back")
		}
		low, high := notice("a", "low"), notice("a", "high")
		low.Severity, high.Severity = "P3", "P2"
		low.Kind, high.Kind = "paging.acked", "incident.resolved"
		low.Actions = append(low.Actions, notifiers.Action{Kind: notifiers.Investigate, Ref: "i-1"})
		e.holdsBack("in an open digest window", low)
		e.holdsBack("in an open digest window", high)
		e.holdsBack("that is folded and comes again", low)
		e.got(s, 1)
		// The window is of one target, one incident and one tenant.
		_, b := e.adds("b", all, every)
		e.notifies("acme", notice("b", "k1"))
		e.got(b, 1)
		other := notice("a", "other")
		other.IncidentKey = "service:payments"
		e.notifies("acme", other)
		e.notifies("globex", notice("a", "k1"))
		e.got(s, 3)
		e.s.site.Elapse(e.t)
		got := e.got(s, 4)[3]
		text := got.n.Title + "\n" + got.n.Body
		for _, f := range got.n.Fields {
			text += "\n" + f.Value
		}
		l, h := strings.Index(text, low.Title), strings.Index(text, high.Title)
		if got.tenant != "acme" || got.n.Target != "a" || got.n.IncidentKey != low.IncidentKey || got.n.ReplyTo != first || h < 0 || l < h || strings.Count(text, low.Title) != 1 {
			e.fail("the end of the window gives %+v for %s; want one message under %q with both notices once, the higher priority first", got.n, got.tenant, first)
		}
		if want := []string{high.Kind, low.Kind}; !slices.Equal(got.n.Folded, want) {
			e.fail("the digest has the kinds %q, want %q", got.n.Folded, want)
		}
		if want := notifiers.Steps(high, low); len(want) != 3 || !slices.Equal(got.n.Actions, want) {
			e.fail("the end of the window gives the actions %+v; want those of both notices once, %+v", got.n.Actions, want)
		}
		e.got(b, 1)
	}},
	{"notifiers/guard-digest-again", func(e *env) {
		// What a digest delivered is delivered: a job that runs again after the window sends nothing.
		_, s := e.adds("a", all, every)
		e.notifies("acme", notice("a", "k1"))
		folded := []notifiers.Notification{notice("a", "k2"), notice("a", "k3")}
		for _, n := range folded {
			e.holdsBack("in an open digest window", n)
		}
		e.s.site.Elapse(e.t)
		digest := e.got(s, 2)[1].id
		for _, n := range folded {
			if id := e.notifies("acme", n); id != digest {
				e.fail("a notice that a digest delivered comes again and gets the id %q, want that of the digest, %q", id, digest)
			}
		}
		e.s.site.Elapse(e.t)
		e.got(s, 2)
	}},
	{"notifiers/guard-digest-overtakes", func(e *env) {
		// So is it for one that was with a listener when the window ended. A listener has a second to answer, and
		// the job of a window may begin later than that, so the listener gets the notice once the digest leaves.
		digest, asked := newHeld(), newHeld()
		var calls, asks atomic.Int32
		_, s := e.does("a", func(ctx context.Context, n notifiers.Notification) error {
			if calls.Add(1) == 2 {
				return digest.send(ctx, n)
			}
			return nil
		})
		e.notifies("acme", notice("a", "k1"))
		e.holdsBack("in an open digest window", notice("a", "k2"))
		e.listens(func(ctx context.Context, _ notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			if asks.Add(1) == 1 {
				return notifiers.Allow, asked.send(ctx, notifiers.Notification{})
			}
			return notifiers.Allow, nil
		})
		again := make(chan string, 1)
		go func() {
			<-digest.entered
			go func() {
				id, err := e.reg.Notify(as(e.t, "acme"), notice("a", "k2"))
				again <- fmt.Sprint(id, err)
			}()
			<-asked.entered
			digest.free()
		}()
		e.s.site.Elapse(e.t)
		asked.free()
		if got, want := <-again, fmt.Sprint(e.got(s, 2)[1].id, nil); got != want {
			e.fail("a notice that a digest delivered while a listener had it gets %q, want %q", got, want)
		}
		e.s.site.Elapse(e.t)
		e.got(s, 2)
	}},
	{"notifiers/guard-digest-fails", func(e *env) {
		// A digest that is not delivered goes out at the next end of a window.
		var down atomic.Bool
		_, s := e.does("a", func(context.Context, notifiers.Notification) error {
			if down.Load() {
				return errOut
			}
			return nil
		})
		e.notifies("acme", notice("a", "k1"))
		folded := []notifiers.Notification{notice("a", "k2"), notice("a", "k3")}
		for _, n := range folded {
			e.holdsBack("in an open digest window", n)
		}
		down.Store(true)
		e.s.site.Elapse(e.t)
		e.got(s, 1)
		e.holdsBack("that waits in a digest and comes again", folded[0])
		down.Store(false)
		e.s.site.Elapse(e.t)
		got := e.got(s, 2)[1]
		for _, n := range folded {
			if !strings.Contains(got.n.Title+"\n"+got.n.Body, n.Title) {
				e.fail("the digest failed once and is then %+v; want %q in it", got.n, n.Title)
			}
		}
		e.s.site.Elapse(e.t)
		e.got(s, 2)
	}},
	{"notifiers/guard-digest-disabled", func(e *env) {
		// The end of a window asks again who may be notified.
		_, s := e.adds("a", all, every)
		e.notifies("acme", notice("a", "k1"))
		e.holdsBack("in an open digest window", notice("a", "k2"))
		e.s.site.Tenants.Disable("", "acme")
		e.s.site.Elapse(e.t)
		e.got(s, 1)
	}},
	{"notifiers/guard-first", func(e *env) {
		// Many notices of an incident at once make one first message.
		_, s := e.adds("a", all, every)
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() { _, _ = e.reg.Notify(as(e.t, "acme"), notice("a", fmt.Sprint("k", i))) })
		}
		wg.Wait()
		e.got(s, 1)
	}},
	{"notifiers/guard-capabilities", func(e *env) {
		_, none := e.adds("none", notifiers.Capabilities{}, every)
		_, able := e.adds("able", all, every)
		for _, target := range []string{"none", "able"} {
			first := e.notifies("acme", notice(target, "k1"))
			e.s.site.Elapse(e.t)
			reply := notice(target, "k2")
			e.notifies("acme", reply)
			e.s.site.Elapse(e.t)
			update := notice(target, "k3")
			update.Update = true
			e.notifies("acme", update)
			if target == "none" {
				for i, got := range e.got(none, 3) {
					if got.n.ReplyTo != "" || got.n.Update || len(got.n.Actions) != 0 {
						e.fail("a notifier that reports nothing got %+v as message %d; want no reply, update or action", got.n, i+1)
					}
				}
				continue
			}
			got := e.got(able, 3)
			if got[0].n.ReplyTo != "" || got[1].n.ReplyTo != first || got[1].n.Update || got[2].n.ReplyTo != first || !got[2].n.Update || !reflect.DeepEqual(got[0].n.Actions, reply.Actions) {
				e.fail("a notifier that reports everything got %+v, %+v and %+v; want the first alone, a reply to %q and an update of it, with their actions", got[0].n, got[1].n, got[2].n, first)
			}
		}
	}},
	{"notifiers/guard-first-update", func(e *env) {
		// An update of an incident that has no message on the target is its first message.
		_, s := e.adds("a", all, every)
		n := notice("a", "k1")
		n.Update = true
		e.notifies("acme", n)
		if got := e.got(s, 1)[0].n; got.Update || got.ReplyTo != "" {
			e.fail("an update with no message before it is sent as %+v; want a new message", got)
		}
	}},
	{"notifiers/guard-binding", func(e *env) {
		_, notices := e.adds("notices", all, notifiers.Options{Receives: []notifiers.Class{notifiers.Incident, notifiers.Approval}})
		_, pages := e.adds("pages", notifiers.Capabilities{Direct: true}, notifiers.Options{Receives: []notifiers.Class{notifiers.Page}})
		_, blunt := e.adds("blunt", notifiers.Capabilities{Threads: true}, every)
		_, nothing := e.adds("nothing", all, notifiers.Options{})
		for class, want := range map[notifiers.Class][]string{
			notifiers.Incident: {"blunt", "notices"}, notifiers.Approval: {"blunt", "notices"}, notifiers.Digest: {"blunt"}, notifiers.Page: {"pages"}, "pages": nil,
		} {
			if got, err := e.reg.Targets(as(e.t, "acme"), class); err != nil || !slices.Equal(got, want) {
				e.fail("Targets(%s) = %v, %v, want %v", class, got, err, want)
			}
		}
		digest := notice("notices", "k1")
		digest.Class = notifiers.Digest
		for _, c := range []struct {
			n    notifiers.Notification
			want error
		}{
			{digest, notifiers.ErrNotReceived}, {page("notices", "k1", alice), notifiers.ErrNotReceived}, {notice("pages", "k1"), notifiers.ErrNotReceived},
			{notice("nothing", "k1"), notifiers.ErrNotReceived}, {page("blunt", "k1", alice), notifiers.ErrNotDirect}, {notice("nobody", "k1"), tenants.ErrUnknown},
		} {
			e.refuses("of class "+string(c.n.Class)+" to "+c.n.Target, c.n, c.want)
		}
		for _, s := range []*sink{notices, pages, blunt, nothing} {
			e.got(s, 0)
		}
		e.notifies("acme", page("pages", "k1", alice))
		e.got(pages, 1)
	}},
	{"notifiers/guard-bound", func(e *env) {
		// A notifier with no place for the notices of a tenant is no target of them, and one of its pages. A place
		// that is set later counts from the next notice on.
		s := &bound{sink: sink{can: all}, place: map[string]bool{"globex": true}}
		e.mount(files("a", every, s))
		is := func(tenant string, class notifiers.Class, want ...string) {
			if got, err := e.reg.Targets(as(e.t, tenant), class); err != nil || !slices.Equal(got, want) {
				e.fail("Targets(%s) of %s = %v, %v, want %v", class, tenant, got, err, want)
			}
		}
		is("acme", notifiers.Incident)
		is("acme", notifiers.Page, "a")
		is("globex", notifiers.Incident, "a")
		e.refuses("to a target with no place for it", notice("a", "k1"), notifiers.ErrNotReceived)
		e.got(&s.sink, 0)
		e.notifies("acme", page("a", "p1", alice))
		e.notifies("globex", notice("a", "k1"))
		s.set("acme")
		is("acme", notifiers.Incident, "a")
		e.notifies("acme", notice("a", "k1"))
		e.got(&s.sink, 3)
	}},
	{"notifiers/guard-dedupe", func(e *env) {
		_, s := e.adds("a", all, every)
		for i, n := range []notifiers.Notification{notice("a", "k1"), page("a", "p1", alice)} {
			first := e.notifies("acme", n)
			for range 2 {
				if again := e.notifies("acme", n); again != first {
					e.fail("a notification of class %s that comes again gets the id %q, and the first got %q", n.Class, again, first)
				}
			}
			if keys := s.keys(); len(keys) != i+1 {
				e.fail("the notifier got the keys %v, want one for each of %d notifications", keys, i+1)
			}
		}
	}},
	{"notifiers/guard-at-once", func(e *env) {
		// Two workers with one notification make one call, and the later gets the answer of the first.
		var calls atomic.Int32
		e.does("a", func(context.Context, notifiers.Notification) error {
			calls.Add(1)
			time.Sleep(20 * time.Millisecond) // so that the others come while it is under way
			return nil
		})
		for i, n := range []notifiers.Notification{notice("a", "k1"), page("a", "p1", alice)} {
			ids := make([]string, 8)
			var wg sync.WaitGroup
			for j := range ids {
				wg.Go(func() { ids[j], _ = e.reg.Notify(as(e.t, "acme"), n) })
			}
			wg.Wait()
			if slices.Sort(ids); ids[0] == "" || ids[0] != ids[len(ids)-1] || calls.Load() != int32(i+1) {
				e.fail("a notification of class %s that comes %d times at once makes %d calls and gets the ids %q; want one", n.Class, len(ids), calls.Load()-int32(i), ids)
			}
		}
	}},
	{"notifiers/guard-invalid", func(e *env) {
		_, s := e.adds("a", all, every)
		nobody, person, reply := page("a", "k1", alice), notice("a", "k1"), notice("a", "k1")
		nobody.Recipient, person.Recipient, reply.ReplyTo = nil, nobody.Recipient, "m-1"
		for what, n := range map[string]notifiers.Notification{"with nothing in it": {}, "that is a page to nobody": nobody, "that is a notice to a person": person, "with a replyTo": reply} {
			e.refuses(what, n, notifiers.ErrNotification)
		}
		e.got(s, 0)
	}},
	{"notifiers/guard-tenants", func(e *env) {
		_, s := e.adds("a", all, every)
		if none, err := e.reg.Targets(e.t.Context(), notifiers.Incident); !errors.Is(err, tenants.ErrNoTenant) || len(none) != 0 {
			e.fail("the targets under no handle are %v, %v; want none and tenants.ErrNoTenant", none, err)
		}
		ended, cancel := context.WithCancel(as(e.t, "acme"))
		cancel()
		if _, err := e.reg.Targets(ended, notifiers.Incident); !errors.Is(err, context.Canceled) {
			e.fail("the targets under a context that has ended: %v, want its error", err)
		}
		if _, err := e.reg.Notify(e.t.Context(), notice("a", "k1")); !errors.Is(err, tenants.ErrNoTenant) {
			e.fail("Notify under no handle = %v, want tenants.ErrNoTenant", err)
		}
		e.s.site.Tenants.Disable("", "globex")
		for _, n := range []notifiers.Notification{notice("a", "k1"), page("a", "p1", alice)} {
			if id, err := e.reg.Notify(as(e.t, "globex"), n); id != "" || !errors.Is(err, tenants.ErrDisabled) {
				e.fail("Notify for a tenant that the row is disabled for = %q, %v; want tenants.ErrDisabled", id, err)
			}
		}
		if got, err := e.reg.Targets(as(e.t, "globex"), notifiers.Incident); err != nil || len(got) != 0 {
			e.fail("the targets of a tenant that the row is disabled for are %v, %v", got, err)
		}
		e.got(s, 0)
		e.notifies("acme", notice("a", "k1"))
		e.got(s, 1)
	}},
	{"notifiers/guard-tree", func(e *env) {
		// A notifier in the tree of a tenant is of that tenant, and two trees may hold one name.
		_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
		in := map[string]*sink{}
		for _, tenant := range []string{"acme", "globex"} {
			h, _ := tenants.FromContext(as(e.t, tenant))
			tree, err := roots.Tree(h)
			if err != nil {
				e.fail("Tree(%s): %v", tenant, err)
			}
			in[tenant] = &sink{can: all}
			e.active(tree.Plugin(files("own", every, in[tenant]), nil), "the notifier in the tree of "+tenant)
		}
		e.notifies("acme", notice("own", "k1"))
		e.got(in["acme"], 1)
		e.got(in["globex"], 0)
		if _, err := e.reg.Notify(as(e.t, "default"), notice("own", "k1")); !errors.Is(err, tenants.ErrUnknown) {
			e.fail("Notify for a tenant that has no such notifier = %v, want tenants.ErrUnknown", err)
		}
		if got := e.reg.Inventory(); len(got) != 2 || got[0] != (notifiers.Registration{Tenant: "acme", Name: "own"}) || got[1] != (notifiers.Registration{Tenant: "globex", Name: "own"}) {
			e.fail("Inventory = %+v, want own of acme and own of globex", got)
		}
	}},
	{"notifiers/guard-tree-listener", func(e *env) {
		// A listener in the tree of a tenant has a say in the notices of that tenant alone.
		_, s := e.adds("a", all, every)
		_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
		h, _ := tenants.FromContext(as(e.t, "globex"))
		tree, err := roots.Tree(h)
		if err != nil {
			e.fail("Tree(globex): %v", err)
		}
		e.active(tree.Plugin(listener(func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			return notifiers.Drop, nil
		}), nil), "the listener in the tree of globex")
		e.notifies("acme", notice("a", "k1"))
		if id, err := e.reg.Notify(as(e.t, "globex"), notice("a", "k1")); id != "" || err != nil {
			e.fail("Notify for the tenant whose tree has a listener that drops = %q, %v; want no id and no error", id, err)
		}
		if got := e.got(s, 1)[0]; got.tenant != "acme" {
			e.fail("the notice of %s is sent past the listener in its own tree", got.tenant)
		}
	}},
	{"notifiers/guard-failure", func(e *env) {
		// The error of a notifier reaches the caller, and the message may be sent again.
		var well atomic.Bool
		_, s := e.does("a", func(context.Context, notifiers.Notification) error {
			if well.Load() {
				return nil
			}
			return errOut
		})
		for _, n := range []notifiers.Notification{notice("a", "k1"), page("a", "p1", alice)} {
			well.Store(false)
			if id, err := e.reg.Notify(as(e.t, "acme"), n); id != "" || !errors.Is(err, errOut) {
				e.fail("Notify through a notifier that fails = %q, %v; want its error", id, err)
			}
			well.Store(true)
			if id := e.notifies("acme", n); id == "" {
				e.fail("a notification of class %s that failed is held back when it comes again", n.Class)
			}
		}
		e.got(s, 2)
	}},
	{"notifiers/guard-address", func(e *env) {
		// What one address does not take withholds no message to another one.
		_, s := e.does("a", func(_ context.Context, n notifiers.Notification) error {
			if n.Recipient.Address != alice {
				return fmt.Errorf("conformance: %w", notifiers.ErrAddress)
			}
			return nil
		})
		const refused = 64 // far above the failures that open a breaker
		for i := range refused {
			e.refuses("to an address that does not take it", page("a", fmt.Sprint("p", i), "gone@example.org"), notifiers.ErrAddress)
		}
		e.notifies("acme", page("a", "after", alice))
		e.got(s, 1)
	}},
	{"notifiers/guard-dispose", func(e *env) {
		f, s := e.adds("a", all, every)
		e.dispose(f)
		if got := e.names(); len(got) != 0 {
			e.fail("after the notifier's fiber was disposed Inventory = %v", got)
		}
		if _, err := e.reg.Notify(as(e.t, "acme"), notice("a", "k1")); err == nil {
			e.fail("Notify after the notifier's fiber was disposed gives no error")
		}
		e.got(s, 0)
		h, late := e.hold()
		e.dispose(h)
		if err := e.reg.Register(late, "late", every, s); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
	}},
	{"notifiers/guard-release", func(e *env) {
		e.adds("a", all, every)
		old := e.reg
		_, live := e.hold()
		inactive := func(when string) {
			id, err := old.Notify(as(e.t, "acme"), page("a", "p1", alice))
			reg := old.Register(live, "x", every, &sink{})
			none, away := old.Targets(as(e.t, "acme"), notifiers.Page)
			if !errors.Is(err, kernel.ErrInactive) || id != "" || !errors.Is(reg, kernel.ErrInactive) || len(old.Inventory()) != 0 || len(none) != 0 || !errors.Is(away, kernel.ErrInactive) {
				e.fail("%s: Notify = %q, %v, Register = %v, Inventory = %v; want kernel.ErrInactive, from Targets too, and nothing", when, id, err, reg, old.Inventory())
			}
		}
		if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.s.fiber, "the restarted dispatcher")
		inactive("on the first activation, with the second one ACTIVE")
		e.notifies("acme", page("a", "p2", alice)) // the notifier registered again
		old = e.reg
		e.dispose(e.s.fiber)
		inactive("after the dispatcher was disposed")
	}},
	{"notifiers/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[notifiers.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside notifiers.Registry: %v", doors)
		}
	}},
}...)

func (e *env) names() []string {
	var out []string
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

// notifies fails the case unless n is sent now.
func (e *env) notifies(tenant string, n notifiers.Notification) string {
	e.t.Helper()
	id, err := e.reg.Notify(as(e.t, tenant), n)
	if err != nil || id == "" {
		e.fail("Notify of %q for %s = %q, %v; want the id of its delivery", n.DedupeKey, tenant, id, err)
	}
	return id
}

// holdsBack fails the case unless n is taken and not sent now.
func (e *env) holdsBack(what string, n notifiers.Notification) {
	e.t.Helper()
	if id, err := e.reg.Notify(as(e.t, "acme"), n); id != "" || err != nil {
		e.fail("Notify of a notice %s = %q, %v; want no id and no error", what, id, err)
	}
}

func (e *env) refuses(what string, n notifiers.Notification, want error) {
	e.t.Helper()
	if id, err := e.reg.Notify(as(e.t, "acme"), n); id != "" || !errors.Is(err, want) {
		e.fail("Notify of a notification %s = %q, %v; want %v", what, id, err, want)
	}
}

// got fails the case unless s was sent want messages.
func (e *env) got(s *sink, want int) []sent {
	e.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) != want {
		var titles []string
		for _, m := range s.sent {
			titles = append(titles, m.n.Title)
		}
		e.fail("the notifier was sent %d messages, want %d: %q", len(s.sent), want, titles)
	}
	return slices.Clone(s.sent)
}

// listens mounts a listener of the gate.
func (e *env) listens(fn func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error)) {
	e.t.Helper()
	e.mount(listener(fn))
}

func listener(fn func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error)) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/listener", Hooks: []kernel.HookUse{notifiers.PreSend.Use("policy")},
		Apply: func(c *kernel.Context, _ any) error { notifiers.PreSend.On(c, "policy", fn); return nil }})
}

// hold mounts a fiber that needs nothing and returns it with its context.
func (e *env) hold() (*kernel.Fiber, *kernel.Context) {
	e.t.Helper()
	var held *kernel.Context
	f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder",
		Apply: func(c *kernel.Context, _ any) error { held = c; return nil }}))
	return f, held
}

// adds mounts a notifier that delivers everything.
func (e *env) adds(name string, can notifiers.Capabilities, o notifiers.Options) (*kernel.Fiber, *sink) {
	e.t.Helper()
	s := &sink{can: can}
	return e.mount(files(name, o, s)), s
}

// does mounts a notifier that can everything and does do before it delivers.
func (e *env) does(name string, do func(context.Context, notifiers.Notification) error) (*kernel.Fiber, *sink) {
	e.t.Helper()
	s := &sink{can: all, do: do}
	return e.mount(files(name, every, s)), s
}

// files is a plugin that registers n under name, and again at each activation.
func files(name string, o notifiers.Options, n notifiers.Notifier) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/notifier-" + name, Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error { return notifiers.Key.Of(c).Register(c, name, o, n) }})
}

// sink is a notifier that keeps what it is sent. As a true one it delivers a key once.
type sink struct {
	can notifiers.Capabilities
	do  func(context.Context, notifiers.Notification) error

	mu   sync.Mutex
	sent []sent
}

type sent struct {
	tenant, id string
	n          notifiers.Notification
	at         time.Time
}

func (s *sink) Capabilities() notifiers.Capabilities { return s.can }

// bound is a sink whose notices have a place for some tenants alone.
type bound struct {
	sink
	place map[string]bool // under the mutex of the sink
}

func (b *bound) Reaches(ctx context.Context) bool {
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.place[h.Tenant()]
}

func (b *bound) set(tenant string) { b.mu.Lock(); defer b.mu.Unlock(); b.place[tenant] = true }

func (s *sink) Send(ctx context.Context, n notifiers.Notification) (string, error) {
	if s.do != nil {
		if err := s.do(ctx, n); err != nil {
			return "", err
		}
	}
	h, _ := tenants.FromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.sent {
		if m.tenant == h.Tenant() && m.n.DedupeKey == n.DedupeKey {
			return m.id, nil
		}
	}
	m := sent{h.Tenant(), fmt.Sprintf("m-%d", len(s.sent)+1), n, time.Now()}
	s.sent = append(s.sent, m)
	return m.id, nil
}

func (s *sink) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, m := range s.sent {
		out = append(out, m.n.DedupeKey)
	}
	return out
}

// held is a Send that ends once it is freed, whatever its context.
type held struct {
	entered, release chan struct{}
	free             func()
}

func newHeld() *held {
	h := &held{entered: make(chan struct{}, 1), release: make(chan struct{})}
	h.free = sync.OnceFunc(func() { close(h.release) })
	return h
}

func (h *held) send(context.Context, notifiers.Notification) error {
	h.entered <- struct{}{}
	<-h.release
	return nil
}
