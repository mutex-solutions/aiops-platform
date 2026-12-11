// SPDX-License-Identifier: Apache-2.0

package container

import (
	"errors"
	"fmt"
	"strings"
)

// The label of the two directories of a runner container (ADR-061 decision 83; G3-D12):
// where the host has SELinux, Run writes on each, once it has made it and before it
// writes into it, the current context of the directory with the type container_file_t at
// the level s0, and reads it back; the files written into it then take the type. A test
// sets the three calls; selinux_linux.go holds those of the host, which has SELinux where
// selinuxfs is mounted at /sys/fs/selinux, so an empty directory of that name does not
// count. The library labels the directory of an instance with its own copy of this
// helper.
var (
	selinux  = selinuxfs
	getLabel = getxattr
	setLabel = setxattr
)

// label labels the directory dir container_file_t at s0, where the host has SELinux.
func label(dir string) error {
	if !selinux() {
		return nil
	}
	cur, err := getLabel(dir)
	f := strings.SplitN(cur, ":", 4)
	if err == nil && len(f) < 3 {
		err = errors.New("no context user:role:type")
	}
	want := ""
	if err == nil {
		want = f[0] + ":" + f[1] + ":container_file_t:s0"
		err = setLabel(dir, want)
	}
	if err == nil {
		if got, gerr := getLabel(dir); gerr != nil || got != want {
			err = fmt.Errorf("it reads %q: %v", got, gerr)
		}
	}
	if err != nil {
		return fmt.Errorf("the label container_file_t of %s (ADR-061 decision 83): %w", dir, err)
	}
	return nil
}
