package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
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
	expectfail.Run(t, "lane X3 writes the entries container-runtime and docker-compose with the job remote-runtime that first runs them", func(t testing.TB) {
		r := repositoryRegister(t)
		holdsNames(t, r, map[string][]string{"container-runtime": {"docker"}, "docker-compose": {"docker-compose"}}, []string{"tool", "user-installs"})
		if e := entryOf(t, r, "container-runtime"); !slices.ContainsFunc(e.Importers, func(i importer) bool {
			return i.Dir == "sdk/testkit/ocitest" && !i.Tests && i.Decision != ""
		}) {
			t.Errorf("the entry container-runtime lists no importer sdk/testkit/ocitest with its decision: %+v", e.Importers)
		}
		finds := func(key, text, want string) {
			if bad := lint(r, []place{{key + ":1", key, text}}); !slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(b, want) }) {
				t.Errorf("%s holding %q: U1 and U3 find %q, want %q", key, text, bad, want)
			}
		}
		finds("sdk/def/operations/v0/operations.go", "// config.json under DOCKER_CONFIG", `U1: "docker" is a name of the register entry container-runtime`)
		finds("sdk/def/launch/v0/fake/fake.go", "// docker compose up", `U3: "docker-compose" is a name of the register entry docker-compose`)
		finds("boot/x.go", "// the Docker socket", `U1: "docker"`)
		finds("loader/x.go", "// docker-compose", `U1: "docker-compose"`)
		finds("ids", "acme/docker-tools", `U1: "docker"`)
		for key, text := range map[string]string{"sdk/def/launch/v0/launch.go": "// Compose composes layers 0 to 4",
			"sdk/testkit/ocitest/ocitest.go": `w.Header().Set("Docker-Content-Digest", d)`} {
			if bad := lint(r, []place{{key, key, text}}); len(bad) > 0 {
				t.Errorf("%s: %q", key, bad)
			}
		}
		nowhere(t, r, "container-runtime", "docker-compose")
	})
}
