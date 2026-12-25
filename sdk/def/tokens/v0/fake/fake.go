// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the tokens definition (07-c4-plugin-sdk.md section
// 8.1). It makes real tokens, ES256 over keys of its own, and holds the rules of the definition
// on a clock that a test moves with Advance. Every tenant is active but those of Suspend. The
// first key of each purpose is made with Ready, or as auth-keys does through Keys. It imports
// the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The issuers of every fake.
const (
	Issuer      = "https://edge.example.com"
	AdminIssuer = "https://admin.example.com"
)

// Raised is one event that the fake would have raised.
type Raised struct{ Topic, Tenant, Object string }

type of struct{ tenant, id string }

type bootstrap struct {
	tokens.Bootstrap
	hash [sha256.Size]byte
}

type service struct {
	tokens.Service
	name           string
	denied, warned bool
}

type signing struct {
	tokens.SigningKey
	key *ecdsa.PrivateKey
}

// Fake holds what the provider would store, over every activation of its plugin.
type Fake struct {
	calllog.Log

	mu        sync.Mutex
	now       time.Time
	edgeRole  bool
	suspended map[string]bool
	bootstrap map[of]*bootstrap
	clients   map[of]tokens.Client
	services  map[of]*service
	keys      []*signing
	raised    []Raised
	meter     tokens.Meter
}

// New returns the fake of a process of the worker role, and the plugin that provides tokens.Key.
func New() (*Fake, kernel.Plugin) { return newFake(false) }

// NewOnEdge is New for a process of the edge role, which has no key of the administrators.
func NewOnEdge() (*Fake, kernel.Plugin) { return newFake(true) }

func newFake(edge bool) (*Fake, kernel.Plugin) {
	f := &Fake{now: time.Now().UTC().Truncate(time.Second), edgeRole: edge, suspended: map[string]bool{}, bootstrap: map[of]*bootstrap{},
		clients: map[of]tokens.Client{}, services: map[of]*service{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/tokens-fake", Provides: []kernel.AnyKey{tokens.Key},
		Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, view{f, c}) }})
}

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// Advance moves the clock of the fake and raises what falls due.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	for _, k := range slices.SortedFunc(maps.Keys(f.services), func(a, b of) int { return cmp.Or(cmp.Compare(a.tenant, b.tenant), cmp.Compare(a.id, b.id)) }) {
		if s := f.services[k]; !s.denied && !s.warned && s.Expires.Sub(f.now) <= tokens.Warn && f.now.Before(s.Expires) {
			s.warned = true
			f.raised = append(f.raised, Raised{tokens.ExpiringTopic, k.tenant, s.ID})
		}
	}
}

// Suspend makes the tenant one that is not active.
func (f *Fake) Suspend(tenant string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.suspended[tenant] = true
}

// Raised returns the events so far, in order.
func (f *Fake) Raised() []Raised {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.raised)
}

// Ready publishes a key of the purpose that signs from now on.
func (f *Fake) Ready(p tokens.Purpose) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := f.make(p)
	k.Rendered, k.Published, k.NotBefore = f.now, f.now, f.now
}

func (f *Fake) make(p tokens.Purpose) *signing {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	k := &signing{SigningKey: tokens.SigningKey{Kid: tokens.NewUUID(), Purpose: p, Created: f.now}, key: key}
	f.keys = append(f.keys, k)
	return k
}

func (f *Fake) states() (out []tokens.SigningKey) {
	for _, k := range f.keys {
		out = append(out, k.SigningKey)
	}
	return out
}

func (f *Fake) of(kid string) *signing {
	for _, k := range f.keys {
		if k.Kid == kid {
			return k
		}
	}
	return nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// sign returns the token of c, signed by the key of the purpose that signs now.
func (f *Fake) sign(p tokens.Purpose, c tokens.Claims) (string, error) {
	state, err := tokens.Signer(f.states(), p, f.now)
	if err != nil {
		return "", err
	}
	k := f.of(state.Kid)
	c.Issuer, c.ID = Issuer, cmp.Or(c.ID, tokens.NewUUID())
	if p == tokens.Admins {
		c.Issuer = AdminIssuer
	}
	if c.Type == tokens.ServiceType && k.HeldUntil.Before(c.Expires.Add(tokens.Skew)) {
		k.HeldUntil = c.Expires.Add(tokens.Skew)
	}
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": c.Type, "kid": k.Kid})
	body, err := c.Encode(f.now)
	if err != nil {
		return "", err
	}
	text := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.key, sum[:])
	if err != nil {
		return "", err
	}
	return text + "." + b64(slices.Concat(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32)))), nil
}

type view struct {
	f   *Fake
	act *kernel.Context
}

// enter takes the lease of a call, records it and holds the lock until leave.
func (v view) enter(ctx context.Context, method string) (leave func(), err error) {
	done, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("tokens fake after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		done()
		return nil, err
	}
	v.f.AddTenant(ctx, method)
	v.f.mu.Lock()
	return func() { v.f.mu.Unlock(); done() }, nil
}

// tenant is enter for a call of the tenant of ctx.
func (v view) tenant(ctx context.Context, method string) (string, func(), error) {
	leave, err := v.enter(ctx, method)
	if err != nil {
		return "", nil, err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		leave()
		return "", nil, tenants.ErrNoTenant
	}
	return h.Tenant(), leave, nil
}

func (f *Fake) active(tenant string) error {
	if f.suspended[tenant] {
		return tokens.ErrSuspended
	}
	return nil
}

func (v view) CreateBootstrap(ctx context.Context, s tokens.BootstrapSpec) (tokens.Bootstrap, string, error) {
	tenant, leave, err := v.tenant(ctx, "CreateBootstrap")
	if err != nil {
		return tokens.Bootstrap{}, "", err
	}
	defer leave()
	if err := cmp.Or(s.Check(), v.f.active(tenant)); err != nil {
		return tokens.Bootstrap{}, "", err
	}
	secret := tokens.NewSecret()
	b := tokens.Bootstrap{ID: tokens.NewUUID(), Expires: v.f.now.Add(s.TTL), MaxUses: s.MaxUses, CIDR: s.CIDR.Masked(), Attributes: maps.Clone(s.Attributes)}
	v.f.bootstrap[of{tenant, b.ID}] = &bootstrap{b, tokens.Hash(secret)}
	return b, tokens.BootstrapToken(tenant, secret), nil
}

func (v view) RevokeBootstrap(ctx context.Context, id string) error {
	tenant, leave, err := v.tenant(ctx, "RevokeBootstrap")
	if err != nil {
		return err
	}
	defer leave()
	if v.f.bootstrap[of{tenant, id}] == nil {
		return tokens.ErrNotFound
	}
	delete(v.f.bootstrap, of{tenant, id})
	return nil
}

func (v view) CheckBootstrap(ctx context.Context, raw string, from netip.Addr) (tokens.Grant, error) {
	leave, err := v.enter(ctx, "CheckBootstrap")
	if err != nil {
		return tokens.Grant{}, err
	}
	defer leave()
	tenant, secret, ok := tokens.ParseBootstrap(raw)
	for at, b := range v.f.bootstrap {
		if !ok || at.tenant != tenant || b.hash != tokens.Hash(secret) || !v.f.now.Before(b.Expires) {
			continue
		}
		if err := v.f.active(tenant); err != nil {
			return tokens.Grant{}, err
		}
		if b.CIDR.IsValid() && !b.CIDR.Contains(from.Unmap()) {
			return tokens.Grant{}, tokens.ErrAddress
		}
		if b.Uses >= b.MaxUses {
			return tokens.Grant{}, tokens.ErrSpent
		}
		return tokens.Grant{Tenant: tenant, ID: b.ID, Attributes: maps.Clone(b.Attributes)}, nil
	}
	return tokens.Grant{}, tokens.ErrRefused
}

func (v view) Issue(ctx context.Context, g tokens.Grant, a tokens.Agent) (string, error) {
	leave, err := v.enter(ctx, "Issue")
	if err != nil {
		return "", err
	}
	defer leave()
	if err := a.Check(g.Tenant); err != nil {
		return "", err
	}
	b := v.f.bootstrap[of{g.Tenant, g.ID}]
	if b == nil || !v.f.now.Before(b.Expires) {
		return "", tokens.ErrRefused
	}
	if err := v.f.active(g.Tenant); err != nil {
		return "", err
	}
	if b.Uses >= b.MaxUses {
		return "", tokens.ErrSpent
	}
	at := of{g.Tenant, a.ID}
	c := v.f.client(at)
	secret := tokens.NewSecret()
	if _, err := c.Open(tokens.Hash(secret), v.f.now); err != nil {
		return "", err
	}
	c.Kind, c.Pods = a.Kind, a.Pods
	b.Uses++
	v.f.clients[at] = c
	return secret, nil
}

// client is a copy of the client at at.
func (f *Fake) client(at of) tokens.Client {
	c := f.clients[at]
	c.ID, c.Lines = at.id, slices.Clone(c.Lines)
	return c
}

// proven returns the client that holds the secret, and where.
func (f *Fake) proven(id, secret string) (of, tokens.Client, tokens.Place, error) {
	tenant, ok := tokens.ParseClientID(id)
	at := of{tenant, id}
	c := f.client(at)
	p, err := c.Find(tokens.Hash(secret), f.now)
	if err == nil && !ok {
		err = tokens.ErrRefused
	}
	if err == nil {
		err = f.active(tenant)
	}
	return at, c, p, err
}

func (v view) CheckClient(ctx context.Context, id, secret string) error {
	leave, err := v.enter(ctx, "CheckClient")
	if err != nil {
		return err
	}
	defer leave()
	_, _, _, err = v.f.proven(id, secret)
	return err
}

func (v view) Reissue(ctx context.Context, id, secret string, pods int) (string, error) {
	leave, err := v.enter(ctx, "Reissue")
	if err != nil {
		return "", err
	}
	defer leave()
	if err := tokens.CheckPods(pods); err != nil {
		return "", err
	}
	at, c, p, err := v.f.proven(id, secret)
	if err != nil {
		return "", err
	}
	next := tokens.NewSecret()
	err = c.Rotate(p, tokens.Hash(next), v.f.now)
	if err != nil && !errors.Is(err, tokens.ErrRotating) {
		return "", err
	}
	if err == nil && pods != 0 && c.Kind == tokens.Cluster {
		c.Pods = pods
	}
	if v.f.clients[at] = c; err != nil {
		return "", err
	}
	return next, nil
}

func (v view) Token(ctx context.Context, id, secret string, scopes []string) (string, error) {
	leave, err := v.enter(ctx, "Token")
	if err != nil {
		return "", err
	}
	defer leave()
	at, c, p, err := v.f.proven(id, secret)
	if err != nil {
		return "", err
	}
	if err := tokens.CheckAgentScopes(scopes); err != nil {
		return "", err
	}
	c.Use(p, v.f.now)
	v.f.clients[at] = c
	t, err := v.f.sign(tokens.Edge, tokens.Claims{Type: tokens.AgentType, Tenant: at.tenant, Subject: id, Scopes: scopes, Expires: v.f.now.Add(tokens.TTL)})
	if err == nil {
		if _, tell := v.f.meter.Over(c, v.f.now); tell {
			v.f.raised = append(v.f.raised, Raised{tokens.OverBudgetTopic, at.tenant, id})
		}
	}
	return t, err
}

func (v view) Client(ctx context.Context, id string) (tokens.Client, error) {
	tenant, leave, err := v.tenant(ctx, "Client")
	if err != nil {
		return tokens.Client{}, err
	}
	defer leave()
	if _, ok := v.f.clients[of{tenant, id}]; !ok {
		return tokens.Client{}, tokens.ErrNotFound
	}
	return v.f.client(of{tenant, id}).Shown(v.f.now), nil
}

// change runs fn on the agent of the tenant of ctx and keeps what it leaves.
func (v view) change(ctx context.Context, method, id string, fn func(*tokens.Client) error) error {
	tenant, leave, err := v.tenant(ctx, method)
	if err != nil {
		return err
	}
	defer leave()
	at := of{tenant, id}
	if of, ok := tokens.ParseClientID(id); !ok || of != tenant {
		return tokens.ErrNotFound
	}
	c := v.f.client(at)
	if err := fn(&c); err != nil {
		return err
	}
	v.f.clients[at] = c
	if len(c.Lines) == 0 && !c.Revoked {
		delete(v.f.clients, at)
	}
	return nil
}

func (v view) SetPods(ctx context.Context, id string, pods int) error {
	return v.change(ctx, "SetPods", id, func(c *tokens.Client) error {
		if len(c.Lines) == 0 {
			return tokens.ErrNotFound
		}
		if c.Kind != tokens.Cluster {
			return tokens.ErrInvalid
		}
		c.Pods = pods
		return tokens.CheckPods(pods)
	})
}

func (v view) Retire(ctx context.Context, id string, line int, older bool) error {
	return v.change(ctx, "Retire", id, func(c *tokens.Client) error { return c.End(line, older) })
}

func (v view) Revoke(ctx context.Context, id string) error {
	return v.change(ctx, "Revoke", id, func(c *tokens.Client) error { c.Revoked = true; return nil })
}

func (v view) MintService(ctx context.Context, s tokens.ServiceSpec) (tokens.Service, string, error) {
	tenant, leave, err := v.tenant(ctx, "MintService")
	if err != nil {
		return tokens.Service{}, "", err
	}
	defer leave()
	life, err := s.Check()
	if err = cmp.Or(err, v.f.active(tenant)); err != nil {
		return tokens.Service{}, "", err
	}
	out := tokens.Service{ID: tokens.NewUUID(), Expires: v.f.now.Add(life)}
	t, err := v.f.sign(tokens.Edge, tokens.Claims{Type: tokens.ServiceType, Tenant: tenant, Subject: s.Name, Scopes: s.Scopes, ID: out.ID, Expires: out.Expires})
	if err != nil {
		return tokens.Service{}, "", err
	}
	v.f.services[of{tenant, out.ID}] = &service{Service: out, name: s.Name}
	return out, t, nil
}

func (v view) RevokeService(ctx context.Context, id string) error {
	tenant, leave, err := v.tenant(ctx, "RevokeService")
	if err != nil {
		return err
	}
	defer leave()
	s := v.f.services[of{tenant, id}]
	if s == nil {
		return tokens.ErrNotFound
	}
	if !s.denied {
		denied := 0
		for _, o := range v.f.services {
			if o.denied {
				denied++
			}
		}
		if denied >= tokens.MaxDenied {
			return tokens.ErrDenylistFull
		}
		s.denied = true
		v.f.raised = append(v.f.raised, Raised{Topic: tokens.DenylistTopic, Object: id})
	}
	return nil
}

func (v view) MintAdmin(ctx context.Context, ttl time.Duration) (string, error) {
	leave, err := v.enter(ctx, "MintAdmin")
	if err != nil {
		return "", err
	}
	defer leave()
	switch {
	case v.f.edgeRole:
		return "", tokens.ErrRole
	case ttl < time.Second || ttl > tokens.TTL:
		return "", tokens.ErrInvalid
	}
	h, _ := tenants.FromContext(ctx)
	return v.f.sign(tokens.Admins, tokens.Claims{Type: tokens.AdminType, Tenant: h.Tenant(), Subject: "tokens-fake", Scopes: []string{tokens.AdminScope}, Expires: v.f.now.Add(ttl)})
}

func (v view) Verify(ctx context.Context, raw, audience string) (tokens.Claims, error) {
	leave, err := v.enter(ctx, "Verify")
	if err != nil {
		return tokens.Claims{}, err
	}
	defer leave()
	var head struct{ Alg, Typ, Kid string }
	p := strings.Split(raw, ".")
	if len(p) != 3 {
		return tokens.Claims{}, tokens.ErrRefused
	}
	h, herr := base64.RawURLEncoding.DecodeString(p[0])
	body, berr := base64.RawURLEncoding.DecodeString(p[1])
	sig, serr := base64.RawURLEncoding.DecodeString(p[2])
	if errors.Join(herr, berr, serr) != nil || json.Unmarshal(h, &head) != nil || head.Alg != "ES256" || len(sig) != 64 {
		return tokens.Claims{}, tokens.ErrRefused
	}
	k := v.f.of(head.Kid)
	sum := sha256.Sum256([]byte(p[0] + "." + p[1]))
	if k == nil || len(tokens.Listed([]tokens.SigningKey{k.SigningKey}, k.Purpose, v.f.now)) == 0 ||
		!ecdsa.Verify(&k.key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return tokens.Claims{}, tokens.ErrRefused
	}
	issuer := Issuer
	if k.Purpose == tokens.Admins {
		issuer = AdminIssuer
	}
	c, err := tokens.DecodeClaims(body, head.Typ, k.Purpose, issuer, audience, v.f.now)
	if err != nil {
		return tokens.Claims{}, err
	}
	if c.Type == tokens.ServiceType {
		if s := v.f.services[of{c.Tenant, c.ID}]; s == nil || s.denied {
			return tokens.Claims{}, tokens.ErrRevoked
		}
		if err := v.f.active(c.Tenant); err != nil {
			return tokens.Claims{}, err
		}
	}
	return c, nil
}

func (view) Issuers() (edge, admin string) { return Issuer, AdminIssuer }

func (v view) JWKS(ctx context.Context) ([]byte, error)      { return v.jwks(ctx, tokens.Edge) }
func (v view) AdminJWKS(ctx context.Context) ([]byte, error) { return v.jwks(ctx, tokens.Admins) }

func (v view) jwks(ctx context.Context, p tokens.Purpose) ([]byte, error) {
	leave, err := v.enter(ctx, "JWKS")
	if err != nil {
		return nil, err
	}
	defer leave()
	keys := []map[string]string{}
	for _, k := range tokens.Listed(v.f.states(), p, v.f.now) {
		point, err := v.f.of(k.Kid).key.PublicKey.Bytes()
		if err != nil {
			return nil, err
		}
		keys = append(keys, map[string]string{"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": k.Kid, "x": b64(point[1:33]), "y": b64(point[33:])})
	}
	return json.Marshal(map[string]any{"keys": keys})
}

func (v view) Denylist(ctx context.Context) ([]string, error) {
	leave, err := v.enter(ctx, "Denylist")
	if err != nil {
		return nil, err
	}
	defer leave()
	var out []string
	for at, s := range v.f.services {
		if s.denied && v.f.now.Before(s.Expires.Add(tokens.Skew)) {
			out = append(out, at.id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (v view) Keys() tokens.Keys { return keys{v} }
