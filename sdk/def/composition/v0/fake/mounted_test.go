// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestMountedServesTheRowsMountedNow(t *testing.T) {
	f, provider := fake.New()
	f.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{
		{ID: "a", Plugin: "aiops/a", State: kernel.Active},
		{ID: "b", Plugin: "aiops/b", State: kernel.Pending},
	}})
	consumer := kernel.Define(kernel.Plugin{ID: "aiops/consumer", Inject: []kernel.Dep{kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			rd := composition.Key.Of(c)
			got := rd.Mounted(composition.ScopeProcess)
			if len(got) != 2 || got[0].ID != "a" || got[1].Plugin != "aiops/b" || got[1].State != kernel.Pending {
				t.Errorf("Mounted(process) = %+v", got)
			}
			if tenant := rd.Mounted(composition.ScopeTenant); len(tenant) != 0 {
				t.Errorf("Mounted(tenant) = %+v", tenant)
			}
			if len(got) == 2 {
				got[0].ID = "changed"
				if again := rd.Mounted(composition.ScopeProcess); again[0].ID != "a" {
					t.Error("Mounted returned a shared slice")
				}
			}
			return nil
		}})
	root := kerneltest.New(t)
	kerneltest.Mount(root, provider, consumer)
}

func TestMountedIncludesACandidateBesideCommitted(t *testing.T) {
	f, _ := fake.New()
	committed := []composition.Row{{ID: "a", Plugin: "aiops/a", State: kernel.Active}}
	f.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: committed})
	candidate := append(append([]composition.Row(nil), committed...), composition.Row{ID: "cand", Plugin: "aiops/c", State: kernel.Pending})
	f.Mount(composition.ScopeProcess, candidate)
	if g, _ := f.Committed(composition.ScopeProcess); len(g.Rows) != 1 || g.Rows[0].ID != "a" {
		t.Errorf("Committed changed by Mount: %+v", g)
	}
	got := f.Mounted(composition.ScopeProcess)
	if len(got) != 2 || got[1].ID != "cand" || got[1].State != kernel.Pending {
		t.Errorf("Mounted = %+v", got)
	}
	got[1].ID = "changed"
	if again := f.Mounted(composition.ScopeProcess); again[1].ID != "cand" {
		t.Error("Mounted returned a shared slice")
	}
}
