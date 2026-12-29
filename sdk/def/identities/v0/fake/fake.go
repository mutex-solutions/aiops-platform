// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the identities definition, with Verifier, a
// contribution that knows the credentials that a test writes with As. A test of a consumer
// mounts both; one that needs a Caller and no request makes it with Caller. The guard of the
// dispatcher has fixed limits, per row: a call may take one second, four may be in flight,
// and three failures in a row open the breaker, which lets a trial call through each 100 ms.
// It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/internal"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake records what its plugin is asked. Its methods read the current activation.
type Fake struct {
	mu        sync.Mutex
	table     *identities.Table
	verifiers map[string]identities.Verifier // by name, those that have left included
	calls     []Call
}

// Call is one recorded call of Verify: the claim that it answered with, or the error.
type Call struct {
	Claim identities.Claim
	Err   error
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{verifiers: map[string]identities.Verifier{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/identities-fake", Provides: []kernel.AnyKey{identities.Key},
		Apply: func(c *kernel.Context, _ any) error {
			t := identities.NewTable(c, (&guard{rows: map[string]*row{}}).do)
			f.mu.Lock()
			f.table = t
			f.mu.Unlock()
			return identities.Provide(c, recorder{Table: t, f: f})
		}})
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() []string {
	var out []string
	for _, r := range f.Registrations() {
		out = append(out, r.Name)
	}
	return out
}

// Registrations returns what Registry.Inventory does.
func (f *Fake) Registrations() []identities.Registration {
	f.mu.Lock()
	t := f.table
	f.mu.Unlock()
	if t == nil {
		return nil
	}
	return t.Inventory()
}

// Calls returns every call of Verify so far, in order, of every activation.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Contribution returns the verifier last registered under name, so a test can call it after
// its fiber is released.
func (f *Fake) Contribution(name string) (identities.Verifier, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.verifiers[name]
	return v, ok
}

// Drive asks each verifier once who a request is from whose bearer token is a text of the
// tenant of ctx, for the generated two-tenant test. The context of the call carries no handle,
// as the one of a real request, whose tenant is what the verifiers answer. An answer that
// refuses the request is as good as any; one that names what another tenant sent fails.
func (f *Fake) Drive(ctx context.Context) error {
	var errs []error
	for _, name := range f.Inventory() {
		v, _ := f.Contribution(name)
		within, cancel := calllog.Entry(ctx)
		within = tenants.With(within, tenants.Handle{})
		r := httptest.NewRequestWithContext(within, http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+calllog.Text(ctx))
		_ = v.Mine(within, r) // Verify is called whatever it says
		claim, err := v.Verify(within, r)
		cancel()
		if errors.Is(err, kernel.ErrInactive) {
			errs = append(errs, fmt.Errorf("the verifier %q was not called: %w", name, err))
		}
		errs = append(errs, calllog.Check(ctx, name, fmt.Sprint(claim, err)))
	}
	return errors.Join(errs...)
}

// recorder is the table of one activation, which records in f.
type recorder struct {
	*identities.Table
	f *Fake
}

func (r recorder) Register(c *kernel.Context, name string, v identities.Verifier) error {
	err := r.Table.Register(c, name, v)
	if err == nil {
		r.f.mu.Lock()
		defer r.f.mu.Unlock()
		r.f.verifiers[name] = v
	}
	return err
}

func (r recorder) Ask(ctx context.Context, req *http.Request) (identities.Claim, error) {
	claim, err := r.Table.Ask(ctx, req)
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.calls = append(r.f.calls, Call{Claim: claim, Err: err})
	return claim, err
}

// guard is the cap and the breaker of each row; a row that no loader mounted is its name.
type guard struct {
	mu   sync.Mutex
	rows map[string]*row
}

type row struct {
	flying, failed int       // the calls in flight; the calls that failed in a row
	until          time.Time // with the breaker open: when it lets the next trial through
}

// The limits of the guard.
const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

var errGuard = errors.New("identities fake: the guard makes no call")

func (g *guard) do(ctx context.Context, r identities.Registration, _ context.Context, enter func() (func(), bool), call func(context.Context) error) (err error) {
	g.mu.Lock()
	key := r.Tenant + "/" + cmp.Or(r.Row, r.Name)
	if g.rows[key] == nil {
		g.rows[key] = &row{}
	}
	w := g.rows[key]
	if w.flying == inFlight || w.failed >= breakAfter && time.Now().Before(w.until) {
		g.mu.Unlock()
		return errGuard
	}
	w.flying, w.until = w.flying+1, time.Now().Add(rest)
	g.mu.Unlock()
	made := false
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		w.flying--
		switch {
		case !made || err != nil && ctx.Err() != nil: // says nothing of the row
		case err != nil:
			w.failed, w.until = w.failed+1, time.Now().Add(rest)
		default:
			w.failed = 0
		}
	}()
	leave, ok := enter()
	if !ok {
		return errGuard
	}
	defer leave()
	made = true
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	return call(within)
}

// Issuer is the issuer of the subjects of Caller, and of a claim that As is given with none.
const Issuer = "fake"

// Caller returns a caller that no request stands behind, with the subject of Issuer. Only a
// test can make one.
func Caller(tenant, subject string, verified bool) identities.Caller {
	return internal.New(tenant, identities.Claim{Issuer: Issuer, Subject: subject}.PlatformSubject(), verified, "", "", nil)
}

// CallerOf returns the caller of any claim, for one whose issuer or groups matter, such as the process of a harness.
func CallerOf(tenant string, c identities.Claim) identities.Caller {
	return internal.New(tenant, c.PlatformSubject(), c.Verified, "", "", c.Groups)
}

// SiteOperator returns the caller that aiops/identity-site-operator makes, of the tenant default,
// which no request stands behind.
func SiteOperator() identities.Caller {
	return internal.New("default", identities.Claim{Issuer: "aiops-site:0123", Subject: "site-operator"}.PlatformSubject(), false, "", identities.SiteOperator, nil)
}

// scheme is the scheme of the Authorization header that Verifier knows.
const scheme = "Fake"

// As puts the credential of c into r, in place of another, and returns r.
func As(r *http.Request, c identities.Claim) *http.Request {
	word := "unverified"
	if c.Verified {
		word = "verified"
	}
	r.Header.Set("Authorization", strings.Join([]string{scheme, word, c.Tenant, cmp.Or(c.Issuer, Issuer), c.Subject}, " "))
	return r
}

// AsExpired puts a credential into r that Verifier knows and refuses.
func AsExpired(r *http.Request) *http.Request {
	r.Header.Set("Authorization", scheme+" expired")
	return r
}

// Verifier is the plugin of a verifier that knows the credentials of As, under the name fake.
var Verifier = kernel.Define(kernel.Plugin{ID: "aiops/identities-fake-verifier", Inject: []kernel.Dep{kernel.Need(identities.Key)},
	Apply: func(c *kernel.Context, _ any) error {
		return identities.Key.Of(c).Register(c, "fake", verifier{c})
	}})

type verifier struct{ c *kernel.Context }

func (verifier) Mine(_ context.Context, r *http.Request) bool {
	word, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	return word == scheme
}

func (v verifier) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	p := strings.SplitN(r.Header.Get("Authorization"), " ", 5)
	switch {
	case !v.Mine(ctx, r):
		return identities.Claim{}, identities.ErrNotMine
	case len(p) == 5 && (p[1] == "verified" || p[1] == "unverified"):
		return identities.Claim{Tenant: p[2], Issuer: p[3], Subject: p[4], Verified: p[1] == "verified"}, nil
	}
	return identities.Claim{}, errors.New("identities fake: the credential is not valid")
}
