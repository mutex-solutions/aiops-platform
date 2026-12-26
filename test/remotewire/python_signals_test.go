// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/remotewire/proxytest"
)

// TestPythonParsesSignals runs the obligations half of the suite of signals on a parser in Python,
// through the proxy fiber of the release and over mutual TLS, with the payloads of
// examples/signal-ingest-remote (00-decisions.md section 4.1).
func TestPythonParsesSignals(t *testing.T) {
	python(t)
	const id = "aiops-test/signals-ok"
	manifest, err := os.ReadFile(filepath.Join(root(t), "python", "tests", "plugins", "signals_ok", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	h := proxytest.NewHome(t)
	h.Pair(id)
	address := net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), freePort(t))
	start(t, "signals_ok", address, "AIOPS_REMOTE_CREDENTIALS="+credentials(h.Dir, id))
	h.Line(id, address, proxytest.Attempt(1))
	families := conformance.Fixtures(t, filepath.Join(root(t), "examples", "signal-ingest-remote", "fixtures", "signals"))
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		k := h.Kernel(t)
		return conformance.Contribution(k.Root.Plugin(proxytest.Suite(t, manifest), map[string]any{"name": "remote"}), families...), k.Root
	})
}
