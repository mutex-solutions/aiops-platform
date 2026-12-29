// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func request() *http.Request { return httptest.NewRequest("GET", "/v1/incidents", nil) }

// The fake passes the guard half of the suite, which aiops/identity passes.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, p := fake.New()
		return conformance.Dispatcher(root.Plugin(p, nil)), root
	})
}

// The verifier of the fake passes the obligations half.
func TestObligations(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		valid := map[string]conformance.Valid{}
		for name, c := range map[string]identities.Claim{
			"alice of acme":   {Tenant: "acme", Issuer: fake.Issuer, Subject: "alice", Verified: true},
			"alice of globex": {Tenant: "globex", Issuer: "another", Subject: "alice", Verified: true},
			"unverified":      {Tenant: "acme", Issuer: fake.Issuer, Subject: "bob"},
		} {
			valid[name] = conformance.Valid{Request: fake.As(request(), c), Claim: c}
		}
		return conformance.Contribution(root.Plugin(fake.Verifier, nil), conformance.Credentials{
			Valid: valid, Expired: conformance.Bad{Request: fake.AsExpired(request())}, Forged: conformance.Bad{Absent: "a credential of the fake has no signature"}}), root
	})
}

// leaky is a verifier that checks nothing of a credential, and prints one that it cannot read,
// without its scheme. No part of that one has eight characters. It knows a cookie too, of
// which it takes none.
type leaky struct{ c *kernel.Context }

func (leaky) Mine(_ context.Context, r *http.Request) bool {
	_, err := r.Cookie("leaky")
	return err == nil || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer leaky")
}

func (l leaky) Verify(_ context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := l.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	if k, err := r.Cookie("leaky"); err == nil {
		return identities.Claim{}, fmt.Errorf("no session has the cookie %s", k.Value)
	}
	h := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	p := strings.Split(h, ":")
	switch {
	case p[0] != "leaky":
		return identities.Claim{}, identities.ErrNotMine
	case len(p) == 3:
		return identities.Claim{Tenant: p[1], Issuer: "leaky", Subject: p[2], Verified: true}, nil
	}
	return identities.Claim{}, fmt.Errorf("malformed credential %q", h)
}

// leakyCredential names, in the process of a leaky subject, the credential that it refuses.
const leakyCredential = "IDENTITIES_LEAKY_SUBJECT"

func leakySubject(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	with := func(h string) *http.Request {
		r := request()
		r.Header.Set("Authorization", "Bearer "+h)
		return r
	}
	name := os.Getenv(leakyCredential)
	refused := map[string]*http.Request{"malformed": with("leaky:hunter2"), "cookie": request()}[name]
	if name == "cookie" {
		refused.Header.Set("Cookie", "leaky=0123456789abcdef; theme=dark")
	}
	return conformance.Contribution(root.Plugin(kernel.Define(kernel.Plugin{ID: "test/leaky", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { return identities.Key.Of(c).Register(c, "leaky", leaky{c}) }}), nil),
		conformance.Credentials{Valid: map[string]conformance.Valid{"alice": {Request: with("leaky:acme:alice"), Claim: identities.Claim{Tenant: "acme", Issuer: "leaky", Subject: "alice", Verified: true}}},
			Refused: map[string]*http.Request{name: refused}}), root
}

// The suite refuses a verifier whose error holds the credential, and one whose test names no
// expired and no wrongly signed credential and does not say why.
func TestTheSuiteRefusesALeakyVerifier(t *testing.T) {
	if os.Getenv(leakyCredential) != "" {
		conformance.Run(t, leakySubject)
		return
	}
	run := func(credential string, more ...string) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTheSuiteRefusesALeakyVerifier$", "-test.v")
		cmd.Env = append(os.Environ(), leakyCredential+"="+credential)
		out, _ := cmd.CombinedOutput()
		for _, want := range append(more, fmt.Sprintf("identities/refuse: the error of the credential %q holds it", credential)) {
			if !strings.Contains(string(out), want) {
				t.Errorf("the suite does not say %q:\n%s", want, out)
			}
		}
	}
	run("malformed", "names no expired credential and no reason", "names no wrongly signed credential and no reason")
	run("cookie")
}

// A consumer's test reads the calls, and makes a caller with no request behind it.
func TestRecords(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, fake.Verifier)
	_, _, reg := deftest.Consume(t, root, identities.Key)
	alice := identities.Claim{Tenant: "acme", Issuer: fake.Issuer, Subject: "alice", Verified: true}
	got, err := reg.Verify(t.Context(), fake.As(request(), alice))
	if err != nil || got != fake.Caller("acme", "alice", true) {
		t.Fatalf("Verify = %+v, %v", got, err)
	}
	if _, err := reg.Verify(t.Context(), request()); err == nil {
		t.Error("a request with no credential passed")
	}
	if calls := f.Calls(); len(calls) != 2 || !reflect.DeepEqual(calls[0].Claim, alice) || calls[0].Err != nil || calls[1].Err == nil {
		t.Errorf("Calls = %+v", calls)
	}
	if names := f.Inventory(); !slices.Equal(names, []string{"fake"}) {
		t.Errorf("Inventory = %v", names)
	}
}
