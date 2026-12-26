// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the tokens definition: ADR-001 decision 5 row by row, the
// life of each credential and of a signing key, and that no credential of one tenant opens
// anything of another (04-c3-agent-fleet-gateway.md section 8). It reads the tokens with the
// standard library, against the key set that the provider publishes. Each case mounts a
// provider of its own.
package conformance

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, in a process of the role, worker
// or edge. The tenants acme and globex are active, and no key is there.
type Mount func(t *testing.T, role string) *Site

// Site is one mounted provider.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Advance moves the clock of the provider, and has it do what fell due meanwhile.
	Advance func(d time.Duration)
	// Suspend makes the tenant one that is not active.
	Suspend func(tenant string)
	// Raised returns the payload of each event of the topic so far, with the tenant before it, "" for the platform.
	Raised func(topic string) []string
}

const a, b = "acme", "globex"

type env struct {
	*testing.T
	*Site
	v tokens.Tokens
}

func (e *env) as(tenant string) context.Context { return tenantsfake.As(e.Context(), tenant) }

func (e *env) is(what string, err, want error) {
	e.Helper()
	if !errors.Is(err, want) || want == nil && err != nil {
		e.Errorf("%s = %v, want %v", what, err, want)
	}
}

func (e *env) must(what string, err error) {
	e.Helper()
	if err != nil {
		e.Fatalf("%s: %v", what, err)
	}
}

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "tokens", "obligations", "guard")
	with := func(t *testing.T, role string, keys ...tokens.Purpose) *env {
		s := mount(t, role)
		_, _, v := deftest.Consume(t, s.Root, tokens.Key)
		e := &env{t, s, v}
		for _, p := range keys {
			e.published(p)
		}
		return e
	}
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*env)
		}{
			{"tokens.O1 a bootstrap token has an end, a number of uses and a CIDR", bootstrapLife},
			{"tokens.O2 a credential of one tenant is nothing under another", otherTenant},
			{"tokens.O3 fifty enrolments at once stay within max_uses", fifty},
			{"tokens.O4 the token of an agent", agentToken},
			{"tokens.O5 a revoked agent and a suspended tenant are refused", revokedAndSuspended},
			{"tokens.O6 a rotation, by what its line holds", rotation},
			{"tokens.O7 a secret that nobody used for a day is dropped", abandoned},
			{"tokens.O8 an enrolment, by the lines of the agent", enrolment},
			{"tokens.O9 three machines of one id enrol before they ask for tokens", threeMachines},
			{"tokens.O10 a host that is off for an hour keeps its secret", offForAnHour},
			{"tokens.O11 two enrolments at once", atOnce},
			{"tokens.O12 an operator ends a secret, a line and an agent", operator},
			{"tokens.O13 an agent over its budget gets its token and raises an alert", overBudget},
			{"tokens.O14 a service token", serviceToken},
			{"tokens.O15 a denied token stays denied until its end", denylist},
			{"tokens.O16 Verify takes what the provider signed and nothing else", verify},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(with(t, "worker", tokens.Edge)) })
		}
		rec.Run(t, "tokens.O17 a key signs after its publication and its margin, and ends behind its last token", func(t *testing.T) { rotationOfKeys(with(t, "worker")) })
		rec.Run(t, "tokens.O18 a dropped key ends its tokens", func(t *testing.T) { drop(with(t, "worker", tokens.Edge)) })
		rec.Run(t, "tokens.O19 an administrator has an issuer and a key set apart", func(t *testing.T) { admin(with(t, "worker", tokens.Edge, tokens.Admins)) })
		rec.Run(t, "tokens.O20 the key of the administrators is of the worker role alone", func(t *testing.T) { edgeRole(with(t, "edge", tokens.Edge)) })
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "tokens.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(with(t, "worker", tokens.Edge)) })
		rec.Run(t, "tokens.G2 no side door", func(t *testing.T) {
			e := with(t, "worker")
			if doors := deftest.SideDoors[tokens.Tokens](e.v); len(doors) > 0 {
				t.Errorf("provided value methods outside tokens.Tokens: %v", doors)
			}
			if doors := deftest.SideDoors[tokens.Keys](e.v.Keys()); len(doors) > 0 {
				t.Errorf("Keys has methods outside tokens.Keys: %v", doors)
			}
		})
		rec.Run(t, "tokens.G3 a call of a tenant needs a handle", func(t *testing.T) {
			for name, err := range ofTenant(with(t, "worker", tokens.Edge), t.Context()) {
				if !errors.Is(err, tenants.ErrNoTenant) {
					t.Errorf("%s with no handle = %v, want ErrNoTenant", name, err)
				}
			}
		})
	})
}

// token is a new bootstrap token of the tenant with n uses.
func (e *env) token(tenant string, n int) (tokens.Bootstrap, string) {
	e.Helper()
	b, raw, err := e.v.CreateBootstrap(e.as(tenant), tokens.BootstrapSpec{TTL: 100 * 24 * time.Hour, MaxUses: n})
	e.must("CreateBootstrap", err)
	return b, raw
}

func (e *env) grant(tenant string, n int) tokens.Grant {
	e.Helper()
	_, raw := e.token(tenant, n)
	g, err := e.v.CheckBootstrap(e.Context(), raw, netip.Addr{})
	e.must("CheckBootstrap", err)
	return g
}

func host(tenant string) tokens.Agent {
	return tokens.Agent{ID: tokens.NewClientID(tenant), Kind: tokens.Host}
}

func (e *env) issue(g tokens.Grant, agent tokens.Agent) string {
	e.Helper()
	s, err := e.v.Issue(e.Context(), g, agent)
	e.must("Issue", err)
	return s
}

func (e *env) ask(id, secret string) error {
	_, err := e.v.Token(e.Context(), id, secret, []string{"fleet"})
	return err
}

// asks wants each of the secrets to get a token, or none.
func (e *env) asks(what string, want error, id string, secrets ...string) {
	e.Helper()
	for i, s := range secrets {
		if err := e.ask(id, s); !errors.Is(err, want) || want == nil && err != nil {
			e.Errorf("%s: a token for secret %d = %v, want %v", what, i+1, err, want)
		}
	}
}

func (e *env) checks(what string, want error, id string, secrets ...string) {
	e.Helper()
	for i, s := range secrets {
		e.is(what+": the check of secret "+string(rune('1'+i)), e.v.CheckClient(e.Context(), id, s), want)
	}
}

func bootstrapLife(e *env) {
	spec := tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 2, CIDR: netip.MustParsePrefix("192.0.2.17/24"), Attributes: map[string]string{"env": "prod"}}
	made, raw, err := e.v.CreateBootstrap(e.as(a), spec)
	e.must("CreateBootstrap", err)
	if tenant, _, ok := tokens.ParseBootstrap(raw); !ok || tenant != a || made.ID == "" || strings.Contains(raw, made.ID) || made.Uses != 0 {
		e.Fatalf("the token is %+v, and its text names %q", made, tenant)
	}
	in, out := netip.MustParseAddr("192.0.2.200"), netip.MustParseAddr("192.0.3.1")
	for _, from := range []netip.Addr{in, netip.AddrFrom16(in.As16())} {
		if g, err := e.v.CheckBootstrap(e.Context(), raw, from); err != nil || g.Tenant != a || g.ID != made.ID || g.Attributes["env"] != "prod" {
			e.Errorf("CheckBootstrap from %s = %+v, %v", from, g, err)
		}
	}
	for _, from := range []netip.Addr{out, {}, netip.MustParseAddr("2001:db8::1")} {
		_, err := e.v.CheckBootstrap(e.Context(), raw, from)
		e.is("CheckBootstrap from "+from.String(), err, tokens.ErrAddress)
	}
	wrong := tokens.BootstrapToken(a, tokens.NewSecret())
	for _, text := range []string{"", wrong, raw[:len(raw)-1], raw + "x", "Bearer " + raw, tokens.BootstrapToken("nobody", tokens.NewSecret()), tokens.BootstrapToken("platform", tokens.NewSecret())} {
		_, err := e.v.CheckBootstrap(e.Context(), text, in)
		e.is("CheckBootstrap of another text", err, tokens.ErrRefused)
	}
	g, err := e.v.CheckBootstrap(e.Context(), raw, in) // the checks counted no use
	e.must("CheckBootstrap", err)
	e.issue(g, host(a))
	e.issue(g, host(a))
	_, err = e.v.CheckBootstrap(e.Context(), raw, in)
	e.is("CheckBootstrap of a token that is spent", err, tokens.ErrSpent)
	_, err = e.v.Issue(e.Context(), g, host(a))
	e.is("Issue with a token that is spent", err, tokens.ErrSpent)

	_, raw, err = e.v.CreateBootstrap(e.as(a), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	e.must("CreateBootstrap", err)
	g, err = e.v.CheckBootstrap(e.Context(), raw, out)
	e.must("CheckBootstrap of a token with no CIDR", err)
	e.Advance(time.Hour)
	_, err = e.v.CheckBootstrap(e.Context(), raw, in)
	e.is("CheckBootstrap after the TTL", err, tokens.ErrRefused)
	_, err = e.v.Issue(e.Context(), g, host(a))
	e.is("Issue after the TTL", err, tokens.ErrRefused)

	gone, raw := e.token(a, 9)
	g, err = e.v.CheckBootstrap(e.Context(), raw, in)
	e.must("CheckBootstrap", err)
	agent := host(a)
	secret := e.issue(g, agent)
	e.must("RevokeBootstrap", e.v.RevokeBootstrap(e.as(a), gone.ID))
	_, err = e.v.CheckBootstrap(e.Context(), raw, in)
	e.is("CheckBootstrap of a deleted token", err, tokens.ErrRefused)
	_, err = e.v.Issue(e.Context(), g, host(a))
	e.is("Issue with a token that was deleted after the check", err, tokens.ErrRefused)
	e.is("a second RevokeBootstrap", e.v.RevokeBootstrap(e.as(a), gone.ID), tokens.ErrNotFound)
	e.asks("the agent of a deleted token", nil, agent.ID, secret)

	for name, bad := range map[string]tokens.BootstrapSpec{"no TTL": {MaxUses: 1}, "no use": {TTL: time.Hour}, "an attribute of the agent": {TTL: time.Hour, MaxUses: 1, Attributes: map[string]string{"host.arch": "x"}}} {
		_, _, err := e.v.CreateBootstrap(e.as(a), bad)
		e.is("CreateBootstrap with "+name, err, tokens.ErrInvalid)
	}
	for name, bad := range map[string]tokens.Agent{"no id": {Kind: tokens.Host}, "an agent of another tenant": host(b), "no kind": {ID: tokens.NewClientID(a)}} {
		_, err := e.v.Issue(e.Context(), e.grant(a, 1), bad)
		e.is("Issue for "+name, err, tokens.ErrInvalid)
	}
}

func otherTenant(e *env) {
	made, raw := e.token(a, 9)
	_, secret, _ := tokens.ParseBootstrap(raw)
	_, err := e.v.CheckBootstrap(e.as(b), tokens.BootstrapToken(b, secret), netip.Addr{})
	e.is("the bootstrap token of acme under globex", err, tokens.ErrRefused)
	if g, err := e.v.CheckBootstrap(e.as(b), raw, netip.Addr{}); err != nil || g.Tenant != a {
		e.Errorf("the tenant of a bootstrap token is %q, %v; want the one that it names", g.Tenant, err)
	}
	agent := host(a)
	held := e.issue(tokens.Grant{Tenant: a, ID: made.ID}, agent)
	_, uuid, _ := strings.Cut(agent.ID, ".")
	theirs := b + "." + uuid
	e.asks("the client of acme under globex", tokens.ErrRefused, theirs, held)
	_, err = e.v.Reissue(e.as(b), theirs, held, 0)
	e.is("a rotation of the client of acme under globex", err, tokens.ErrRefused)
	_, err = e.v.Issue(e.Context(), tokens.Grant{Tenant: b, ID: made.ID}, tokens.Agent{ID: theirs, Kind: tokens.Host})
	e.is("Issue under globex with the token of acme", err, tokens.ErrRefused)
	s, _, err := e.v.MintService(e.as(a), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	e.must("MintService", err)
	for name, err := range map[string]error{"RevokeBootstrap": e.v.RevokeBootstrap(e.as(b), made.ID), "Revoke": e.v.Revoke(e.as(b), agent.ID), "Retire": e.v.Retire(e.as(b), agent.ID, 1, false),
		"SetPods": e.v.SetPods(e.as(b), agent.ID, 1), "RevokeService": e.v.RevokeService(e.as(b), s.ID)} {
		e.is(name+" by globex of what is of acme", err, tokens.ErrNotFound)
	}
	_, err = e.v.Client(e.as(b), agent.ID)
	e.is("Client of acme for globex", err, tokens.ErrNotFound)
	e.asks("the client of acme", nil, agent.ID, held)
}

func fifty(e *env) {
	const all, uses = 50, 20
	g := e.grant(a, uses)
	secrets, errs := make([]string, all), make([]error, all)
	agents := make([]tokens.Agent, all)
	var wg sync.WaitGroup
	for i := range all {
		agents[i] = host(a)
		wg.Go(func() { secrets[i], errs[i] = e.v.Issue(e.Context(), g, agents[i]) })
	}
	wg.Wait()
	given := 0
	for i := range all {
		if errs[i] == nil {
			given++
			e.asks("an agent of the fifty", nil, agents[i].ID, secrets[i])
			continue
		}
		e.is("Issue beyond max_uses", errs[i], tokens.ErrSpent)
		_, err := e.v.Client(e.as(a), agents[i].ID)
		e.is("the client of a refused enrolment", err, tokens.ErrNotFound)
	}
	if given != uses {
		e.Errorf("%d of %d enrolments got a secret, want %d", given, all, uses)
	}
}

func revokedAndSuspended(e *env) {
	g := e.grant(a, 9)
	agent, other := host(a), host(a)
	secret, keeps := e.issue(g, agent), e.issue(g, other)
	e.asks("before the revocation", nil, agent.ID, secret)
	e.must("Revoke", e.v.Revoke(e.as(a), agent.ID))
	e.must("a second Revoke", e.v.Revoke(e.as(a), agent.ID))
	e.asks("a revoked agent", tokens.ErrRevoked, agent.ID, secret)
	e.asks("a revoked agent with another secret", tokens.ErrRefused, agent.ID, tokens.NewSecret())
	_, err := e.v.Reissue(e.Context(), agent.ID, secret, 0)
	e.is("a rotation of a revoked agent", err, tokens.ErrRevoked)
	_, err = e.v.Issue(e.Context(), g, agent)
	e.is("Issue for a revoked agent", err, tokens.ErrRevoked)
	early := host(a) // between the two writes of its enrolment
	e.must("Revoke of an agent with no client", e.v.Revoke(e.as(a), early.ID))
	_, err = e.v.Issue(e.Context(), g, early)
	e.is("Issue for an agent that was revoked before it had a client", err, tokens.ErrRevoked)

	_, raw := e.token(a, 9)
	_, service, err := e.v.MintService(e.as(a), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	e.must("MintService", err)
	theirs, their := host(b), e.grant(b, 1)
	theirSecret := e.issue(their, theirs)
	e.Suspend(a)
	e.asks("an agent of a suspended tenant", tokens.ErrSuspended, other.ID, keeps)
	if err := e.ask(other.ID, tokens.NewSecret()); errors.Is(err, tokens.ErrSuspended) || !errors.Is(err, tokens.ErrRefused) {
		e.Errorf("a wrong secret in a suspended tenant = %v, which says more than that it is refused", err)
	}
	_, err = e.v.CheckBootstrap(e.Context(), raw, netip.Addr{})
	e.is("a bootstrap token of a suspended tenant", err, tokens.ErrSuspended)
	_, err = e.v.Issue(e.Context(), g, host(a))
	e.is("Issue in a suspended tenant", err, tokens.ErrSuspended)
	_, _, err = e.v.MintService(e.as(a), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	e.is("MintService in a suspended tenant", err, tokens.ErrSuspended)
	_, err = e.v.Verify(e.Context(), service, tokens.Audience)
	e.is("the service token of a suspended tenant", err, tokens.ErrSuspended)
	e.asks("an agent of another tenant", nil, theirs.ID, theirSecret)
}

func released(e *env) {
	g := e.grant(a, 9)
	agent := host(a)
	secret := e.issue(g, agent)
	keys := e.v.Keys()
	deftest.Dispose(e, e.Root, e.Provider)
	calls := ofTenant(e, e.as(a))
	_, calls["CheckBootstrap"] = e.v.CheckBootstrap(e.Context(), "", netip.Addr{})
	_, calls["Issue"] = e.v.Issue(e.Context(), g, agent)
	calls["CheckClient"] = e.v.CheckClient(e.Context(), agent.ID, secret)
	_, calls["Reissue"] = e.v.Reissue(e.Context(), agent.ID, secret, 0)
	calls["Token"] = e.ask(agent.ID, secret)
	_, calls["MintAdmin"] = e.v.MintAdmin(e.Context(), time.Minute)
	_, calls["Verify"] = e.v.Verify(e.Context(), "", tokens.Audience)
	_, calls["JWKS"] = e.v.JWKS(e.Context())
	_, calls["AdminJWKS"] = e.v.AdminJWKS(e.Context())
	_, calls["Denylist"] = e.v.Denylist(e.Context())
	_, calls["Keys.List"] = keys.List(e.Context())
	_, calls["Keys.Next"] = keys.Next(e.Context(), tokens.Edge)
	calls["Keys.Rendered"] = keys.Rendered(e.Context(), "k")
	calls["Keys.Publish"] = keys.Publish(e.Context(), "k", tokens.MinMargin)
	_, calls["Keys.Retire"] = keys.Retire(e.Context())
	calls["Keys.Drop"] = keys.Drop(e.Context(), "k")
	for name, err := range calls {
		if !errors.Is(err, kernel.ErrInactive) {
			e.Errorf("%s after release = %v, want ErrInactive", name, err)
		}
	}
}

// ofTenant calls each method that is for the tenant of ctx.
func ofTenant(e *env, ctx context.Context) map[string]error {
	id := tokens.NewClientID(a)
	_, _, create := e.v.CreateBootstrap(ctx, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	_, client := e.v.Client(ctx, id)
	_, _, service := e.v.MintService(ctx, tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	return map[string]error{"CreateBootstrap": create, "RevokeBootstrap": e.v.RevokeBootstrap(ctx, "x"), "Client": client, "SetPods": e.v.SetPods(ctx, id, 1),
		"Retire": e.v.Retire(ctx, id, 1, false), "Revoke": e.v.Revoke(ctx, id), "MintService": service, "RevokeService": e.v.RevokeService(ctx, "x")}
}

func overBudget(e *env) {
	g := e.grant(a, 9)
	alerts := func(id string) (n int) {
		for _, r := range e.Raised(tokens.OverBudgetTopic) {
			if strings.HasPrefix(r, a+" ") && strings.Contains(r, id) {
				n++
			}
		}
		return n
	}
	asks := func(agent tokens.Agent, secret string, n int) {
		e.Helper()
		for range n {
			e.asks("an agent whatever its budget", nil, agent.ID, secret)
		}
	}
	h := host(a)
	secret := e.issue(g, h)
	asks(h, secret, 10)
	if n := alerts(h.ID); n != 0 {
		e.Errorf("a host that starts raises %d alerts", n)
	}
	asks(h, secret, 10)
	if n := alerts(h.ID); n != 1 {
		e.Errorf("a host with twice its budget raises %d alerts, want one", n)
	}
	e.Advance(3 * tokens.TTL)
	for range 4 { // a fleet at its rate
		asks(h, secret, 5)
		e.Advance(tokens.TTL)
	}
	if n := alerts(h.ID); n != 1 {
		e.Errorf("a host at its rate raises %d alerts more", n-1)
	}

	c := tokens.Agent{ID: tokens.NewClientID(a), Kind: tokens.Cluster, Pods: 3}
	secret = e.issue(g, c)
	asks(c, secret, 12)
	if n := alerts(c.ID); n != 0 {
		e.Errorf("a cluster of 3 pods that starts raises %d alerts", n)
	}
	asks(c, secret, 1)
	if n := alerts(c.ID); n != 1 {
		e.Errorf("a cluster over its budget raises %d alerts, want one", n)
	}
	e.must("SetPods", e.v.SetPods(e.as(a), c.ID, 10))
	e.Advance(2 * tokens.TTL)
	asks(c, secret, 40)
	if n := alerts(c.ID); n != 1 {
		e.Errorf("a cluster of 10 pods that starts raises %d alerts", n-1)
	}
	e.is("SetPods of a host", e.v.SetPods(e.as(a), h.ID, 2), tokens.ErrInvalid)
	e.is("SetPods below zero", e.v.SetPods(e.as(a), c.ID, -1), tokens.ErrInvalid)
	e.is("SetPods of nobody", e.v.SetPods(e.as(a), tokens.NewClientID(a), 2), tokens.ErrNotFound)
	_, err := e.v.Reissue(e.Context(), c.ID, secret, 7)
	e.must("Reissue", err)
	if got, err := e.v.Client(e.as(a), c.ID); err != nil || got.Pods != 7 || got.Kind != tokens.Cluster {
		e.Errorf("the client after a rotation that names 7 pods is %+v, %v", got, err)
	}
}

func scopesOf(s string) []string { f := strings.Fields(s); slices.Sort(f); return f }
