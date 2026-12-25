// SPDX-License-Identifier: Apache-2.0

package authkeys_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authkeys "github.com/mutex-solutions/aiops-platform/plugins/auth-keys"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	gatewayfake "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// every is how long a key is the newest one in these cases: the fake of jobs makes a run for each
// minute that went by, and a month has 43,200 of them.
const every = 6 * time.Hour

// refusing is a gateway whose Render fails while down is set.
type refusing struct {
	gateway.Gateway
	down *atomic.Bool
}

func (r refusing) Render(ctx context.Context) error {
	if r.down.Load() {
		return errors.New("the render cannot be asked for")
	}
	return r.Gateway.Render(ctx)
}

// dated are the tokens of the site, whose keys of ahead were published by a clock that ran so far ahead.
type dated struct {
	tokens.Tokens
	s *site
}

type datedKeys struct {
	tokens.Keys
	s *site
}

func (d dated) Keys() tokens.Keys { return datedKeys{d.Tokens.Keys(), d.s} }

func (d datedKeys) List(ctx context.Context) ([]tokens.SigningKey, error) {
	all, err := d.Keys.List(ctx)
	for i, k := range all {
		if by, ok := d.s.ahead.Load(k.Kid); ok {
			all[i].Published, all[i].NotBefore = k.Published.Add(by.(time.Duration)), k.NotBefore.Add(by.(time.Duration))
		}
	}
	return all, err
}

// site is the row with fakes around it, on one time.
type site struct {
	*testing.T
	root   *kernel.Root
	row    *kernel.Fiber
	clock  *clockfake.Clock
	jobs   *jobsfake.Fake
	issuer *tokensfake.Fake
	gate   *gatewayfake.Fake
	tokens tokens.Tokens

	ahead  sync.Map                        // by kid, how far ahead the clock ran that published it
	down   atomic.Bool                     // gateway.Render fails
	stuck  bool                            // a render that was asked for is not made
	serves func(renders []string) []string // what the ready replicas serve, a moment after a render
}

func newest(all []string) []string { return []string{all[len(all)-1], all[len(all)-1]} }

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t)}
	s.serves = newest
	var p [5]kernel.Plugin
	s.clock, p[0] = clockfake.NewAt(time.Now().UTC().Truncate(time.Second)) // where that of the tokens stands
	s.jobs, p[1] = jobsfake.NewWith(s.clock.Now)
	var issued tokens.Tokens
	var issuer kernel.Plugin
	s.issuer, issuer = tokensfake.New()
	kerneltest.Mount(kerneltest.New(t), issuer, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { issued = tokens.Key.Of(c); return nil }}))
	p[2] = kernel.Define(kernel.Plugin{ID: "test/tokens", Provides: []kernel.AnyKey{tokens.Key},
		Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, tokens.Tokens(dated{issued, s})) }})
	p[3] = kernel.Define(kernel.Plugin{ID: "test/platform", Provides: []kernel.AnyKey{sql.PlatformKey}, // whose methods the row never calls
		Apply: func(c *kernel.Context, _ any) error { return sql.PlatformKey.Provide(c, struct{ sql.Platform }{}) }})
	var real gateway.Gateway
	var gatePlugin kernel.Plugin
	s.gate, gatePlugin = gatewayfake.New()
	kerneltest.Mount(kerneltest.New(t), gatePlugin, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { real = gateway.Key.Of(c); return nil }}))
	p[4] = kernel.Define(kernel.Plugin{ID: "test/gateway", Provides: []kernel.AnyKey{gateway.Key},
		Apply: func(c *kernel.Context, _ any) error { return gateway.Key.Provide(c, refusing{real, &s.down}) }})
	kerneltest.Mount(s.root, append(p[:], kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.tokens = tokens.Key.Of(c); return nil }}))...)
	return s
}

// start mounts the row, or mounts it again with another config, and waits for its first step.
func (s *site) start(config map[string]any) {
	s.Helper()
	if config == nil {
		config = map[string]any{}
	}
	config["every"] = every.String()
	if s.row != nil {
		if err := errors.Join(s.row.Dispose(s.Context()), s.row.Await(s.Context())); err != nil {
			s.Fatal(err)
		}
	}
	s.row = s.root.Plugin(authkeys.Plugin, config)
	if err := errors.Join(s.row.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
	// The step runs beside the row, and takes no time of the clock. No replica serves its render
	// before pass, so what the step does behind it changes nothing.
	for tries := 0; !s.down.Load() && (!s.gate.Asked() || slices.ContainsFunc(s.list(), func(k tokens.SigningKey) bool { return k.Rendered.IsZero() })); tries++ {
		if tries > 5000 {
			s.Fatal("the row asked for no render at its start")
		}
		time.Sleep(time.Millisecond)
	}
	s.settle()
}

// settle makes the render that waits, with the keys as they are now.
func (s *site) settle() {
	s.Helper()
	if s.stuck {
		return
	}
	var kids []string
	for _, k := range s.list() {
		kids = append(kids, k.Kid)
	}
	s.gate.SetKeys(kids...)
	s.gate.Settle()
}

// pass lets the time go by, minute by minute, with what the row does in each.
func (s *site) pass(d time.Duration) {
	s.Helper()
	for ; d > 0; d -= time.Minute {
		if all := s.gate.Renders(); len(all) > 0 {
			s.gate.SetReplicas(s.serves(all)...)
		}
		s.issuer.Advance(time.Minute)
		s.clock.Advance(time.Minute)
		if _, err := s.jobs.RunDue(s.Context()); err != nil {
			s.Fatal(err)
		}
		s.settle()
	}
}

// jump is pass with nothing done but in the last minute.
func (s *site) jump(d time.Duration) {
	s.Helper()
	s.issuer.Advance(d - time.Minute)
	s.clock.Advance(d - time.Minute)
	s.pass(time.Minute)
}

func (s *site) list() []tokens.SigningKey {
	s.Helper()
	all, err := s.tokens.Keys().List(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	return all
}

// of are the keys of the purpose, newest first.
func (s *site) of(p tokens.Purpose) []tokens.SigningKey {
	s.Helper()
	return slices.DeleteFunc(s.list(), func(k tokens.SigningKey) bool { return k.Purpose != p })
}

// signs returns the kid that signs for the purpose now, "" for none.
func (s *site) signs(p tokens.Purpose) string {
	s.Helper()
	k, err := tokens.Signer(s.list(), p, s.clock.Now())
	if err != nil && !errors.Is(err, tokens.ErrNoKey) {
		s.Fatal(err)
	}
	return k.Kid
}

var purposes = []tokens.Purpose{tokens.Edge, tokens.Admins}

// A site with no key makes one for each issuer at once, and one render brings both. A key is
// published when the replicas serve it, and signs the margin later and not before.
func TestTheFirstKeys(t *testing.T) {
	s := newSite(t)
	s.start(nil)
	for _, p := range purposes {
		if k := s.of(p); len(k) != 1 || k[0].Rendered.IsZero() || !k[0].Published.IsZero() {
			t.Errorf("the keys of %s before a replica was asked: %+v", p, k)
		}
	}
	if n := len(s.gate.Renders()); n != 1 {
		t.Errorf("%d renders for the two first keys, want 1", n)
	}
	s.pass(time.Minute)
	for _, p := range purposes {
		k := s.of(p)
		if len(k) != 1 || k[0].Published.IsZero() || k[0].NotBefore.Sub(k[0].Published) != tokens.MinMargin {
			t.Fatalf("the keys of %s once the replicas serve them: %+v", p, k)
		}
		if kid := s.signs(p); kid != "" {
			t.Errorf("the key of %s signs before its margin", p)
		}
	}
	s.pass(tokens.MinMargin)
	if _, err := s.tokens.MintAdmin(t.Context(), time.Minute); err != nil {
		t.Errorf("an administrator's token behind the margin: %v", err)
	}
	if s.signs(tokens.Edge) == "" {
		t.Error("the key of the edge does not sign behind its margin")
	}
	s.pass(time.Hour)
	if n := len(s.gate.Renders()); n != 1 || len(s.list()) != 2 {
		t.Errorf("an hour in which nothing is due made %d renders and %d keys", n-1, len(s.list())-2)
	}
}

// running is a site whose first keys sign.
func running(t *testing.T) *site {
	t.Helper()
	s := newSite(t)
	s.start(nil)
	s.pass(time.Minute + tokens.MinMargin)
	if s.signs(tokens.Edge) == "" || s.signs(tokens.Admins) == "" {
		t.Fatal("the first keys do not sign")
	}
	return s
}

// Every so often each key gets a successor. The old one signs until that takes over
// and stays in the key set for a token of it that is left, and then it goes, from the gateway too.
func TestAKeyIsReplaced(t *testing.T) {
	s := running(t)
	old := map[tokens.Purpose]string{tokens.Edge: s.signs(tokens.Edge), tokens.Admins: s.signs(tokens.Admins)}
	s.jump(every - 10*time.Minute)
	if n := len(s.list()); n != 2 {
		t.Fatalf("%d keys before they are due, want 2", n)
	}
	s.pass(6 * time.Minute) // the keys were published five minutes ago when running returned
	for _, p := range purposes {
		k := s.of(p)
		if len(k) != 2 || k[0].Published.IsZero() || k[1].Kid != old[p] {
			t.Fatalf("the keys that are due of %s are %+v", p, k)
		}
		if s.signs(p) != old[p] {
			t.Errorf("the new key of %s signs within its margin", p)
		}
		if want := k[0].NotBefore.Add(tokens.TTL + tokens.Skew); !k[1].RetireAfter.Equal(want) {
			t.Errorf("the old key of %s ends at %s, want %s", p, k[1].RetireAfter, want)
		}
	}
	s.pass(tokens.MinMargin)
	for _, p := range purposes {
		if kid := s.signs(p); kid == "" || kid == old[p] {
			t.Errorf("the key of %s that signs behind the margin is %q", p, kid)
		}
	}
	before := len(s.gate.Renders())
	s.pass(tokens.TTL + tokens.Skew + time.Minute)
	if n := len(s.list()); n != 2 {
		t.Errorf("%d keys once the old ones have ended, want 2", n)
	}
	if n := len(s.gate.Renders()); n != before+1 {
		t.Errorf("the gateway was rendered %d times without the ended keys, want once", n-before)
	}
}

// The clock ran hours ahead when the first keys were published, and is right again. They sign once that
// time comes round, so the row makes another one for each issuer, which signs behind its margin.
func TestAKeyOfTheFutureIsReplaced(t *testing.T) {
	s := running(t)
	old := s.signs(tokens.Edge)
	for _, k := range s.list() {
		s.ahead.Store(k.Kid, 7*time.Hour)
	}
	if s.signs(tokens.Edge) != "" {
		t.Fatal("a key signs before its time")
	}
	s.pass(2*time.Minute + tokens.MinMargin)
	for _, p := range purposes {
		if kid := s.signs(p); kid == "" || kid == old {
			t.Errorf("behind the margin the key of %s that signs is %q", p, kid)
		}
	}
	s.pass(10 * time.Minute)
	if n := len(s.list()); n > 4 {
		t.Errorf("the row goes on making keys: there are %d", n)
	}
}

// The time of a key that a clock published which ran some minutes ahead comes round while its successor
// signs. Once a key signs again there is one for each minute after.
func TestSigningGoesOnWhenTheTimeOfAnOldKeyComes(t *testing.T) {
	for _, by := range []time.Duration{2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 18 * time.Minute, 7 * time.Hour} {
		s := running(t)
		for _, k := range s.list() {
			s.ahead.Store(k.Kid, by)
		}
		for _, p := range purposes {
			if s.signs(p) != "" {
				t.Fatalf("%s ahead: a key of %s signs before its time", by, p)
			}
		}
		began := map[tokens.Purpose]bool{}
		for minute := range 45 {
			s.pass(time.Minute)
			for _, p := range purposes {
				signs := s.signs(p) != ""
				if began[p] = began[p] || signs; began[p] && !signs || !signs && minute > 7 {
					t.Errorf("%s ahead: in the minute %d no key of %s signs", by, minute+1, p)
				}
			}
		}
	}
}

// Whatever keeps the render of a new key from every replica, the key is never published and the one
// before it goes on, for as long as that lasts; once it is mended the rotation ends by itself.
func TestAFailedRenderLeavesTheKeyUnpublished(t *testing.T) {
	for _, c := range []struct {
		name        string
		fails, ends func(*site)
	}{
		{"the render cannot be asked for", func(s *site) { s.down.Store(true) }, func(s *site) { s.down.Store(false) }},
		{"the render is not made", func(s *site) { s.stuck = true }, func(s *site) { s.stuck = false; s.settle() }},
		{"a replica keeps the render before it", func(s *site) { s.serves = func(all []string) []string { return []string{all[len(all)-1], all[0]} } }, func(s *site) { s.serves = newest }},
		{"no replica is ready", func(s *site) { s.serves = func([]string) []string { return nil } }, func(s *site) { s.serves = newest }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := running(t)
			old := map[tokens.Purpose]string{tokens.Edge: s.signs(tokens.Edge), tokens.Admins: s.signs(tokens.Admins)}
			c.fails(s)
			s.jump(every)
			s.pass(time.Hour)
			waits := map[tokens.Purpose]string{}
			for _, p := range purposes {
				k := s.of(p)
				if len(k) != 2 || !k[0].Published.IsZero() || !k[1].RetireAfter.IsZero() || s.signs(p) != old[p] {
					t.Fatalf("with a render that does not land the keys of %s are %+v, and %q signs", p, k, s.signs(p))
				}
				waits[p] = k[0].Kid
			}
			c.ends(s)
			s.pass(2*time.Minute + tokens.MinMargin)
			for _, p := range purposes {
				if s.signs(p) != waits[p] {
					t.Errorf("behind the failure %q signs for %s, want the key that waited, %q", s.signs(p), p, waits[p])
				}
			}
		})
	}
}

// A key that is compromised goes as soon as the row runs with its id, with every token that it
// signed, and the gateway is rendered without it. Its successor does not wait until it is due.
func TestACompromisedKeyIsDroppedAtOnce(t *testing.T) {
	s := running(t)
	lost, kept := s.signs(tokens.Edge), s.signs(tokens.Admins)
	acme := tenantsfake.As(t.Context(), "acme")
	_, raw, err := s.tokens.MintService(acme, tokens.ServiceSpec{Name: "dashboards", Scopes: []string{"metrics:read"}})
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"drop": []any{lost}}
	s.start(config)
	if _, err := s.tokens.Verify(t.Context(), raw, tokens.Audience); !errors.Is(err, tokens.ErrRefused) {
		t.Errorf("a token of the dropped key: %v; want a refusal", err)
	}
	k := s.of(tokens.Edge)
	if len(k) != 1 || k[0].Kid == lost || !k[0].Published.IsZero() || s.signs(tokens.Admins) != kept || len(s.of(tokens.Admins)) != 1 {
		t.Fatalf("behind the drop the keys are %+v", s.list())
	}
	if v, there, err := gatewayOf(s).Version(t.Context(), k[0].Kid); err != nil || !there || v != s.gate.Renders()[len(s.gate.Renders())-1] {
		t.Errorf("the render without the key does not bring its successor: %q, %t, %v", v, there, err)
	}
	s.pass(time.Minute + tokens.MinMargin)
	if s.signs(tokens.Edge) != k[0].Kid {
		t.Error("the successor of a dropped key does not sign behind its margin")
	}
	s.start(config) // the id stays in the config
	s.pass(time.Hour)
	if s.signs(tokens.Edge) != k[0].Kid || len(s.list()) != 2 {
		t.Errorf("an id that is gone already changed the keys to %+v", s.list())
	}
}

// A drop whose render could not be asked for is not forgotten: the gateway would go on to take the
// tokens of the key.
func TestADropIsRenderedInTheEnd(t *testing.T) {
	s := running(t)
	s.down.Store(true)
	before := len(s.gate.Renders())
	s.start(map[string]any{"drop": []any{s.signs(tokens.Edge)}})
	s.pass(3 * time.Minute)
	if n := len(s.gate.Renders()); n != before {
		t.Fatalf("%d renders while none can be asked for", n-before)
	}
	s.down.Store(false)
	s.pass(time.Minute)
	if n := len(s.gate.Renders()); n != before+1 {
		t.Errorf("%d renders once one can be asked for, want 1", n-before)
	}
}

func gatewayOf(s *site) (g gateway.Gateway) {
	s.Helper()
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/gateway-reader", Inject: []kernel.Dep{kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { g = gateway.Key.Of(c); return nil }}))
	return g
}

func TestConfig(t *testing.T) {
	if got, err := authkeys.Plugin.Decode(nil); err != nil || got.(*authkeys.Config).Every != 30*24*time.Hour || got.(*authkeys.Config).Margin != tokens.MinMargin {
		t.Errorf("the default config is %+v, %v; want a new key each month and the margin of the gateway", got, err)
	}
	for _, c := range []struct {
		config map[string]any
		says   string
	}{
		{nil, ""},
		{map[string]any{"every": "1h", "margin": "10m"}, ""},
		{map[string]any{"margin": "299s"}, "margin is"},
		{map[string]any{"every": "6m", "margin": "10m"}, "every is"},
		{map[string]any{"drop": []any{""}}, "an empty id"},
	} {
		_, err := authkeys.Plugin.Decode(c.config)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%v: %v; want %q", c.config, err, c.says)
		}
	}
}
