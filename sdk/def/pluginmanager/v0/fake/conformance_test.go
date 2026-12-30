// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, mount) }

func mount(t *testing.T) conformance.Site {
	s, _ := mountFake(t)
	return s
}

func mountFake(t *testing.T) (conformance.Site, *fake.Fake) {
	f, p := fake.New()
	root := kerneltest.New(t)
	deftest.Tenants(t, root)
	_, _, dir := deftest.Consume(t, root, tenants.Key)
	if err := dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: conformance.Ann.Subject(), Role: tenants.PlatformAdmin}); err != nil {
		t.Fatal(err)
	}
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	s := conformance.Site{Root: root, Provider: fiber, Queue: f.Queue, Spec: "oci://registry.test/hours:0.1.0", ID: "acme/hours", Digest: "sha256:" + strings.Repeat("a", 64), Records: f.Records,
		Silent:    func() (string, <-chan struct{}) { return "oci://silent.test/x:1", f.Silence("oci://silent.test/x:1") },
		Dropping:  f.Dropping,
		Approve:   func(_ *testing.T, scope string, _ identities.Caller) { f.Approve(scope) },
		PutSecret: func() { f.PutSecret(conformance.Scope) }}
	row := plugininventory.Row{ID: conformance.Row, Plugin: "aiops/metrics-query-http", State: kernel.Active}
	f.Put(row)
	f.Put(plugininventory.Row{ID: conformance.Manager, Plugin: "aiops/plugin-manager", State: kernel.Active})
	f.SetSite(pluginmanager.Site{Site: operations.Site{Added: []operations.Added{
		{ID: conformance.Scope, Rows: []operations.AddedRow{{ID: row.ID, Enabled: true}, {ID: conformance.OffRow}}},
		{ID: "acme/identity", Registers: []string{"identities"}, Rows: []operations.AddedRow{{ID: conformance.IdentityRow}}},
	}}, Mounted: []plugininventory.Row{row}})
	f.SetSettings(operations.RowSettings{Row: row.ID, Plugin: row.Plugin, Added: conformance.Scope, Enabled: true,
		Fields: []operations.SettingField{{Name: conformance.ConfigField, Set: true, Value: json.RawMessage(`"initial label"`)}}})
	f.SetWants(conformance.Scope, []operations.Want{{Scope: conformance.Scope, Name: conformance.WantedSecret, Rows: []string{row.ID},
		Digest: strings.Repeat("b", 64)}})
	f.Offer(s.Spec, operations.Inspected{ID: s.ID, Version: "0.1.0", Digest: s.Digest})
	f.OfferReview(s.Spec, pluginmanager.Review{ID: s.ID, Version: "0.1.0", Digest: s.Digest,
		Added: operations.Added{ID: s.ID, Title: "Hours", Rows: []operations.AddedRow{{ID: "hours:quiet", Plugin: s.ID}}}})
	f.Store(conformance.Scope, conformance.Stored)
	return s, f
}

func TestHoldAct(t *testing.T) {
	s, f := mountFake(t)
	_, _, m := deftest.Consume(t, s.Root, pluginmanager.Key)
	ctx, cancel := context.WithTimeout(identities.With(t.Context(), conformance.Ann), 10*time.Second)
	defer cancel()
	id := strings.Repeat("a", 64)
	at, finish := f.HoldAct(id, operations.StageVerified)
	defer finish("")
	if _, err := m.Start(ctx, pluginmanager.Ask{ID: id, Do: pluginmanager.Install, Spec: s.Spec, Digest: s.Digest}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-at:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	a, err := m.Act(ctx, id)
	if err != nil || a.End != "" || len(a.Stages) != 3 || a.Stages[2].Name != operations.StageVerified {
		t.Fatalf("held act = %+v, %v, want verified", a, err)
	}
	finish(pluginmanager.EndRefused)
	for a.End == "" && ctx.Err() == nil {
		a, err = m.Act(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Millisecond):
		}
	}
	if a.End != pluginmanager.EndRefused || len(s.Queue.Submissions()) != 0 || len(f.Records()) != 1 {
		t.Errorf("held act ended as %+v with submissions %+v and records %+v", a, s.Queue.Submissions(), f.Records())
	}
}
