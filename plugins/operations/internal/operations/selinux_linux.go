// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"strings"
	"syscall"
)

// selinuxMagic is the magic number of selinuxfs that statfs(2) reports.
const selinuxMagic = 0xf97cff8c

// selinuxfs reports whether selinuxfs is mounted at /sys/fs/selinux (G3-D12).
func selinuxfs() bool {
	var st syscall.Statfs_t
	return syscall.Statfs("/sys/fs/selinux", &st) == nil && uint32(st.Type) == selinuxMagic
}

// getLabel reads the label of p, the extended attribute security.selinux.
func getLabel(p string) (string, error) {
	b := make([]byte, 1024)
	n, err := syscall.Getxattr(p, "security.selinux", b)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b[:n]), "\x00"), nil
}

// setLabel writes the label of p.
func setLabel(p, label string) error {
	return syscall.Setxattr(p, "security.selinux", []byte(label), 0)
}
