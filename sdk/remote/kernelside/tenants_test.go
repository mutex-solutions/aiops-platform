// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotetenants "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tenants/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A plugin of sdk/remotehost reads the record of the tenant of its connection through the key
// of the definition (ADR-041 decision 13 and its addition on tenants): the record that the
// directory holds at each call, without its pool and its cell. No handle that a call carries
// changes the tenant, and every other method makes no call.
func TestTheTenantThroughTheCallback(t *testing.T) {
	f, p := tenantsfake.New()
	f.Put(tenants.Record{ID: "acme", Plan: "team", Status: tenants.StatusActive, Cohort: "early", Pool: "shared-2", Cell: "cell-7"}, tenants.Limits{Version: 1})
	root := kerneltest.New(t)
	provider := root.Context().Plugin(p, nil)
	directory := make(chan tenants.Tenants, 1)
	root.Context().Plugin(kernel.Define(kernel.Plugin{ID: "aiops/remote", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Apply: func(c *kernel.Context, _ any) error {
		directory <- tenants.Key.Of(c)
		return nil
	}}), nil)
	srv := remotetenants.Serve(next(t, directory))
	peer := accepting(make(chan registration, 1))
	calls := make(chan string, 64)
	peer.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) { // as the proxy serves one
		calls <- cb.Definition + " " + cb.Method
		return srv.ServeCallback(tenantsfake.As(ctx, "acme"), cb.Method, cb.Payload, cb.Handle)
	}
	got := make(chan tenants.Tenants, 1)
	plugin := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Apply: func(c *kernel.Context, _ any) error {
		got <- tenants.Key.Of(c)
		return nil
	}})
	conn := served(t, plugin, peer, remotetenants.Adapter)
	if err := conn.Activate(timeout(t, 10*time.Second), "g1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	far, ctx := next(t, got), timeout(t, 20*time.Second)

	want := tenants.Record{ID: "acme", Plan: "team", Status: tenants.StatusActive, Cohort: "early"}
	for what, ctx := range map[string]context.Context{"no handle": ctx, "the handle of another tenant": tenantsfake.As(ctx, "globex")} {
		if r, err := far.Record(ctx); err != nil || r != want {
			t.Errorf("the record under %s: %+v, %v; want %+v", what, r, err, want)
		}
	}
	want.Status = "suspended"
	f.Put(want, tenants.Limits{Version: 2})
	if r, err := far.Record(ctx); err != nil || r != want {
		t.Errorf("the record of a tenant that is suspended since: %+v, %v; want %+v", r, err, want)
	}

	sent := len(calls)
	_, limits := far.Limits(ctx)
	_, list := far.List(ctx)
	_, overlay := far.Overlay(ctx, "echo")
	_, audience := far.Audience(ctx)
	_, bindings := far.Bindings(ctx)
	_, users := far.PlatformUsers(ctx)
	for what, err := range map[string]error{"Limits": limits, "List": list, "Overlay": overlay, "Audience": audience, "Bindings": bindings, "PlatformUsers": users,
		"PutBinding": far.PutBinding(ctx, tenants.Binding{}), "DeleteBinding": far.DeleteBinding(ctx, tenants.Binding{}), "PutPlatformUser": far.PutPlatformUser(ctx, tenants.PlatformUser{}),
		"DeletePlatformUser": far.DeletePlatformUser(ctx, tenants.PlatformUser{})} {
		if !errors.Is(err, remote.ErrNotOffered) {
			t.Errorf("%s: %v, want remote.ErrNotOffered", what, err)
		}
	}
	if !far.Enabled(ctx, "echo") {
		t.Error("Enabled answers false in a process that cannot read it")
	}
	if len(calls) != sent || sent != 3 || next(t, calls) != "tenants@0.2 Info" {
		t.Errorf("%d callbacks for 3 records and %d for the other methods", sent, len(calls)-sent)
	}

	if err := errors.Join(provider.Dispose(ctx), provider.Await(ctx)); err != nil {
		t.Fatal(err)
	}
	if _, err := far.Record(ctx); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the record once the directory is released: %v, want kernel.ErrInactive", err)
	}
	_, err := remotetenants.Serve(failingDirectory{}).ServeCallback(ctx, "Info", nil, nil)
	if st := remote.StatusOf(err); st.Code != codes.Unknown || st.Message != tenants.ErrNotFound.Error() {
		t.Errorf("a tenant that the directory does not hold: %+v, want UNKNOWN with its text", st)
	}
	if conn.Err() != nil {
		t.Errorf("the session ended: %v", conn.Err())
	}
}

// failingDirectory holds no tenant.
type failingDirectory struct{ tenants.Tenants }

func (failingDirectory) Record(context.Context) (tenants.Record, error) {
	return tenants.Record{}, tenants.ErrNotFound
}
