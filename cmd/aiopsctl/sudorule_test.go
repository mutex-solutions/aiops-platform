// SPDX-License-Identifier: Apache-2.0

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The sudoers rule of the systemd job admits root's steps of ADR-061 decision 48 in their
// one form each, and no argument that spans words: an install that names another target
// directory, or an enable of a second unit, is refused, as sudo -l lists it, which runs
// nothing (G3-D30). Installing and enabling a unit as root is still root's power, so the
// rule is the job's, for its throwaway machine, and no operator's setup.
func TestSystemdUnitsSudoRule(t *testing.T) {
	systemdUnits(t)
	expectfail.Run(t, "the sudoers rule of the job matches a word of the arguments across words: round 1 of group 3 fixes it", func(t testing.TB) {
		unit, dir := "/etc/systemd/system/"+unitName(t)+".service", t.TempDir()
		for _, c := range []struct {
			args []string
			ok   bool
		}{
			{[]string{"/usr/bin/install", "-o", "root", "-g", "root", "-m", "0644", filepath.Join(dir, "remote-plugin-x.service"), unit}, true},
			{[]string{"/usr/bin/systemctl", "enable", "--now", "remote-plugin-x.service"}, true},
			{[]string{"/usr/bin/install", "-o", "root", "-g", "root", "-m", "0644", "-t", "/etc/sudoers.d", filepath.Join(dir, "grant"), unit}, false},
			{[]string{"/usr/bin/install", "-o", "root", "-g", "root", "-m", "0644", filepath.Join(dir, "x.service"), "/etc/systemd/system/remote-plugin-x.service", unit}, false},
			{[]string{"/usr/bin/systemctl", "enable", "--now", "remote-plugin-x.service", "sshd.service"}, false},
		} {
			out, err := runtimeCmd(t, "sudo", append([]string{"-n", "-l"}, c.args...)...)
			if (err == nil) != c.ok {
				t.Errorf("sudo -l %s: %v, %s; want it admitted %t", strings.Join(c.args, " "), err, out, c.ok)
			}
		}
	})
}
