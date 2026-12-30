// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// entryOf returns the entry id of the register of the repository, failing t without it.
func entryOf(t testing.TB, r register, id string) entry {
	t.Helper()
	i := slices.IndexFunc(r.Entries, func(e entry) bool { return e.ID == id })
	if i < 0 {
		t.Fatalf("no entry %s", id)
	}
	return r.Entries[i]
}

func repositoryRegister(t testing.TB) register {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", registerFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestThePostgres18StoreUsesTheRegisteredImage(t *testing.T) {
	e := entryOf(t, repositoryRegister(t), "postgresql-18")
	if !slices.Contains(e.Images, image{Ref: container.Postgres18Image, Key: "postgres-18"}) {
		t.Error("the entry postgresql-18 does not pin the image of the postgres-18 job")
	}
	if !slices.ContainsFunc(e.Evidence, func(ev evidence) bool {
		return ev.Version == "18.7-trixie" && strings.Contains(ev.Source, container.Postgres18ConfigID)
	}) {
		t.Error("the entry postgresql-18 does not record the config ID of the postgres-18 image")
	}
}

// holdsNames checks the entries ids of r against the form of ADR-054 decision 34 for a
// program that CI runs and an operator installs: form process, behind none, the names
// given, a pin, the modes tool and user-installs, no role (decision 48), the mark
// needs-approval and default false; and U7 passes each with no role.
func holdsNames(t testing.TB, r register, names map[string][]string, modes []string) {
	t.Helper()
	var own register
	for id, want := range names {
		e := entryOf(t, r, id)
		if !slices.Equal(e.Names, want) || e.Form != "process" || e.Behind != "none" || e.Pin == "" || e.Role != "" ||
			!slices.Equal(e.Modes, modes) || e.Mark != "needs-approval" || e.Default == nil || *e.Default {
			t.Errorf("the entry %s reads names %q, form %s, behind %s, pin %q, role %q, modes %q, mark %s; want names %q, process, none, a pin, no role, modes %q, needs-approval and default false",
				id, e.Names, e.Form, e.Behind, e.Pin, e.Role, e.Modes, e.Mark, want, modes)
		}
		own.Entries = append(own.Entries, e)
	}
	if bad := check(own, inputs{}); len(bad) > 0 {
		t.Errorf("U7 fails the entries: %q", bad)
	}
}

// nowhere checks that U1 finds no name of the entries ids in the places of the
// repository: no file under sdk/, boot/ or loader/ outside an importer of the entry,
// no id, schema or command path, and no documentation place (ADR-054 decisions 14 and
// 22; G3-D42).
func nowhere(t testing.TB, r register, ids ...string) {
	t.Helper()
	var own register
	for _, id := range ids {
		own.Entries = append(own.Entries, entryOf(t, r, id))
	}
	own.Exceptions = r.Exceptions
	ps, err := places(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if bad := lint(own, ps); len(bad) > 0 {
		t.Errorf("U1 finds names of %q in the repository:\n%s", ids, strings.Join(bad, "\n"))
	}
}

// The entries of the container runtime and of Compose, which the CI job remote-runtime
// runs (ADR-054 decisions 34, 48, 51 and 52; G3-D7, G3-D23, G3-D34 and G3-D42). The
// entry container-runtime carries docker and lists sdk/testkit/ocitest as its importer,
// for the header that the wire fixes; docker-compose carries docker-compose and never
// the bare word compose. U1 then refuses both names in a definition, its fake and its
// suite, in boot/, in loader/ and in an id, and the comment of the operations
// definition that named the credential file of docker names that of the caller's
// client.
func TestContainerRuntimeEntries(t *testing.T) {
	r := repositoryRegister(t)
	holdsNames(t, r, map[string][]string{"container-runtime": {"docker"}, "docker-compose": {"docker-compose"}}, []string{"tool", "user-installs"})
	if e := entryOf(t, r, "container-runtime"); !slices.ContainsFunc(e.Importers, func(i importer) bool {
		return i.Dir == "sdk/testkit/ocitest" && !i.Tests && i.Decision != ""
	}) {
		t.Errorf("the entry container-runtime lists no importer sdk/testkit/ocitest with its decision: %+v", e.Importers)
	}
	finds(t, r, "sdk/def/operations/v0/operations.go", "// config.json under DOCKER_CONFIG", `U1: "docker" is a name of the register entry container-runtime`)
	finds(t, r, "sdk/def/launch/v0/fake/fake.go", "// docker compose up", `U3: "docker-compose" is a name of the register entry docker-compose`)
	finds(t, r, "boot/x.go", "// the Docker socket", `U1: "docker"`)
	finds(t, r, "loader/x.go", "// docker-compose", `U1: "docker-compose"`)
	finds(t, r, "ids", "acme/docker-tools", `U1: "docker"`)
	for key, text := range map[string]string{"sdk/def/launch/v0/launch.go": "// Compose composes layers 0 to 4",
		"sdk/testkit/ocitest/ocitest.go": `w.Header().Set("Docker-Content-Digest", d)`} {
		if bad := lint(r, []place{{key, key, text}}); len(bad) > 0 {
			t.Errorf("%s: %q", key, bad)
		}
	}
	nowhere(t, r, "container-runtime", "docker-compose")
}

// finds checks that U1 or U3 finds want where the place key holds text.
func finds(t testing.TB, r register, key, text, want string) {
	t.Helper()
	if bad := lint(r, []place{{key + ":1", key, text}}); !slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, want) }) {
		t.Errorf("%s holding %q: U1 and U3 find %q, want %q", key, text, bad, want)
	}
}

// The entries of the machine of the CI job systemd-units (ADR-054 decision 53; ADR-063
// decision 50; G3-D9, G3-D24 and G3-D34): podman, the rootless Podman of the site user
// with its helpers in contains, which an operator installs too; fedora-cloud-base, the
// image of the machine by file and SHA-256; and qemu, which boots it. Both are tools of
// the job alone. The init of the machine, systemd, is no entry. U1 then refuses each
// name in a definition, its fake and its suite, in boot/, in loader/ and in an id, and
// the repository holds none of them there.
func TestMachineEntries(t *testing.T) {
	r := repositoryRegister(t)
	holdsNames(t, r, map[string][]string{"podman": {"podman"}}, []string{"tool", "user-installs"})
	holdsNames(t, r, map[string][]string{"fedora-cloud-base": {"fedora"}, "qemu": {"qemu"}}, []string{"tool"})
	if e := entryOf(t, r, "fedora-cloud-base"); len(e.Images) != 1 || !strings.Contains(e.Images[0].Ref, "50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0") {
		t.Errorf("the entry fedora-cloud-base names the images %+v; want the one image by its file and SHA-256", e.Images)
	}
	if slices.ContainsFunc(r.Entries, func(e entry) bool { return e.ID == "systemd" || slices.Contains(e.Names, "systemd") }) {
		t.Error("an entry carries systemd; the init of the machine is no entry (ADR-054 decision 53)")
	}
	finds(t, r, "sdk/def/launch/v0/launch.go", "// on rootless Podman", `U1: "podman" is a name of the register entry podman`)
	finds(t, r, "sdk/def/launch/v0/conformance/conformance.go", "// a podman network", `U3: "podman"`)
	finds(t, r, "boot/x.go", "// under QEMU", `U1: "qemu" is a name of the register entry qemu`)
	finds(t, r, "loader/x.go", "// a Fedora machine", `U1: "fedora" is a name of the register entry fedora-cloud-base`)
	finds(t, r, "ids", "acme/podman-tools", `U1: "podman"`)
	nowhere(t, r, "podman", "fedora-cloud-base", "qemu")
}
