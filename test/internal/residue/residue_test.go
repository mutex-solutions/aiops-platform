// SPDX-License-Identifier: Apache-2.0

package residue

import (
	"slices"
	"testing"
)

// A purge answers for each row that is gone, for every row of limiter but the lease of its
// approval, and for a job changed in what the clock does not move; the clock's items and new
// jobs of its scopes are not its work.
func TestDisturbed(t *testing.T) {
	got := Disturbed([]string{"changed: rows audit_chain.audit_event platform", "changed: rows jobs_queue.river_job aiops/paging clock",
		"new: rows limiter.tenant_lease default/plugin-manager/approval/t1",
		"new: rows jobs_queue.river_job aiops/audit-chain", "new: rows jobs_queue.river_job aiops/audit-chain 42",
		"changed: rows jobs_queue.river_job acme/vault", "changed: rows jobs_queue.river_job aiops/paging",
		"changed: rows jobs_queue.river_job aiops/paging 42", "gone: rows jobs_queue.river_job aiops/paging",
		"changed: rows limiter.tenant_lease default/other", "gone: rows limiter.tenant_lease default/other", "gone: schema acme__vault"})
	if want := []string{"changed: rows jobs_queue.river_job acme/vault", "changed: rows jobs_queue.river_job aiops/paging",
		"changed: rows jobs_queue.river_job aiops/paging 42", "gone: rows jobs_queue.river_job aiops/paging",
		"changed: rows limiter.tenant_lease default/other", "gone: rows limiter.tenant_lease default/other", "gone: schema acme__vault"}; !slices.Equal(got, want) {
		t.Errorf("a purge answers for %q, want %q", got, want)
	}
}
