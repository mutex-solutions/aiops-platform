// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Site is what stands around a dispatcher under test.
type Site struct {
	// Tenants is the fake of tenants that the root holds.
	Tenants *tenantsfake.Fake
	// Tell is an event of an incident of the tenant of ctx, which the provider of incidents then has. It
	// returns once the dispatcher did what it asks for. Calls may be made at once.
	Tell func(ctx context.Context, topic string, e incidents.Event) error
	// Later lets the time pass for the tenant, and returns once what is due is done.
	Later func(ctx context.Context, d time.Duration) error
	// Beat is one beat of the dead-man watch, as it comes from the alert router.
	Beat func(ctx context.Context) error
	// Lines is what the dispatcher wrote on the timeline of the incident, and Told counts the events of
	// a topic that it wrote for the tenant.
	Lines func(tenant, incident string) []string
	Told  func(tenant, topic string) int
}

// Dispatcher names the fiber of a dispatcher under test, which provides oncallproviders.Key: Run runs
// the guard half on it.
func Dispatcher(f *kernel.Fiber, s Site) Subject { return Subject{fiber: f, site: &s} }

// The people, and the policy of the pagers of the guard half.
var (
	amy   = identitiesfake.Caller("acme", "amy", true)
	eve   = identitiesfake.Caller("globex", "eve", true)
	steps = []string{"first", "second"}
	// policies are those of every pager here.
	policies = map[string][]string{"night": steps}
)

const (
	cart    = "service:prod/shop/cart"
	billing = "service:prod/pay/billing"
	host    = "host:ext/db01"
)

func guards() []check {
	out := []check{
		{"oncallproviders/guard-register", func(e *env) {
			a := e.pager("a", false)
			b := e.pager("b", false)
			la, _ := a.fiber.Effects(e.t.Context())
			lb, _ := b.fiber.Effects(e.t.Context())
			if !slices.Contains(la, oncallproviders.Label("a")) || slices.Contains(la, oncallproviders.Label("b")) || !slices.Contains(lb, oncallproviders.Label("b")) {
				e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
			}
			for _, c := range []struct {
				name string
				p    oncallproviders.Provider
				want error
			}{{"", does(nil), tenants.ErrName}, {"a", does(nil), tenants.ErrName}, {"none", nil, oncallproviders.ErrProvider}} {
				if err := e.root.Plugin(files(c.name, c.p), nil).Await(e.t.Context()); !errors.Is(err, c.want) {
					e.fail("Register(%q) = %v, want %v", c.name, err, c.want)
				}
			}
			if got, err := e.reg.Providers(e.as("acme")); err != nil || !slices.Equal(got, []string{"a", "b"}) || !slices.Equal(e.names(), got) {
				e.fail("after refused registrations Providers = %v, %v and Inventory = %v; want a and b", got, err, e.names())
			}
		}},
		{"oncallproviders/guard-bindings", func(e *env) {
			e.pager("a", false)
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "a", Policy: "night"}))
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: cart, Provider: "a", Policy: "x"}))
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: cart, Provider: "a", Policy: "night", MinPriority: "P1"}))
			want := []oncallproviders.Binding{{Match: "*", Provider: "a", Policy: "night", MinPriority: "P2"}, {Match: cart, Provider: "a", Policy: "night", MinPriority: "P1"}}
			if got, err := e.reg.Bindings(e.as("acme")); err != nil || !slices.Equal(got, want) {
				e.fail("Bindings = %+v, %v; want %+v", got, err, want)
			}
			if got, err := e.reg.Bindings(e.as("globex")); err != nil || len(got) != 0 {
				e.fail("another tenant has the bindings %+v, %v", got, err)
			}
			for what, c := range map[string]struct {
				err, want error
			}{
				"a match that is no service":   {e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: host, Provider: "a", Policy: "night"}), oncallproviders.ErrBinding},
				"no policy":                    {e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "a"}), oncallproviders.ErrBinding},
				"a provider that is not there": {e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "none", Policy: "night"}), tenants.ErrUnknown},
				"a caller of another tenant":   {e.reg.Bind(e.as("acme"), eve, oncallproviders.Binding{Provider: "a", Policy: "night"}), oncallproviders.ErrCaller},
				"a stranger who unbinds":       {e.reg.Unbind(e.as("acme"), eve, "*"), oncallproviders.ErrCaller},
			} {
				if !errors.Is(c.err, c.want) {
					e.fail("%s = %v, want %v", what, c.err, c.want)
				}
			}
			e.must("Unbind", e.reg.Unbind(e.as("acme"), amy, cart))
			e.must("Unbind", e.reg.Unbind(e.as("acme"), amy, "service:none"))
			if got, _ := e.reg.Bindings(e.as("acme")); !slices.Equal(got, want[:1]) {
				e.fail("after Unbind the bindings are %+v", got)
			}
		}},
		{"oncallproviders/guard-page-once", func(e *env) {
			a := e.bound("a", "P2")
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P3", ""))
			e.sent(a, "i-1", 0)
			e.tell("acme", incidents.TopicJoined, event("i-1", cart, "P3", "P3"))
			e.sent(a, "i-1", 0)
			for range 2 { // the outbox may bring an event twice
				e.tell("acme", incidents.TopicJoined, event("i-1", cart, "P2", "P3"))
				e.sent(a, "i-1", 1)
			}
			e.tell("acme", incidents.TopicJoined, event("i-1", cart, "P1", "P2"))
			e.sent(a, "i-1", 1)
			for range 2 {
				e.tell("acme", incidents.TopicOpened, event("i-2", host, "P1", ""))
				e.sent(a, "i-2", 1)
			}
			req, _ := a.Asked("acme", "i-2")
			if req.Policy != "night" || req.Key != host || req.Priority != "P1" || !strings.Contains(req.Title, "P1") {
				e.fail("the provider was asked for %+v", req)
			}
			if p := e.page("i-2"); p.Provider != "a" || p.Policy != "night" || p.Ref == "" || p.Status != oncallproviders.Sent || p.Asked.IsZero() || p.Sent.IsZero() || p.Attempts != 1 {
				e.fail("the page is %+v", p)
			}
			// An overflow is paged as it opens, whatever its priority, and its joins page nobody.
			e.tell("acme", incidents.TopicOpened, event("i-3", "storm:unmapped", "P4", ""))
			e.sent(a, "i-3", 1)
			if n := e.count("i-1", "One page is out"); n != 1 {
				e.fail("the timeline says %d times that a page is out: %v", n, e.site.Lines("acme", "i-1"))
			}
		}},
		{"oncallproviders/guard-no-provider", func(e *env) {
			for range 2 {
				e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			}
			e.tell("acme", incidents.TopicOpened, event("i-2", cart, "P3", ""))
			e.later("acme", time.Hour)
			if one, two := e.site.Lines("acme", "i-1"), e.site.Lines("acme", "i-2"); !slices.Equal(one, []string{oncallproviders.SaysNoProvider}) || len(two) != 0 {
				e.fail("with no provider the timelines say %q and %q; want %q once, on the incident at the threshold", one, two, oncallproviders.SaysNoProvider)
			}
			if got, err := e.reg.Pages(e.as("acme"), "i-1"); err != nil || len(got) != 0 {
				e.fail("with no provider the pages are %+v, %v", got, err)
			}
			if err := e.reg.Ack(e.as("acme"), amy, oncallproviders.ViaAPI, "i-1"); !errors.Is(err, oncallproviders.ErrNoPage) {
				e.fail("Ack with no page = %v, want ErrNoPage", err)
			}
			if err := e.reg.Page(e.as("acme"), amy, "i-1"); !errors.Is(err, oncallproviders.ErrNoProvider) {
				e.fail("Page with no provider = %v, want ErrNoProvider", err)
			}
			if who, err := e.reg.WhoIsOnCall(e.as("acme")); err != nil || len(who) != 0 {
				e.fail("with no provider WhoIsOnCall = %+v, %v", who, err)
			}
			if got, err := e.reg.Providers(e.as("acme")); err != nil || len(got) != 0 {
				e.fail("with no provider Providers = %v, %v", got, err)
			}
		}},
		{"oncallproviders/guard-no-policy", func(e *env) {
			a := e.pager("a", false)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: billing, Provider: "a", Policy: "night"}))
			e.tell("acme", incidents.TopicOpened, event("i-2", cart, "P1", ""))
			for _, id := range []string{"i-1", "i-2"} {
				if got := e.site.Lines("acme", id); !slices.Equal(got, []string{oncallproviders.SaysNoPolicy}) {
					e.fail("with no policy for the incident %s the timeline says %q, want %q", id, got, oncallproviders.SaysNoPolicy)
				}
				e.sent(a, id, 0)
			}
			if err := e.reg.Page(e.as("acme"), amy, "i-1"); !errors.Is(err, oncallproviders.ErrNoPolicy) {
				e.fail("Page with no policy = %v, want ErrNoPolicy", err)
			}
			// Once a policy is there, a person who asks gets the page.
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "a", Policy: "night"}))
			for range 2 {
				e.must("Page", e.reg.Page(e.as("acme"), amy, "i-1"))
				e.later("acme", time.Second)
				e.sent(a, "i-1", 1)
			}
		}},
		{"oncallproviders/guard-gone", func(e *env) {
			// The provider that the binding names has left: nobody is paged, and the line says why.
			a := e.bound("a", "P2")
			deftest.Dispose(e.t, e.root, a.fiber)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if got := e.site.Lines("acme", "i-1"); !slices.Equal(got, []string{oncallproviders.SaysNoProvider}) {
				e.fail("with the bound provider gone the timeline says %q", got)
			}
		}},
		{"oncallproviders/guard-match", func(e *env) {
			a, b := e.bound("a", "P2"), e.pager("b", false)
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: "service:prod/shop/*", Provider: "b", Policy: "night", MinPriority: "P3"}))
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P3", ""))
			e.tell("acme", incidents.TopicOpened, event("i-2", billing, "P2", ""))
			e.tell("acme", incidents.TopicOpened, event("i-3", billing, "P3", ""))
			e.sent(b, "i-1", 1)
			e.sent(a, "i-1", 0)
			e.sent(a, "i-2", 1)
			e.sent(b, "i-2", 0)
			e.sent(a, "i-3", 0)
		}},
		{"oncallproviders/guard-ack", func(e *env) {
			a := e.bound("a", "P2")
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if err := e.reg.Ack(e.as("acme"), eve, oncallproviders.ViaAPI, "i-1"); !errors.Is(err, oncallproviders.ErrCaller) {
				e.fail("Ack by a caller of another tenant = %v, want ErrCaller", err)
			}
			if err := e.reg.Ack(e.as("globex"), eve, oncallproviders.ViaAPI, "i-1"); !errors.Is(err, oncallproviders.ErrNoPage) {
				e.fail("Ack of the page of another tenant = %v, want ErrNoPage", err)
			}
			for range 2 {
				e.must("Ack", e.reg.Ack(e.as("acme"), amy, oncallproviders.ViaAPI, "i-1"))
				e.later("acme", time.Second)
			}
			a.Lapse("acme", "i-1")
			if got := a.Rang("acme", "i-1"); !slices.Equal(got, steps[:1]) {
				e.fail("after the acknowledgement the provider went on to %v", got)
			}
			if p := e.page("i-1"); p.Status != oncallproviders.Acked || p.AckedBy != amy.Subject() || p.AckedVia != oncallproviders.ViaAPI {
				e.fail("the acknowledged page is %+v", p)
			}
			if n, told := e.count("i-1", "acknowledged by "+amy.Subject()), e.site.Told("acme", oncallproviders.TopicAcked); n != 1 || told != 1 {
				e.fail("the acknowledgement is %d times on the timeline and told %d times", n, told)
			}
			e.tell("acme", incidents.TopicResolved, event("i-1", cart, "P1", "P1"))
			e.later("acme", time.Second)
			if p := e.page("i-1"); p.Status != oncallproviders.Resolved || p.AckedBy != amy.Subject() {
				e.fail("after the end of the incident the page is %+v", p)
			}
			if err := e.reg.Ack(e.as("acme"), amy, oncallproviders.ViaAPI, "i-1"); !errors.Is(err, oncallproviders.ErrNoPage) {
				e.fail("Ack of a resolved page = %v, want ErrNoPage", err)
			}
		}},
		{"oncallproviders/guard-resolve", func(e *env) {
			a := e.bound("a", "P2")
			for id, topic := range map[string]string{"i-1": incidents.TopicResolved, "i-2": incidents.TopicMerged} {
				e.tell("acme", incidents.TopicOpened, event(id, cart, "P1", ""))
				e.tell("acme", topic, event(id, cart, "P1", "P1"))
				e.later("acme", time.Second)
				a.Lapse("acme", id)
				if p, rang := e.page(id), a.Rang("acme", id); p.Status != oncallproviders.Resolved || !slices.Equal(rang, steps[:1]) {
					e.fail("after %s the page is %+v and the provider asked %v", topic, p, rang)
				}
			}
		}},
		{"oncallproviders/guard-outside", func(e *env) {
			// Somebody acknowledges with the provider itself, and the next look says so.
			a := e.bound("a", "P2")
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			a.Answer("acme", "i-1", "bob")
			e.later("acme", oncallproviders.Refresh)
			if p := e.page("i-1"); p.Status != oncallproviders.Acked || p.AckedBy != "bob" || p.AckedVia != oncallproviders.ViaProvider || e.count("i-1", "acknowledged by bob") != 1 {
				e.fail("after an acknowledgement outside the page is %+v, and the timeline says %q", p, e.site.Lines("acme", "i-1"))
			}
		}},
		{"oncallproviders/guard-escalate", func(e *env) {
			a := e.bound("a", "P2")
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			a.Lapse("acme", "i-1")
			e.later("acme", oncallproviders.Refresh)
			if got, p := a.Rang("acme", "i-1"), e.page("i-1"); !slices.Equal(got, steps) || p.Status != oncallproviders.Sent {
				e.fail("after the first step the provider asked %v and the page is %+v", got, p)
			}
			a.Lapse("acme", "i-1")
			for range 2 {
				e.later("acme", oncallproviders.Refresh)
			}
			if p := e.page("i-1"); p.Status != oncallproviders.Unacknowledged || e.count("i-1", "Nobody acknowledged") != 1 || e.site.Told("acme", oncallproviders.TopicUnacknowledged) != 1 {
				e.fail("after the last step the page is %+v, and the timeline says %q", p, e.site.Lines("acme", "i-1"))
			}
			e.must("Ack", e.reg.Ack(e.as("acme"), amy, oncallproviders.ViaAPI, "i-1")) // late is better than never
			if p := e.page("i-1"); p.Status != oncallproviders.Acked {
				e.fail("an unanswered page that somebody acknowledges is %+v", p)
			}
		}},
		{"oncallproviders/guard-retry", func(e *env) {
			a := e.bound("a", "P2")
			a.Fail(deftest.ErrFar)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if p := e.page("i-1"); p.Status != oncallproviders.Pending || p.Attempts != 1 || e.count("i-1", "The page is pending") != 1 {
				e.fail("while the provider fails the page is %+v, and the timeline says %q", p, e.site.Lines("acme", "i-1"))
			}
			a.Fail(nil)
			e.until("the page is sent once the provider is well", func() bool { return e.page("i-1").Status == oncallproviders.Sent })
			e.sent(a, "i-1", 1)
			a.Fail(deftest.ErrFar)
			e.tell("acme", incidents.TopicOpened, event("i-2", billing, "P1", ""))
			e.until("the page has failed after its attempts", func() bool { return e.page("i-2").Status == oncallproviders.Failed })
			if e.count("i-2", "The page has failed") != 1 || e.count("i-2", "The page is pending") != 1 || e.site.Told("acme", oncallproviders.TopicFailed) != 1 {
				e.fail("the timeline of a page that failed says %q", e.site.Lines("acme", "i-2"))
			}
		}},
		{"oncallproviders/guard-ended-first", func(e *env) {
			a := e.bound("a", "P2")
			a.Fail(deftest.ErrFar)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			e.tell("acme", incidents.TopicResolved, event("i-1", cart, "P1", "P1"))
			a.Fail(nil)
			for range 5 {
				e.later("acme", 10*time.Minute)
			}
			e.sent(a, "i-1", 0)
			if p := e.page("i-1"); p.Status != oncallproviders.Resolved {
				e.fail("the page of an incident that ended before it was sent is %+v", p)
			}
		}},
		{"oncallproviders/guard-lost", func(e *env) {
			// The provider pages and its answer is lost. What ends the incident ends that page too, and so does
			// an acknowledgement: nobody is asked for one that is over.
			a := e.bound("a", "P2")
			a.Lose(deftest.ErrFar)
			ends := map[string]func(){
				"i-1": func() { e.tell("acme", incidents.TopicResolved, event("i-1", cart, "P1", "P1")) },
				"i-2": func() { e.must("Ack", e.reg.Ack(e.as("acme"), amy, oncallproviders.ViaAPI, "i-2")) },
				"i-3": func() {
					e.until("the page has failed after its attempts", func() bool { return e.page("i-3").Status == oncallproviders.Failed })
					e.tell("acme", incidents.TopicResolved, event("i-3", cart, "P1", "P1"))
				},
			}
			for _, id := range slices.Sorted(maps.Keys(ends)) { // i-3 last, since its attempts open the breaker
				e.tell("acme", incidents.TopicOpened, event(id, cart, "P1", ""))
				ends[id]()
				e.later("acme", oncallproviders.Refresh)
				a.Lapse("acme", id)
				if got := a.Rang("acme", id); !slices.Equal(got, steps[:1]) {
					e.fail("the page of %s, whose answer was lost, went on to %v, and here it is %+v", id, got, e.page(id))
				}
			}
		}},
		{"oncallproviders/guard-wrong-policy", func(e *env) {
			// The binding of one service names a policy that the provider does not have. Neither its pages nor
			// their ends hold up a page by another one, nor the next page once the binding is right.
			a := e.bound("a", "P2")
			binds := func(policy string) {
				e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: cart, Provider: "a", Policy: policy}))
			}
			ids := []string{"i-1", "i-2", "i-3", "i-4", "i-5", "i-6"}
			binds("none")
			for _, id := range ids {
				e.tell("acme", incidents.TopicOpened, event(id, cart, "P1", ""))
			}
			e.tell("acme", incidents.TopicOpened, event("other", billing, "P1", ""))
			e.sent(a, "other", 1)
			for _, id := range ids {
				e.tell("acme", incidents.TopicResolved, event(id, cart, "P1", "P1"))
			}
			binds("night")
			e.tell("acme", incidents.TopicOpened, event("next", cart, "P1", ""))
			e.sent(a, "next", 1)
		}},
		{"oncallproviders/guard-given-up", func(e *env) {
			// The answer of a page is lost, and the provider takes no end of it. It is not asked for ever, the
			// timeline says that a page may be open there, and the next page goes out once the breaker lets a call through.
			a := e.bound("a", "P2")
			a.Lose(deftest.ErrFar)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			a.Lose(nil)
			a.Fail(deftest.ErrFar)
			e.tell("acme", incidents.TopicResolved, event("i-1", cart, "P1", "P1"))
			e.until("the provider is asked no more", func() bool { return e.count("i-1", "is asked no more") == 1 })
			a.Fail(nil)
			e.tell("acme", incidents.TopicOpened, event("i-2", cart, "P1", ""))
			e.until("the next page is sent", func() bool { return e.page("i-2").Status == oncallproviders.Sent })
			e.sent(a, "i-2", 1)
			e.later("acme", oncallproviders.Refresh)
			a.Lapse("acme", "i-1")
			if got := a.Rang("acme", "i-1"); !slices.Equal(got, steps) {
				e.fail("the provider was asked to end the page of i-1 once more, and asked %v", got)
			}
		}},
		{"oncallproviders/guard-one-breaker", func(e *env) {
			// The breaker is of the row for the tenant, by whichever policies it pages.
			var asked atomic.Int32
			e.mount(files("a", does(func(context.Context) error { asked.Add(1); return deftest.ErrFar })))
			for match, policy := range map[string]string{cart: "night", billing: "day"} {
				e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Match: match, Provider: "a", Policy: policy}))
			}
			for i := int32(1); asked.Load() == i-1; i++ {
				if i > 64 {
					e.fail("a provider that failed 64 times is still asked for the next page")
				}
				e.tell("acme", incidents.TopicOpened, event(fmt.Sprint("i-", i), cart, "P1", ""))
			}
			before := asked.Load()
			e.tell("acme", incidents.TopicOpened, event("other", billing, "P1", ""))
			if n := asked.Load() - before; n != 0 {
				e.fail("a provider that is left alone for one policy is asked %d times by another", n)
			}
		}},
		{"oncallproviders/guard-away", func(e *env) {
			// The answer of a page is lost and its provider leaves before the incident ends. No call says anything
			// of that page meanwhile, so the provider hears of the end once it is back, however late.
			a := e.bound("a", "P2")
			a.Lose(deftest.ErrFar)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			a.Lose(nil)
			deftest.Dispose(e.t, e.root, a.fiber)
			e.tell("acme", incidents.TopicResolved, event("i-1", cart, "P1", "P1"))
			for range 20 {
				e.later("acme", oncallproviders.Refresh)
			}
			e.mount(a.plugin)
			for range 2 {
				e.later("acme", oncallproviders.Refresh)
			}
			a.Lapse("acme", "i-1")
			if got := a.Rang("acme", "i-1"); !slices.Equal(got, steps[:1]) || e.count("i-1", "is asked no more") != 0 {
				e.fail("a provider that was away was not told of the end: it asked %v, and the timeline says %q", got, e.site.Lines("acme", "i-1"))
			}
		}},
		{"oncallproviders/guard-forgotten", func(e *env) {
			// A page that the provider has no more has ended.
			a := e.bound("a", "P2")
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			a.Forget("acme", "i-1")
			e.later("acme", oncallproviders.Refresh)
			if p := e.page("i-1"); p.Status != oncallproviders.Resolved {
				e.fail("a page that the provider has no more is %+v", p)
			}
		}},
		{"oncallproviders/guard-who", func(e *env) {
			a := e.bound("a", "P2")
			if got, err := e.reg.WhoIsOnCall(e.as("acme")); err != nil || len(got) != 1 || got[0].Known || got[0].Binding.Policy != "night" {
				e.fail("before the first refresh WhoIsOnCall = %+v, %v; want one duty that is not known", got, err)
			}
			e.later("acme", oncallproviders.Refresh)
			a.Fail(deftest.ErrFar) // a reader never waits for a provider
			got, err := e.reg.WhoIsOnCall(e.as("acme"))
			if err != nil || len(got) != 1 || !got[0].Known || len(got[0].OnCall.Responders) != 2 || got[0].OnCall.Responders[0].Subject != "first" {
				e.fail("WhoIsOnCall = %+v, %v; want first at the front", got, err)
			}
			for range 4 {
				e.later("acme", oncallproviders.Refresh)
			}
			if old, err := e.reg.WhoIsOnCall(e.as("acme")); err != nil || len(old) != 1 || old[0].Known || !old[0].At.Equal(got[0].At) {
				e.fail("with the provider away for four refreshes WhoIsOnCall = %+v, %v; want one that is not known, with its age", old, err)
			}
			if other, err := e.reg.WhoIsOnCall(e.as("globex")); err != nil || len(other) != 0 {
				e.fail("another tenant reads %+v, %v", other, err)
			}
		}},
		{"oncallproviders/guard-heartbeat", func(e *env) {
			// A provider with a monitor gets each beat, and a missed one is its own to page.
			a := e.binds("a", "P2", true)
			a.Aim("https://monitor.example/beat/1")
			for range 2 {
				e.must("Beat", e.site.Beat(e.as("acme")))
			}
			if a.Beats("acme") != 2 || a.Beats("globex") != 0 {
				e.fail("after two beats of acme the provider has %d, and %d of globex", a.Beats("acme"), a.Beats("globex"))
			}
			w, err := e.reg.Watch(e.as("acme"))
			if err != nil || w.Beat.IsZero() || w.Missed || w.Target != "https://monitor.example/beat/1" {
				e.fail("the watch is %+v, %v", w, err)
			}
			e.later("acme", 11*time.Minute)
			if w, _ = e.reg.Watch(e.as("acme")); !w.Missed || e.site.Told("acme", oncallproviders.TopicMissed) != 0 {
				e.fail("with a monitor at the provider a missed beat is told %d times here, and the watch is %+v", e.site.Told("acme", oncallproviders.TopicMissed), w)
			}
		}},
		{"oncallproviders/guard-missed", func(e *env) {
			e.pager("plain", false)
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "plain", Policy: "night"}))
			e.later("acme", time.Hour) // nobody watches a tenant that never had a beat
			e.must("Beat", e.site.Beat(e.as("acme")))
			e.later("acme", 9*time.Minute)
			if w, err := e.reg.Watch(e.as("acme")); err != nil || w.Missed || e.site.Told("acme", oncallproviders.TopicMissed) != 0 {
				e.fail("nine minutes after a beat the watch is %+v, %v, and told %d times", w, err, e.site.Told("acme", oncallproviders.TopicMissed))
			}
			for range 3 {
				e.later("acme", 2*time.Minute)
			}
			if w, _ := e.reg.Watch(e.as("acme")); !w.Missed || e.site.Told("acme", oncallproviders.TopicMissed) != 1 || e.site.Told("acme", oncallproviders.TopicRecovered) != 0 {
				e.fail("after the timeout the watch is %+v, and told %d times; want once", w, e.site.Told("acme", oncallproviders.TopicMissed))
			}
			for range 2 {
				e.must("Beat", e.site.Beat(e.as("acme")))
			}
			if w, _ := e.reg.Watch(e.as("acme")); w.Missed || e.site.Told("acme", oncallproviders.TopicRecovered) != 1 || e.site.Told("globex", oncallproviders.TopicMissed) != 0 {
				e.fail("after the next beat the watch is %+v, and the recovery is told %d times; want once", w, e.site.Told("acme", oncallproviders.TopicRecovered))
			}
		}},
		{"oncallproviders/guard-disabled", func(e *env) {
			a := e.bound("a", "P2")
			e.must("Bind", e.reg.Bind(e.as("globex"), eve, oncallproviders.Binding{Provider: "a", Policy: "night"}))
			e.site.Tenants.Disable("", "globex")
			e.tell("globex", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if _, n := a.Asked("globex", "i-1"); n != 0 || !slices.Equal(e.site.Lines("globex", "i-1"), []string{oncallproviders.SaysNoProvider}) {
				e.fail("a provider that is disabled for globex was asked %d times, and the timeline says %q", n, e.site.Lines("globex", "i-1"))
			}
			e.sent(a, "i-1", 1)
		}},
		{"oncallproviders/guard-tree", func(e *env) {
			// A provider in the tree of a tenant pages for that tenant alone.
			_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
			own := map[string]*fake.Pager{}
			for _, by := range []struct {
				tenant string
				who    string
			}{{"acme", "amy"}, {"globex", "eve"}} {
				h, _ := tenants.FromContext(tenantsfake.As(e.t.Context(), by.tenant))
				tree, err := roots.Tree(h)
				e.must("Tree", err)
				p, plugin := fake.NewPager("own", false, policies)
				e.active(tree.Plugin(plugin, nil), "the provider in the tree of "+by.tenant)
				own[by.tenant] = p
				e.must("Bind", e.reg.Bind(e.as(by.tenant), identitiesfake.Caller(by.tenant, by.who, true), oncallproviders.Binding{Provider: "own", Policy: "night"}))
			}
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if _, a := own["acme"].Asked("acme", "i-1"); a != 1 || len(own["globex"].Rang("acme", "i-1")) != 0 {
				e.fail("the page of acme reached its own provider %d times, and that of globex asked %v", a, own["globex"].Rang("acme", "i-1"))
			}
			if got, err := e.reg.Providers(e.as("default")); err != nil || len(got) != 0 {
				e.fail("a tenant with no provider in its tree has %v, %v", got, err)
			}
		}},
	}
	for _, c := range deftest.GuardCases {
		if c.Name != "cancelled" { // a page has no caller that could leave
			out = append(out, check{"oncallproviders/guard-" + c.Name, func(e *env) { c.Run(e.guarded(), e.t.Context()) }})
		}
	}
	return append(out, []check{
		{"oncallproviders/guard-answer", func(e *env) {
			// What a provider answers is held to its form: a reference of another incident is none.
			e.mount(files("a", does(func(context.Context) error { return nil })))
			e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: "a", Policy: "wrong"}))
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", ""))
			if p := e.page("i-1"); p.Status != oncallproviders.Pending || p.Ref != "" {
				e.fail("with a reference of another incident the page is %+v", p)
			}
		}},
		{"oncallproviders/guard-dispose", func(e *env) {
			a := e.pager("a", false)
			deftest.Dispose(e.t, e.root, a.fiber)
			if got := e.names(); len(got) != 0 {
				e.fail("after the provider's fiber was disposed Inventory = %v", got)
			}
			h, late, _ := deftest.Consume(e.t, e.root, oncallproviders.Key)
			deftest.Dispose(e.t, e.root, h)
			if err := e.reg.Register(late, "late", does(nil)); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
				e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
			}
		}},
		{"oncallproviders/guard-refusals", func(e *env) {
			ended, cancel := context.WithCancel(e.as("acme"))
			cancel()
			e.refused(e.t.Context(), tenants.ErrNoTenant, "with no tenant")
			e.refused(ended, context.Canceled, "under an ended context")
		}},
		{"oncallproviders/guard-release", func(e *env) {
			a := e.bound("a", "P2")
			old := e.reg
			var live *kernel.Context
			e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
			e.must("restart", e.fiber.Update(e.t.Context(), nil))
			e.settle()
			e.active(e.fiber, "the restarted dispatcher")
			if err := old.Register(live, "x", does(nil)); !errors.Is(err, kernel.ErrInactive) || len(old.Inventory()) != 0 {
				e.fail("on the first activation, with the second one ACTIVE, Register = %v and Inventory = %v; want kernel.ErrInactive and nothing", err, old.Inventory())
			}
			e.refused(e.as("acme"), kernel.ErrInactive, "on the first activation")
			_, _, e.reg = deftest.Consume(e.t, e.root, oncallproviders.Key)
			e.tell("acme", incidents.TopicOpened, event("i-1", cart, "P1", "")) // the provider registered again, and the binding stayed
			e.sent(a, "i-1", 1)
		}},
		{"oncallproviders/guard-side-door", func(e *env) {
			if doors := deftest.SideDoors[oncallproviders.Registry](e.reg); len(doors) > 0 {
				e.fail("the provided registry has methods outside oncallproviders.Registry: %v", doors)
			}
		}},
	}...)
}

// refused holds each method with a tenant to an error that matches want.
func (e *env) refused(ctx context.Context, want error, when string) {
	e.t.Helper()
	r := e.reg
	if tenantOf(ctx) != "" && errors.Is(want, tenants.ErrNoTenant) {
		e.fail("the case is wrong")
	}
	_, providers := r.Providers(ctx)
	_, bindings := r.Bindings(ctx)
	_, who := r.WhoIsOnCall(ctx)
	_, pages := r.Pages(ctx, "i-1")
	_, watch := r.Watch(ctx)
	for name, err := range map[string]error{"Providers": providers, "Bindings": bindings, "WhoIsOnCall": who, "Pages": pages, "Watch": watch,
		"Bind": r.Bind(ctx, amy, oncallproviders.Binding{Provider: "a", Policy: "night"}), "Unbind": r.Unbind(ctx, amy, "*"), "Page": r.Page(ctx, amy, "i-1"),
		"Ack": r.Ack(ctx, amy, oncallproviders.ViaAPI, "i-1")} {
		if !errors.Is(err, want) {
			e.fail("%s %s = %v, want %v", name, when, err, want)
		}
	}
}

// event is an event of an incident, whose priority was was.
func event(id, key, priority, was string) incidents.Event {
	k, err := entity.Parse(key)
	if err != nil {
		panic(err)
	}
	return incidents.Event{Incident: id, Key: k, Pillar: "incident", State: incidents.Open, Policy: "automatic", Priority: priority, Was: was, Entry: 1}
}

// does is a provider that runs a function at each call of Page.
type does func(context.Context) error

func (d does) Page(ctx context.Context, req *oncallproviders.PageRequest) (*oncallproviders.PageRef, error) {
	if err := d(ctx); err != nil {
		return nil, err
	}
	id := req.IncidentID
	if req.Policy == "wrong" {
		id = "another"
	}
	return &oncallproviders.PageRef{IncidentID: id, Ref: "r-" + req.IncidentID}, nil
}

func (does) WhoIsOnCall(context.Context, *oncallproviders.WhoRequest) (*oncallproviders.OnCall, error) {
	return &oncallproviders.OnCall{}, nil
}
func (does) Ack(context.Context, *oncallproviders.PageAction) error     { return nil }
func (does) Resolve(context.Context, *oncallproviders.PageAction) error { return nil }
func (does) Status(context.Context, *oncallproviders.PageRef) (*oncallproviders.PageStatus, error) {
	return &oncallproviders.PageStatus{State: oncallproviders.PageOpen}, nil
}

func files(name string, p oncallproviders.Provider) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/provider-" + name, Inject: []kernel.Dep{kernel.Need(oncallproviders.Key)},
		Apply: func(c *kernel.Context, _ any) error { return oncallproviders.Key.Of(c).Register(c, name, p) }})
}

// guarded is the guard cases on the page of an incident of its own: a call that fails leaves it pending.
func (e *env) guarded() deftest.Guarded {
	var n atomic.Int32
	made := 0
	key := func(name string) string { return "service:prod/shop/" + name }
	return deftest.Guarded{Fail: e.fail,
		Mount: func(do func(context.Context) error) *kernel.Fiber {
			name := []string{"a", "b"}[made]
			made++
			f := e.mount(files(name, does(do)))
			for tenant, who := range map[string]string{"acme": "amy", "globex": "eve"} {
				e.must("Bind", e.reg.Bind(e.as(tenant), identitiesfake.Caller(tenant, who, true), oncallproviders.Binding{Match: key(name), Provider: name, Policy: "night"}))
			}
			return f
		},
		Call: func(ctx context.Context, tenant string, second bool) error {
			name, id := "a", fmt.Sprint("g-", n.Add(1))
			if second {
				name = "b"
			}
			as := tenantsfake.As(ctx, tenant)
			if err := e.site.Tell(as, incidents.TopicOpened, event(id, key(name), "P1", "")); err != nil {
				return err
			}
			list, err := e.reg.Pages(as, id)
			switch {
			case err != nil:
				return err
			case len(list) == 1 && list[0].Status == oncallproviders.Sent:
				return nil
			}
			return deftest.ErrFar
		}}
}

func (e *env) tell(tenant, topic string, ev incidents.Event) {
	e.t.Helper()
	e.must("an event of "+ev.Incident, e.site.Tell(e.as(tenant), topic, ev))
}

func (e *env) later(tenant string, d time.Duration) {
	e.t.Helper()
	e.must("time that passes", e.site.Later(e.as(tenant), d))
}

// until lets the time pass until ok holds.
func (e *env) until(what string, ok func() bool) {
	e.t.Helper()
	for range 200 {
		if ok() {
			return
		}
		e.later("acme", time.Minute)
	}
	e.fail("it never holds that %s", what)
}

// page is the one page of an incident of acme.
func (e *env) page(incident string) oncallproviders.Page {
	e.t.Helper()
	list, err := e.reg.Pages(e.as("acme"), incident)
	if err != nil || len(list) != 1 || list[0].Incident != incident {
		e.fail("Pages of %s = %+v, %v; want one", incident, list, err)
	}
	return list[0]
}

// count is how many lines of the timeline of an incident of acme hold part.
func (e *env) count(incident, part string) (n int) {
	for _, l := range e.site.Lines("acme", incident) {
		if strings.Contains(l, part) {
			n++
		}
	}
	return n
}

// sent holds how often a pager was asked for the page of an incident of acme.
func (e *env) sent(p *pager, incident string, want int) {
	e.t.Helper()
	if _, n := p.Asked("acme", incident); n != want {
		e.fail("the provider was asked %d times for the page of %s, want %d", n, incident, want)
	}
}

type pager struct {
	*fake.Pager
	plugin kernel.Plugin
	fiber  *kernel.Fiber
}

func (e *env) pager(name string, monitor bool) *pager {
	e.t.Helper()
	p, plugin := fake.NewPager(name, monitor, policies)
	return &pager{p, plugin, e.mount(plugin)}
}

// bound is a pager that acme has bound for every incident from the threshold on.
func (e *env) bound(name, threshold string) *pager { return e.binds(name, threshold, false) }

func (e *env) binds(name, threshold string, monitor bool) *pager {
	e.t.Helper()
	p := e.pager(name, monitor)
	e.must("Bind", e.reg.Bind(e.as("acme"), amy, oncallproviders.Binding{Provider: name, Policy: "night", MinPriority: threshold}))
	return p
}

func (e *env) names() (out []string) {
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.fiber, "the dispatcher")
	_, _, e.reg = deftest.Consume(e.t, e.root, oncallproviders.Key)
	e.settle()
}
