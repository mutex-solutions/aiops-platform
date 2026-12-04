// SPDX-License-Identifier: Apache-2.0

//go:build unix

package remotehost

import (
	"fmt"
	"os"
	"syscall"
)

// ownDir refuses a socket directory that is no directory, that is not of mode 0700 or
// that another user owns (ADR-041 decision 23). The check of the owner is built on the
// platforms that the build constraint unix names, which alone serve the Unix socket form
// (the owner answers of 2026-12-04 on group 1, under decision 35).
func ownDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("the socket directory: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("the socket directory %s is not a directory", dir)
	}
	if fi.Mode().Perm() != 0o700 {
		return fmt.Errorf("the socket directory %s is of mode %#o, not 0700", dir, fi.Mode().Perm())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != getuid() {
		return fmt.Errorf("the socket directory %s is not owned by the user of the process", dir)
	}
	return nil
}
