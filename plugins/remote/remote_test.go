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
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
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
	table := adapters()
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

// These cases inspect the value without mounting it.
const noRun = 0

// Proxy decodes the kept plugin.yaml with go-yaml into the manifest of FromManifest
// (answer G2-Q15), which reads no entrypoint and builds the value of a manifest that
// carries one: the value of the plugin under its own id, which needs the registry of
// echoers and the fixed needs of the proxy plugin, sidecars with the id as its instance
// (ADR-047 decision 64). Bytes that do not decode build no value, and neither does a
// manifest that uses a key that Proxy does not serve, since a release serves no callback.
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
	kerneltest.Mount(root, sp, lp, ep)
	type dialled struct {
		endpoint string
		files    kernelside.Files
	}
	got := make(chan dialled, 8)
	v, err := Over([]byte(kept), load, func(_ context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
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
