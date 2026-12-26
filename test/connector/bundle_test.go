// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAnOptionalBundleIsInstalledByItsName: a bundle of the release that no profile lists comes with plugin
// install, its rows off until each is enabled, and goes with plugin remove. Nothing is fetched and nobody edits
// a file (00-decisions.md section 4.4; 08-profiles-roadmap-adrs.md section 1.5).
func TestAnOptionalBundleIsInstalledByItsName(t *testing.T) {
	for bundle, rows := range map[string][]string{"aiops-oncall-external": {"on-call-provider-external"},
		"aiops-chatops-slack": {"approval-surface-slack", "chat-commands-slack", "chat-surface-slack", "identity-link-slack", "notifier-slack"}} {
		d := newDesk(t)
		layer := filepath.Join(d.home, "profiles", "self-host-full")
		has := func(when string, on map[string]string) {
			t.Helper()
			dump := d.does(d.work, "profile", "render", "--profile", "self-host-full", "--dump")
			for _, row := range rows {
				want := on[row]
				if _, line, found := strings.Cut(dump, "\nrow "+row+" "); found != (want != "") || !strings.Contains(strings.SplitN(line, "\n", 2)[0], want) {
					t.Errorf("%s the row %s is %q, want %s", when, row, strings.SplitN(line, "\n", 2)[0], want)
				}
			}
		}
		off, one := map[string]string{}, map[string]string{}
		for _, row := range rows {
			off[row], one[row] = "enabled=false", "enabled=false"
		}
		one[rows[0]] = "enabled=true"
		d.does(d.work, "plugin", "install", bundle, "--profile", "self-host-full")
		has("behind plugin install", off)
		if code, _, says := d.run(d.work, "plugin", "install", bundle, "--profile", "self-host-full"); code == 0 || !strings.Contains(says, "lists "+bundle) {
			t.Errorf("a second install ends with %d: %s", code, says)
		}
		d.does(d.work, "plugin", "enable", rows[0], "--profile", "self-host-full")
		has("behind plugin enable", one)
		d.does(d.work, "plugin", "remove", bundle, "--profile", "self-host-full")
		has("behind plugin remove", nil)
		if b, err := os.ReadFile(filepath.Join(layer, "aiops.patch.yml")); err != nil || strings.Contains(string(b), rows[0]) {
			t.Errorf("behind plugin remove the profile layer is %s, %v", b, err)
		}
	}
	d := newDesk(t)
	for _, bundle := range []string{"aiops-base", "aiops-none"} { // one that the profile is made of, and one that is none
		if code, _, says := d.run(d.work, "plugin", "remove", bundle, "--profile", "self-host-full"); code == 0 {
			t.Errorf("plugin remove %s: %s", bundle, says)
		}
	}
	if code, _, says := d.run(d.work, "plugin", "install", "aiops-none", "--profile", "self-host-full"); code == 0 || !strings.Contains(says, "aiops-none") {
		t.Errorf("a bundle that is none is installed: %s", says)
	}
}
