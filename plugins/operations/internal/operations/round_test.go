// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The image of remote code is named so that Docker reads its registry as the host from
// which install read the artifact: a first component with no ".", no ":" and other than
// localhost is a namespace of Docker Hub to Docker, so such a registry is refused with the
// reason and the form to write instead (ADR-047 decision 31).
func TestTheImageNameIsTheRegistryOfTheArtifact(t *testing.T) {
	l := Library{Box: newRemoteBox()}
	a := trusted{pluginYAML: pluginYAML{ID: "acme/echo", Entrypoint: "./echo"}, image: "sha256:" + strings.Repeat("ab", 32)}
	for repo, ok := range map[string]bool{"registry/acme/echo": false, "registry:443/acme/echo": true, "localhost/acme/echo": true, "registry.example/acme/echo": true} {
		_, _, err := l.remoteChanges(Home{Dir: t.TempDir()}, a, repo)
		if ok && err != nil || !ok && (!errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "Docker Hub") || !strings.Contains(err.Error(), "registry:443")) {
			t.Errorf("the unit of the image %s: %v; want it admitted %t, a refusal naming Docker Hub and the form registry:443 otherwise", repo, err, ok)
		}
	}
}

// image.json is one object of exactly the three members mediaType, digest and size, by
// those names in that case, each once (ADR-047 decision 23).
func TestImageJSONHoldsItsMembersOnce(t *testing.T) {
	d := "sha256:" + strings.Repeat("ab", 32)
	for name, body := range map[string]string{
		"keys in another case": fmt.Sprintf(`{"MEDIATYPE":"application/vnd.oci.image.manifest.v1+json","Digest":"%s","SIZE":1244}`, d),
		"a duplicate key":      fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","digest":"%s","size":1244}`, strings.Repeat("cd", 32), d),
	} {
		l := Library{Box: newRemoteBox(), LockWait: time.Second}
		home := filepath.Join(t.TempDir(), "home")
		out := handRemote(t, l, home, []string{"remote"}, imageLayer(body, d))
		_, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: out})
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "image.json") {
			t.Errorf("%s: %v; want a refusal naming image.json", name, err)
		}
	}
}

// A remote removal still names the profile items it kept after dropping the
// enabled field, even when it also checks other profiles (ADR-047 decision 10).
func TestRemoveNamesTheRemoteProfileItemItKeeps(t *testing.T) {
	l, home := site(t, newUnitBox())
	const layer = "profiles/dev/aiops.patch.yml"
	put(t, Home{Dir: home}, layer, "- {id: 'echo-remote:echo', enabled: true, config: {level: 2}}\n")
	ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
	if err != nil {
		t.Fatal(err)
	}
	var items []map[string]any
	if err := readYAML(filepath.Join(home, layer), &items); err != nil || len(items) != 1 || items[0]["id"] != "echo-remote:echo" || items[0]["enabled"] != nil || items[0]["config"] == nil {
		t.Fatalf("the kept profile layer: %v, %v", items, err)
	}
	expectfail.Run(t, "the check of other profiles overwrites the note of a kept remote item", func(t testing.TB) {
		if !strings.Contains(strings.Join(ch.Notes, "\n"), `kept in `+layer+`: {"config":{"level":2},"id":"echo-remote:echo"}`) {
			t.Errorf("notes %q do not name the kept item of %s", ch.Notes, layer)
		}
	})
}

// In a process whose toolbox carries no Unit, Remove stops nothing, so it keeps the files
// of the unit and the instance, which the command run on the host needs to stop the unit,
// and a note says so (ADR-047 decision 37; ADR-061 decision 49).
func TestRemoveWithNoUnitKeepsTheUnitFiles(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	b.running, b.carried = true, false
	ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
	_, uerr := os.Stat(filepath.Join(home, "remote", "units", "acme", "echo-remote"))
	_, ierr := os.Stat(filepath.Join(home, "remote", "instances", "acme", "echo-remote"))
	if err != nil || uerr != nil || ierr != nil || !strings.Contains(strings.Join(ch.Notes, "\n"), "stay until") {
		t.Errorf("Remove with no Unit: %v, the unit files %v, the instance %v, notes %q; want both kept and a note", err, uerr, ierr, ch.Notes)
	}
}

// The line of a Disable whose stop failed is the text of ADR-061 decision 49: the head
// of the library, the change that is kept, and the stop to run; it matches ErrNotStopped.
func TestTheNotStoppedLineIsDecision49s(t *testing.T) {
	b := newUnitBox()
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	l, home := site(t, b)
	if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
		t.Fatal(err)
	}
	b.running, b.fails = true, map[string]error{"stop": errors.New("the stop fails")}
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}
	_, err := l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
	want := "operations: the row echo-remote:echo is disabled and the credential of acme/echo-remote is revoked; its unit was not stopped: the stop fails: run \"docker stop " +
		unit.Name("acme/echo-remote") + "\""
	if !errors.Is(err, def.ErrNotStopped) || err.Error() != want {
		t.Errorf("Disable with a stop that fails: %v; want %q", err, want)
	}
}

// A disable of the row of a remote plugin that a later layer keeps enabled in the render
// of the changed profile revokes nothing: an enabled row still names the plugin, so the
// pin stays, Unit is not asked, the unit is left, and a note names the layer (ADR-061
// decision 49; ADR-063 decision 68; ADR-041 decisions 26 and 37, their notes of
// 2026-12-09).
func TestDisableUnderAnOverrideLeavesTheUnit(t *testing.T) {
	b := newUnitBox()
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	l, home := site(t, b)
	if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
		t.Fatal(err)
	}
	b.running, b.calls = true, nil
	ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
	_, perr := os.Stat(filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem"))
	if err != nil || perr != nil || ch.Unit != (def.UnitDone{ID: "acme/echo-remote", Outcome: def.UnitLeft}) || len(b.calls) != 0 || !b.running ||
		!strings.Contains(strings.Join(ch.Notes, "\n"), "overrides the change") {
		t.Errorf("Disable under an override = %+v, %v, the pin %v, calls %q; want the pin kept and the unit left", ch, err, perr, b.calls)
	}
}
