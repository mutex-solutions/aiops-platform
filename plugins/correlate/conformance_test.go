// SPDX-License-Identifier: Apache-2.0

package correlate_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/correlate"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/conformance"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountCorrelator) }

// MountCorrelator is the mount that step 5 of plugin check looks up by its name.
func MountCorrelator(t *testing.T) (*kernel.Fiber, *kernel.Root) {
	root := kerneltest.New(t)
	_, dir := tenantsfake.New()
	_, inc := incidentsfake.New()
	_, clk := clockfake.New()
	kerneltest.Mount(root, dir, inc, clk)
	return root.Plugin(correlate.Plugin, nil), root
}
