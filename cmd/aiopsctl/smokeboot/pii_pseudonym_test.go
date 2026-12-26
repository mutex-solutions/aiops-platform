// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"sync"
	"testing"

	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestPIIPseudonymSuiteOnDSN is the suite of pii on the row beside the real rows of secrets, kek,
// sql and durable.
func TestPIIPseudonymSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		s := newSecretsSite(t)
		return &conformance.Env{Root: s.root, Provider: s.mount(piipseudonym.Plugin, nil, moduleOf(t, piipseudonym.Plugin))}
	})
}

// TestPIIPseudonymOnDSN: two processes of a site that get the first texts of a tenant at once
// agree on its salt, which is the one secret of the row and no plain text in the table, and a
// purge of the row takes it.
func TestPIIPseudonymOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSecretsSite(t)
	var views []pii.PII
	for _, on := range []*secretsSite{s, s.peer(t, kekKey('k'))} {
		on.mount(piipseudonym.Plugin, nil, moduleOf(t, piipseudonym.Plugin))
		kerneltest.Mount(on.root, kernel.Define(kernel.Plugin{ID: "aiops-test/scrubs", Inject: []kernel.Dep{kernel.Need(pii.Key)},
			Apply: func(c *kernel.Context, _ any) error { views = append(views, pii.Key.Of(c)); return nil }}))
	}
	scrub := func(tenant string) string {
		t.Helper()
		got := make([]string, 8)
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				out, err := views[i%2].Scrub(tenantsfake.As(t.Context(), tenant), "bob@example.org")
				if err != nil {
					t.Errorf("Scrub of process %d for %s: %v", i%2, tenant, err)
				}
				got[i] = out
			})
		}
		wg.Wait()
		for _, g := range got {
			if g != got[0] || g == "" {
				t.Fatalf("the texts of %s have the pseudonyms %v, want one", tenant, got)
			}
		}
		return got[0]
	}
	acme, globex := scrub("acme"), scrub("globex")
	if acme == globex || scrub("acme") != acme {
		t.Errorf("acme has %s and globex %s; want one for each, and the same again", acme, globex)
	}
	var secrets int
	if err := s.admin.QueryRow(t.Context(), `SELECT count(*) FROM secrets.secret WHERE scope = $1 AND name = 'salt'`, piipseudonym.ID).Scan(&secrets); err != nil || secrets != 2 {
		t.Errorf("the row has %d salts, %v; want one for each of 2 tenants", secrets, err)
	}
	if err := s.Purge(tenantsfake.As(t.Context(), "acme"), piipseudonym.ID, "acme"); err != nil {
		t.Fatal(err)
	}
	if scrub("acme") == acme || scrub("globex") != globex {
		t.Error("after a purge of acme its pseudonym is the old one, or that of globex is another")
	}
}
