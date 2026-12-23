package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
)

// The driver takes -write and --write, as the Go flag syntax does, and refuses a
// call with no directory.
func TestFlags(t *testing.T) {
	for _, flag := range []string{"-write", "--write"} {
		var out strings.Builder
		if err := run([]string{flag, t.TempDir()}, &out); err != nil || !strings.HasPrefix(out.String(), "plugingen: 0 plugins") {
			t.Errorf("%s on a directory with no plugin: %v, %q", flag, err, out.String())
		}
	}
	if err := run([]string{"--write"}, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("no directory: %v", err)
	}
}

// dirs maps each plugin of the release table, of the test distribution and of the
// test release to its directory: one plugin per directory (ADR-048 decision 18).
var dirs = map[string]string{
	"aiops/loader":                   "loader",
	"aiops/clock":                    "plugins/clock",
	"aiops/config-refs":              "plugins/config-refs",
	"aiops/readiness":                "plugins/readiness",
	"aiops/reload":                   "plugins/reload",
	"aiops/reload-socket":            "plugins/reload-socket",
	"aiops/restart-policy":           "plugins/restart-policy",
	"aiops/remote":                   "plugins/remote",
	"aiops/sidecars-static":          "plugins/sidecars-static",
	"aiops/cli":                      "plugins/cli",
	"aiops/command-profile":          "plugins/command-profile",
	"aiops/command-plugin":           "plugins/command-plugin",
	"aiops/command-trust":            "plugins/command-trust",
	"aiops/command-dist":             "plugins/command-dist",
	"aiops/command-key":              "plugins/command-key",
	"aiops/operations":               "plugins/operations",
	"aiops/sql-postgres":             "plugins/sql-postgres",
	"aiops/sql-platform":             "plugins/sql-platform",
	"aiops/durable":                  "plugins/durable",
	"aiops/kek-local-file":           "plugins/kek-local-file",
	"aiops/kv-postgres":              "plugins/kv-postgres",
	"aiops/secrets":                  "plugins/secrets",
	"aiops/limiter":                  "plugins/limiter",
	"aiops/telemetry":                "plugins/telemetry",
	"aiops/blob-s3":                  "plugins/blob-s3",
	"aiops/jobs-queue":               "plugins/jobs-queue",
	"aiops/events-outbox":            "plugins/events-outbox",
	"aiops/http-server":              "plugins/http-server",
	"aiops/tenant-handle":            "plugins/tenant-handle",
	"aiops-test/durable-toy":         "test/dist/plugins/durable-toy",
	"aiops-test/sql-probe":           "test/dist/plugins/sql-probe",
	"aiops-test/tenant-probe":        "test/dist/plugins/tenant-probe",
	"aiops-test/tenant-rogue":        "test/dist/plugins/tenant-rogue",
	"aiops-test/kv-test":             "test/dist/plugins/kv-test",
	"aiops-test/secrets-probe":       "test/dist/plugins/secrets-probe",
	"aiops-test/kv-probe":            "test/dist/plugins/kv-probe",
	"aiops-test/limiter-probe":       "test/dist/plugins/limiter-probe",
	"aiops-test/telemetry-probe":     "test/dist/plugins/telemetry-probe",
	"aiops-test/blob-probe":          "test/dist/plugins/blob-probe",
	"aiops-test/jobs-test":           "test/dist/plugins/jobs-test",
	"aiops-test/jobs-probe":          "test/dist/plugins/jobs-probe",
	"aiops-test/events-test":         "test/dist/plugins/events-test",
	"aiops-test/events-poll":         "test/dist/plugins/events-poll",
	"aiops-test/events-subscriber":   "test/dist/plugins/events-subscriber",
	"aiops-test/load":                "test/dist/plugins/load",
	"aiops-test/load-driver":         "test/dist/plugins/load-driver",
	"aiops-test/ledger":              "test/dist/plugins/ledger",
	"aiops-test/ledger-two":          "test/dist/plugins/ledger-two",
	"aiops-test/events-probe":        "test/dist/plugins/events-probe",
	"aiops-test/http-probe":          "test/dist/plugins/http-probe",
	"aiops-test/toy-provider":        "test/dist/plugins/toy-provider",
	"aiops-test/toy-consumer":        "test/dist/plugins/toy-consumer",
	"aiops-test/toy-spine":           "test/dist/plugins/toy-spine",
	"aiops-test/fail-apply":          "test/dist/plugins/fail-apply",
	"aiops-test/panic-apply":         "test/dist/plugins/panic-apply",
	"aiops-test/slow-apply":          "test/dist/plugins/slow-apply",
	"aiops-test/bad-config":          "test/dist/plugins/bad-config",
	"aiops-test/rogue-provider":      "test/dist/plugins/rogue-provider",
	"aiops-test/leaky-goroutine":     "test/dist/plugins/leaky-goroutine",
	"aiops-test/slow-dispose":        "test/dist/plugins/slow-dispose",
	"aiops-test/unserved-version":    "test/dist/plugins/unserved-version",
	"aiops-test/unsigned-row":        "test/dist/plugins/unsigned-row",
	"aiops-test/foreign-attestation": "test/dist/plugins/foreign-attestation",
	"aiops-test/test-state":          "test/dist/plugins/teststate",
	"aiops-test/test-submit":         "test/dist/plugins/testsubmit",
	"aiops-test/probe-provider":      "test/dist/plugins/probe-provider",
	"aiops/example-dispatch":         "examples/dispatch",
	"aiops/example-echoer":           "examples/echoer",
	"aiops/example-scoped":           "examples/scoped",
	"aiops/example-stamper":          "examples/stamper",
	"aiops/example-caller":           "examples/caller",
}

// Every plugin of the module tables, the release table of dist, the test plugins of
// test/dist and the toy plugins of the test release, has a plugin.yaml beside its
// package with its id, the seven generated fields and no S1 field, and the generated
// cycle test beside it (ADR-060 decisions 11, 13, 28 and 44). The parity step of make
// check and of CI, which this command runs, holds their content to what plugingen
// writes.
func TestEveryPluginOfTheModuleTablesHasAGeneratedManifest(t *testing.T) {
	root := filepath.Join("..", "..")
	var ids []string
	for _, m := range testdist.Modules() { // the release table, the test plugins and the toy plugins
		ids = append(ids, m.Plugin.ID)
	}
	var listed []string
	for id := range dirs {
		listed = append(listed, id)
	}
	slices.Sort(ids)
	slices.Sort(listed)
	if !slices.Equal(ids, listed) {
		t.Fatalf("the module tables hold %v, this test lists %v", ids, listed)
	}
	found, err := pluginDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for id, dir := range dirs {
		src, err := os.ReadFile(filepath.Join(root, dir, "plugin.yaml"))
		if err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		var m map[string]any
		if err := yaml.Unmarshal(src, &m); err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		if m["id"] != id {
			t.Errorf("%s/plugin.yaml: id %v", dir, m["id"])
		}
		for _, f := range []string{"uses", "provides", "registers", "hooks", "configSchema", "durable", "requires"} {
			if _, ok := m[f]; !ok {
				t.Errorf("%s/plugin.yaml: no %s", dir, f)
			}
		}
		if _, ok := m["needs"]; ok {
			t.Errorf("%s/plugin.yaml: the S1 field needs is left", dir)
		}
		if _, err := os.Stat(filepath.Join(root, dir, plugingen.CycleFile)); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
		if !slices.Contains(found, filepath.Join(root, dir)) {
			t.Errorf("%s: the parity step does not find it", dir)
		}
	}
}

// A release serves no definition outside sdk/def: the test definitions are fixtures of
// the launcher's tests at suite revision 0, so the check fails when a release's signed
// manifest links a package that holds a definition.yaml anywhere else (ADR-060
// decisions 28 and 55). The test distribution serves its two.
func TestAReleaseServesOnlyTheDefinitionsOfTheSDK(t *testing.T) {
	root := filepath.Join("..", "..")
	release, err := os.ReadFile(filepath.Join(root, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := servesOnlySDK(root, release); err != nil {
		t.Fatalf("the release: %v", err)
	}
	if err := servesOnlySDK(root, testdist.Signed); err == nil ||
		!strings.Contains(err.Error(), "test/dist/def/spine/v0, github.com/mutex-solutions/aiops-platform/test/dist/def/toy/v0") {
		t.Fatalf("the test distribution as a release: %v", err)
	}
	if err := servesOnlySDK(root, []byte("x: [")); err == nil {
		t.Fatal("a malformed manifest passes")
	}
}

// The release module table is generated into dist/ from the modules of dist/dist.yaml
// and committed, and the parity step of make check and of CI, which this command runs,
// fails when it differs (ADR-060 decision 20). The release lists no package under
// examples/ or test/, so the shipped table gains nothing (ADR-060 decision 38). The input
// of the test release, test/release/dist.yaml, has the same form: the release table plus
// the dispatcher, the two instantiable echoers, the caller, teststate, the provider of the
// test definition probe, events-poll, the events subscriber and the rows of the test bundle
// infra-load, the two ledgers among them, with every binding, every listener of a sealed hook
// and the required set of the release; its table generates too, and a module that declares no
// plugin is refused.
func TestReleaseTableIsGenerated(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(p string) []byte {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	input := read("dist/dist.yaml")
	if got, err := table(root, input); err != nil || !bytes.Equal(got, read("dist/modules.go")) {
		t.Fatalf("dist/modules.go is not what plugingen writes from dist/dist.yaml: %v", err)
	}
	rel, err := boot.ParseDist("dist.yaml", input)
	if err != nil || slices.ContainsFunc(rel.Modules, func(m string) bool { return strings.Contains(m, "/examples/") || strings.Contains(m, "/test/") }) {
		t.Fatalf("the release lists %v (%v)", rel.Modules, err)
	}
	data := read("test/release/dist.yaml")
	tst, err := boot.ParseDist("test/release/dist.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	toys := []string{modPath + "/examples/caller", modPath + "/examples/dispatch", modPath + "/examples/echoer", modPath + "/examples/scoped", modPath + "/test/dist/plugins/events-poll",
		modPath + "/test/dist/plugins/events-subscriber", modPath + "/test/dist/plugins/kv-test", modPath + "/test/dist/plugins/ledger",
		modPath + "/test/dist/plugins/ledger-two", modPath + "/test/dist/plugins/load",
		modPath + "/test/dist/plugins/load-driver", modPath + "/test/dist/plugins/probe-provider", modPath + "/test/dist/plugins/teststate",
		modPath + "/test/dist/plugins/testsubmit"}
	if want := slices.Sorted(slices.Values(slices.Concat(rel.Modules, toys))); !slices.Equal(tst.Modules, want) {
		t.Errorf("the test release lists %v, want %v", tst.Modules, want)
	}
	listeners := func(d boot.DistManifest) (out []boot.Binding) {
		for _, h := range d.SealedHooks {
			out = append(out, boot.Binding{Key: h.Hook, Plugins: h.Plugins})
		}
		return out
	}
	for _, side := range []struct {
		name     string
		rel, tst []boot.Binding
	}{{"providers", rel.Providers, tst.Providers}, {"consumers", rel.Consumers, tst.Consumers}, {"listeners", listeners(rel), listeners(tst)}} {
		for _, b := range side.rel {
			i := slices.IndexFunc(side.tst, func(x boot.Binding) bool { return x.Key == b.Key })
			if i < 0 || slices.ContainsFunc(b.Plugins, func(id string) bool { return !slices.Contains(side.tst[i].Plugins, id) }) {
				t.Errorf("the test release binds %s %s to less than the release's %v", side.name, b.Key, b.Plugins)
			}
		}
	}
	if len(tst.SealedHooks) != len(rel.SealedHooks) || !slices.Equal(tst.RequiredKeys, rel.RequiredKeys) || !slices.Equal(tst.RequiredRows, rel.RequiredRows) {
		t.Errorf("the test release has other sealed hooks or another required set: %+v", tst)
	}
	if src, err := table(root, data); err != nil || !bytes.Contains(src, []byte(`"`+modPath+`/test/dist/plugins/teststate"`)) {
		t.Errorf("the table of the test release: %v", err)
	}
	if _, err := table(root, []byte("modules: ["+modPath+"/boot]\n")); err == nil || !strings.Contains(err.Error(), modPath+"/boot declares no plugin") {
		t.Errorf("a module that declares no plugin: %v", err)
	}
}

// The release module table hands on its factory, Proxy of the package that declares
// aiops/remote, in one function more beside Modules, and nil for a table that holds no
// aiops/remote. A function of that name in a package of any other id is not read, and a
// package of aiops/remote that declares none, here one of that form under another name,
// is refused (ADR-044 decision 39). The packages are written here, so no proxy code is
// needed.
func TestTheTableHandsOnItsFactory(t *testing.T) {
	clock, err := os.ReadFile(filepath.Join("..", "..", "plugins", "clock", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const proxy = "\nfunc Proxy(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) { return kernel.Plugin{}, nil }\n"
	for dir, p := range map[string][2]string{"remote": {"aiops/remote", proxy}, "other": {"aiops/other", proxy}, "bare": {"aiops/remote", strings.Replace(proxy, "Proxy", "Build", 1)}} {
		d := filepath.Join(root, "plugins", dir)
		man := strings.Replace(string(clock), "id: aiops/clock", "id: "+p[0], 1)
		code := "package " + dir + "\n\nimport (\n\tlaunch \"" + modPath + "/sdk/def/launch/v0\"\n\t\"" + modPath + "/sdk/kernel\"\n)\n\nvar Plugin kernel.Plugin\n" + p[1]
		if err := errors.Join(os.MkdirAll(d, 0o755), os.WriteFile(filepath.Join(d, "plugin.yaml"), []byte(man), 0o644),
			os.WriteFile(filepath.Join(d, "plugin.go"), []byte(code), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	input := func(dirs ...string) []byte {
		for i, d := range dirs {
			dirs[i] = modPath + "/plugins/" + d
		}
		return []byte("modules: [" + strings.Join(dirs, ", ") + "]\n")
	}
	const fn = "func Remote() func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {\n\treturn "
	if got, err := table(root, input("other", "remote")); err != nil || !bytes.Contains(got, []byte(fn+"p1.Proxy\n}")) {
		t.Errorf("the table of aiops/remote and of another plugin that declares Proxy: %v\n%s", err, got)
	}
	if got, err := table(root, input("other")); err != nil || !bytes.Contains(got, []byte(fn+"nil\n}")) {
		t.Errorf("a table with no aiops/remote: %v\n%s", err, got)
	}
	if _, err := table(root, input("bare")); err == nil || !strings.Contains(err.Error(), modPath+"/plugins/bare declares aiops/remote and no func Proxy") {
		t.Errorf("aiops/remote with no factory: %v", err)
	}
}

// A directory that holds a plugin.toml is the directory of a plugin of another language:
// its plugin.yaml is written by aiops-sdk manifest from plugin.toml and the decorators,
// not from a Go value, so plugingen neither reads it nor writes a generated half into it
// (ADR-048 decision 26; ADR-063 decision 17; G4-D46).
func TestADirectoryThatHoldsAPluginTomlIsSkipped(t *testing.T) {
	root := t.TempDir()
	goPlugin := filepath.Join(root, "go-plugin")
	otherPlugin := filepath.Join(root, "other-plugin")
	for _, dir := range []string{goPlugin, otherPlugin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("manifestVersion: \"1.0\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(otherPlugin, "plugin.toml"), []byte("manifestVersion = \"1.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs, err := pluginDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{goPlugin}; !slices.Equal(dirs, want) {
		t.Fatalf("pluginDirs reads %v, want %v: the directory that holds plugin.toml is a plugin of another language and is skipped", dirs, want)
	}
}
