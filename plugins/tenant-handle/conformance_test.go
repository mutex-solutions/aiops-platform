// SPDX-License-Identifier: Apache-2.0

package tenanthandle_test

import (
	"testing"

	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The tenant-handle row passes the group-1 suite of tenants, as its fake does.
func TestConformance(t *testing.T) {
	conformance.Run(t, MountTenants)
}

// MountTenants mounts the tenant-handle row for the plugin's suite (plugin check step 5).
func MountTenants(t *testing.T) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	f := root.Plugin(tenanthandle.Plugin, nil)
	active(t, f)
	return root, f
}
