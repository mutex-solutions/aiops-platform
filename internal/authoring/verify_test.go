// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Suite of plugin verify (ADR-044 decision 33, its notes of 2026-11-28 to 2026-12-07;
// ADR-061 decisions 76 and 78 to 85; G3-D28): the binary that this aiopsctl embeds, run
// once in a runner container on the network of the unit, whose run directory holds the
// copy of plugin.yaml, the signed manifest, the address of the unit that the endpoint
// table of the throwaway home names, and copies of its kernel pair and of the pin; and
// the run bounded.

const verifyUnit = "remote-plugin-acme--echo-remote-1076b3611030feea"

// staticBinary is a minimal static ELF file for amd64, the platform of the image.
func staticBinary() []byte {
	var b bytes.Buffer
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: 1, Phoff: 64, Ehsize: 64, Phentsize: 56, Shentsize: 64}
	copy(h.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	_ = binary.Write(&b, binary.LittleEndian, h)
	return b.Bytes()
}

// verifyHome is a throwaway home of plugin verify as the code of install leaves it, and
// the directory of the copy of plugin.yaml.
func verifyHome(t *testing.T) (string, string) {
	t.Helper()
	home, dir := t.TempDir(), t.TempDir()
	for name, data := range map[string]string{"remote/kernel/key.pem": "kernel key", "remote/kernel/cert.pem": "kernel cert",
		"remote/pins/acme/echo-remote/cert.pem": "the pin",
		"remote/sidecars.json":                  `{"tableVersion":1,"endpoints":[{"name":"acme/echo-remote","address":"` + verifyUnit + `:7443","attempt":"00"}]}`} {
		p := filepath.Join(home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(data), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("id: acme/echo-remote\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, dir
}

// With no embedded binary the answer is ErrNotCarried; with one, the run directory holds
// what the binary reads, and the runner runs on the network of the unit.
func TestSuiteOfPluginVerify(t *testing.T) {
	home, dir := verifyHome(t)
	fixtures := filepath.Join(dir, "fixtures")
	if err := errors.Join(os.MkdirAll(filepath.Join(fixtures, "echoers"), 0o700), os.WriteFile(filepath.Join(fixtures, "echoers", "a.json"), []byte("{}"), 0o600)); err != nil {
		t.Fatal(err)
	}
	q := launch.SuiteRequest{Dir: dir, Fixtures: fixtures, Definitions: map[string]string{"echoers": "0.2"}, Halves: []string{"obligations"}, Runtime: "remote",
		Seed:  launch.Seed{Secrets: map[string]string{"api-token": "a value"}},
		Image: "registry.test/acme/echo-remote@sha256:" + strings.Repeat("ab", 32), RunnerImage: "registry.test/site/aiops@sha256:" + strings.Repeat("cd", 32), Home: home, ID: "acme/echo-remote"}
	if _, err := (Tools{Signed: []byte("signed")}).Suite(t.Context(), q); !errors.Is(err, launch.ErrNotCarried) {
		t.Errorf("Suite of plugin verify with no embedded binary: %v; want ErrNotCarried", err)
	}
	var run, network, test string
	files := map[string]string{}
	seam := func(_ context.Context, c container.Cmd) ([]byte, error) {
		switch {
		case c.Args[0] == "version":
			return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Engine"}]}`), nil
		case c.Args[0] == "image":
			return []byte(`["` + q.RunnerImage + `"] linux/amd64`), nil
		case c.Args[0] == "run":
			for i, a := range c.Args {
				switch {
				case a == "--network":
					network = c.Args[i+1]
				case strings.HasPrefix(a, "-test.run="):
					test = strings.TrimPrefix(a, "-test.run=")
				case strings.HasSuffix(a, ",dst="+container.RunMount):
					run = strings.TrimSuffix(strings.TrimPrefix(a, "type=bind,src="), ",dst="+container.RunMount)
				}
			}
			_ = filepathWalk(run, files)
			return nil, os.WriteFile(filepath.Join(run, "report.json"), []byte(`{"Definitions":[{"Name":"echoers","Revision":5,"Halves":["obligations"]}]}`), 0o600)
		}
		return nil, nil
	}
	tl := Tools{Signed: []byte("signed"), Suites: fstest.MapFS{"suites/runtime-remote.test": {Data: staticBinary()}}, Runtime: container.Runtime{Exec: seam}}
	rep, err := tl.Suite(t.Context(), q)
	if err != nil || len(rep.Definitions) != 1 || rep.Definitions[0].Revision != 5 {
		t.Fatalf("Suite of plugin verify = %+v, %v", rep, err)
	}
	want := map[string]string{"plugin.yaml": "id: acme/echo-remote\n", "distribution.yaml": "signed", "address": verifyUnit + ":7443\n",
		"kernel/key.pem": "kernel key", "kernel/cert.pem": "kernel cert", "pin/cert.pem": "the pin", "seed.json": `{"secrets":{"api-token":"a value"}}`,
		"fixtures/echoers/a.json": "{}"}
	if network != verifyUnit || test != "^TestSuites$/^(echoers)$" || len(files) != len(want) {
		t.Errorf("the run: network %q, tests %q, files %q", network, test, files)
	}
	for k, v := range want {
		if files[k] != v {
			t.Errorf("the run directory holds %s = %q; want %q", k, files[k], v)
		}
	}
}

// Suite with Preflight runs nothing: with no embedded binary it answers ErrNotCarried;
// with one, a reference of RunnerImage that is a path answers ErrNoImage, and one that
// the runtime holds for the platform of the binary an empty report, each with no
// container run (ADR-061 decision 81).
func TestSuiteOfPluginVerifyPreflight(t *testing.T) {
	home, dir := verifyHome(t)
	q := launch.SuiteRequest{Dir: dir, Runtime: "remote", Image: "registry.test/acme/echo-remote@sha256:" + strings.Repeat("ab", 32),
		RunnerImage: "registry.test/site/aiops@sha256:" + strings.Repeat("cd", 32), Home: home, ID: "acme/echo-remote", Preflight: true}
	var calls []string
	seam := func(_ context.Context, c container.Cmd) ([]byte, error) {
		calls = append(calls, c.Args[0])
		switch c.Args[0] {
		case "version":
			return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Engine"}]}`), nil
		case "image":
			return []byte(`["` + c.Args[len(c.Args)-1] + `"] linux/amd64`), nil
		case "run":
			return nil, os.WriteFile(filepath.Join(strings.TrimSuffix(strings.TrimPrefix(c.Args[slices.Index(c.Args, "--mount")+1], "type=bind,src="), ",dst="+container.RunMount), "report.json"), []byte(`{}`), 0o600)
		}
		return nil, nil
	}
	if _, err := (Tools{Signed: []byte("signed"), Runtime: container.Runtime{Exec: seam}}).Suite(t.Context(), q); !errors.Is(err, launch.ErrNotCarried) || slices.Contains(calls, "run") {
		t.Errorf("Preflight with no embedded binary: %v, calls %q; want ErrNotCarried and nothing run", err, calls)
	}
	tl := Tools{Signed: []byte("signed"), Suites: fstest.MapFS{"suites/runtime-remote.test": {Data: staticBinary()}}, Runtime: container.Runtime{Exec: seam}}
	path := q
	path.RunnerImage = "/srv/aiops/layout@sha256:" + strings.Repeat("01", 32)
	if _, err := tl.Suite(t.Context(), path); !errors.Is(err, launch.ErrNoImage) || slices.Contains(calls, "run") {
		t.Errorf("Preflight of a path: %v, calls %q; want ErrNoImage and nothing run", err, calls)
	}
	if rep, err := tl.Suite(t.Context(), q); err != nil || len(rep.Definitions) != 0 || slices.Contains(calls, "run") {
		t.Errorf("Preflight of a held reference = %+v, %v, calls %q; want an empty report and nothing run", rep, err, calls)
	}
}

// A run past VerifyBound fails with the bound named, its runner container removed.
func TestSuiteOfPluginVerifyBound(t *testing.T) {
	home, dir := verifyHome(t)
	bound := VerifyBound
	VerifyBound = 50 * time.Millisecond
	defer func() { VerifyBound = bound }()
	var calls []string
	seam := func(ctx context.Context, c container.Cmd) ([]byte, error) {
		calls = append(calls, c.Args[0])
		switch c.Args[0] {
		case "version":
			return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Engine"}]}`), nil
		case "image":
			return []byte(`["registry.test/site/aiops@sha256:` + strings.Repeat("cd", 32) + `"] linux/amd64`), nil
		case "run":
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, nil
	}
	tl := Tools{Signed: []byte("signed"), Suites: fstest.MapFS{"suites/runtime-remote.test": {Data: staticBinary()}}, Runtime: container.Runtime{Exec: seam}}
	_, err := tl.Suite(t.Context(), launch.SuiteRequest{Dir: dir, Definitions: map[string]string{"echoers": "0.2"}, Runtime: "remote",
		Image: "registry.test/acme/echo-remote@sha256:" + strings.Repeat("ab", 32), RunnerImage: "registry.test/site/aiops@sha256:" + strings.Repeat("cd", 32), Home: home, ID: "acme/echo-remote"})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "the run passed its bound of 50ms, and its runner container was stopped and removed") ||
		!slices.Contains(calls, "rm") {
		t.Errorf("a run past its bound: %v, calls %q; want the bound named and the container removed", err, calls)
	}
}

// filepathWalk reads each file under dir into files, by its slash path under dir.
func filepathWalk(dir string, files map[string]string) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(b)
		return err
	})
}
