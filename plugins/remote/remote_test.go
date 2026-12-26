// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/remote/internal/proxy"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	echoersfake "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotecredentials "github.com/mutex-solutions/aiops-platform/sdk/remote/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0/runs"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// kept is the plugin.yaml that install kept of a remote plugin that registers echoers,
// in the form that plugingen writes, with what FromManifest does not read: entrypoint
// among them (ADR-048 decision 43).
const kept = `# A remote plugin.
manifestVersion: "1.0"
id: acme/echo
version: 1.2.3
title: Echo
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./echo-remote
uses: []
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  properties:
    greeting: {type: string}
durable: []
requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}
`

// The table of the generated adapters holds one entry for each directory
// sdk/remote/def/<name>/v<N> of the module sdk/remote, at a minor of that major, with the
// key of the registry of the definition and the constructor of its kernel half (answer
// G2-Q14 of the owner answers of 2026-12-05 on group 2, under ADR-041 decision 35). It
// reads the tree of the repository, where make check runs it; the release pipeline runs
// the tests of the plugin in the served root module, which holds no module sdk/remote
// beside it, since the zip of a module holds no nested module, and there it has nothing
// to read.
func TestTheAdapterTableHoldsEachGeneratedAdapter(t *testing.T) {
	root := filepath.Join("..", "..", "sdk", "remote")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no tree of the module sdk/remote beside the plugin: the tests run in the served root module")
	}
	adaptersFound, err := filepath.Glob(filepath.Join(root, "def", "*", "v*", "zz_adapter.go"))
	if err != nil || len(adaptersFound) == 0 {
		t.Fatalf("no generated adapter under sdk/remote/def: %v", err)
	}
	table := adapters(new(runs.Table))
	for _, file := range adaptersFound {
		dir := filepath.Dir(file)
		name, major := filepath.Base(filepath.Dir(dir)), strings.TrimPrefix(filepath.Base(dir), "v")
		i := slices.IndexFunc(table, func(a proxy.Adapter) bool { return strings.HasPrefix(a.Definition, name+"@"+major+".") })
		if i < 0 {
			t.Errorf("sdk/remote/def/%s/v%s has no entry in the table of plugins/remote", name, major)
			continue
		}
		if a := table[i]; a.Key == nil || a.Key.Name() == "" || a.Register == nil {
			t.Errorf("the entry of %s holds no key or no constructor of its kernel half", a.Definition)
		}
	}
	if len(table) != len(adaptersFound) {
		t.Errorf("the table holds %d entries for %d generated adapters", len(table), len(adaptersFound))
	}
}

// The table of the callbacks holds one entry for each definition marked callback whose
// wire form the module sdk/remote has (ADR-064 decision 39), in the forms that its class
// allows. It reads the tree as the case above does.
func TestEveryCallbackHasAnEntry(t *testing.T) {
	root := filepath.Join("..", "..", "sdk", "remote")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no tree of the module sdk/remote beside the plugin: the tests run in the served root module")
	}
	found, err := filepath.Glob(filepath.Join(root, "def", "*", "v*", "zz_callback.go"))
	if err != nil || len(found) == 0 {
		t.Fatalf("no generated callback under sdk/remote/def: %v", err)
	}
	table := callbacks(new(runs.Table))
	for _, file := range found {
		dir := filepath.Dir(file)
		name, major := filepath.Base(filepath.Dir(dir)), strings.TrimPrefix(filepath.Base(dir), "v")
		if !slices.ContainsFunc(table, func(k Callback) bool {
			d := k.Need
			if d.Key() == nil {
				d = k.Want
			}
			if name == "credentials" { // its key is bound to the dispatcher of executors
				return k.Definition == name && d.Key() == nil && remotecredentials.Definition[:len(name)+2] == name+"@"+major
			}
			return k.Definition == name && d.Key() != nil && d.Key().Name() == name && fmt.Sprint(d.Key().Major()) == major
		}) {
			t.Errorf("sdk/remote/def/%s/v%s has no entry in the table of plugins/remote", name, major)
		}
	}
	if len(table) != len(found) {
		t.Errorf("the table holds %d entries for %d generated callbacks", len(table), len(found))
	}
	for _, k := range table {
		if key := k.Need.Key(); key != nil && k.Want.Key() != nil {
			if bound, _, _ := kernel.KeyClasses(key); bound {
				t.Errorf("%s is provider-bound and has a want", k.Definition)
			}
		}
	}
}

// The table of the listeners holds one entry for each definition whose listeners the module
// sdk/remote has, with each hook that they serve (ADR-066 decision 7). It reads the tree as the
// cases above do.
func TestEveryRemoteHookHasAnEntry(t *testing.T) {
	root := filepath.Join("..", "..", "sdk", "remote")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no tree of the module sdk/remote beside the plugin: the tests run in the served root module")
	}
	found, err := filepath.Glob(filepath.Join(root, "def", "*", "v*", "zz_listener.go"))
	if err != nil || len(found) == 0 || len(found) != len(listeners()) {
		t.Fatalf("the table holds %d entries for the generated listeners %q: %v", len(listeners()), found, err)
	}
	for _, k := range listeners() {
		src, err := os.ReadFile(filepath.Join(root, "def", k.Definition, "v0", "zz_listener.go"))
		if err != nil {
			t.Error(err)
		}
		for _, u := range k.Hooks {
			if !strings.Contains(string(src), fmt.Sprintf("case %q:", u.Hook())) || k.Listens.Key() == nil {
				t.Errorf("the entry of %s has the hook %s, which its listeners do not serve, or no need of the scrub", k.Definition, u.Hook())
			}
		}
	}
}

// metrics and tracer are never a need, so that no instance waits for its telemetry, and
// secrets, which is provider-bound, is never a want: a manifest that says so builds no
// value, and one with the other form does (ADR-064 decisions 13 and 18).
func TestMetricsAsNeedIsRefused(t *testing.T) {
	for uses, ok := range map[string]bool{"metrics, major: 0, as: need": false, "tracer, major: 0, as: need": false, "secrets, major: 0, as: want": false,
		"metrics, major: 0, as: want": true, "tracer, major: 0, as: want": true, "secrets, major: 0, as: need": true} {
		_, err := Proxy([]byte(strings.Replace(kept, "uses: []", "uses:\n  - {key: "+uses+"}", 1)), noRun, nil)
		if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "no key of a definition marked callback")) {
			t.Errorf("uses %s: %v, want a value: %v", uses, err, ok)
		}
	}
}

// tenants is provider-bound, so it is a need alone, and the one key of its definition that a
// callback answers for: a manifest that uses another key of it builds no value (ADR-041
// decision 13; ADR-048 decision 39).
func TestTenantsIsANeedAlone(t *testing.T) {
	for uses, ok := range map[string]bool{"tenants, major: 0, as: need": true, "tenants, major: 0, as: want": false, "authz, major: 0, as: need": false,
		"tenantMint, major: 0, as: need": false, "tenantRoots, major: 0, as: need": false, "tenants.Bound, major: 0, as: need": false} {
		_, err := Proxy([]byte(strings.Replace(kept, "uses: []", "uses:\n  - {key: "+uses+"}", 1)), noRun, nil)
		if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "no key of a definition marked callback")) {
			t.Errorf("uses %s: %v, want a value: %v", uses, err, ok)
		}
	}
}

// What S5 lets a remote plugin reach: the append to the audit chain, which is a need alone, the
// lease of the call in flight, which no manifest takes, since credentials is bound to the
// dispatcher of executors, and the three gates that the release marks remote, each at both of its
// stages and through no key at all (ADR-041 decisions 13 and 14; ADR-066 decisions 7 and 11).
func TestTheReleaseServesTheRemoteSideOfS5(t *testing.T) {
	for uses, ok := range map[string]bool{"audit, major: 0, as: need": true, "audit, major: 0, as: want": false, "audit.Bound, major: 0, as: need": false,
		"credentials, major: 0, as: need": false, "leases, major: 0, as: need": false, "approval, major: 0, as: need": false, "changes, major: 0, as: need": false} {
		_, err := Proxy([]byte(strings.Replace(kept, "uses: []", "uses:\n  - {key: "+uses+"}", 1)), noRun, nil)
		if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "no key of a definition marked callback")) {
			t.Errorf("uses %s: %v, want a value: %v", uses, err, ok)
		}
	}
	if !slices.ContainsFunc(callbacks(new(runs.Table)), func(k Callback) bool {
		return k.Definition == "credentials" && k.Need.Key() == nil && k.Want.Key() == nil && k.Of != nil
	}) {
		t.Error("the release answers no callback of credentials")
	}
	for _, hook := range []string{"approval/gates", "change/pre-dispatch", "notify/pre-send"} {
		for _, stage := range []string{"window", "policy"} {
			v, err := Proxy([]byte(strings.Replace(kept, "hooks: []", "hooks:\n  - {hook: "+hook+", stage: "+stage+"}", 1)), noRun, nil)
			if err != nil {
				t.Error(err)
				continue
			}
			if !slices.ContainsFunc(v.Hooks, func(u kernel.HookUse) bool { return u.Hook() == hook && u.Stage() == stage }) ||
				!slices.ContainsFunc(v.Inject, func(d kernel.Dep) bool { return d.Key() != nil && d.Key().Name() == "pii" && !d.Optional() }) {
				t.Errorf("a listener on %s at %s injects %v and declares %v; want the need of pii and the hook", hook, stage, v.Inject, v.Hooks)
			}
		}
	}
}

// These cases inspect the value without mounting it.
var noRun launch.RemoteLimits

// Proxy decodes the kept plugin.yaml with go-yaml into the manifest of FromManifest
// (answer G2-Q15), which reads no entrypoint and builds the value of a manifest that
// carries one: the value of the plugin under its own id, which needs the registry of
// echoers and the fixed needs of the proxy plugin, sidecars with the id as its instance
// (ADR-047 decision 64). Bytes that do not decode build no value, and neither does a
// manifest that uses a key of no definition that a release serves the callbacks of.
func TestProxyBuildsTheValueOfAKeptManifest(t *testing.T) {
	v, err := Proxy([]byte(kept), noRun, nil)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, d := range v.Inject {
		keys = append(keys, d.Key().Name())
		if cfg, ok := d.Config(); d.Key().Name() == "sidecars" && (!ok || !strings.Contains(fmt.Sprint(cfg), "acme/echo")) {
			t.Errorf("the need of sidecars has the instances %v, want acme/echo", cfg)
		}
	}
	if v.ID != "acme/echo" || !slices.Contains(keys, echoers.Key.Name()) || !slices.Contains(keys, launch.RemoteHandshakeKey.Name()) {
		t.Errorf("the value: %s with the needs %v", v.ID, keys)
	}
	if _, err := Proxy([]byte("id: ["), noRun, nil); err == nil || !strings.Contains(err.Error(), "the kept plugin.yaml") {
		t.Errorf("bytes that do not decode: %v", err)
	}
	uses := strings.Replace(kept, "uses: []", "uses:\n  - {key: cb, major: 0, as: need}", 1)
	if _, err := Proxy([]byte(uses), noRun, nil); err == nil || !strings.Contains(err.Error(), "no key of a definition marked callback") {
		t.Errorf("a manifest that uses a callback that Proxy does not serve: %v", err)
	}
}

// The test callback key and its hooks, made in the test: a plugin's tests import no
// definition of the test tree.
var (
	cbKey    = kernel.NewKey[any]("cb", 0)
	cbHook   = kernel.NewEvent[string]("cb/heard", kernel.OwnedBy(cbKey))
	cbSealed = kernel.NewEvent[string]("cb/sealed", kernel.OwnedBy(cbKey), kernel.Sealed())
)

// Factory serves the callbacks and the hooks that its caller passes (answers G2-QA and
// G2-Q12): a manifest that uses the callback key and listens on its hook builds a value
// that injects the key and declares the hook. A hook of that set that is sealed builds no
// value for a manifest that names it (ADR-034, the S2b part, case 12).
func TestFactoryServesTheCallbacksOfItsCaller(t *testing.T) {
	served := []Callback{{Definition: "cb", Need: kernel.Need(cbKey), Want: kernel.Want(cbKey),
		Hooks: []kernel.HookUse{cbHook.Use(kernel.DefaultStage), cbSealed.Use(kernel.DefaultStage)}, Of: func(c *kernel.Context) any { return cbKey.Of(c) }}}
	uses := strings.Replace(strings.Replace(kept, "uses: []", "uses:\n  - {key: cb, major: 0, as: need}", 1), "hooks: []", "hooks:\n  - {hook: cb/heard, stage: default}", 1)
	v, err := Factory(kernelside.Timings{}, served)([]byte(uses), noRun, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(v.Inject, func(d kernel.Dep) bool { return d.Key().Name() == "cb" && !d.Optional() }) ||
		!slices.ContainsFunc(v.Hooks, func(u kernel.HookUse) bool { return u.Hook() == "cb/heard" }) {
		t.Errorf("the value injects %v and declares %v, want cb and cb/heard", v.Inject, v.Hooks)
	}
	sealed := strings.Replace(uses, "cb/heard", "cb/sealed", 1)
	if _, err := Factory(kernelside.Timings{}, served)([]byte(sealed), noRun, nil); err == nil || !strings.Contains(err.Error(), "the hook is sealed") {
		t.Errorf("a manifest that names a sealed hook of the set: %v", err)
	}
}

// An entry of the caller for a definition that the release serves takes the place of the
// release's, so the check runner serves its fakes through the wire forms of its own file
// (ADR-064 decision 39): with a kv that is a need alone, a manifest that wants kv builds no
// value, which the table of the release admits.
func TestACallbackOfTheCallerReplacesTheReleases(t *testing.T) {
	served := []Callback{{Definition: "kv", Need: kernel.Need(kv.Key), Of: func(c *kernel.Context) any { return kv.Key.Of(c) }}}
	for as, ok := range map[string]bool{"need": true, "want": false} {
		uses := []byte(strings.Replace(kept, "uses: []", "uses:\n  - {key: kv, major: 0, as: "+as+"}", 1))
		if _, err := Proxy(uses, noRun, nil); err != nil {
			t.Errorf("kv as a %s in a release: %v", as, err)
		}
		if _, err := Factory(kernelside.Timings{}, served)(uses, noRun, nil); (err == nil) != ok {
			t.Errorf("kv as a %s with the entry of the caller: %v, want a value: %v", as, err, ok)
		}
	}
}

// Over takes the dial of its connections from its caller (ADR-044 decision 32; answer
// G2-Q4): the value dials through it with the endpoint that sidecars gives and the files
// of the plugin under the home that cmdline gives, and a dial that fails is the failure of
// the proxy at the step of the dial.
func TestOverDialsThroughItsCaller(t *testing.T) {
	home := t.TempDir()
	var load time.Duration
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { load = c.LoadDeadline }))
	side, sp := sidecarsfake.New()
	side.Set("acme/echo", "127.0.0.1:7", strings.Repeat("a", 32))
	l, lp := launchfake.New()
	l.Flags = map[string]string{"home": home}
	l.HandshakeFn = func([]byte) (launch.HandshakeEntry, error) { return nil, nil }
	_, ep := echoersfake.New()
	kerneltest.Mount(root, sp, lp, ep, tenantsfake.Plugin)
	type dialled struct {
		endpoint string
		files    kernelside.Files
	}
	got := make(chan dialled, 8)
	v, err := Over([]byte(kept), launch.RemoteLimits{Load: load, Series: 1, AttributeKeys: 1, ValueBytes: 1, ExportsPerSecond: 1, RecordsPerExport: 1}, func(_ context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
		got <- dialled{endpoint, files}
		return nil, errors.New("the dial of the test")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := root.Plugin(v, nil)
	f.Await(t.Context())
	d := <-got
	want := kernelside.Files{Plugin: "acme/echo", Key: filepath.Join(home, "remote", "kernel", "key.pem"),
		Cert: filepath.Join(home, "remote", "kernel", "cert.pem"), Pin: filepath.Join(home, "remote", "pins", "acme", "echo", "cert.pem")}
	if d.endpoint != "127.0.0.1:7" || d.files != want {
		t.Errorf("the dial got %q and %+v, want the line of acme/echo and %+v", d.endpoint, d.files, want)
	}
	if st, _ := f.State(t.Context()); st != kernel.Failed {
		t.Errorf("the proxy is %s after its dial failed, want FAILED", st)
	}
}

// A remote plugin may parse a family of payloads (00-decisions.md section 4.1, the parse half of
// signals): a manifest that registers with signals builds a value that waits for the registry.
func TestARemotePluginMayParseSignals(t *testing.T) {
	v, err := Proxy([]byte(strings.Replace(strings.Replace(kept, "key: echoers", "key: signals", 1), `echoers: ["0.2"]`, `signals: ["0.1"]`, 1)), noRun, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(v.Inject, func(d kernel.Dep) bool { return d.Key().Name() == "signals" && !d.Optional() }) {
		t.Errorf("the value injects %v, want the need of signals", v.Inject)
	}
}

// A remote plugin may be the harness of a run (ADR-051 decision 14): a manifest that registers with
// harnesses and calls back llm and tools builds a value that waits for the three. It may also bring a
// tool, whose key is both: a registry to register with and a callback to use (ADR-048 decision 16).
func TestARemotePluginMayBeAHarnessOrATool(t *testing.T) {
	for registers, uses := range map[string][]string{"harnesses": {"llm", "tools"}, "tools": nil} {
		m := strings.Replace(strings.Replace(kept, "key: echoers", "key: "+registers, 1), `echoers: ["0.2"]`, registers+`: ["0.1"]`, 1)
		if len(uses) > 0 {
			m = strings.Replace(m, "uses: []", "uses:\n  - {key: "+strings.Join(uses, ", major: 0, as: need}\n  - {key: ")+", major: 0, as: need}", 1)
		}
		v, err := Proxy([]byte(m), noRun, nil)
		if err != nil {
			t.Errorf("a manifest that registers with %s: %v", registers, err)
			continue
		}
		for _, k := range append(uses, registers) {
			if !slices.ContainsFunc(v.Inject, func(d kernel.Dep) bool { return d.Key().Name() == k && !d.Optional() }) {
				t.Errorf("the value of one that registers with %s injects %v, want the need of %s", registers, v.Inject, k)
			}
		}
	}
}
