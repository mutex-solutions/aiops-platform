// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// host is what the library reads of the host beside the home, a seam of the tests: the
// site user, the uid and gid of this process, and SELinux, whether the host has it, with
// the two calls of the label of the directory of an instance (ADR-047 decision 56;
// G3-D12).
type host struct {
	ids      func() (uid, gid int)
	selinux  func() bool
	getLabel func(path string) (string, error)
	setLabel func(path, label string) error
}

// system returns the host of the library: the seam of a test, or this process and its
// host, which has SELinux where selinuxfs is mounted at /sys/fs/selinux, so that an
// empty directory of that name does not count, and whose labels are the extended
// attribute security.selinux (G3-D12; selinux_linux.go). A host that is not Linux has
// no SELinux.
func (l Library) system() *host {
	if l.host != nil {
		return l.host
	}
	return &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: selinuxfs, getLabel: getLabel, setLabel: setLabel}
}

// label gives the directory of an instance and its files the type container_file_t at
// the level s0 of the shared label, where the host has SELinux, and says so for each path
// (ADR-047 decisions 56 and 57, the note of 2026-12-07 at decision 56): each file first,
// then the directory, each the current context of its path with that type and that
// level, and then every label read back, so that a run cut off part-way leaves what the
// next read finds. A write that is refused, or a label that reads back otherwise, fails
// and names the path and the error.
func (s *host) label(dir string) ([]string, error) {
	if !s.selinux() {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		paths = append(paths, filepath.Join(dir, e.Name()))
	}
	paths = append(paths, dir)
	want := map[string]string{}
	for _, p := range paths {
		cur, err := s.getLabel(p)
		f := strings.SplitN(cur, ":", 4)
		if err == nil && len(f) < 3 {
			err = errors.New("no context user:role:type")
		}
		if err == nil {
			want[p] = f[0] + ":" + f[1] + ":container_file_t:s0"
			err = s.setLabel(p, want[p])
		}
		if err != nil {
			return nil, fmt.Errorf("the label container_file_t of %s (ADR-047 decision 56): %w", p, err)
		}
	}
	var notes []string
	for _, p := range paths {
		got, err := s.getLabel(p)
		if err == nil && got != want[p] {
			err = fmt.Errorf("it reads %q", got)
		}
		if err != nil {
			return nil, fmt.Errorf("the label %s of %s does not read back (ADR-047 decision 56): %w", want[p], p, err)
		}
		notes = append(notes, p+": labelled container_file_t")
	}
	return notes, nil
}
