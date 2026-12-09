// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A remote row whose kept files no longer hash to the locked digest is denied before the
// ten checks, as its manifest does not read, and at boot and in profile render the denial
// says that its unit may still run and names the command that stops it, as a denial of
// checks 5 and 10 does (ADR-020 decision 32; ADR-061 decision 52, its note of 2026-12-07).
// The entry points that start no unit say nothing of a unit.
func TestTheDenialOfAChangedRemoteRowNamesItsUnit(t *testing.T) {
	expectfail.Run(t, "a remote row whose kept files do not read is denied with no word of its unit: round 1 of group 3 fixes it", func(t testing.TB) {
		for _, kept := range []string{"bundle.yaml", "plugin.yaml"} {
			for _, entry := range []Entry{EntryBoot, EntryRender, EntryInstall, EntryCheck, EntryOffline} {
				fx := newRemoteFix(remoteText("acme/echo"))
				f := fx.home["bundles/acme/echo/"+kept]
				f.Data = append(append([]byte{}, f.Data...), "# changed\n"...)
				d, denied := fx.gateAt(t, entry).Denial("echo:e1")
				switch {
				case !denied || !strings.Contains(d.Reason, "does not hash"):
					t.Errorf("a changed %s at %s: %+v, %t; want the row denied by its kept files", kept, entry, d, denied)
				case entry == EntryBoot || entry == EntryRender:
					if !strings.HasSuffix(d.Reason, stillRuns) || strings.Count(d.Reason, `run "aiopsctl`) != 1 {
						t.Errorf("a changed %s at %s: %q; want it to end with %q", kept, entry, d.Reason, stillRuns)
					}
				case strings.Contains(d.Reason, "its unit may still run"):
					t.Errorf("a changed %s at %s, which starts no unit: %q", kept, entry, d.Reason)
				}
			}
		}
	})
}
