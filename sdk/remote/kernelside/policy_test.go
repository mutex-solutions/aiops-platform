// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteaudit "github.com/mutex-solutions/aiops-platform/sdk/remote/def/audit/v0"
	remotecredentials "github.com/mutex-solutions/aiops-platform/sdk/remote/def/credentials/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The callbacks of S5 between a plugin of sdk/remotehost and the kernel side (ADR-041 decision 13).
// Append of audit writes to the chain of the tenant of the connection, whatever handle the context
// of the call has, and the plugin reads no chain. The lease of a call in flight comes for its
// handle alone.
func TestAuditAndTheLeaseThroughTheCallbacks(t *testing.T) {
	_, p := auditfake.New()
	root := kerneltest.New(t)
	provider := root.Context().Plugin(p, nil)
	views := make(chan audit.Audit, 1)
	root.Context().Plugin(kernel.Define(kernel.Plugin{ID: "aiops/remote", Inject: []kernel.Dep{kernel.Need(audit.Key)}, Apply: func(c *kernel.Context, _ any) error {
		views <- audit.Key.Of(c)
		return nil
	}}), nil)
	near := next(t, views)
	calls := new(remotecredentials.Calls)
	servers := map[string]remote.CallbackServer{remoteaudit.Definition: remoteaudit.Serve(near), remotecredentials.Definition: calls.Serve()}
	sent := make(chan string, 64)
	peer := accepting(make(chan registration, 1))
	peer.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) { // as the proxy serves one
		sent <- cb.Definition + " " + cb.Method
		return servers[cb.Definition].ServeCallback(tenantsfake.As(ctx, "acme"), cb.Method, cb.Payload, cb.Handle)
	}
	got := make(chan audit.Audit, 1)
	session := make(chan remote.Session, 1)
	plugin := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(audit.Key), kernel.Need(raw)}, Apply: func(c *kernel.Context, _ any) error {
		got <- audit.Key.Of(c)
		session <- raw.Of(c)
		return nil
	}})
	conn := served(t, plugin, peer, remoteaudit.Adapter, remote.CallbackAdapter("raw@0.1", raw, func(c *kernel.Context, s remote.Session) error { return raw.Provide(c, s) }))
	if err := conn.Activate(timeout(t, 10*time.Second), "g1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	far, s, ctx := next(t, got), next(t, session), timeout(t, 20*time.Second)

	records := []audit.Record{{Actor: "https://i#alice", Action: "acme.synced", Object: "job-7", Detail: map[string]string{"count": "3", "digest": "ab"}}, {Action: "acme.rested"}}
	for _, r := range records {
		if err := far.Append(tenantsfake.As(ctx, "globex"), r); err != nil {
			t.Fatal(err)
		}
	}
	page, err := near.Export(tenantsfake.As(ctx, "acme"), 0, 10)
	if err != nil || len(page.Events) != len(records) {
		t.Fatalf("the chain of acme = %+v, %v", page, err)
	}
	for i, e := range page.Events {
		if want := records[i]; e.Actor != want.Actor || e.Action != want.Action || e.Object != want.Object || !maps.Equal(e.Detail, want.Detail) {
			t.Errorf("the event %d is %+v, want %+v", i, e, want)
		}
	}
	if err := far.Append(ctx, audit.Record{}); err == nil || !strings.Contains(err.Error(), "needs an action") {
		t.Errorf("a record with no action: %v", err)
	}
	before := len(sent)
	if err := far.Append(ctx, audit.Record{Action: "a", Detail: map[string]string{"k": "\xff"}}); err == nil || !strings.Contains(err.Error(), "AppendRequest.detail is not valid UTF-8") {
		t.Errorf("a detail that is not UTF-8: %v", err)
	}
	_, export := far.Export(ctx, 0, 10)
	if tx := far.AppendTx(nil, records[0]); !errors.Is(tx, remote.ErrNotOffered) || !errors.Is(export, remote.ErrNotOffered) || len(sent) != before {
		t.Errorf("AppendTx = %v and Export = %v with %d callbacks, want remote.ErrNotOffered and none", tx, export, len(sent)-before)
	}

	end := time.Now().Add(time.Minute).Truncate(time.Microsecond)
	of := make(chan string, 1)
	handle, done := calls.Open(tenantsfake.As(ctx, "globex"), func(ctx context.Context) (credentials.Lease, error) {
		h, _ := tenants.FromContext(ctx)
		of <- h.Tenant()
		return credentials.Bare([]byte("s3cret"), end), nil
	})
	l, err := remotecredentials.Lease(ctx, s, handle)
	if err != nil || string(l.Value()) != "s3cret" || !l.Expires.Equal(end) || !l.Valid(time.Now()) || next(t, of) != "globex" {
		t.Errorf("the lease of the call = %q until %v, %v", l.Value(), l.Expires, err)
	}
	second, over := calls.Open(ctx, func(context.Context) (credentials.Lease, error) {
		return credentials.Bare([]byte("other"), end), nil
	})
	defer over()
	if l, err := remotecredentials.Lease(ctx, s, second); err != nil || string(l.Value()) != "other" || slices.Equal(handle, second) || len(second) != 32 {
		t.Errorf("the lease of the second call = %q, %v", l.Value(), err)
	}
	done()
	for what, h := range map[string][]byte{"of a call that ended": handle, "none": nil, "made up": make([]byte, 32)} {
		if l, err := remotecredentials.Lease(ctx, s, h); !isStatus(err, codes.FailedPrecondition, remote.ReasonInactive) || !errors.Is(err, kernel.ErrInactive) || l.Value() != nil {
			t.Errorf("a handle %s: %q, %v; want inactive", what, l.Value(), err)
		}
	}

	if err := errors.Join(provider.Dispose(ctx), provider.Await(ctx)); err != nil {
		t.Fatal(err)
	}
	if err := far.Append(ctx, records[0]); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("an Append once the provider is released: %v, want kernel.ErrInactive", err)
	}
	if conn.Err() != nil {
		t.Errorf("the session ended: %v", conn.Err())
	}
}

// A lease that comes back once its call is over is not handed to the process.
func TestALeaseThatIsLateIsNotHandedOver(t *testing.T) {
	calls := new(remotecredentials.Calls)
	var done func()
	handle, end := calls.Open(t.Context(), func(context.Context) (credentials.Lease, error) {
		done() // the call returns while the lease is asked for
		return credentials.Bare([]byte("s3cret"), time.Now().Add(time.Minute)), nil
	})
	done = end
	out, err := calls.Serve().ServeCallback(t.Context(), "Write", nil, handle)
	if len(out) != 0 || !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the answer = %q, %v; want nothing", out, err)
	}
}
