// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The steps 2 to 4 of plugin check on a Python plugin, a directory that holds plugin.toml,
// which aiopsctl recognizes by the file and whose keys it never reads (ADR-061 decision
// 51; ADR-048 decision 26; ADR-063 decision 17). Step 2 runs the command of the Python
// SDK, aiops-sdk manifest, in two forms; step 3 validates the config examples and the
// schema and runs no Go rule; step 4 starts `python -m <package>` as written and drives it
// with the binary that drives a remote process, with no Go test and no compile of the
// plugin's code. No case here needs an interpreter: AIOPS_SDK names a stand-in, and the
// entrypoint is started through a stand-in named python.

// pyManifest is the plugin.yaml of the fixture, in the form that aiops-sdk manifest
// writes from plugin.toml (ADR-048 decisions 25 to 27): the hand-written fields, then the
// generated half, with the two stages of probe/seen that its listener registers.
const pyManifest = `manifestVersion: "1.0"
id: acme/pyprobe
version: 0.1.0
title: Pyprobe
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: python -m acme_pyprobe
uses:
  - {key: probe, major: 0, as: need}
provides: []
registers: []
hooks:
  - {hook: probe/seen, stage: early}
  - {hook: probe/seen, stage: late}
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {probe: ["0.1"]}}
`

// writeTree writes files below dir, each at its slash path.
func writeTree(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// tree returns the name and the SHA-256 of every file below dir, in path order, so that a
// case reads that a step left the directory as it was.
func tree(t testing.TB, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		if err == nil {
			sum := sha256.Sum256(b)
			out = append(out, filepath.ToSlash(rel)+" "+hex.EncodeToString(sum[:]))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sdkStandIn writes into dir the stand-in for aiops-sdk that AIOPS_SDK names: a program
// that records the words of each call in the file that AIOPS_TEST_SDK_CALLS names, copies
// the document that AIOPS_TEST_SDK_WRITES names to the path that the call gives, writes
// AIOPS_TEST_SDK_SAID on its standard error stream, and exits with AIOPS_TEST_SDK_CODE.
// The two forms of the command are the ones of G4-D13: `manifest --out FILE DIR` and
// `manifest DIR`.
func sdkStandIn(t testing.TB, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "aiops-sdk")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$AIOPS_TEST_SDK_CALLS"
if [ -n "$AIOPS_TEST_SDK_WRITES" ]; then
	case "$2" in
	--out) cp "$AIOPS_TEST_SDK_WRITES" "$3" ;;
	*) cp "$AIOPS_TEST_SDK_WRITES" "$2/plugin.yaml" ;;
	esac
fi
if [ -n "$AIOPS_TEST_SDK_SAID" ]; then printf '%s\n' "$AIOPS_TEST_SDK_SAID" >&2; fi
exit "${AIOPS_TEST_SDK_CODE:-0}"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// pythonPlugin returns a new directory of a Python plugin, with its plugin.toml and the
// plugin.yaml that aiops-sdk manifest writes from it.
func pythonPlugin(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"plugin.toml":              "manifestVersion = \"1.0\"\nid = \"acme/pyprobe\"\nentrypoint = \"python -m acme_pyprobe\"\n\n[python]\nmodule = \"acme_pyprobe.__main__\"\n",
		"plugin.yaml":              pyManifest,
		"acme_pyprobe/__init__.py": "",
		"acme_pyprobe/__main__.py": "from aiops_sdk import serve\n",
	})
	return dir
}

// Step 2 of a Python plugin is aiops-sdk manifest, which step 2 runs twice (ADR-061
// decision 51; G4-D13): without --write the command writes the document to a path of a
// temporary directory and leaves the plugin directory as it was, and the step compares
// that document with the committed plugin.yaml, both read by the one reader, on every
// field; with --write the command writes the directory's plugin.yaml.
func TestGenerateOfAPythonPlugin(t *testing.T) {
	do := func(t testing.TB) {
		dir := pythonPlugin(t)
		calls := filepath.Join(t.TempDir(), "calls")
		doc := filepath.Join(t.TempDir(), "plugin.yaml")
		if err := os.WriteFile(doc, []byte(pyManifest), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
		t.Setenv("AIOPS_TEST_SDK_CALLS", calls)
		t.Setenv("AIOPS_TEST_SDK_WRITES", doc)
		before := tree(t, dir)
		ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
		if err != nil || len(ds) != 0 {
			t.Fatalf("Generate = %+v, %v; want no diagnostic of an equal document", ds, err)
		}
		if after := tree(t, dir); !slices.Equal(before, after) {
			t.Errorf("the directory holds %v after the check, and held %v: the --out form leaves it as it was", after, before)
		}
		got, err := os.ReadFile(calls)
		if line := strings.TrimSuffix(string(got), "\n"); err != nil || !strings.HasPrefix(line, "manifest --out ") || !strings.HasSuffix(line, " "+dir) {
			t.Errorf("the step ran the command %q, %v; want manifest --out FILE %s", got, err, dir)
		}
		// With --write the command writes the directory's plugin.yaml, and nothing else
		// of plugin check --write runs: the two generated tests belong to a Go plugin.
		other := strings.Replace(pyManifest, "version: 0.1.0", "version: 0.2.0", 1)
		if err := os.WriteFile(doc, []byte(other), 0o600); err != nil {
			t.Fatal(err)
		}
		ds, err = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir, Write: true})
		if err != nil || len(ds) != 0 {
			t.Fatalf("Generate with --write = %+v, %v", ds, err)
		}
		if b, err := os.ReadFile(calls); err != nil || !strings.HasSuffix(string(b), "\nmanifest "+dir+"\n") {
			t.Errorf("the step ran the command %q, %v; want the two forms of G4-D13", b, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "plugin.yaml")); err != nil || string(b) != other {
			t.Errorf("plugin.yaml after --write = %q, %v; want the document of the command", b, err)
		}
		if after := tree(t, dir); len(after) != len(before) {
			t.Errorf("the directory holds %v after --write, and held %v", after, before)
		} else if slices.ContainsFunc(after, func(l string) bool {
			return strings.HasPrefix(l, "zz_") || strings.HasPrefix(l, "plugin_test")
		}) {
			t.Errorf("plugin check --write wrote a generated test into %v, and the two belong to a Go plugin", after)
		}
	}
	do(t)
}

// Step 2 compares the document that aiops-sdk manifest writes with the committed
// plugin.yaml, both read by boot's strict reader, on every field of the manifest as read;
// it fails on a difference and on a missing plugin.yaml (ADR-048 decisions 15, 26 and 41;
// G4-D13).
func TestTheParityOfThePythonManifest(t *testing.T) {
	do := func(t testing.TB) {
		for _, c := range []struct {
			name    string
			files   map[string]string
			want    string
			check   string
			missing bool
		}{
			{"a hand-written field differs", map[string]string{"plugin.yaml": strings.Replace(pyManifest, "version: 0.1.0", "version: 0.2.0", 1)},
				`plugin.yaml: version is "0.2.0", and aiops-sdk manifest writes "0.1.0"`, "2", false},
			{"a generated field differs", map[string]string{"plugin.yaml": strings.Replace(pyManifest, "configSchema: {}", `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema"}`, 1)},
				"plugin.yaml: configSchema is ", "2", false},
			{"no plugin.yaml", map[string]string{}, "plugin.yaml: ", "2", true},
		} {
			dir := pythonPlugin(t)
			files := c.files
			files["plugin.toml"] = "id = \"acme/pyprobe\"\n"
			if c.missing {
				if err := os.Remove(filepath.Join(dir, "plugin.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			writeTree(t, dir, files)
			t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
			t.Setenv("AIOPS_TEST_SDK_CALLS", filepath.Join(t.TempDir(), "calls"))
			t.Setenv("AIOPS_TEST_SDK_WRITES", filepath.Join(t.TempDir(), "document.yaml"))
			if err := os.WriteFile(os.Getenv("AIOPS_TEST_SDK_WRITES"), []byte(pyManifest), 0o600); err != nil {
				t.Fatal(err)
			}
			ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
			if err != nil || len(ds) != 1 || ds[0].Check != c.check || !strings.Contains(ds[0].Text, c.want) {
				t.Errorf("Generate of the case %q = %+v, %v; want one diagnostic of check %s holding %q", c.name, ds, err, c.check, c.want)
			}
		}
	}
	do(t)
}

// A program that is not found or does not exit 0 makes step 2 fail, with one diagnostic
// of check 2 in the words of ADR-061 decision 51, and it is no not-run: a Python author
// needs aiops-sdk (07:51).
func TestGenerateReportsTheProgramOfStepTwo(t *testing.T) {
	do := func(t testing.TB) {
		dir := pythonPlugin(t)
		missing := filepath.Join(t.TempDir(), "aiops-sdk")
		t.Setenv("AIOPS_SDK", missing)
		ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
		want := "aiops-sdk manifest: " + missing + ": fork/exec " + missing + ": no such file or directory: install aiops-sdk, or set AIOPS_SDK to its command"
		if err != nil || len(ds) != 1 || ds[0].Check != "2" || ds[0].Text != want {
			t.Errorf("Generate with a missing program = %+v, %v; want one diagnostic of check 2: %s", ds, err, want)
		}
		t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
		t.Setenv("AIOPS_TEST_SDK_CALLS", filepath.Join(t.TempDir(), "calls"))
		t.Setenv("AIOPS_TEST_SDK_WRITES", "")
		fresh := t.TempDir()
		writeTree(t, fresh, map[string]string{"plugin.toml": "manifestVersion = \"1.0\"\nid = \"acme/pyprobe\"\n"})
		ds, err = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: fresh, Write: true})
		if err != nil || len(ds) != 1 || ds[0].Check != "2" || !strings.Contains(ds[0].Text, "wrote no document at") {
			t.Errorf("Generate --write of a program that writes nothing: %+v, %v; want one diagnostic of check 2", ds, err)
		}
		stale := t.TempDir()
		writeTree(t, stale, map[string]string{
			"plugin.toml": "manifestVersion = \"1.0\"\nid = \"acme/pyprobe\"\n",
			"plugin.yaml": "# the manifest of an older run\n",
		})
		ds, err = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: stale, Write: true})
		if err != nil || len(ds) != 1 || ds[0].Check != "2" || !strings.Contains(ds[0].Text, "wrote no document at") {
			t.Errorf("Generate --write over a stale plugin.yaml with a program that writes nothing: %+v, %v; want one diagnostic of check 2", ds, err)
		}
		invalid := filepath.Join(t.TempDir(), "plugin.yaml")
		if err := os.WriteFile(invalid, []byte("# not a manifest\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AIOPS_TEST_SDK_WRITES", invalid)
		refused := t.TempDir()
		writeTree(t, refused, map[string]string{
			"plugin.toml": "manifestVersion = \"1.0\"\nid = \"acme/pyprobe\"\n",
			"plugin.yaml": "# the manifest of an older run\n",
		})
		ds, err = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: refused, Write: true})
		if err != nil || len(ds) == 0 || ds[0].Check != "2" {
			t.Errorf("Generate --write of a document that the strict reader refuses: %+v, %v; want diagnostics of check 2", ds, err)
		}
		t.Setenv("AIOPS_TEST_SDK_WRITES", "")
		t.Setenv("AIOPS_TEST_SDK_SAID", "no plugin.toml")
		t.Setenv("AIOPS_TEST_SDK_CODE", "1")
		ds, err = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
		if want := "exit status 1: no plugin.toml: install aiops-sdk, or set AIOPS_SDK to its command"; err != nil || len(ds) != 1 ||
			ds[0].Check != "2" || !strings.HasPrefix(ds[0].Text, "aiops-sdk manifest: ") || !strings.HasSuffix(ds[0].Text, want) {
			t.Errorf("Generate with a program that exits 1 = %+v, %v; want one diagnostic of check 2 ending in %q", ds, err, want)
		}
	}
	do(t)
}

// The manifest command replaces PYTHONDONTWRITEBYTECODE in the environment of the
// caller instead of appending a second entry, so the command and the interpreter that
// imports the plugin read 1 rather than an inherited value (ADR-061 decision 51, its
// note of 2026-12-13).
func TestManifestReplacesBytecodeSetting(t *testing.T) {
	expectfail.Run(t, "the manifest environment appends a second PYTHONDONTWRITEBYTECODE", func(t testing.TB) {
		dir := pythonPlugin(t)
		t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
		t.Setenv("AIOPS_TEST_SDK_CALLS", filepath.Join(t.TempDir(), "calls"))
		t.Setenv("AIOPS_TEST_SDK_WRITES", "")
		t.Setenv("PYTHONDONTWRITEBYTECODE", "0")
		old := manifestCommand
		t.Cleanup(func() { manifestCommand = old })
		var got *exec.Cmd
		manifestCommand = func(ctx context.Context, name string, args ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, name, args...)
			got = cmd
			return cmd
		}
		_, _ = (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
		if got == nil {
			t.Fatal("the step ran no command")
		}
		var entries []string
		for _, e := range got.Env {
			if strings.HasPrefix(e, "PYTHONDONTWRITEBYTECODE=") {
				entries = append(entries, e)
			}
		}
		if !slices.Equal(entries, []string{"PYTHONDONTWRITEBYTECODE=1"}) {
			t.Errorf("the manifest command environment has PYTHONDONTWRITEBYTECODE entries %q, want one entry with value 1", entries)
		}
	})
}

// A failed aiops-sdk manifest with several lines on its standard error stream is one
// diagnostic of check 2 in the words of ADR-061 decision 51, not one per line: the later
// lines keep the program and the remedy with it.
func TestFailedManifestIsOneDiagnostic(t *testing.T) {
	dir := pythonPlugin(t)
	t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
	t.Setenv("AIOPS_TEST_SDK_CALLS", filepath.Join(t.TempDir(), "calls"))
	t.Setenv("AIOPS_TEST_SDK_SAID", "first line\nsecond line")
	t.Setenv("AIOPS_TEST_SDK_CODE", "1")
	ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir})
	want := "aiops-sdk manifest: " + os.Getenv("AIOPS_SDK") + ": exit status 1: first line second line: install aiops-sdk, or set AIOPS_SDK to its command"
	if err != nil || len(ds) != 1 || ds[0].Check != "2" || ds[0].Text != want {
		t.Errorf("Generate with a two-line failure = %+v, %v; want one diagnostic of check 2: %s", ds, err, want)
	}
}

// A failed write must put the original document back, not a temporary copy with
// a different mode. A backup in the system temporary directory cannot be renamed
// back into the plugin when the two directories are on different filesystems.
func TestFailedPythonWritePreservesTheAuthorsManifest(t *testing.T) {
	do := func(t testing.TB) {
		dir := pythonPlugin(t)
		path := filepath.Join(dir, "plugin.yaml")
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		original, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("AIOPS_SDK", sdkStandIn(t, t.TempDir()))
		t.Setenv("AIOPS_TEST_SDK_CALLS", filepath.Join(t.TempDir(), "calls"))
		invalid := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(invalid, []byte("# incomplete\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := tree(t, dir)
		for _, tc := range []struct{ code, output string }{{"1", invalid}, {"0", ""}, {"0", invalid}} {
			t.Setenv("AIOPS_TEST_SDK_WRITES", tc.output)
			t.Setenv("AIOPS_TEST_SDK_CODE", tc.code)
			ds, err := (Tools{}).Generate(t.Context(), launch.GenerateRequest{Dir: dir, Write: true})
			if err != nil || len(ds) == 0 || ds[0].Check != "2" {
				t.Fatalf("failed write: %+v, %v; want a step 2 diagnostic", ds, err)
			}
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(original, after) || after.Mode() != original.Mode() || !slices.Equal(tree(t, dir), before) {
				t.Errorf("failed write (exit %s): original manifest, mode or content changed: %v", tc.code, err)
			}
		}
	}
	do(t)
}

// Step 3 of a Python plugin: the directory holds plugin.toml, so no Go rule runs on it,
// and its config examples are held to the configSchema of plugin.yaml, read as the
// launcher reads a row config; a schema that does not compile is one finding on
// plugin.yaml (ADR-048 decisions 26 and 35; ADR-061 decision 51; G4-D15).
func TestVetOfAPythonPlugin(t *testing.T) {
	do := func(t testing.TB) {
		const schema = `configSchema: {$schema: "https://json-schema.org/draft/2020-12/schema", `
		bad := strings.Replace(pyManifest, "configSchema: {}", schema+`type: nonsense}`, 1)
		for _, c := range []struct {
			name  string
			files map[string]string
			file  string
			text  string
		}{
			{"a schema that does not compile", map[string]string{"plugin.yaml": bad}, "plugin.yaml",
				`type "nonsense" is not one of object, array, string, integer, number, boolean`},
			{"an example that does not validate", map[string]string{
				"plugin.yaml":               strings.Replace(pyManifest, "configSchema: {}", schema+`type: object, properties: {name: {type: string}}, additionalProperties: false}`, 1),
				"testdata/config/loud.json": `{"name": 3}`}, "testdata/config/loud.json", "does not validate against the derived schema"},
		} {
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{
				"go.mod":      "module example.com/acme/pyprobe\n\ngo 1.26.0\n",
				"plugin.toml": "id = \"acme/pyprobe\"\n",
				"stray.go":    "package pyprobe\n\nfunc init() {}\n",
			})
			writeTree(t, dir, c.files)
			ds, err := (Tools{}).Vet(t.Context(), dir)
			if err != nil || len(ds) != 1 || ds[0].Check != "3" || ds[0].File != c.file || !strings.Contains(ds[0].Text, c.text) {
				t.Errorf("Vet of the case %q = %+v, %v; want one finding of step 3 on %s holding %q, and no Go rule", c.name, ds, err, c.file, c.text)
			}
		}
	}
	do(t)
}

// Step 4 of a Python plugin starts its entrypoint as written, `python -m <package>`, in
// the plugin directory and with the environment of the caller, and drives it with the
// binary that drives a remote process (ADR-044 decision 33; ADR-061 decision 51). It
// compiles no plugin code and runs no Go test of the plugin, whatever files the directory
// holds: the stand-in named python answers the protocol, and the Go test of the fixture
// fails if it runs.
func TestSuiteOfAPythonPlugin(t *testing.T) {
	do := func(t testing.TB) {
		bin := filepath.Join(shortDir(t), "python")
		build := exec.Command("go", "build", "-trimpath", "-o", bin, "./test/remotewire/cmd/pystand")
		build.Dir = repoFile(t, "")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build of the stand-in: %v: %s", err, out)
		}
		observed, listened := filepath.Join(t.TempDir(), "observed"), filepath.Join(t.TempDir(), "listened")
		t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("AIOPS_TEST_OBSERVED", observed)
		t.Setenv("AIOPS_TEST_LISTENED", listened)
		t.Setenv("AIOPS_TEST_CALLER", "the environment of the caller")
		dir := repoFile(t, "internal/authoring/testdata/pyprobe")
		r, err := (Tools{}).Suite(t.Context(), launch.SuiteRequest{Dir: dir, Runtime: "remote", Against: repoFile(t, "test/dist/distribution.yaml")})
		if err != nil || len(r.Definitions) != 1 || len(r.Definitions[0].Failed) > 0 || len(r.Definitions[0].Skipped) > 0 {
			t.Fatalf("step 4 = %+v, %v; want one result with no failure: no Go test of the plugin ran", r, err)
		}
		if slices.ContainsFunc(r.Definitions[0].Failed, func(f string) bool { return strings.Contains(f, "go build ./cmd/") }) {
			t.Errorf("step 4 compiled the plugin's code: %+v", r.Definitions[0].Failed)
		}
		b, err := os.ReadFile(observed)
		if err != nil {
			t.Fatalf("the entrypoint of the run wrote nothing: %v", err)
		}
		for _, want := range []string{"args: python -m acme_pyprobe\n", "cwd: " + dir + "\n", "caller: the environment of the caller\n"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("the entrypoint was started as %q, want it to hold %q: the words of the entrypoint, the plugin directory and the environment of the caller", b, want)
			}
		}
	}
	do(t)
}

// The entrypoint's environment writes no bytecode into the author's plugin directory: the
// run passes PYTHONDONTWRITEBYTECODE=1, as python-env's own file does, so plugin check of a
// Python plugin leaves no __pycache__ in the directory of the checkout (ADR-061 decision 51,
// the second confirmation round of group 4).
func TestTheEntrypointWritesNoBytecode(t *testing.T) {
	out := filepath.Join(t.TempDir(), "env")
	t.Setenv("AIOPS_TEST_ENV_OUT", out)
	t.Setenv("PYTHONDONTWRITEBYTECODE", "")
	do := func(tb testing.TB) {
		dir := tb.TempDir()
		const src = `package main

import (
	"net"
	"os"
)

func main() {
	if f, err := os.Create(os.Getenv("AIOPS_TEST_ENV_OUT")); err == nil {
		_, _ = f.WriteString(os.Getenv("PYTHONDONTWRITEBYTECODE"))
		_ = f.Close()
	}
	l, err := net.Listen("unix", os.Getenv("AIOPS_REMOTE_LISTEN"))
	if err != nil {
		os.Exit(1)
	}
	defer l.Close()
	select {}
}
`
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
			tb.Fatal(err)
		}
		bin := filepath.Join(dir, "entry")
		build := exec.Command("go", "build", "-o", bin, filepath.Join(dir, "main.go"))
		build.Env = append(os.Environ(), "GO111MODULE=off")
		if b, err := build.CombinedOutput(); err != nil {
			tb.Fatalf("go build: %v: %s", err, b)
		}
		run := tb.TempDir()
		if err := os.Mkdir(filepath.Join(run, "socket"), 0o700); err != nil {
			tb.Fatal(err)
		}
		stop, err := start(context.Background(), run, dir, []string{bin})
		if err != nil {
			tb.Fatalf("start: %v", err)
		}
		stop()
		b, err := os.ReadFile(out)
		if err != nil || string(b) != "1" {
			tb.Errorf("the entrypoint's PYTHONDONTWRITEBYTECODE = %q, %v; want 1", b, err)
		}
	}
	do(t)
}
