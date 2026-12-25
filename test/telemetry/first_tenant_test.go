// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"testing"
	"time"
)

const (
	saga = "SELECT concat_ws(' ', tenant, status) FROM tenant_lifecycle.lifecycle_step"
	// firstTenant bounds the wait for the tenant default: the first signing key signs five minutes
	// after the gateway serves it, and the saga looks for it every ten seconds.
	firstTenant = 20 * time.Minute
)

// TestTheFirstTenantBehindTheGateway (X1): a site starts as the dev compose starts it, on an empty
// database and beside a gateway that finds no file at first. The kernel renders the first keys, the
// gateway serves them, and the saga of the tenant default waits for the key that signs and makes the
// tenant at its first attempt, also where the gateway comes late: no wait is an attempt (ADR-068
// decision 39). An enrolment then answers the address that prepare.sh wrote, at which the agent
// reaches the gateway.
func TestTheFirstTenantBehindTheGateway(t *testing.T) {
	t.Parallel() // the whole takes as long as TestAHostBehindTheGateway
	for name, late := range map[string]time.Duration{"at once": 0, "a gateway that is two minutes late": 2 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t, "", late)
			took := s.until(firstTenant, "the first tenant", saga, "default done")
			attempts := s.column("SELECT attempts::text FROM tenant_lifecycle.lifecycle_step")
			signs := s.column("SELECT max(not_before - published_at)::text FROM auth.signing_key")
			starts, _ := s.proxy.state()
			t.Logf("the tenant default is made %s after the start of the kernel, at attempt %s; the first keys sign %s after they are published; the gateway was started %d times",
				took.Round(time.Second), attempts, signs, starts)
			if attempts[0] != "1" {
				t.Errorf("the tenant is made at attempt %s: a wait for the key or the gateway counted as one", attempts[0])
			}
			if rows := s.waiting(); len(rows) > 0 {
				t.Errorf("rows that are not ACTIVE, with what they wait for: %v", rows)
			}
			if status := s.p.Snap().Status; !status.Ready || len(status.Rows) < 40 {
				t.Errorf("the site is ready: %t, with %d rows", status.Ready, len(status.Rows))
			}
			got, err := s.enrols(s.ctl(t, "agent", "token", "create"), "first")
			if err != nil {
				t.Fatal(err)
			}
			if got.EdgeURL != s.edge {
				t.Errorf("an enrolment answers the address %q, and prepare.sh was given that of %q", got.EdgeURL, s.edge)
			}
			if token, code, err := s.token(got.AgentID, got.ClientSecret, "metrics:write"); err != nil || code != 200 || token == "" {
				t.Errorf("the first token of the agent: %d, %v", code, err)
			}
		})
	}
}
