// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"encoding/json"
	"errors"
	"testing"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite, which aiops/approval has to pass.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Site {
		root := kerneltest.New(t)
		dir, tp := tenantsfake.New()
		comp, cp := compositionfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp, cp)
		s := conformance.Site{Root: root, Provider: root.Plugin(p, nil), Tenants: dir, Composition: comp,
			Store: func(_ *testing.T, tenant string, table approval.Table) { f.Store(tenant, table) },
			Lapse: func(t *testing.T, tenant, id string) {
				if err := f.Lapse(tenant, id); err != nil {
					t.Fatal(err)
				}
			},
			Sweep: func(t *testing.T, tenant string) {
				if err := f.Sweep(tenant); err != nil {
					t.Fatal(err)
				}
			},
			Break: func(_ *testing.T, key string) {
				if key == "" {
					f.Break(nil)
				} else {
					f.Break(errors.New(key + " refuses"))
				}
			},
			Records: func(_ *testing.T, tenant string) (out []audit.Record) {
				for _, s := range f.Said(tenant) {
					if s.Topic == "" {
						out = append(out, s.Record)
					}
				}
				return out
			},
			Events: func(t *testing.T, tenant string) (out []events.Event) {
				for _, s := range f.Said(tenant) {
					if s.Topic != "" {
						b, err := json.Marshal(s.Event)
						if err != nil {
							t.Fatal(err)
						}
						out = append(out, events.Event{Topic: s.Topic, Payload: b})
					}
				}
				return out
			}}
		if err := root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		return s
	})
}

// A test of a consumer needs no other fake on the root, and reads the book.
func TestAlone(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, _, floor := deftest.Consume(t, root, approval.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	target, err := entity.Parse("cluster:prod")
	if err != nil {
		t.Fatal(err)
	}
	k, err := floor.Request(ctx, approval.Request{Digest: [32]byte{1}, ActionClass: "restart", Targets: []entity.Ref{target}, Tier: 1, Requester: "fake#alice"})
	if err != nil {
		t.Fatal(err)
	}
	if k, err = floor.Decide(ctx, k.ID, identitiesfake.Caller("acme", "bob", true), approval.VoteApprove, k.Digest, "test", ""); err != nil || k.State != approval.Approved {
		t.Fatalf("the ticket is %+v, %v", k, err)
	}
	// The scripted decisions, for a consumer with no people.
	if err := f.Revoke("acme", k.ID); err != nil {
		t.Fatal(err)
	}
	if k, err = floor.Recheck(ctx, k.ID); err != nil || k.State != approval.Open || !k.Decisions[0].Void {
		t.Fatalf("after Revoke the ticket is %+v, %v", k, err)
	}
	if err := f.Approve("acme", k.ID); err != nil {
		t.Fatal(err)
	}
	if k, err = floor.Recheck(ctx, k.ID); err != nil || k.State != approval.Approved {
		t.Fatalf("after Approve the ticket is %+v, %v", k, err)
	}
	if err := f.Deny("acme", k.ID); !errors.Is(err, approval.ErrClosed) {
		t.Errorf("Deny of an approved ticket = %v", err)
	}
	if all := f.Tickets("acme"); len(all) != 1 || all[0].State != approval.Approved || len(f.Tickets("globex")) != 0 {
		t.Errorf("the book holds %+v", all)
	}
}
