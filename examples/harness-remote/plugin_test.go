// SPDX-License-Identifier: Apache-2.0

package harnessremote_test

import (
	"testing"

	harnessremote "github.com/mutex-solutions/aiops-platform/examples/harness-remote"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the obligations of the harnesses suite on the plugin in process (T2), the
// value that its main serves in the runtime remote.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(harnessremote.Plugin, nil)), root
	})
}
