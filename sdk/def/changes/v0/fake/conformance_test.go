// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite, which aiops/change-hub has to pass.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, tp := tenantsfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp)
		do := func(call func(tenant, id string) error) func(*testing.T, string, string) {
			return func(t *testing.T, tenant, id string) {
				t.Helper()
				if err := call(tenant, id); err != nil {
					t.Fatal(err)
				}
			}
		}
		return conformance.Provider(root.Plugin(p, nil), conformance.Site{Approve: do(f.Approve), Deny: do(f.Deny), Lapse: do(f.Lapse), Revoke: do(f.Revoke),
			Expire: func(*testing.T) { f.Expire() }, Abandon: func(*testing.T) { f.Abandon() },
			Conclude: func(t *testing.T, tenant, id string, v changes.Verdict, reason string) {
				t.Helper()
				if err := f.Conclude(tenant, id, v, reason); err != nil {
					t.Fatal(err)
				}
			}, Land: func(_ *testing.T, tenant string, x conformance.Landed) {
				f.Land(tenant, changes.Candidate{ID: "ext-" + x.App, Source: "pipeline", Actor: changes.Unknown, Start: x.Start, Outcome: "synced", Targets: x.Targets, Summary: x.App})
			}}), root
	})
}

// A test of a consumer needs no other fake on the root, and reads the book.
func TestAlone(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, _, led := deftest.Consume(t, root, changes.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	c, err := led.Propose(ctx, identitiesfake.Caller("acme", "alice", false), conformance.Plan())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Approve("acme", c.ID); err != nil {
		t.Fatal(err)
	}
	f.Tamper(func(changes.ChangeToken) changes.ChangeToken { return "forged" })
	if tok, err := led.Dispatch(ctx, c.ID, conformance.Plan()); err != nil || string(tok) != "forged" {
		t.Errorf("Dispatch of a tampered fake = %v", err)
	}
	if all := f.Changes("acme"); len(all) != 1 || all[0].State != changes.Applying || len(f.Changes("globex")) != 0 {
		t.Errorf("the book holds %+v", all)
	}
	if calls := f.TenantCalls(); !slices.ContainsFunc(calls, func(c struct{ Tenant, Method, Driven, Holds string }) bool {
		return c.Tenant == "acme" && c.Method == "Propose"
	}) {
		t.Errorf("TenantCalls = %+v", calls)
	}
}
