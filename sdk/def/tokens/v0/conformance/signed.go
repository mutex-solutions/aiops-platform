// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// jwt is a token as the gateway reads it.
type jwt struct {
	Typ, Kid string
	Claims   map[string]any
	Life     time.Duration // exp less iat
}

func raw64(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }

// kids are the ids of a key set, which holds nothing but public keys.
func (e *env) kids(set []byte, err error) (out []string) {
	e.Helper()
	var in struct{ Keys []map[string]any }
	if err != nil || json.Unmarshal(set, &in) != nil || in.Keys == nil {
		e.Fatalf("the key set is %s, %v", set, err)
	}
	for _, k := range in.Keys {
		if k["d"] != nil || k["kty"] != "EC" || k["crv"] != "P-256" || k["alg"] != "ES256" || k["use"] != "sig" {
			e.Errorf("a key of the set is of the type %v, the curve %v, for %v with %v, or it is private", k["kty"], k["crv"], k["use"], k["alg"])
		}
		out = append(out, k["kid"].(string))
	}
	slices.Sort(out)
	return out
}

func (e *env) edge() []string      { e.Helper(); return e.kids(e.v.JWKS(e.Context())) }
func (e *env) admins() []string    { e.Helper(); return e.kids(e.v.AdminJWKS(e.Context())) }
func (e *env) kid(t string) string { e.Helper(); return e.open(t, e.v.JWKS).Kid }

// open checks the signature of token against the key set, as the gateway does.
func (e *env) open(token string, set func(context.Context) ([]byte, error)) jwt {
	e.Helper()
	b, err := set(e.Context())
	e.kids(b, err)
	out, ok := opened(token, b)
	if !ok {
		e.Fatal("no key of the set signed the token")
	}
	return out
}

func opened(token string, set []byte) (out jwt, ok bool) {
	p := strings.Split(token, ".")
	var head struct{ Alg, Typ, Kid string }
	var keys struct{ Keys []struct{ Kid, X, Y string } }
	if len(p) != 3 || json.Unmarshal(raw64(p[0]), &head) != nil || json.Unmarshal(raw64(p[1]), &out.Claims) != nil || json.Unmarshal(set, &keys) != nil || head.Alg != "ES256" {
		return out, false
	}
	sig, sum := raw64(p[2]), sha256.Sum256([]byte(p[0]+"."+p[1]))
	for _, k := range keys.Keys {
		point := slices.Concat([]byte{4}, raw64(k.X), raw64(k.Y))
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if k.Kid != head.Kid || err != nil || len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			continue
		}
		exp, _ := out.Claims["exp"].(float64)
		iat, _ := out.Claims["iat"].(float64)
		out.Typ, out.Kid, out.Life = head.Typ, head.Kid, time.Duration(exp-iat)*time.Second
		return out, true
	}
	return out, false
}

func (j jwt) wants(e *env, what, typ string, life time.Duration, claims map[string]any) {
	e.Helper()
	if j.Typ != typ || j.Life != life {
		e.Errorf("%s has the type %q and lives %s, want %q and %s", what, j.Typ, j.Life, typ, life)
	}
	for k, want := range claims {
		if got := j.Claims[k]; got != want {
			e.Errorf("%s has %s = %v, want %v", what, k, got, want)
		}
	}
	if id, _ := j.Claims["jti"].(string); id == "" {
		e.Errorf("%s has no jti", what)
	}
}

// published has the provider publish a new key of the purpose, and waits for its margin.
func (e *env) published(p tokens.Purpose) string {
	e.Helper()
	kid, err := e.v.Keys().Next(e.Context(), p)
	e.must("Keys.Next", err)
	e.must("Keys.Rendered", e.v.Keys().Rendered(e.Context(), kid))
	e.must("Keys.Publish", e.v.Keys().Publish(e.Context(), kid, tokens.MinMargin))
	e.Advance(tokens.MinMargin)
	return kid
}

func agentToken(e *env) {
	agent := host(a)
	secret := e.issue(e.grant(a, 1), agent)
	edge, _ := e.v.Issuers()
	one, err := e.v.Token(e.Context(), agent.ID, secret, []string{"metrics:write", "logs:write"})
	e.must("Token", err)
	got := e.open(one, e.v.JWKS)
	got.wants(e, "the token of an agent", tokens.AgentType, 15*time.Minute, map[string]any{"iss": edge, "sub": agent.ID, "tenant": a, "orgid": a, "aud": "gateway"})
	if s, _ := got.Claims["scope"].(string); !slices.Equal(scopesOf(s), []string{"logs:write", "metrics:write"}) {
		e.Errorf("the scope is %q", s)
	}
	for _, s := range tokens.AgentScopes() {
		two, err := e.v.Token(e.Context(), agent.ID, secret, []string{s})
		e.must("Token for "+s, err)
		if j := e.open(two, e.v.JWKS); j.Claims["scope"] != s || j.Claims["jti"] == got.Claims["jti"] {
			e.Errorf("the token for %s has the scope %v and the jti %v", s, j.Claims["scope"], j.Claims["jti"])
		}
	}
	for _, bad := range [][]string{nil, {"admin"}, {"metrics:read"}, {"fleet", "logs:read"}, {"fleet logs:write"}, {""}} {
		_, err := e.v.Token(e.Context(), agent.ID, secret, bad)
		e.is("Token for "+strings.Join(bad, ","), err, tokens.ErrScope)
	}
	for name, id := range map[string]string{"nobody": tokens.NewClientID(a), "no tenant": tokens.NewClientID("nobody"), "the platform": tokens.NewClientID("platform"), "no id": "", "a tenant": a, "a form": a + "." + strings.ToUpper(agent.ID[len(a)+1:])} {
		e.asks("a client id of "+name, tokens.ErrRefused, id, secret)
	}
	for _, wrong := range []string{"", secret[:42], secret + "a", tokens.NewSecret()} {
		if err := e.ask(agent.ID, wrong); !errors.Is(err, tokens.ErrRefused) || wrong != "" && strings.Contains(err.Error(), wrong) {
			e.Errorf("a wrong secret = %v", err)
		}
	}
}

func serviceToken(e *env) {
	day := 24 * time.Hour
	edge, _ := e.v.Issuers()
	mint := func(name string, life time.Duration, scopes ...string) (tokens.Service, string) {
		e.Helper()
		s, raw, err := e.v.MintService(e.as(a), tokens.ServiceSpec{Name: name, Scopes: scopes, Life: life})
		e.must("MintService", err)
		return s, raw
	}
	s, raw := mint("dashboards", 0, "metrics:read", "logs:read")
	j := e.open(raw, e.v.JWKS)
	j.wants(e, "a service token", tokens.ServiceType, 365*day, map[string]any{"iss": edge, "sub": "dashboards", "tenant": a, "orgid": a, "aud": "gateway", "jti": s.ID})
	mint("exporter", day, "metrics:write")
	for name, bad := range map[string]tokens.ServiceSpec{"a write scope": {Name: "x", Scopes: []string{"logs:write"}}, "a write beside a read": {Name: "x", Scopes: []string{"metrics:write", "metrics:read"}},
		"no scope": {Name: "x"}, "the admin scope": {Name: "x", Scopes: []string{"admin"}}, "rules:write": {Name: "x", Scopes: []string{"rules:write"}}} {
		_, _, err := e.v.MintService(e.as(a), bad)
		e.is("MintService with "+name, err, tokens.ErrScope)
	}
	for name, bad := range map[string]tokens.ServiceSpec{"no name": {Scopes: []string{"logs:read"}}, "a name with a sign": {Name: "x#y", Scopes: []string{"logs:read"}}, "a life below zero": {Name: "x", Scopes: []string{"logs:read"}, Life: -1}} {
		_, _, err := e.v.MintService(e.as(a), bad)
		e.is("MintService with "+name, err, tokens.ErrInvalid)
	}

	// The key that signed it leaves the set behind it, whatever keys come after.
	e.published(tokens.Edge)
	e.Advance(300 * day)
	gone, err := e.v.Keys().Retire(e.Context())
	if err != nil || len(gone) != 0 || len(e.edge()) != 2 {
		e.Errorf("Retire = %q, %v, and the set holds %d keys; a service token needs the old one", gone, err, len(e.edge()))
	}
	named := func() (n int) {
		for _, r := range e.Raised(tokens.ExpiringTopic) {
			if strings.HasPrefix(r, a+" ") && strings.Contains(r, s.ID) {
				n++
			}
		}
		return n
	}
	if n := named(); n != 0 {
		e.Errorf("%d events 65 days before its end", n)
	}
	e.Advance(40 * day)
	e.Advance(day)
	if n := named(); n != 1 {
		e.Errorf("%d events within the last 30 days, want one", n)
	}
	if c, err := e.v.Verify(e.Context(), raw, tokens.Audience); err != nil || c.Subject != "dashboards" || c.Tenant != a || c.Type != tokens.ServiceType || !c.Expires.Equal(s.Expires.Truncate(time.Second)) {
		e.Errorf("Verify of a service token after 341 days = %+v, %v", c, err)
	}
	e.Advance(24*day + 2*time.Minute)
	_, err = e.v.Verify(e.Context(), raw, tokens.Audience)
	e.is("Verify of a service token after its end", err, tokens.ErrRefused)
	if gone, err := e.v.Keys().Retire(e.Context()); err != nil || !slices.Equal(gone, []string{j.Kid}) || slices.Contains(e.edge(), j.Kid) {
		e.Errorf("Retire = %q, %v; want the key of the service token that has ended", gone, err)
	}
}

func denylist(e *env) {
	ids := func(what string, want ...string) {
		e.Helper()
		got, err := e.v.Denylist(e.Context())
		slices.Sort(want)
		if err != nil || !slices.Equal(got, want) {
			e.Errorf("%s: the denylist is %q, %v; want %q", what, got, err, want)
		}
	}
	mint := func(tenant string, life time.Duration) (tokens.Service, string) {
		e.Helper()
		s, raw, err := e.v.MintService(e.as(tenant), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}, Life: life})
		e.must("MintService", err)
		return s, raw
	}
	long, longRaw := mint(a, time.Hour)
	short, _ := mint(b, 10*time.Minute)
	kept, keptRaw := mint(a, time.Hour)
	ids("at first")
	for range 2 { // the second changes nothing
		e.must("RevokeService", e.v.RevokeService(e.as(a), long.ID))
	}
	e.must("RevokeService", e.v.RevokeService(e.as(b), short.ID))
	ids("after two", long.ID, short.ID)
	if n := len(e.Raised(tokens.DenylistTopic)); n != 2 {
		e.Errorf("%d events of the denylist, want one for each token", n)
	}
	_, err := e.v.Verify(e.Context(), longRaw, tokens.Audience)
	e.is("Verify of a denied token", err, tokens.ErrRevoked)
	_, err = e.v.Verify(e.Context(), keptRaw, tokens.Audience)
	e.is("Verify of the token beside it", err, nil)
	e.is("RevokeService of nothing", e.v.RevokeService(e.as(a), "nothing"), tokens.ErrNotFound)

	e.Suspend(a)
	ids("while the tenant is suspended", long.ID, short.ID)
	e.Advance(10*time.Minute + 30*time.Second)
	ids("while the gateway may still take the one that ended", long.ID, short.ID)
	e.Advance(time.Minute)
	ids("behind the end of one", long.ID)
	e.must("RevokeService in a suspended tenant", e.v.RevokeService(e.as(a), kept.ID))
	ids("after the last one", long.ID, kept.ID)
}

func verify(e *env) {
	agent := host(a)
	secret := e.issue(e.grant(a, 1), agent)
	raw, err := e.v.Token(e.Context(), agent.ID, secret, []string{"fleet"})
	e.must("Token", err)
	c, err := e.v.Verify(e.as(b), raw, tokens.Audience)
	edge, _ := e.v.Issuers()
	if err != nil || c.Type != tokens.AgentType || c.Issuer != edge || c.Tenant != a || c.Subject != agent.ID || !slices.Equal(c.Scopes, []string{"fleet"}) || c.ID == "" {
		e.Errorf("Verify = %+v, %v", c, err)
	}
	head, rest, _ := strings.Cut(raw, ".")
	body, sig, _ := strings.Cut(rest, ".")
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	other := strings.Replace(string(raw64(body)), `"tenant":"`+a, `"tenant":"`+b, 1)
	for name, bad := range map[string]string{"nothing": "", "no token": "a.b.c", "another payload": head + "." + b64(other) + "." + sig, "no signature": head + "." + body + ".",
		"the algorithm none": b64(`{"alg":"none","typ":"aiops-agent+jwt"}`) + "." + body + ".", "a header of another type": b64(strings.Replace(string(raw64(head)), "aiops-agent", "aiops-service", 1)) + "." + body + "." + sig,
		"a key that nobody has": b64(`{"alg":"ES256","typ":"aiops-agent+jwt","kid":"x"}`) + "." + body + "." + sig} {
		_, err := e.v.Verify(e.Context(), bad, tokens.Audience)
		e.is("Verify of "+name, err, tokens.ErrRefused)
	}
	_, err = e.v.Verify(e.Context(), raw, "another")
	e.is("Verify for another audience", err, tokens.ErrRefused)
	e.Advance(tokens.TTL + 30*time.Second) // as the gateway takes it
	_, err = e.v.Verify(e.Context(), raw, tokens.Audience)
	e.is("Verify within the skew of the gateway", err, nil)
	e.Advance(time.Minute)
	_, err = e.v.Verify(e.Context(), raw, tokens.Audience)
	e.is("Verify after the end", err, tokens.ErrRefused)
}

func rotationOfKeys(e *env) {
	keys, agent := e.v.Keys(), host(a)
	secret := e.issue(e.grant(a, 1), agent)
	sign := func() string {
		e.Helper()
		t, err := e.v.Token(e.Context(), agent.ID, secret, []string{"fleet"})
		e.must("Token", err)
		return t
	}
	none := func(when string) { e.Helper(); e.asks(when, tokens.ErrNoKey, agent.ID, secret) }
	none("with no key")
	if got := e.edge(); len(got) != 0 {
		e.Errorf("the set holds %q before the first key", got)
	}
	one, err := keys.Next(e.Context(), tokens.Edge)
	e.must("Next", err)
	if again, err := keys.Next(e.Context(), tokens.Edge); err != nil || again != one {
		e.Errorf("a second Next = %q, %v; want the key that is not published", again, err)
	}
	if got := e.edge(); !slices.Equal(got, []string{one}) {
		e.Errorf("the set holds %q, want the next key, which the gateway renders", got)
	}
	none("before the render")
	e.is("Publish before the render", keys.Publish(e.Context(), one, tokens.MinMargin), tokens.ErrInvalid)
	e.must("Rendered", keys.Rendered(e.Context(), one))
	none("before the publication, as for a render that never lands")
	e.is("Publish with a short margin", keys.Publish(e.Context(), one, tokens.MinMargin-time.Second), tokens.ErrInvalid)
	e.must("Publish", keys.Publish(e.Context(), one, tokens.MinMargin))
	none("before not_before")
	e.Advance(tokens.MinMargin - 30*time.Second)
	none("before not_before")
	e.Advance(30 * time.Second)
	first := sign()
	if e.kid(first) != one {
		e.Error("another key signed")
	}

	two, err := keys.Next(e.Context(), tokens.Edge)
	e.must("Next", err)
	e.must("Rendered", keys.Rendered(e.Context(), two))
	if e.kid(sign()) != one {
		e.Error("a key that is not published signed")
	}
	margin := 10 * time.Minute
	e.must("Publish", keys.Publish(e.Context(), two, margin))
	e.must("a second Publish", keys.Publish(e.Context(), two, 9*margin))
	e.Advance(margin - 30*time.Second)
	last := sign()
	if e.kid(last) != one {
		e.Error("a key signed within its margin")
	}
	e.Advance(30 * time.Second)
	if e.kid(sign()) != two {
		e.Error("the older key signs after the switch")
	}
	e.Advance(tokens.TTL)
	if gone, err := keys.Retire(e.Context()); err != nil || len(gone) != 0 || !slices.Contains(e.edge(), one) {
		e.Errorf("Retire one TTL after the switch = %q, %v; want none, since the gateway takes a token for a minute more", gone, err)
	}
	e.Advance(tokens.Skew)
	if got := e.edge(); !slices.Equal(got, []string{two}) {
		e.Errorf("the set holds %q, want %q alone", got, two)
	}
	if gone, err := keys.Retire(e.Context()); err != nil || !slices.Equal(gone, []string{one}) {
		e.Errorf("Retire = %q, %v; want %q", gone, err, one)
	}
	all, err := keys.List(e.Context())
	if err != nil || len(all) != 1 || all[0].Kid != two || all[0].Purpose != tokens.Edge || all[0].Published.IsZero() || !all[0].RetireAfter.IsZero() || all[0].Created.IsZero() {
		e.Errorf("List = %+v, %v", all, err)
	}
	for name, err := range map[string]error{"Rendered": keys.Rendered(e.Context(), one), "Publish": keys.Publish(e.Context(), one, margin), "Drop": keys.Drop(e.Context(), one)} {
		e.is(name+" of a key that is gone", err, tokens.ErrNotFound)
	}
	_, err = keys.Next(e.Context(), "other")
	e.is("Next of no purpose", err, tokens.ErrInvalid)
}

func drop(e *env) {
	agent := host(a)
	secret := e.issue(e.grant(a, 1), agent)
	raw, err := e.v.Token(e.Context(), agent.ID, secret, []string{"fleet"})
	e.must("Token", err)
	_, service, err := e.v.MintService(e.as(a), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	e.must("MintService", err)
	e.must("Drop", e.v.Keys().Drop(e.Context(), e.kid(raw)))
	if got := e.edge(); len(got) != 0 {
		e.Errorf("the set holds %q after the drop", got)
	}
	for _, t := range []string{raw, service} {
		_, err := e.v.Verify(e.Context(), t, tokens.Audience)
		e.is("Verify of a token of a dropped key", err, tokens.ErrRefused)
	}
	e.asks("after the drop", tokens.ErrNoKey, agent.ID, secret)
	e.published(tokens.Edge)
	e.asks("with the next key", nil, agent.ID, secret)

	// The key before a dropped one is still at the gateway, so it signs on, and without its end.
	sign := func() string {
		e.Helper()
		t, err := e.v.Token(e.Context(), agent.ID, secret, []string{"fleet"})
		e.must("Token", err)
		return e.kid(t)
	}
	before := sign()
	stolen := e.published(tokens.Edge)
	if got := sign(); got != stolen {
		e.Fatalf("the key %s signs after the publication of %s", got, stolen)
	}
	e.must("Drop", e.v.Keys().Drop(e.Context(), stolen))
	for range 3 {
		if got := sign(); got != before {
			e.Errorf("the key %s signs after the drop, want %s", got, before)
		}
		e.Advance(tokens.TTL)
	}
	e.is("a second Drop", e.v.Keys().Drop(e.Context(), stolen), tokens.ErrNotFound)
}

func admin(e *env) {
	edge, admins := e.v.Issuers()
	if edge == "" || admins == "" || edge == admins {
		e.Fatalf("the issuers are %q and %q", edge, admins)
	}
	raw, err := e.v.MintAdmin(e.Context(), 5*time.Minute)
	e.must("MintAdmin", err)
	j := e.open(raw, e.v.AdminJWKS)
	j.wants(e, "the token of an administrator", tokens.AdminType, 5*time.Minute, map[string]any{"iss": admins, "aud": "gateway", "scope": "admin", "tenant": nil, "orgid": nil})
	set, err := e.v.JWKS(e.Context())
	e.must("JWKS", err)
	if _, ok := opened(raw, set); ok || slices.ContainsFunc(e.admins(), func(k string) bool { return slices.Contains(e.edge(), k) }) {
		e.Error("the key of an administrator is in the set of the agents")
	}
	raw, err = e.v.MintAdmin(e.as(a), tokens.TTL)
	e.must("MintAdmin for a tenant", err)
	e.open(raw, e.v.AdminJWKS).wants(e, "the token for a tenant", tokens.AdminType, tokens.TTL, map[string]any{"tenant": a, "orgid": a})
	if c, err := e.v.Verify(e.Context(), raw, tokens.Audience); err != nil || c.Type != tokens.AdminType || c.Tenant != a || c.Issuer != admins {
		e.Errorf("Verify = %+v, %v", c, err)
	}
	for _, ttl := range []time.Duration{0, -time.Minute, tokens.TTL + time.Second} {
		_, err := e.v.MintAdmin(e.Context(), ttl)
		e.is("MintAdmin for "+ttl.String(), err, tokens.ErrInvalid)
	}
}

func edgeRole(e *env) {
	_, err := e.v.MintAdmin(e.Context(), time.Minute)
	e.is("MintAdmin on the edge role", err, tokens.ErrRole)
	_, err = e.v.Keys().Next(e.Context(), tokens.Admins)
	e.is("a key of the administrators on the edge role", err, tokens.ErrRole)
	agent := host(a)
	e.asks("an agent on the edge role", nil, agent.ID, e.issue(e.grant(a, 1), agent))
}
