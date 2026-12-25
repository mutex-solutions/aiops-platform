// SPDX-License-Identifier: Apache-2.0

package metricsqueryhttp_test

import (
	"testing"

	metricsqueryhttp "github.com/mutex-solutions/aiops-platform/plugins/metrics-query-http"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/conformance"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountMetricsquery) }

// MountMetricsquery is the mount that step 5 of plugin check looks up by its name: the row itself,
// over HTTP to a server that replays the corpus.
func MountMetricsquery(t *testing.T, store *conformance.Store) *conformance.Env {
	root := kerneltest.New(t)
	_, dp := dialerfake.New()
	held, sp := secretsfake.New()
	held.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: metricsqueryhttp.ID}, true
	})
	held.Seed("acme", metricsqueryhttp.ID, "", "store-token", []byte("token-of-acme")) // the tenant of the suite
	kerneltest.Mount(root, dp, sp)
	fiber := root.Plugin(metricsqueryhttp.Plugin, map[string]any{"endpoint": store.Serve(t, apiPath), "auth": map[string]any{"secret": "store-token"}})
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &conformance.Env{Root: root, Provider: fiber, Calls: store.Calls}
}
