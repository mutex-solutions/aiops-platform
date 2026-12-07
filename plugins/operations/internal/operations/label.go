// SPDX-License-Identifier: Apache-2.0

package operations

// host is what the library reads of the host beside the home, a seam of the tests: the
// site user, the uid and gid of this process, and SELinux, whether the host has it, with
// the two calls of the label of the directory of an instance (ADR-047 decision 56;
// G3-D12). Not built yet.
type host struct {
	ids      func() (uid, gid int)
	selinux  func() bool
	getLabel func(path string) (string, error)
	setLabel func(path, label string) error
}
