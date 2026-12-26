// SPDX-License-Identifier: Apache-2.0

package harnesstoy_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	harnesstoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/harness-toy"
)

// The obligations half of the suite of harnesses runs on the toy.
func TestConformance(t *testing.T) { conformance.Run(t, MountHarnesses) }

// MountHarnesses is the mount that step 5 of plugin check looks up by its name.
func MountHarnesses(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(harnesstoy.Plugin, nil)), root
}
