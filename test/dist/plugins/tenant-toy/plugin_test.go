// SPDX-License-Identifier: Apache-2.0

package tenanttoy_test

import (
	"strings"
	"testing"

	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	tenanttoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tenant-toy"
)

// inTree is a root with the tree of the tenant acme, on the fakes of the process keys.
func inTree(t *testing.T) *kernel.Root {
	t.Helper()
	root := kerneltest.New(t)
	db := sqlfake.For(t, tenanttoy.Plugin)
	_, kvp := kvfake.New()
	_, secretsp := secretsfake.New()
	_, auditp := auditfake.New()
	_, bound := treesfake.NewBound(tenanttoy.Plugin)
	kerneltest.Mount(root, db.Plugin, kvp, secretsp, auditp, tenantsfake.Plugin, bound)
	return root
}

// The echoer passes the obligations half.
func TestConformance(t *testing.T) { conformance.Run(t, MountEchoers) }

// MountEchoers is the mount that step 5 of plugin check looks up by its name.
func MountEchoers(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := inTree(t)
	return conformance.Contribution(root.Plugin(tenanttoy.Plugin, nil)), root
}

// The echoer keeps what it is told through the bound views, and names its tenant.
func TestTheToyKeepsItsValue(t *testing.T) {
	root := inTree(t)
	_, echoersp := echoersfake.New()
	kerneltest.Mount(root, echoersp)
	f := root.Plugin(tenanttoy.Plugin, map[string]any{"token": "t"})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reg echoers.Registry
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(echoers.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = echoers.Key.Of(c); return nil }}))
	for _, tc := range [][2]string{{"hi", "acme: hi"}, {"get 0", `acme holds notes [] kv "" secret "" token "t": get 0`}, {"put one", "acme: put one"},
		{"put two", "acme: put two"}, {"get 1", `acme holds notes ["one" "two"] kv "two" secret "two" token "t": get 1`}} {
		if got, err := reg.Echo(t.Context(), "toy", tc[0]); err != nil || got != tc[1] || !strings.HasSuffix(got, tc[0]) {
			t.Errorf("Echo(%q) = %q, %v; want %q", tc[0], got, err, tc[1])
		}
	}
	if err := root.Plugin(tenanttoy.Plugin, map[string]any{"echoer": "other", "failFor": "acme"}).Await(t.Context()); err == nil {
		t.Error("the row starts for the tenant that failFor names")
	}
}
