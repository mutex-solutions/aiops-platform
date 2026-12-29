// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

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
	f, p := fake.New()
	root := kerneltest.New(t)
	deftest.Tenants(t, root)
	_, _, dir := deftest.Consume(t, root, tenants.Key)
	if err := dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: conformance.Ann.Subject(), Role: tenants.PlatformAdmin}); err != nil {
		t.Fatal(err)
	}
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	s := conformance.Site{Root: root, Provider: fiber, Queue: f.Queue, Spec: "oci://registry.test/hours:0.1.0", ID: "acme/hours", Digest: "sha256:0a", Records: f.Records,
		Silent:   func() (string, <-chan struct{}) { return "oci://silent.test/x:1", f.Silence("oci://silent.test/x:1") },
		Dropping: f.Dropping,
		Approve:  func(_ *testing.T, scope string, _ identities.Caller) { f.Approve(scope) }}
	row := plugininventory.Row{ID: conformance.Row, Plugin: "aiops/metrics-query-http", State: kernel.Active}
	f.Put(row)
	f.Put(plugininventory.Row{ID: conformance.Manager, Plugin: "aiops/plugin-manager", State: kernel.Active})
	f.SetSite(pluginmanager.Site{Site: operations.Site{Added: []operations.Added{{ID: conformance.Scope,
		Rows: []operations.AddedRow{{ID: row.ID, Enabled: true}, {ID: conformance.OffRow}}}}}, Mounted: []plugininventory.Row{row}})
	f.Offer(s.Spec, operations.Inspected{ID: s.ID, Digest: s.Digest})
	f.Store(conformance.Scope, conformance.Stored)
	return s
}
