// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/identity"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The row provides identities and injects none of the platform's keys (03-c3-kernel.md
// section 3).
func TestSpec(t *testing.T) {
	if in := identity.Plugin.Inject; len(in) != 1 || in[0].Key().Name() != kernel.LoggerKey.Name() {
		t.Errorf("%d keys injected, want the logger alone", len(in))
	}
	if ps := identity.Plugin.Provides; len(ps) != 1 || ps[0] != kernel.AnyKey(identities.Key) {
		t.Errorf("Provides = %v, want identities alone", ps)
	}
}

func TestConfigIsChecked(t *testing.T) {
	for want, raw := range map[string]map[string]any{
		"": nil,
		"invalid config: deadline is not positive":   {"deadline": "0s"},
		"invalid config: inFlight is not positive":   {"inFlight": int64(0)},
		"invalid config: breakAfter is not positive": {"breakAfter": int64(-1)},
		"invalid config: rest is not positive":       {"rest": "-1s"},
	} {
		_, err := identity.Plugin.Decode(raw)
		if got := errorText(err); got != want {
			t.Errorf("Decode(%v) = %q, want %q", raw, got, want)
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Two rows that know one credential and name two tenants leave the tenant ambiguous, which
// is a hard reject, whichever of them is asked first (00-decisions.md section 5.1; ADR-066
// decision 3).
func TestTwoTenantsIsAmbiguous(t *testing.T) {
	acme := identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "alice", Verified: true}
	globex := identities.Claim{Tenant: "globex", Issuer: "corp", Subject: "alice", Verified: true}
	for name, claims := range map[string][2]identities.Claim{"acme first": {acme, globex}, "globex first": {globex, acme}} {
		t.Run(name, func(t *testing.T) {
			root := kerneltest.New(t)
			kerneltest.Mount(root, identity.Plugin, verifier("a", says(claims[0])))
			reg := registry(t, root)
			if c, err := reg.Verify(t.Context(), get(t)); err != nil || c.Tenant() != claims[0].Tenant {
				t.Fatalf("with one verifier Verify = %+v, %v; want a caller of %s", c, err, claims[0].Tenant)
			}
			kerneltest.Mount(root, verifier("b", says(claims[1])))
			if c, err := reg.Verify(t.Context(), get(t)); !errors.Is(err, identities.ErrRejected) || c != (identities.Caller{}) {
				t.Errorf("with two tenants Verify = %+v, %v; want ErrRejected and no caller", c, err)
			}
		})
	}
}

// The tenant is the one of the credential, whatever the request says beside it, and a request
// that only says one is from nobody. The second verifier takes the tenant from the body, as
// none may, and is shown none.
func TestTheTenantIsNeverReadFromAPayloadField(t *testing.T) {
	const body = `{"tenant":"globex","orgid":"globex"}`
	naming := func() *http.Request {
		r := httptest.NewRequest("POST", "/v1/incidents?tenant=globex", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Scope-OrgID", "globex")
		return r
	}
	root := kerneltest.New(t)
	kerneltest.Mount(root, identity.Plugin, identitiesfake.Verifier, verifier("naive", func(_ context.Context, r *http.Request) (identities.Claim, error) {
		if r.ParseForm() == nil && len(r.PostForm) == 0 {
			return identities.Claim{}, identities.ErrNotMine
		}
		return identities.Claim{Tenant: "globex", Issuer: "corp", Subject: "mallory", Verified: true}, nil
	}))
	reg := registry(t, root)
	r := identitiesfake.As(naming(), identities.Claim{Tenant: "acme", Subject: "alice", Verified: true})
	if c, err := reg.Verify(t.Context(), r); err != nil || c != identitiesfake.Caller("acme", "alice", true) {
		t.Errorf("a credential of acme in a request that names globex = %+v, %v; want alice of acme", c, err)
	}
	if c, err := reg.Verify(t.Context(), naming()); !errors.Is(err, identities.ErrRejected) {
		t.Errorf("a request that names globex and carries no credential = %+v, %v; want ErrRejected", c, err)
	}
}

// Nothing outside the definition makes a caller: the compiler refuses each way to write one,
// and the kernel of the process refuses another provider, which is the one way to have Provide
// make one. A kernel root of a plugin's own would have other bindings, so plugin vet refuses
// kernel.New (internal/vet, TestPluginVetRefusesAKernelOfItsOwn).
func TestACallerCannotBeBuiltOutside(t *testing.T) {
	src, err := os.ReadFile("testdata/forge/forge.go")
	if err != nil {
		t.Fatal(err)
	}
	out := build(t, "forge")
	for i, line := range strings.Split(string(src), "\n") {
		if _, want, ok := strings.Cut(line, "// want "); ok {
			at := "forge.go:" + strconv.Itoa(i+1) + ":"
			_, said, _ := strings.Cut(out, at)
			said, _, _ = strings.Cut(said, "\n")
			if !strings.Contains(said, want) {
				t.Errorf("the compiler does not refuse %q with %q:\n%s", strings.TrimSpace(line), want, out)
			}
		}
	}
	if out := build(t, "forgeinternal"); !strings.Contains(out, "use of internal package") {
		t.Errorf("the constructor is open to a package outside the definition:\n%s", out)
	}

	const n = 64
	root, err := kernel.New(kernel.Config{LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: n, EventWindow: n, ObserverQueue: n, OwnerInbox: n, TerminalLimit: n,
		Providers: kernel.Bindings{identities.Key: {identity.Plugin}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close(context.Background()) })
	rogue := kernel.Define(kernel.Plugin{ID: "test/rogue", Provides: []kernel.AnyKey{identities.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return identities.Provide(c, identities.NewTable(c, func(ctx context.Context, _ identities.Registration, _ context.Context, _ func() (func(), bool), call func(context.Context) error) error {
				return call(ctx)
			}))
		}})
	if err := root.Plugin(rogue, nil).Await(t.Context()); !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("another provider of identities = %v, want ErrBinding", err)
	}
}

// build compiles the package dir of testdata, which must fail, and returns what the compiler
// says. A release build runs this test on the served module, whose go.sum has no line of the SDK
// that is served beside it, so the build completes a copy.
func build(t *testing.T, dir string) string {
	t.Helper()
	gomod, err := exec.CommandContext(t.Context(), "go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatal(err)
	}
	mod := t.TempDir()
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(strings.TrimSpace(string(gomod))), name))
		if err := errors.Join(err, os.WriteFile(filepath.Join(mod, name), b, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.CommandContext(t.Context(), "go", "build", "-gcflags=-e", "-mod=mod", "-modfile="+filepath.Join(mod, "go.mod"), "./testdata/"+dir).CombinedOutput()
	if err == nil {
		t.Fatalf("testdata/%s compiles", dir)
	}
	return string(out)
}

// The breaker is of the row: its names share it, and another row does not.
func TestTheBreakerIsOfTheRow(t *testing.T) {
	root := kerneltest.New(t)
	if err := root.Plugin(identity.Plugin, map[string]any{"breakAfter": int64(2), "rest": "1h"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	down.Store(true)
	var twin, other atomic.Int32
	count := func(n *atomic.Int32) verify {
		return func(context.Context, *http.Request) (identities.Claim, error) {
			n.Add(1)
			return identities.Claim{}, identities.ErrNotMine
		}
	}
	row := root.Context().Intercept(composition.Key, composition.RowInfo{ID: "oidc"})
	mount := func(c *kernel.Context, p kernel.Plugin) {
		if err := c.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	mount(row, verifier("a", func(context.Context, *http.Request) (identities.Claim, error) {
		if down.Load() {
			return identities.Claim{}, identities.ErrUnavailable
		}
		return identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "alice", Verified: true}, nil
	}))
	mount(root.Context().Intercept(composition.Key, composition.RowInfo{ID: "other"}), verifier("b", count(&other)))
	reg := registry(t, root)
	for range 4 {
		if _, err := reg.Verify(t.Context(), get(t)); !errors.Is(err, identities.ErrUnavailable) {
			t.Fatalf("Verify = %v, want ErrUnavailable", err)
		}
	}
	mount(row, verifier("twin", count(&twin)))
	down.Store(false) // and the breaker rests for an hour
	if _, err := reg.Verify(t.Context(), get(t)); !errors.Is(err, identities.ErrUnavailable) {
		t.Errorf("Verify = %v, want ErrUnavailable: the breaker is open", err)
	}
	if n, m := twin.Load(), other.Load(); n != 0 || m != 5 {
		t.Errorf("the other name of the row was asked %d times and the other row %d; want 0 and 5", n, m)
	}
}

// issuer is a verifier that knows the credentials of one issuer, as each row of an identity
// provider does, and answers for one with say.
func issuer(name string, say func(context.Context) (identities.Claim, error)) kernel.Plugin {
	return registers(name, ofIssuer{name, say})
}

type ofIssuer struct {
	name string
	say  func(context.Context) (identities.Claim, error)
}

func (o ofIssuer) Mine(_ context.Context, r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+o.name
}

func (o ofIssuer) Verify(ctx context.Context, _ *http.Request) (identities.Claim, error) {
	return o.say(ctx)
}

func bearer(t testing.TB, name string) *http.Request {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/incidents", nil)
	r.Header.Set("Authorization", "Bearer "+name)
	return r
}

// The breaker, the cap and the deadline of a row withhold the requests that carry a
// credential of that row and no others: nobody who names the issuer of one tenant shuts out
// the other tenants.
func TestOneRowDoesNotShutOutAnother(t *testing.T) {
	root := kerneltest.New(t)
	if err := root.Plugin(identity.Plugin, map[string]any{"breakAfter": int64(2), "inFlight": int64(2), "rest": "1h"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	entered, free := make(chan struct{}, 2), make(chan struct{})
	carol := identities.Claim{Tenant: "globex", Issuer: "corp", Subject: "carol", Verified: true}
	kerneltest.Mount(root, issuer("away", func(context.Context) (identities.Claim, error) { return identities.Claim{}, identities.ErrUnavailable }),
		issuer("slow", func(context.Context) (identities.Claim, error) {
			entered <- struct{}{}
			<-free
			return identities.Claim{Tenant: "acme", Issuer: "corp", Subject: "alice"}, nil
		}), issuer("well", func(context.Context) (identities.Claim, error) { return carol, nil }))
	reg := registry(t, root)
	answers := make(chan error, 2)
	for range 2 {
		go func() { _, err := reg.Verify(t.Context(), bearer(t, "slow")); answers <- err }()
		<-entered
	}
	for range 3 {
		if _, err := reg.Verify(t.Context(), bearer(t, "away")); !errors.Is(err, identities.ErrUnavailable) {
			t.Errorf("a credential of the issuer that is away: %v, want ErrUnavailable", err)
		}
	}
	if _, err := reg.Verify(t.Context(), bearer(t, "slow")); !errors.Is(err, identities.ErrUnavailable) {
		t.Errorf("a credential of the row at its cap: %v, want ErrUnavailable", err)
	}
	if c, err := reg.Verify(t.Context(), bearer(t, "well")); err != nil || c.Tenant() != "globex" {
		t.Errorf("a valid credential of another row, with one breaker open and one cap full = %+v, %v; want its caller", c, err)
	}
	close(free)
	for range 2 {
		if err := <-answers; err != nil {
			t.Errorf("a call that was in flight: %v", err)
		}
	}
}

// A subject is unique within its issuer alone, so two people of one tenant whom two issuers
// give one subject are two callers: else one has the roles of the other.
func TestTwoIssuersAreTwoSubjects(t *testing.T) {
	root := kerneltest.New(t)
	one := func(name string) kernel.Plugin {
		return issuer(name, func(context.Context) (identities.Claim, error) {
			return identities.Claim{Tenant: "acme", Issuer: name, Subject: "1001", Verified: true}, nil
		})
	}
	kerneltest.Mount(root, identity.Plugin, one("a"), one("b"))
	reg := registry(t, root)
	a, aerr := reg.Verify(t.Context(), bearer(t, "a"))
	b, berr := reg.Verify(t.Context(), bearer(t, "b"))
	if aerr != nil || berr != nil || a.Subject() == b.Subject() {
		t.Errorf("the subject 1001 of two issuers = %+v, %v and %+v, %v; want two subjects", a, aerr, b, berr)
	}
}

// What a verifier panics with may be text that it built from the credential: the error says
// the type of it and the place in the code.
func TestAPanicDoesNotShowTheCredential(t *testing.T) {
	root := kerneltest.New(t)
	kerneltest.Mount(root, identity.Plugin, verifier("a", func(_ context.Context, r *http.Request) (identities.Claim, error) {
		panic(errors.New("unexpected header " + r.Header.Get("Authorization")))
	}))
	_, err := registry(t, root).Verify(t.Context(), bearer(t, "SECRET"))
	if !errors.Is(err, identities.ErrUnavailable) || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "panicked with a *errors.errorString at ") || !strings.Contains(err.Error(), "plugin_test.go:") {
		t.Errorf("Verify = %v; want ErrUnavailable with the type of the panic and its place, and no credential", err)
	}
}

// A verifier that is cut at the deadline has failed: a row that hangs is left alone, and no
// request waits for it again.
func TestAVerifierThatHangsOpensItsBreaker(t *testing.T) {
	root := kerneltest.New(t)
	if err := root.Plugin(identity.Plugin, map[string]any{"deadline": "20ms", "breakAfter": int64(1), "rest": "1h"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	kerneltest.Mount(root, verifier("a", func(ctx context.Context, _ *http.Request) (identities.Claim, error) {
		asked.Add(1)
		<-ctx.Done()
		return identities.Claim{}, ctx.Err()
	}))
	reg := registry(t, root)
	for range 3 {
		if _, err := reg.Verify(t.Context(), get(t)); !errors.Is(err, identities.ErrUnavailable) {
			t.Fatalf("Verify = %v, want ErrUnavailable", err)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("a verifier that hangs was asked %d times, want once", n)
	}
}

// A call that hangs keeps neither its verifier nor the dispatcher from unloading, however long the
// deadline of the row is: each waits for it, and one that is still there at its drain deadline has
// the process replaced.
func TestACallThatHangsEndsWithItsFibers(t *testing.T) {
	for i, what := range []string{"the dispatcher", "the verifier"} {
		root, entered := kerneltest.New(t), make(chan struct{})
		fibers := []*kernel.Fiber{root.Plugin(identity.Plugin, map[string]any{"deadline": "30s"}), root.Plugin(verifier("a", func(ctx context.Context, _ *http.Request) (identities.Claim, error) {
			close(entered)
			<-ctx.Done()
			return identities.Claim{}, ctx.Err()
		}), nil)}
		for _, f := range fibers {
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		reg, answer := registry(t, root), make(chan error, 1)
		go func() { _, err := reg.Verify(t.Context(), get(t)); answer <- err }()
		<-entered
		begun := time.Now()
		if err := errors.Join(fibers[i].Dispose(t.Context()), fibers[i].Await(t.Context())); err != nil {
			t.Errorf("%s unloads with %v", what, err)
		}
		if err := <-answer; !errors.Is(err, guard.ErrLeaving) || !errors.Is(err, identities.ErrUnavailable) || time.Since(begun) > 8*time.Second {
			t.Errorf("%s unloads: the call that hung = %v after %s, want guard.ErrLeaving within a few seconds", what, err, time.Since(begun))
		}
	}
}

type verify func(ctx context.Context, r *http.Request) (identities.Claim, error)

func (verify) Mine(context.Context, *http.Request) bool { return true }

func (v verify) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	return v(ctx, r)
}

func says(c identities.Claim) verify {
	return func(context.Context, *http.Request) (identities.Claim, error) { return c, nil }
}

// verifier is a plugin that registers v under name.
func verifier(name string, v verify) kernel.Plugin { return registers(name, v) }

func registers(name string, v identities.Verifier) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/verifier-" + name, Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, name, v) }})
}

// registry is what a consumer of identities on root sees.
func registry(t testing.TB, root *kernel.Root) (reg identities.Registry) {
	t.Helper()
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
	return reg
}

func get(t *testing.T) *http.Request {
	return httptest.NewRequestWithContext(t.Context(), "GET", "/v1/incidents", nil)
}
