// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A home whose path holds a glob metacharacter is a literal path: Home, check5,
// remoteIDs, remoteOf, holders, enabledElsewhere, removedRemote and the cleanup after
// Remove read the profiles, locks, records and remote files of this home alone, never
// another home that the old filepath.Glob(h.path(...)) patterns selected instead
// (§4 (cc); ADR-047 decision 14; ADR-061 decision 49; ADR-063 decision 68).
func TestHomePathMetacharactersAreLiteral(t *testing.T) {
	expectfail.Run(t, "filepath.Glob expands metacharacters of the home path, hiding or selecting another home", func(t testing.TB) {
		cases := []struct{ name, home, sibling string }{
			{"literal bracket", `home[1]`, `home1`},
			{"literal backslash", `home\g`, `homeg`},
			{"literal star", `home*`, `home~`},
			{"literal question", `home?`, `home~`},
		}
		for _, c := range cases {
			base := t.TempDir()
			home := filepath.Join(base, c.home)
			sibling := filepath.Join(base, c.sibling)
			lock := func(digest string) string {
				return "lockVersion: 1\nartifacts:\n  - {id: acme/echo-remote, digest: " + digest + "}\n"
			}
			put(t, Home{Dir: home}, "trust.yaml", "signers: []\n")
			put(t, Home{Dir: home}, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
			put(t, Home{Dir: home}, "profiles/dev/plugins.lock", lock("sha256:dev"))
			put(t, Home{Dir: home}, "profiles/other/profile.yaml", "bundles: [aiops-core]\n")
			put(t, Home{Dir: home}, "profiles/other/plugins.lock", lock("sha256:other"))
			put(t, Home{Dir: home}, "verified/sha256-aa/record.yaml", "kind: distribution\ndigest: sha256:aa\nsigner: key\nid: own\n")
			put(t, Home{Dir: home}, "bundles/acme/echo-remote/artifact.json", "{}")
			put(t, Home{Dir: home}, "remote/units/acme/unit-own/compose.yaml", "services: {}\n")
			put(t, Home{Dir: home}, "remote/instances/acme/inst-own/cert.pem", "own\n")
			put(t, Home{Dir: home}, "remote/pins/acme/pin-own/cert.pem", "own\n")
			put(t, Home{Dir: home}, "remote/kernel/cert.pem", "own\n")

			put(t, Home{Dir: sibling}, "trust.yaml", "signers: []\n")
			put(t, Home{Dir: sibling}, "profiles/evil/profile.yaml", "bundles: [acme/echo-remote, acme/unit-own]\n")
			put(t, Home{Dir: sibling}, "profiles/evil/plugins.lock", lock("sha256:evil"))
			put(t, Home{Dir: sibling}, "verified/sha256-ee/record.yaml", "kind: distribution\ndigest: sha256:ee\nsigner: key\nid: evil\n")
			put(t, Home{Dir: sibling}, "bundles/acme/echo-remote/artifact.json", "{}")
			put(t, Home{Dir: sibling}, "remote/units/acme/unit-evil/compose.yaml", "services: {}\n")
			put(t, Home{Dir: sibling}, "remote/instances/acme/inst-evil/cert.pem", "evil\n")
			put(t, Home{Dir: sibling}, "remote/pins/acme/pin-evil/cert.pem", "evil\n")
			put(t, Home{Dir: sibling}, "remote/kernel/cert.pem", "evil\n")

			l := Library{Box: newUnitBox(), LockWait: time.Second}
			h, err := l.Home(t.Context(), def.HomeRequest{Caller: caller(), Home: home})
			if err != nil {
				t.Errorf("Home: %v", err)
			}
			if !slices.Equal(h.Profiles, []string{"dev", "other"}) {
				t.Errorf("Home.Profiles = %v; want [dev other]", h.Profiles)
			}
			if len(h.Records) != 1 || h.Records[0].ID != "own" {
				t.Errorf("Home.Records = %+v; want the record own alone", h.Records)
			}
			ids := slices.Sorted(maps.Keys(h.Remote.IDs))
			if !slices.Equal(ids, []string{"acme/inst-own", "acme/pin-own", "acme/unit-own"}) {
				t.Errorf("Home.Remote.IDs = %v; want the three ids of this home alone", ids)
			}

			if got := remoteIDs(Home{Dir: home}); !slices.Equal(got, []string{"acme/unit-own"}) {
				t.Errorf("remoteIDs = %v; want [acme/unit-own]", got)
			}

			_, why := l.check5(t.Context(), Home{Dir: home}, "acme/echo-remote")
			wantWhy := "the kept artifact.json of acme/echo-remote is not the locked digest sha256:other"
			if why != wantWhy {
				t.Errorf("check5 = %q; want %q", why, wantWhy)
			}

			_, held, unread := holders(Home{Dir: home}, "dev", "acme/echo-remote")
			if len(unread) != 0 || !maps.Equal(held, map[string]string{"other": "sha256:other"}) {
				t.Errorf("holders = %v, %v; want only other at sha256:other", held, unread)
			}

			box := &profileBox{unitBox: newUnitBox(), full: map[string][]launch.Row{
				"other": {{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}},
				"evil":  {{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}},
			}}
			left, notes := Library{Box: box}.enabledElsewhere(t.Context(), Home{Dir: home}, "dev", "acme/echo-remote", launch.Rendered{})
			if left || len(notes) != 0 {
				t.Errorf("enabledElsewhere = %v, %v; want false and no notes", left, notes)
			}

			changes, err := removedRemote(Home{Dir: home}, "acme/unit-own")
			if err != nil || !slices.ContainsFunc(changes, func(c Change) bool { return c.Path == "remote/units/acme/unit-own" && c.Remove }) {
				t.Errorf("%s: removedRemote = %+v, %v; want the files of unit-own removed despite the sibling profile", c.name, changes, err)
			}
		}

		// Only the sibling still names the removed bundle (ADR-047 decision 10).
		for _, c := range cases {
			base := t.TempDir()
			home := filepath.Join(base, c.home)
			sibling := filepath.Join(base, c.sibling)
			l := Library{Box: installBox{&packBox{sum: packSummary()}}, LockWait: time.Second}
			put(t, Home{Dir: home}, "profiles/dev/profile.yaml", "bundles: [aiops-core, acme/connector-x]\n")
			put(t, Home{Dir: home}, "bundles/acme/connector-x/bundle.yaml", "[]\n")
			put(t, Home{Dir: home}, "content/acme/connector-x/example", "fixture")
			put(t, Home{Dir: home}, "profiles/ops/profile.yaml", "bundles: [aiops-core]\n")
			put(t, Home{Dir: sibling}, "profiles/evil/profile.yaml", "bundles: [acme/connector-x]\n")
			if _, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/connector-x"}); err != nil {
				t.Fatalf("%s: Remove: %v", c.name, err)
			}
			for _, rel := range []string{"bundles/acme/connector-x", "content/acme/connector-x"} {
				if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s: %s stays after Remove: %v; want it deleted when no profile of this home names the id", c.name, rel, err)
				}
			}
		}
	})
}
