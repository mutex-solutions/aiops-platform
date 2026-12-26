// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// TestPythonRunsAHarness runs the obligations half of the suite of harnesses on a harness in Python, through
// the proxy fiber of the release and over mutual TLS (07-c4-plugin-sdk.md section 6): its steps are a stream
// of the SDK, and the models and the tools of a run come by the clients of llm and tools that the generator
// writes.
func TestPythonRunsAHarness(t *testing.T) {
	python(t)
	const id = "aiops-test/harness-ok"
	manifest, err := os.ReadFile(filepath.Join(root(t), "python", "tests", "plugins", "harness_ok", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	h := proxytest.NewHome(t)
	h.Pair(id)
	address := net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), freePort(t))
	start(t, "harness_ok", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(h.Dir, id))
	h.Line(id, address, proxytest.Attempt(1))
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		_, mint := tenantsfake.NewFor(kernel.Plugin{Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey}})
		k := h.KernelWith(t, mint)
		return conformance.Contribution(k.Root.Plugin(proxytest.Suite(t, manifest), map[string]any{"name": "remote"}), tenants.MintKey), k.Root
	})
}
