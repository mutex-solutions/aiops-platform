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
	expectfail.Run(t, "the image of a registry with no dot and no port names a repository of Docker Hub: round 1 of group 3 fixes it", func(t testing.TB) {
		l := Library{Box: newRemoteBox()}
		a := trusted{pluginYAML: pluginYAML{ID: "acme/echo", Entrypoint: "./echo"}, image: "sha256:" + strings.Repeat("ab", 32)}
		for repo, ok := range map[string]bool{"registry/acme/echo": false, "registry:443/acme/echo": true, "localhost/acme/echo": true, "registry.example/acme/echo": true} {
			_, _, err := l.remoteChanges(Home{Dir: t.TempDir()}, a, repo)
			if ok && err != nil || !ok && (!errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "Docker Hub") || !strings.Contains(err.Error(), "registry:443")) {
				t.Errorf("the unit of the image %s: %v; want it admitted %t, a refusal naming Docker Hub and the form registry:443 otherwise", repo, err, ok)
			}
		}
	})
}

// image.json is one object of exactly the three members mediaType, digest and size, by
// those names in that case, each once (ADR-047 decision 23).
func TestImageJSONHoldsItsMembersOnce(t *testing.T) {
	outer := t
	expectfail.Run(t, "image.json decodes with encoding/json, which takes any case and the last of two members: round 1 of group 3 fixes it", func(t testing.TB) {
		d := "sha256:" + strings.Repeat("ab", 32)
		for name, body := range map[string]string{
			"keys in another case": fmt.Sprintf(`{"MEDIATYPE":"application/vnd.oci.image.manifest.v1+json","Digest":"%s","SIZE":1244}`, d),
			"a duplicate key":      fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","digest":"%s","size":1244}`, strings.Repeat("cd", 32), d),
		} {
			l := Library{Box: newRemoteBox(), LockWait: time.Second}
			home := filepath.Join(outer.TempDir(), "home")
			out := handRemote(outer, l, home, []string{"remote"}, imageLayer(body, d))
			_, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: out})
			if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "image.json") {
				t.Errorf("%s: %v; want a refusal naming image.json", name, err)
			}
		}
	})
}

// In a process whose toolbox carries no Unit, Remove stops nothing, so it keeps the files
// of the unit and the instance, which the command run on the host needs to stop the unit,
// and a note says so (ADR-047 decision 37; ADR-061 decision 49).
func TestRemoveWithNoUnitKeepsTheUnitFiles(t *testing.T) {
	outer := t
	expectfail.Run(t, "Remove deletes the unit files where Unit is not carried: round 1 of group 3 fixes it", func(t testing.TB) {
		b := newUnitBox()
		l, home := site(outer, b)
		b.running, b.carried = true, false
		ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
		_, uerr := os.Stat(filepath.Join(home, "remote", "units", "acme", "echo-remote"))
		_, ierr := os.Stat(filepath.Join(home, "remote", "instances", "acme", "echo-remote"))
		if err != nil || uerr != nil || ierr != nil || !strings.Contains(strings.Join(ch.Notes, "\n"), "stay until") {
			t.Errorf("Remove with no Unit: %v, the unit files %v, the instance %v, notes %q; want both kept and a note", err, uerr, ierr, ch.Notes)
		}
	})
}

// The line of a Disable whose stop failed is the text of ADR-061 decision 49: the head
// of the library, the change that is kept, and the stop to run; it matches ErrNotStopped.
func TestTheNotStoppedLineIsDecision49s(t *testing.T) {
	outer := t
	expectfail.Run(t, "the line of a stop that failed repeats the head of ErrNotStopped: round 1 of group 3 fixes it", func(t testing.TB) {
		b := newUnitBox()
		b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
		l, home := site(outer, b)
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
	})
}
