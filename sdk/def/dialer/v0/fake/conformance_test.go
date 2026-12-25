// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		f.Refuse("169.254.169.254:80")
		root := kerneltest.New(t)
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return &conformance.Env{Root: root, Provider: fiber, Refused: []string{"169.254.169.254:80"}}
	})
}

// A consumer that calls a public name in a test reaches the server that the test routes, and
// the test reads back the dial, its tenant and the connection that is still open.
func TestFakeRoutesAndRecords(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, _, d := deftest.Consume(t, root, dialer.Key)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.Host) }))
	defer srv.Close()
	f.Route("hooks.example.com:80", srv.Listener.Addr().String())

	c := dialer.Client(d, time.Minute)
	req, err := http.NewRequestWithContext(tenantsfake.As(t.Context(), "acme"), http.MethodPost, "http://hooks.example.com/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "hooks.example.com" {
		t.Errorf("the server saw the host %q", b)
	}
	if got, want := f.Calls(), []fake.Call{{Network: "tcp", Host: "hooks.example.com:80", Tenant: "acme"}}; !slices.Equal(got, want) {
		t.Errorf("Calls = %+v, want %+v", got, want)
	}
	if got, want := f.Inventory(), []string{"connection to hooks.example.com:80"}; !slices.Equal(got, want) {
		t.Errorf("Inventory = %q, want the idle connection", got)
	}
	c.CloseIdleConnections()
	if got := f.Inventory(); len(got) != 0 {
		t.Errorf("Inventory = %q after CloseIdleConnections", got)
	}
	if conn, err := d.DialContext(t.Context(), "tcp", "example.com:443"); err == nil {
		conn.Close()
		t.Error("a name with no route was dialled")
	}
}
