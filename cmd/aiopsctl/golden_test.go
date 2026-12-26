// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/boot"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The golden dumps of the S1 exit (08-profiles-roadmap-adrs.md:693): the three dumps of
// `aiopsctl profile render` for the profile "smoke" of the test distribution, for the
// process that runs every role and for the role api, which is where every row of the
// profile runs. The files are in testdata/test-dist and `go test -update` rewrites them.
//
// The data is the one the test binary links: the signed distribution manifest it
// embeds, test/dist/distribution.yaml, with the manifest of each plugin and served
// data, and the profile and the bundle it embeds. The home trusts the manifest as dist
// use records it (test/trusted; ADR-060 decision 28), so the gate part is the
// evaluated checks. aiopsctl itself is run, as it runs in main, on a file system that
// holds those files.
//
// Not covered by golden files, and said so: the rows of the roles edge and worker,
// which the profile does not have. The volatile paths config.note and config.tag of
// aiops-test/toy-consumer are the marks of its plugin.Volatile fields in the
// configSchema of its manifest (ADR-048 decision 9), and the stage of each hook
// listener is its ordinal in the stages that serves holds (ADR-060 decision 7).

var update = flag.Bool("update", false, "rewrite the golden files")

// testDistFS is a file system with the test distribution as aiopsctl reads it, with
// signed as its signed manifest: dist/ with distribution.yaml, and home/ with the
// profile, the bundle and the records by which the home trusts signed.
func testDistFS(t *testing.T, signed []byte) fstest.MapFS {
	t.Helper()
	d, err := tested()
	if err != nil {
		t.Fatal(err)
	}
	m := fstest.MapFS{"dist/distribution.yaml": {Data: signed}}
	files := trusted.Files(t, signed)
	for name, data := range files {
		m["home/"+name] = &fstest.MapFile{Data: data}
	}
	for _, dir := range []string{"bundles", "profiles"} {
		err := fs.WalkDir(d.Shipped, dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := fs.ReadFile(d.Shipped, p)
			m["home/"+p] = &fstest.MapFile{Data: data}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestGoldenDumpsOfTheTestDistribution(t *testing.T) {
	if apart(t) {
		return
	}
	w := testDistFS(t, testdist.Signed)
	env := map[string]string{"PWD": "/"}
	for _, role := range []string{"", "api"} {
		for _, dump := range []struct{ flag, ext string }{
			{"--dump", "dump"}, {"--dump-hooks", "hooks"}, {"--dump-config-schema", "schema"},
		} {
			name := "smoke"
			args := []string{"profile", "render", "--profile", "smoke", "--home", "home", "--dist", "dist", "--server", dump.flag}
			if role != "" {
				name += "-" + role
				args = append(args, "--role", role)
			}
			t.Run(name+"."+dump.ext, func(t *testing.T) {
				r := do(t, w, env, args...)
				if r.code != 0 {
					t.Fatalf("exit %d; stderr:\n%s", r.code, r.errOut)
				}
				golden(t, filepath.Join("testdata", "test-dist", name+"."+dump.ext+".golden"), r.out)
			})
		}
	}
}

// The goldens of the shipped profiles, aiops-only, cli, dev, self-host-full and agent-host (ADR-061 decisions 27 and 31;
// ADR-062 decision 18; ADR-060 decision 27; ADR-054 decision 14): the dump and the hook
// dump of `aiopsctl profile render --profile <p>`, as a release aiopsctl with no home
// composes each profile from the files it ships, with the module table of the release:
// cli, aiops-core then aiops-cli, with plugin-manager disabled by aiops-cli; dev,
// aiops-core, with plugin-manager enabled, and so self-host-full from S6a (ADR-067) and aiops-only from S8b; agent-host, agent-base then agent-host, which no
// process boots (ADR-061 decision 89), with no such row. Of each server profile there are the two dumps of
// each role beside those of the process that runs them all, since the split of a process is a property of
// them alone (03-c3-kernel.md section 9; 00-decisions.md section 4.5, tier T3). The files are in testdata/<p>, where the name
// lint U1 reads them, and `go test -update` rewrites them; a change to a shipped
// bundle, a row's config or a hook of a shipped profile is a change of these files.
func TestGoldenDumpsOfTheShippedProfiles(t *testing.T) {
	if apart(t) {
		return
	}
	manager := map[string]string{"aiops-only": "enabled=true", "cli": "enabled=false", "dev": "enabled=true", "self-host-full": "enabled=true"}
	for _, p := range []string{"agent-host", "agent-k8s", "aiops-only", "cli", "dev", "self-host-full"} {
		roles := []string{""} // the process that runs them all
		if manager[p] == "enabled=true" {
			roles = append(roles, "api", "edge", "worker")
		}
		for _, role := range roles {
			for _, dump := range []struct{ flag, ext string }{{"--dump", "dump"}, {"--dump-hooks", "hooks"}} {
				name, args := p, []string{"profile", "render", "--profile", p, dump.flag}
				if role != "" {
					name, args = p+"-"+role, append(args, "--role", role)
				}
				t.Run(name+"."+dump.ext, func(t *testing.T) {
					r := do(t, fstest.MapFS{}, nil, args...)
					if r.code != 0 {
						t.Fatalf("exit %d; stderr:\n%s", r.code, r.errOut)
					}
					want, has := "row plugin-manager plugin=aiops/plugin-manager "+manager[p]+" ", manager[p] != "" && (role == "" || role == "worker")
					if dump.ext == "dump" && strings.Contains(r.out, want) != has {
						t.Errorf("the dump of %s and %q:\n%s", name, want, r.out)
					}
					golden(t, filepath.Join("testdata", p, name+"."+dump.ext+".golden"), r.out)
				})
			}
		}
	}
}

// golden compares got with the file, or with -update writes it.
func golden(t *testing.T, file, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (go test -update writes it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the dump (go test -update rewrites it):\n%s", file, firstDiff(string(want), got))
	}
}

// firstDiff names the first line where two texts differ.
func firstDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(wl), len(gl)); i++ {
		var a, b string
		if i < len(wl) {
			a = wl[i]
		}
		if i < len(gl) {
			b = gl[i]
		}
		if a != b {
			return fmt.Sprintf("line %d:\n  golden: %s\n  dump:   %s", i+1, a, b)
		}
	}
	return "no difference"
}

// A render reports the rows that the server's gate check 7 detaches (08 §1.4, "exactly
// what the server would compose"), though render holds no Go value: it reads the
// classes of the definitions from serves of the signed manifest, as the server reads
// them from the Go values (ADR-059 decision 20; ADR-060 decision 14). The variants of
// the manifest drop a binding of a key that a definition binds, so only the definition
// says that the key is bound.
func TestRenderDetachesWhatTheServerDetaches(t *testing.T) {
	if apart(t) {
		return
	}
	d, err := tested()
	if err != nil {
		t.Fatal(err)
	}
	for _, drop := range [][]string{
		{"    reload:\n      - aiops-test/test-state\n      - aiops-test/test-submit\n      - aiops/plugin-manager\n      - aiops/reload-watch-files\n      - aiops/tenant-trees\n"},
		{"    reload:\n      - aiops-test/test-state\n      - aiops-test/test-submit\n      - aiops/plugin-manager\n      - aiops/reload-watch-files\n      - aiops/tenant-trees\n", "    toy.policy:\n      - aiops-test/toy-provider\n"},
	} {
		signed := string(testdist.Signed)
		for _, b := range drop {
			if !strings.Contains(signed, b) {
				t.Fatalf("the signed manifest has no binding %q", b)
			}
			signed = strings.Replace(signed, b, "", 1)
		}
		man, err := boot.ReadDistribution("distribution.yaml", []byte(signed))
		if err != nil {
			t.Fatal(err)
		}
		w := testDistFS(t, []byte(signed))
		home, err := fs.Sub(w, "home")
		if err != nil {
			t.Fatal(err)
		}
		comp, _, err := boot.Compose(boot.Sources{Profile: "smoke", Home: home, Bundles: home},
			boot.Options{Server: true, Modules: d.Registry.Modules})
		if err != nil {
			t.Fatal(err)
		}
		// The server's class rules on the Go values, given no manifest to read classes from.
		in := boot.GateInput{Entry: boot.EntryBoot, Mods: d.Registry.Modules, Bindings: man.Bindings()}
		srv := boot.AdmitWith(boot.WithLoader(comp), in, nil).Gate.Detached
		if len(srv) == 0 {
			t.Fatalf("dropping %q detaches no row on the server", drop)
		}
		r := do(t, w, map[string]string{"PWD": "/"}, "profile", "render", "--profile", "smoke",
			"--home", "home", "--dist", "dist", "--server", "--dump")
		for _, row := range srv {
			if !strings.Contains(r.errOut, "row \""+row+"\" detached") {
				t.Errorf("dropping %q: the server detaches row %q and the render does not say so; stderr:\n%s", drop, row, r.errOut)
			}
		}
	}
}
