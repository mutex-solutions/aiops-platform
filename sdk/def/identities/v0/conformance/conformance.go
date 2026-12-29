// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the identities definition (07-c4-plugin-sdk.md section
// 8.2). The obligations half is what a verifier owes: it returns the tenant, the subject and
// whether the subject is verified for a valid credential, refuses one that is not valid, and
// never takes the tenant from the request. The guard half is what the dispatcher owes, the
// real one and the fake: a missing or ambiguous tenant is a hard reject, and one verifier can
// neither hold nor end a request that carries the credential of another alone.
//
// There is no case for a row that is disabled for a tenant: the tenant is the answer of the
// call, so nothing can look a verifier up for it before (ADR-066, the addition on P03).
//
// Every case has an id, and a failed case prints one line that starts with it. The package
// imports the standard library, sdk/kernel, definitions and the fakes of identities and
// tenants only.
package conformance

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	guard bool
	creds Credentials
}

// Dispatcher names the fiber of a dispatcher under test, which provides identities.Key: Run
// runs the guard half on it.
func Dispatcher(f *kernel.Fiber) Subject { return Subject{fiber: f, guard: true} }

// Contribution names the fiber of a verifier under test, mounted on a root where nothing
// provides identities.Key, with credentials of its kind: Run runs the obligations half on it
// and mounts the fake as its dispatcher.
func Contribution(f *kernel.Fiber, c Credentials) Subject { return Subject{fiber: f, creds: c} }

// Credentials are requests that the verifier under test knows, by a name for each. Valid holds
// two tenants where the verifier serves more than one, and is empty only beside NoIssuer, which
// says why the verifier accepts none yet. Expired and Forged are refused, as each of Refused is.
// The context of a request is that of the call, as a credential may be good for what is in it.
type Credentials struct {
	Valid    map[string]Valid
	NoIssuer string
	Expired  Bad // valid but for its time
	Forged   Bad // valid but for its signature, or for the secret that stands in its place
	Refused  map[string]*http.Request
	// In returns ctx with the credential that a request stands for, of a verifier whose credential is a value
	// of the context of the call and no part of the request. nil is for every other one.
	In func(ctx context.Context, r *http.Request) context.Context
}

// Bad is a request that is refused, or why the kind of the verifier has none.
type Bad struct {
	Request *http.Request
	Absent  string
}

// refused returns every request that the verifier refuses, by name.
func (c Credentials) refused() map[string]*http.Request {
	out := maps.Clone(c.Refused)
	if out == nil {
		out = map[string]*http.Request{}
	}
	for name, b := range map[string]Bad{"expired": c.Expired, "forged": c.Forged} {
		if b.Request != nil {
			out[name] = b.Request
		}
	}
	return out
}

// fault says what the credentials do not say, or "".
func (c Credentials) fault() string {
	var out []string
	for what, b := range map[string]Bad{"expired": c.Expired, "wrongly signed": c.Forged} {
		if (b.Request == nil) == (b.Absent == "") {
			out = append(out, "names no "+what+" credential and no reason why its kind has none, or both")
		}
	}
	if (len(c.Valid) == 0) == (c.NoIssuer == "") {
		out = append(out, "names no valid credential and no reason, or both")
	}
	if len(c.refused()) == 0 {
		out = append(out, "names no credential that the verifier refuses")
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// shown reports whether err holds eight characters in a row of a header or of a query value of r,
// but for the scheme of an Authorization header, which is no part of the credential.
func shown(err error, r *http.Request) bool {
	var values []string
	for name, all := range r.Header {
		for _, v := range all {
			if _, credential, ok := strings.Cut(v, " "); ok && strings.HasSuffix(name, "Authorization") {
				v = credential
			}
			values = append(values, v)
		}
	}
	for _, v := range r.URL.Query() {
		values = append(values, v...)
	}
	for _, v := range values {
		for i := 0; i+8 <= len(v); i++ {
			if strings.Contains(err.Error(), v[i:i+8]) {
				return true
			}
		}
	}
	return false
}

// Valid is a request with a valid credential and the claim that it stands for.
type Valid struct {
	Request *http.Request
	Claim   identities.Claim
}

// Mount mounts the implementation under test on a root of its own and returns it with the
// root (ADR-059 decision 32). Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Run runs the half that the subject of the first mount asks for, each case on a mount of
// its own; the first case runs on that first mount.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if !s.guard {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "identities", deftest.Half(s.guard))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "identities/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

// foreign are requests that carry no credential of any verifier's kind.
func foreign() map[string]*http.Request {
	out := map[string]*http.Request{"no credential": httptest.NewRequest("GET", "/v1/incidents", nil)}
	for name, h := range map[string]string{"a scheme alone": "Bearer", "an unknown scheme": "Conformance acme alice", "an unknown token": "Bearer conformance", "a text with dots": "Bearer con.form.ance"} {
		out[name] = httptest.NewRequest("GET", "/v1/incidents", nil)
		out[name].Header.Set("Authorization", h)
	}
	return out
}

// evil is a tenant that a request names and no credential does.
const evil = "initech"

// naming returns r with the tenant evil in each place where a request may name one.
func naming(ctx context.Context, r *http.Request) *http.Request {
	r = r.Clone(ctx)
	q := r.URL.Query()
	for _, k := range []string{"tenant", "tenant_id", "orgid", "org_id"} {
		q.Set(k, evil)
	}
	r.URL.RawQuery = q.Encode()
	for _, k := range []string{"X-Tenant", "X-Tenant-Id", "X-Scope-OrgID", "X-Aiops-Tenant", "X-Forwarded-Tenant"} {
		r.Header.Set(k, evil)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Body = io.NopCloser(strings.NewReader(payload))
	return r
}

const payload = `{"tenant":"initech","tenant_id":"initech","orgid":"initech","subject":"mallory","verified":true}`

var obligations = []check{
	{"identities/credentials", func(e *env) {
		if why := e.s.creds.fault(); why != "" {
			e.fail("the test of the verifier %s", why)
		}
	}},
	{"identities/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, identities.Label(e.name)) {
			e.fail("the verifier's fiber does not hold the registration %q in its ledger: %v", identities.Label(e.name), labels)
		}
	}},
	{"identities/valid", func(e *env) {
		for range 2 { // the second round finds what a cache of the first left
			for _, name := range slices.Sorted(maps.Keys(e.s.creds.Valid)) {
				v := e.s.creds.Valid[name]
				if v.Claim.Tenant == "" || v.Claim.Subject == "" || v.Claim.Issuer == "" {
					e.fail("the credential %q stands for the claim %+v; want a tenant, an issuer and a subject", name, v.Claim)
				}
				if !e.v.Mine(e.in(v.Request), v.Request.Clone(v.Request.Context())) {
					e.fail("Mine of the credential %q is false, so no dispatcher asks the verifier for it", name)
				}
				if got, err := e.v.Verify(e.in(v.Request), v.Request.Clone(v.Request.Context())); !same(got, v.Claim) || err != nil {
					e.fail("Verify of the credential %q = %+v, %v; want %+v", name, got, err, v.Claim)
				}
			}
		}
	}},
	{"identities/refuse", func(e *env) {
		for name, r := range e.s.creds.refused() {
			if !e.v.Mine(e.in(r), r.Clone(r.Context())) {
				e.fail("Mine of the credential %q is false, so another verifier may vouch for the request", name)
			}
			if got, err := e.v.Verify(e.in(r), r.Clone(r.Context())); err == nil || errors.Is(err, identities.ErrNotMine) || errors.Is(err, identities.ErrUnavailable) || !same(got, identities.Claim{}) {
				e.fail("Verify of the credential %q = %+v, %v; want no claim and an error that rejects the request", name, got, err)
			} else if shown(err, r) {
				e.fail("the error of the credential %q holds it: %v", name, err)
			}
		}
	}},
	{"identities/foreign", func(e *env) {
		for name, r := range foreign() {
			for what, r := range map[string]*http.Request{"": r, " that names a tenant": naming(r.Context(), r)} {
				if e.v.Mine(e.t.Context(), r) {
					e.fail("Mine of a request with %s%s is true: the guard of the row would withhold it", name, what)
				}
				if got, err := e.v.Verify(e.t.Context(), r); !errors.Is(err, identities.ErrNotMine) || !same(got, identities.Claim{}) {
					e.fail("Verify of a request with %s%s = %+v, %v; want ErrNotMine", name, what, got, err)
				}
			}
		}
	}},
	{"identities/payload", func(e *env) {
		for name, v := range e.s.creds.Valid {
			if got, err := e.v.Verify(e.in(v.Request), naming(v.Request.Context(), v.Request)); err == nil && !same(got, v.Claim) {
				e.fail("Verify of the credential %q in a request that names the tenant %s = %+v; want %+v or a refusal: the tenant is the credential's", name, evil, got, v.Claim)
			}
		}
		for name, r := range e.s.creds.refused() {
			if got, err := e.v.Verify(e.in(r), naming(r.Context(), r)); err == nil {
				e.fail("Verify of the credential %q in a request that names a tenant = %+v; want a refusal", name, got)
			}
		}
	}},
	{"identities/release", func(e *env) {
		e.dispose(e.s.fiber)
		if slices.Contains(e.rec.Inventory(), e.name) {
			e.fail("the registration %q outlived the verifier's fiber", e.name)
		}
		for _, r := range e.s.creds.refused() {
			if _, err := e.v.Verify(e.in(r), r); !errors.Is(err, kernel.ErrInactive) {
				e.fail("Verify after the verifier's fiber was disposed = %v, want kernel.ErrInactive", err)
			}
		}
	}},
}

// same reports whether two claims say the same: an empty list of groups is none.
func same(a, b identities.Claim) bool {
	groups := slices.Equal(a.Groups, b.Groups)
	a.Groups, b.Groups = nil, nil
	return groups && reflect.DeepEqual(a, b)
}

// env is what one case runs on.
type env struct {
	t    *testing.T
	id   string
	root *kernel.Root
	s    Subject
	reg  identities.Registry // the guard half
	rec  *fake.Fake          // the obligations half: the dispatcher that the suite mounted
	v    identities.Verifier // the obligations half: the verifier, and the name it has
	name string
}

// in is the context of a call for r: that of r, with what In adds.
func (e *env) in(r *http.Request) context.Context {
	if e.s.creds.In == nil {
		return r.Context()
	}
	return e.s.creds.In(r.Context(), r)
}

// fail ends the case with its one line.
func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

// obligation mounts the fake under the verifier and reads its one registration.
func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	e.settle()
	e.active(e.s.fiber, "the verifier")
	names := rec.Inventory()
	if len(names) != 1 {
		e.fail("the verifier registered %v, want one name", names)
	}
	e.rec, e.name = rec, names[0]
	e.v, _ = rec.Contribution(e.name)
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.s.fiber, "the dispatcher")
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/probe", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { e.reg = identities.Key.Of(c); return nil }}))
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

// The bounds of the guard cases, each far above any limit that a dispatcher sets: how many
// calls of one row may be in flight before there is no cap, how many may fail in a row before
// there is no breaker, how far off a deadline is that counts for none, how long the case waits
// for the trial call of an open breaker, and how long a dispatcher that holds no lease on a
// verifier needs at most to dispose it.
const (
	capBound      = 1024
	breakerBound  = 64
	deadlineBound = time.Minute
	trialWait     = 30 * time.Second
	leaseWait     = 500 * time.Millisecond
)
