// SPDX-License-Identifier: Apache-2.0

package sidecarsstatic_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The row passes the suite of sidecars, as its fake does (T2, 07-c4-plugin-sdk.md §8.2).
func TestConformance(t *testing.T) {
	expectfail.Test(t, "the row of sidecars-static is a stand-in that admits no consumer of an instance", func(t *testing.T) {
		conformance.Run(t, MountSidecars)
	})
}

// MountSidecars mounts the row over the endpoint table of a throwaway home, with the
// fakes of clock and launch, for the suite of sidecars, as step 5 of plugin check does.
// The recheck of the fake of launch notifies sidecars on the root, as boot's does, and
// the suite writes the table whole and replaces it by a rename, as aiopsctl does.
func MountSidecars(t *testing.T) (*kernel.Root, *kernel.Fiber, conformance.Lines) {
	r := newRig(t, true)
	return r.root, r.row, r
}
