// SPDX-License-Identifier: Apache-2.0

package echoerremote_test

import (
	"testing"

	echoerremote "github.com/mutex-solutions/aiops-platform/examples/echoer-remote"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the obligations of the echoers suite on the plugin in process
// (T2), the value that its main serves in the runtime remote.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(echoerremote.Plugin, nil)), root
	})
}

// TestSolo mounts the plugin alone, with the recording fake of echoers (T1).
func TestSolo(t *testing.T) {
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, echoerremote.Plugin)
	if got := rec.Inventory(); len(got) != 1 {
		t.Fatalf("the plugin registered %v, want one echoer", got)
	}
}
