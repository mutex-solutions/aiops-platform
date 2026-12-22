// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"testing"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Subject {
		f, p := fake.New()
		root := kerneltest.New(t)
		site := conformance.NewSite(t, root)
		f.Modules(site.Table("aiops/http-fake"))
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return &conformance.Subject{Site: site, Provider: fiber, Do: f.Do, Keep: f.Keep, Active: f.Active}
	})
}

// A plugin tests its handler on the fake, which runs it only for a request that the test
// identifies, under the context that the test gives.
func TestIdentifyRunsTheHandler(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	fiber, c, v := deftest.Consume(t, root, httpdef.Key)
	r := httpdef.Route{Listener: httpdef.Public, Pattern: "GET /things/{id}", Handler: nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		h, _ := tenants.FromContext(r.Context())
		_, _ = io.WriteString(w, h.Tenant()+" "+r.PathValue("id"))
	})}
	if err := v.Handle(c, r); err != nil {
		t.Fatal(err)
	}
	if got, want := f.Inventory(), []string{httpdef.Label(r)}; !slices.Equal(got, want) {
		t.Errorf("Inventory = %q, want %q", got, want)
	}
	ask := func(token string) (int, string) {
		req := httptest.NewRequest("GET", "/things/7", nil)
		req.Header.Set("Authorization", token)
		res := f.Do(httpdef.Public, req)
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := ask("known"); code != nethttp.StatusUnauthorized {
		t.Errorf("a request before Identify = %d, want 401", code)
	}
	f.Identify(func(r *nethttp.Request) (context.Context, bool) {
		return tenantsfake.As(r.Context(), "acme"), r.Header.Get("Authorization") == "known"
	})
	if code, body := ask("known"); code != nethttp.StatusOK || body != "acme 7" {
		t.Errorf("an identified request = %d %q, want 200 and its tenant and id", code, body)
	}
	if code, _ := ask("unknown"); code != nethttp.StatusUnauthorized {
		t.Errorf("a request that nobody identified = %d, want 401", code)
	}
	deftest.Dispose(t, root, fiber)
	if got := f.Inventory(); len(got) != 0 {
		t.Errorf("Inventory = %q after the row left", got)
	}
	_, c, v = deftest.Consume(t, root, httpdef.Key) // rows that Modules does not name are one owner
	if err := v.Handle(c, r); err != nil {
		t.Errorf("Handle of a route whose row left = %v", err)
	}
}
