// SPDX-License-Identifier: Apache-2.0

package sqlpostgres

import (
	"os"
	"testing"

	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	healthfake "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// An outage leaves the row ACTIVE, so its probe is what says that the database answers no question
// (ADR-021 decision 5).
func TestTheProbeAsksTheDatabaseOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Skip("set AIOPS_TEST_DSN to run this case on PostgreSQL")
	}
	for at, want := range map[string]health.Status{dsn: health.OK, "postgres://u:p@127.0.0.1:1/db": health.Failed} {
		root := kerneltest.New(t)
		probes, p := healthfake.New()
		_, l := launchfake.New()
		kerneltest.Mount(root, p, l)
		if err := root.Plugin(Plugin, map[string]any{"dsn": at, "rolePrefix": "aiops_"}).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		got, err := probes.Read(t.Context())
		if err != nil || len(got) != 1 || got[0].Name != "database" || got[0].Status != want {
			t.Errorf("the probes answer %+v, %v; want %s", got, err, want)
		}
	}
}
