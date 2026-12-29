// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var (
	alice = identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "alice", Verified: true}
	twin  = identities.Claim{Tenant: "acme", Issuer: "partner", Subject: "alice", Verified: true}
	bob   = identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "bob", Verified: true}
	carol = identities.Claim{Tenant: "globex", Issuer: "corp", Subject: "carol", Verified: true}
	weak  = identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "alice"}

	errBad = errors.New("conformance: the credential is not valid")
	errOut = errors.Join(errors.New("conformance: the issuer does not answer"), identities.ErrUnavailable)
)

var guards = []check{
	{"identities/guard-register", func(e *env) {
		fa, fb := e.says("a", alice, nil), e.says("b", alice, nil)
		if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
			e.fail("Inventory = %v, want a and b", got)
		}
		la, _ := fa.Effects(e.t.Context())
		lb, _ := fb.Effects(e.t.Context())
		if !slices.Contains(la, identities.Label("a")) || slices.Contains(la, identities.Label("b")) || !slices.Contains(lb, identities.Label("b")) {
			e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
		}
		for name, v := range map[string]identities.Verifier{"": says{claim: alice}, "a": says{claim: alice}, "none": nil} {
			if err := e.refused(name, v); !errors.Is(err, identities.ErrName) {
				e.fail("Register(%q, %v) = %v, want ErrName", name, v, err)
			}
		}
		if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
			e.fail("after refused registrations Inventory = %v, want a and b", got)
		}
	}},
	{"identities/guard-caller", func(e *env) {
		f, second := e.says("a", connects(alice), nil), e.says("b", connects(alice), nil)
		e.lets(connects(alice))
		e.dispose(second)
		e.dispose(f)
		f = e.says("a", alice, nil)
		e.lets(alice)
		e.dispose(f)
		f = e.says("a", weak, nil)
		e.lets(weak)
		e.dispose(f)
		// The caller of another issuer is another one, whatever its subject is called.
		e.says("a", twin, nil)
		if c := e.lets(twin); c.Subject() == alice.PlatformSubject() {
			e.fail("two issuers give one subject, %q", c.Subject())
		}
	}},
	{"identities/guard-none", func(e *env) {
		e.refuses("with no verifier", identities.ErrRejected)
		e.says("a", identities.Claim{}, identities.ErrNotMine)
		e.refuses("when no verifier knows the credential", identities.ErrRejected)
	}},
	{"identities/guard-every", func(e *env) {
		var asked atomic.Int32
		count := func(claim identities.Claim, err error) identities.Verifier {
			return verify(func(context.Context, *http.Request) (identities.Claim, error) { asked.Add(1); return claim, err })
		}
		e.mount(files("a", count(alice, nil)))
		e.mount(files("b", count(identities.Claim{}, identities.ErrNotMine)))
		e.mount(files("c", count(alice, nil)))
		e.mount(files("d", kind{"another", count(carol, errBad)}))
		e.lets(alice)
		if n := asked.Load(); n != 3 {
			e.fail("%d verifiers were asked, want the 3 that know the credential: one that two know is not decided by the first", n)
		}
	}},
	{"identities/guard-unsure", func(e *env) {
		// A row that cannot judge one credential is well: it withholds no other of its kind.
		e.mount(files("unsure", verify(func(_ context.Context, r *http.Request) (identities.Claim, error) {
			if r.Header.Get("X-Other") != "" {
				return identities.Claim{}, fmt.Errorf("conformance: %w", identities.ErrUnsure)
			}
			return alice, nil
		})))
		other := request()
		other.Header.Set("X-Other", "yes")
		for range breakerBound {
			if c, err := e.reg.Verify(e.t.Context(), other); !errors.Is(err, identities.ErrUnavailable) || c != (identities.Caller{}) {
				e.fail("a credential that its row cannot judge = %+v, %v; want ErrUnavailable", c, err)
			}
		}
		e.lets(alice)
	}},
	{"identities/guard-apart", func(e *env) {
		// A row that is withheld, by its breaker or at its cap, and one that cannot tell which
		// requests are its own, end no request that carries a credential of another row.
		h := newHeld()
		e.mount(files("away", kind{"away", says{err: errOut}}))
		e.mount(files("held", kind{"held", h}))
		e.mount(files("odd", kind{"", says{claim: carol}}))
		e.mount(files("well", kind{"well", says{claim: alice}}))
		ask := func(word string) error {
			r := request()
			r.Header.Set("Authorization", word)
			c, err := e.reg.Verify(e.t.Context(), r)
			if word == "well" && (err != nil || !is(c, alice)) {
				h.free()
				e.fail("a valid credential of a row that is well = %+v, %v; want its caller", c, err)
			}
			return err
		}
		for range breakerBound {
			if err := ask("away"); !errors.Is(err, identities.ErrUnavailable) {
				e.fail("a credential of the row that cannot tell = %v, want ErrUnavailable", err)
			}
		}
		_ = ask("well")
		answers, held := make(chan error, capBound+1), 0
		for full := false; !full && held <= capBound; {
			go func() { answers <- ask("held") }()
			select {
			case <-h.entered:
				held++
			case err := <-answers:
				if full = true; !errors.Is(err, identities.ErrUnavailable) {
					h.free()
					e.fail("a credential of the row at its cap = %v, want ErrUnavailable", err)
				}
			}
		}
		_ = ask("well")
		h.free()
		for range held {
			<-answers
		}
	}},
	{"identities/guard-ambiguous", func(e *env) {
		b := e.says("b", alice, nil)
		e.lets(alice)
		for _, name := range []string{"a", "c"} { // before and after b in the order of names
			for what, claim := range map[string]identities.Claim{"two tenants": carol, "two subjects": bob, "two issuers": twin, "one tenant and none": {Issuer: "corp", Subject: "alice"}} {
				f := e.says(name, claim, nil)
				e.refuses("when the verifiers name "+what, identities.ErrRejected)
				e.dispose(f)
			}
			f := e.says(name, weak, nil)
			e.lets(weak) // verified only where each of them says so
			e.dispose(f)
			f = e.says(name, connects(alice), nil)
			e.lets(alice) // and with the permission of a credential only then
			e.dispose(f)
			f = e.says(name, grouped(alice, "admins"), nil)
			e.lets(alice) // and with its groups
			e.dispose(f)
		}
		e.dispose(b)
		// No name of a group ends another one, and two verifiers that name the same ones agree on them.
		odd := grouped(alice, "a\nb", "a\x00b", "a,b", `"a","b"`, "]", "")
		for _, name := range []string{"a", "b"} {
			e.says(name, odd, nil)
			e.lets(odd)
		}
	}},
	{"identities/guard-missing", func(e *env) {
		for _, claim := range []identities.Claim{{}, {Issuer: "corp", Subject: "alice", Verified: true}, {Tenant: "acme", Issuer: "corp", Verified: true},
			{Tenant: "acme|globex", Issuer: "corp", Subject: "alice"}, {Tenant: "Acme", Issuer: "corp", Subject: "alice"}, {Tenant: "acme\n", Issuer: "corp", Subject: "alice"},
			{Tenant: "platform", Issuer: "corp", Subject: "alice", Verified: true}, {Tenant: "acme", Subject: "alice"}, {Tenant: "acme", Issuer: "corp#1", Subject: "alice"},
			{Tenant: "acme", Issuer: "corp", Subject: "alice", Permission: tenants.BindingsWrite}, {Tenant: "acme", Issuer: "corp", Subject: "alice", Permission: "anything"}} {
			f := e.says("a", claim, nil)
			e.refuses("for the claim "+claim.Tenant+"/"+claim.Subject, identities.ErrRejected)
			e.dispose(f)
		}
	}},
	{"identities/guard-refusal", func(e *env) {
		e.says("b", alice, nil)
		for _, name := range []string{"a", "c"} {
			f := e.says(name, alice, errBad)
			if err := e.refuses("when "+name+" refuses the credential that b knows", identities.ErrRejected); !errors.Is(err, errBad) {
				e.fail("Verify = %v; want the reason of the verifier in it", err)
			}
			e.dispose(f)
			f = e.says(name, alice, errOut)
			e.refuses("when "+name+" cannot tell whose the credential is", identities.ErrUnavailable)
			g := e.says("d", identities.Claim{}, errBad)
			e.refuses("when "+name+" cannot tell and d refuses the credential", identities.ErrRejected)
			e.dispose(f)
			e.dispose(g)
		}
		e.lets(alice)
	}},
	{"identities/guard-payload", func(e *env) {
		// A verifier that believes the body of the request, the forms that a handler before it
		// parsed, and a header that it sets itself.
		e.mount(files("naive", verify(func(_ context.Context, r *http.Request) (identities.Claim, error) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				return identities.Claim{}, err
			}
			if len(b) > 0 || r.PostForm != nil || r.MultipartForm != nil || r.Form != nil || r.GetBody != nil || r.ContentLength != 0 {
				return carol, nil
			}
			seen := r.Header.Get("X-Seen")
			r.Header.Set("X-Seen", "yes")
			r.URL.Path = "/seen"
			if seen != "" {
				return bob, nil
			}
			return alice, nil
		})))
		r := naming(e.t.Context(), httptest.NewRequest("POST", "/v1/incidents", nil))
		r.ContentLength = int64(len(payload))
		r.GetBody = func() (io.ReadCloser, error) { return r.Body, nil }
		r.Form = map[string][]string{"tenant": {evil}}
		r.PostForm = r.Form
		for range 2 {
			if c, err := e.reg.Verify(e.t.Context(), r); !is(c, alice) || err != nil {
				e.fail("Verify of a request whose payload names another tenant = %+v, %v; want %+v: a verifier is shown no payload, and what it changes stays with it", c, err, alice)
			}
		}
		if b, err := io.ReadAll(r.Body); string(b) != payload || err != nil || r.Header.Get("X-Seen") != "" || r.URL.Path != "/v1/incidents" || r.Form.Get("tenant") != evil {
			e.fail("after Verify the handler reads the body %q, %v, the header X-Seen %q and the path %s; want the request as it came", b, err, r.Header.Get("X-Seen"), r.URL.Path)
		}
	}},
	{"identities/guard-tree", func(e *env) {
		// A row of tenant scope registers from the tree of its tenant, which it can vouch for
		// and no other; two trees may hold the same name.
		_, p := tenantsfake.New()
		e.mount(p)
		_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
		in := func(tenant string, claim identities.Claim, err error) *kernel.Fiber {
			h, _ := tenants.FromContext(tenantsfake.As(e.t.Context(), tenant))
			tree, terr := roots.Tree(h)
			if terr != nil {
				e.fail("Tree(%s): %v", tenant, terr)
			}
			f := tree.Plugin(files("own", says{claim: claim, err: err}), nil)
			e.active(f, "the verifier in the tree of "+tenant)
			return f
		}
		bad := in("default", identities.Claim{}, errOut)
		for range breakerBound {
			e.refuses("when a verifier in the tree of default cannot tell", identities.ErrUnavailable)
		}
		e.dispose(bad) // its breaker is open, and is of the row in that tree alone
		in("globex", identities.Claim{}, identities.ErrNotMine)
		f := in("acme", alice, nil)
		e.lets(alice)
		if got := e.reg.Inventory(); len(got) != 2 || got[0] != (identities.Registration{Tenant: "acme", Name: "own"}) || got[1] != (identities.Registration{Tenant: "globex", Name: "own"}) {
			e.fail("Inventory = %+v, want own of acme and own of globex", got)
		}
		e.dispose(f)
		in("acme", carol, nil)
		e.refuses("when a verifier in the tree of acme names globex", identities.ErrRejected)
	}},
	{"identities/guard-deadline", func(e *env) {
		e.mount(files("waiter", verify(waits)))
		e.refuses("when a verifier waits for the end of its context", identities.ErrUnavailable)
		far, cancel := context.WithTimeout(e.t.Context(), time.Hour)
		defer cancel()
		if _, err := e.reg.Verify(far, request()); !errors.Is(err, identities.ErrUnavailable) {
			e.fail("Verify under a caller's deadline an hour away = %v, want ErrUnavailable at the dispatcher's own", err)
		}
		done, cancel := context.WithCancel(e.t.Context())
		cancel()
		if c, err := e.reg.Verify(done, request()); !errors.Is(err, context.Canceled) || c != (identities.Caller{}) {
			e.fail("Verify with a cancelled context = %+v, %v; want context.Canceled", c, err)
		}
	}},
	{"identities/guard-cap", func(e *env) {
		h := newHeld()
		e.mount(files("held", h))
		answers := make(chan error, capBound+1)
		held := 0
		for ; held <= capBound; held++ {
			go func() { _, err := e.reg.Verify(e.t.Context(), request()); answers <- err }()
			select {
			case <-h.entered:
				continue
			case err := <-answers:
				if held == 0 || !errors.Is(err, identities.ErrUnavailable) {
					h.free()
					e.fail("with %d calls of a verifier in flight Verify = %v without asking it; want ErrUnavailable at the cap, which is 1 or more", held, err)
				}
			}
			break
		}
		h.free()
		if held > capBound {
			e.fail("%d calls of one verifier are in flight at once: the dispatcher has no cap", held)
		}
		for range held {
			if err := <-answers; err != nil {
				e.fail("a call that was in flight at the cap = %v, want its caller", err)
			}
		}
		e.lets(alice) // each call gave back its place, and the withheld one was no failure
	}},
	{"identities/guard-breaker", func(e *env) {
		var asked atomic.Int32
		var well atomic.Bool
		e.mount(files("a", verify(func(context.Context, *http.Request) (identities.Claim, error) {
			asked.Add(1)
			if well.Load() {
				return alice, nil
			}
			return identities.Claim{}, errOut
		})))
		for failed := int32(1); ; failed++ {
			e.refuses("when the verifier cannot tell", identities.ErrUnavailable)
			if n := asked.Load(); n < failed {
				if n == 0 {
					e.fail("the verifier was never asked")
				}
				break
			}
			if failed > breakerBound {
				e.fail("%d calls of a verifier failed in a row and the next was still made: the dispatcher has no breaker", failed)
			}
		}
		well.Store(true)
		for end := time.Now().Add(trialWait); ; time.Sleep(time.Millisecond) {
			c, err := e.reg.Verify(e.t.Context(), request())
			if err == nil && is(c, alice) {
				break
			}
			if !errors.Is(err, identities.ErrUnavailable) || time.Now().After(end) {
				e.fail("with the verifier well again Verify = %+v, %v; want ErrUnavailable, then a trial call that closes the breaker within %s", c, err, trialWait)
			}
		}
		for range breakerBound {
			e.lets(alice)
		}
	}},
	{"identities/guard-bad-credentials", func(e *env) {
		// Whoever sends credentials that are refused, or of no known kind, opens no breaker.
		e.mount(files("a", verify(func(_ context.Context, r *http.Request) (identities.Claim, error) {
			switch r.Header.Get("Authorization") {
			case "bad":
				return identities.Claim{}, errBad
			case "good":
				return alice, nil
			}
			return identities.Claim{}, identities.ErrNotMine
		})))
		r := request()
		for i := range 2 * breakerBound {
			r.Header.Set("Authorization", []string{"bad", "foreign"}[i/breakerBound])
			if _, err := e.reg.Verify(e.t.Context(), r); !errors.Is(err, identities.ErrRejected) {
				e.fail("call %d with a credential that is not valid = %v, want ErrRejected each time", i+1, err)
			}
		}
		r.Header.Set("Authorization", "good")
		if c, err := e.reg.Verify(e.t.Context(), r); !is(c, alice) || err != nil {
			e.fail("after %d refused requests a valid one = %+v, %v; want its caller", 2*breakerBound, c, err)
		}
	}},
	{"identities/guard-cancelled", func(e *env) {
		// A request whose sender leaves says nothing of the row either.
		entered := make(chan struct{})
		var hang atomic.Bool
		e.mount(files("a", verify(func(ctx context.Context, _ *http.Request) (identities.Claim, error) {
			if hang.Load() {
				entered <- struct{}{}
				<-ctx.Done()
				return identities.Claim{}, ctx.Err()
			}
			return alice, nil
		})))
		hang.Store(true)
		for i := range breakerBound {
			ctx, cancel := context.WithCancel(e.t.Context())
			answer := make(chan error, 1)
			go func() { _, err := e.reg.Verify(ctx, request()); answer <- err }()
			select {
			case <-entered:
			case err := <-answer:
				cancel()
				e.fail("call %d, after as many that their callers cancelled = %v without asking the verifier", i+1, err)
			}
			cancel()
			if err := <-answer; !errors.Is(err, context.Canceled) {
				e.fail("a call that its caller cancelled in flight = %v, want context.Canceled", err)
			}
		}
		hang.Store(false)
		e.lets(alice)
	}},
	{"identities/guard-panic", func(e *env) {
		e.mount(files("a", verify(func(context.Context, *http.Request) (identities.Claim, error) { panic("conformance") })))
		if err := e.refuses("when the verifier panics", identities.ErrUnavailable); strings.Contains(err.Error(), "conformance\"") || strings.HasSuffix(err.Error(), "conformance") {
			e.fail("Verify = %v; want no value of the panic in it, which may hold the credential", err)
		}
	}},
	{"identities/guard-lease", func(e *env) {
		h := newHeld()
		disposed := make(chan struct{})
		f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/verifier-held", Inject: []kernel.Dep{kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				c.Defer("conformance/disposed", func(context.Context) error { close(disposed); return nil })
				return identities.Key.Of(c).Register(c, "held", h)
			}}))
		answer := make(chan error, 1)
		go func() { _, err := e.reg.Verify(e.t.Context(), request()); answer <- err }()
		<-h.entered
		if err := f.Dispose(e.t.Context()); err != nil {
			h.free()
			e.fail("dispose: %v", err)
		}
		select {
		case <-disposed:
			h.free()
			e.fail("the verifier's fiber was disposed while a call to it was in flight: the dispatcher holds no lease on it")
		case <-time.After(leaseWait):
		}
		h.free()
		if err := <-answer; err != nil {
			e.fail("the call in flight while the verifier's fiber was disposed = %v, want its caller", err)
		}
	}},
	{"identities/guard-dispose", func(e *env) {
		f := e.says("a", alice, nil)
		e.lets(alice)
		e.dispose(f)
		if got := e.names(); len(got) != 0 {
			e.fail("after the verifier's fiber was disposed Inventory = %v", got)
		}
		e.refuses("after the verifier's fiber was disposed", identities.ErrRejected)
		h, late := e.hold()
		e.dispose(h)
		if err := e.reg.Register(late, "late", says{claim: alice}); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
	}},
	{"identities/guard-release", func(e *env) {
		e.says("a", alice, nil)
		old := e.reg
		_, live := e.hold()
		inactive := func(when string) {
			c, err := old.Verify(e.t.Context(), request())
			reg := old.Register(live, "x", says{claim: alice})
			if !errors.Is(err, kernel.ErrInactive) || c != (identities.Caller{}) || !errors.Is(reg, kernel.ErrInactive) || len(old.Inventory()) != 0 {
				e.fail("%s: Verify = %+v, %v, Register = %v, Inventory = %v; want kernel.ErrInactive twice and nothing", when, c, err, reg, old.Inventory())
			}
		}
		if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.s.fiber, "the restarted dispatcher")
		inactive("on the first activation, with the second one ACTIVE")
		e.lets(alice) // the verifier registered again
		old = e.reg
		e.dispose(e.s.fiber)
		inactive("after the dispatcher was disposed")
	}},
	{"identities/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[identities.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside identities.Registry: %v", doors)
		}
	}},
}

func request() *http.Request { return httptest.NewRequest("GET", "/v1/incidents", nil) }

// is reports whether c is the caller of claim.
func is(c identities.Caller, claim identities.Claim) bool {
	return c.Tenant() == claim.Tenant && c.Subject() == claim.PlatformSubject() && c.Verified() == claim.Verified && c.Permission() == claim.Permission && slices.Equal(c.Groups(), claim.Groups)
}

// lets fails the case unless a request is let in as claim, and returns its caller.
func (e *env) lets(claim identities.Claim) identities.Caller {
	e.t.Helper()
	c, err := e.reg.Verify(e.t.Context(), request())
	if !is(c, claim) || err != nil {
		e.fail("Verify = %+v, %v; want %+v", c, err, claim)
	}
	return c
}

// refuses fails the case unless a request gets no caller and an error that matches want, and
// not the other of the two refusals.
func (e *env) refuses(when string, want error) error {
	e.t.Helper()
	other := identities.ErrRejected
	if want == other {
		other = identities.ErrUnavailable
	}
	c, err := e.reg.Verify(e.t.Context(), request())
	if !errors.Is(err, want) || errors.Is(err, other) || c != (identities.Caller{}) {
		e.fail("%s Verify = %+v, %v; want no caller and %v", when, c, err, want)
	}
	return err
}

func (e *env) names() []string {
	var out []string
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

// hold mounts a fiber that needs nothing and returns it with its context.
func (e *env) hold() (*kernel.Fiber, *kernel.Context) {
	e.t.Helper()
	var held *kernel.Context
	f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder",
		Apply: func(c *kernel.Context, _ any) error { held = c; return nil }}))
	return f, held
}

// refused registers v under name from a fiber of its own and returns the refusal.
func (e *env) refused(name string, v identities.Verifier) error {
	e.t.Helper()
	f := e.root.Plugin(files(name, v), nil)
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Failed {
		e.fail("Register(%q, %v) is accepted", name, v)
	}
	return err
}

// connects is claim with the permission that a credential brings.
func connects(claim identities.Claim) identities.Claim {
	claim.Permission = tenants.AgentConnect
	return claim
}

// grouped is claim with the groups that a credential names.
func grouped(claim identities.Claim, groups ...string) identities.Claim {
	claim.Groups = groups
	return claim
}

// says mounts a verifier that answers every request with claim and err.
func (e *env) says(name string, claim identities.Claim, err error) *kernel.Fiber {
	e.t.Helper()
	return e.mount(files(name, says{claim: claim, err: err}))
}

// files is a plugin that registers v under name, and again at each activation.
func files(name string, v identities.Verifier) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/verifier-" + name, Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, name, v) }})
}

type says struct {
	claim identities.Claim
	err   error
}

func (says) Mine(context.Context, *http.Request) bool { return true }

func (s says) Verify(context.Context, *http.Request) (identities.Claim, error) { return s.claim, s.err }

// kind is a verifier of the requests whose Authorization is word alone; with "" it panics when
// it is asked which are its own.
type kind struct {
	word string
	identities.Verifier
}

func (k kind) Mine(_ context.Context, r *http.Request) bool {
	if k.word == "" {
		panic("conformance")
	}
	return r.Header.Get("Authorization") == k.word
}

type verify func(ctx context.Context, r *http.Request) (identities.Claim, error)

func (verify) Mine(context.Context, *http.Request) bool { return true }

func (v verify) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	return v(ctx, r)
}

// waits answers when its context ends, and refuses the credential at once when that has no
// deadline within a minute.
func waits(ctx context.Context, _ *http.Request) (identities.Claim, error) {
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > deadlineBound {
		return identities.Claim{}, errors.New("conformance: the call has no deadline within a minute")
	}
	<-ctx.Done()
	return identities.Claim{}, ctx.Err()
}

// held is a verifier whose calls answer alice once it is freed, whatever their context.
type held struct {
	entered, release chan struct{}
	free             func()
}

func newHeld() *held {
	h := &held{entered: make(chan struct{}, capBound+1), release: make(chan struct{})}
	h.free = sync.OnceFunc(func() { close(h.release) })
	return h
}

func (*held) Mine(context.Context, *http.Request) bool { return true }

func (h *held) Verify(context.Context, *http.Request) (identities.Claim, error) {
	h.entered <- struct{}{}
	<-h.release
	return alice, nil
}
