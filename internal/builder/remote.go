// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// RemoteBinary is the binary that drives a remote process, suites/runtime-remote.test
// (ADR-044 decisions 31 and 41). A definition name holds no hyphen, so it is the suite
// binary of no registry.
const RemoteBinary = "runtime-remote"

// RemoteSuiteTest returns the test file of suites/runtime-remote.test, package remote,
// from d, the signed manifest that the run is judged against: for a release build the
// release's own, and for the overlay compile of an aiopsctl that embeds no binary the one
// that Toolbox.Release gives, the embedded one or the one that --against names (ADR-044
// decisions 42 and 44; G3-D41). The file runs TestActivation and TestSuites through
// internal/remotesuite, on the root of sdk/testkit with the fakes of the fixed needs of the
// proxy fiber, sidecars, launch and tenants, and of pii (decision 32). It passes, of each served major marked
// contrib, the fake of its registry and the obligations half of its suite, which for signals reads
// the payloads of the plugin's fixtures from the run directory (decision 33), and of each
// marked callback the key, the hooks marked remote at each of their stages, the fake, and
// the dispatch of each hook marked remote, which step 4 runs once per stage that the run's
// plugin.yaml lists (ADR-063 decision 51; G4-D44). The value of the fake answers the
// callbacks of a definition of sdk/def through the wire form of its adapter in
// sdk/remote/def, as the proxy of a server serves its provider, and that of another by
// itself; the file has the forms of a uses entry that the class of the key has, a want alone
// for metrics and tracer, which the proxy answers, and a need alone for a key that is
// provider-bound (ADR-064 decision 39). It leaves out one that is bound on the consumer side,
// credentials, whose callback is for a call in flight. The callbacks of llm and of tools are for a run in
// flight, and the proxy answers them from the runs that it serves: the file has no wire form for them, and
// for llm the fake alone, since that of tools is the fake of its registry. The suite of harnesses mounts the
// fakes of tenants and of llm itself (ADR-041, the addition of 2026-12-24 on a remote harness). A definition of sdk/def that marks a hook
// remote has an entry whose Fake checks the gate of each: an owner of it asks the
// listeners what Asked<Word> of the fake of the definition returns, scrubbed by the fake of pii
// (ADR-066 decision 7). The fakes of secrets and tenants hold what the seed
// of the run says (ADR-041, the addition of 2026-12-23 under decision 35). The Go package
// of a definition is the package of d whose path ends in def/<name>/v<major> outside
// sdk/remote, and a hook <name>/<word> is its variable Word there. No fake provides the
// handshake entry, which the binary takes from boot on the signed manifest of the run.
func RemoteSuiteTest(d boot.Distribution) ([]byte, error) {
	var imports, contribs, callbacks strings.Builder
	n := 0
	for _, name := range sortedKeys(d.Serves.Definitions) {
		for _, sd := range d.Serves.Definitions[name] {
			marked := markedHooks(sd)
			if sd.Remote == "no" && len(marked) == 0 || lent(name, sd) {
				continue
			}
			pkg, err := defPackage(d, name, sd.Version, "marked "+sd.Remote)
			if err != nil {
				return nil, err
			}
			n++
			if adapter := callbackAdapter(pkg); adapter != "" && len(marked) > 0 {
				fmt.Fprintf(&imports, "\tr%d %q\n\td%d %q\n", n, adapter, n, pkg)
				if sd.Remote == "no" {
					fmt.Fprintf(&imports, "\tf%d %q\n", n, pkg+"/fake")
				}
				var hooks, gates []string
				for _, h := range marked {
					_, word, _ := strings.Cut(h, "/")
					gates = append(gates, fmt.Sprintf("asks(d%[1]d.Key, seed.Tenant, d%[1]d.%[2]s, f%[1]d.Asked%[2]s())", n, goName(word)))
					for _, st := range sd.Hooks[h].Stages {
						hooks = append(hooks, fmt.Sprintf("d%d.%s.Use(%q)", n, goName(word), st))
					}
				}
				fmt.Fprintf(&callbacks, `		{Definition: %q, Listens: kernel.Need(pii.Key), Hooks: []kernel.HookUse{%s}, Of: func(c *kernel.Context) any { return r%d.Listeners(pii.Key.Of(c)) },
			Fake: func(_ string, seed launch.Seed) (kernel.Plugin, map[string]remotesuite.Dispatch) { return owners(%s) }},
`, name, strings.Join(hooks, ", "), n, strings.Join(gates, ", "))
			}
			if sd.Contrib() {
				fmt.Fprintf(&imports, "\tc%d %q\n\tf%d %q\n", n, pkg+"/conformance", n, pkg+"/fake")
				more, brings := "", ""
				switch name {
				case "signals": // what a sender sends is no suite's to say: the plugin's fixtures do
					more = fmt.Sprintf(`, c%d.Fixtures(t, os.Getenv(remotesuite.RunVar)+"/fixtures/signals")...`, n)
				case "harnesses": // beside the mint of the run
					more, brings = ", tenants.MintKey", `Brings: []string{"llm", "tenants"}, `
				}
				fmt.Fprintf(&contribs, `		{Name: %[1]q, Revision: %[2]d, %[5]sRegistry: func() (kernel.Plugin, func() []string) { r, p := f%[3]d.New(); return p, r.Inventory },
			Run: func(t *testing.T, mount func(t *testing.T) (*kernel.Fiber, *kernel.Root)) {
				c%[3]d.Run(t, func(t *testing.T) (c%[3]d.Subject, *kernel.Root) { f, root := mount(t); return c%[3]d.Contribution(f%[4]s), root })
			}},
`, name, sd.Suite, n, more, brings)
				continue
			}
			if sd.Remote == "no" {
				continue
			}
			var hooks, dispatch []string
			for _, h := range marked {
				_, word, _ := strings.Cut(h, "/")
				dispatch = append(dispatch, fmt.Sprintf("%q: func(ctx context.Context, msg string) (any, error) { return f.Dispatch(ctx, d%d.%s, msg) }",
					h, n, goName(word)))
				for _, st := range sd.Hooks[h].Stages {
					hooks = append(hooks, fmt.Sprintf("d%d.%s.Use(%q)", n, goName(word), st))
				}
			}
			need, want := fmt.Sprintf("Need: kernel.Need(d%d.Key), ", n), fmt.Sprintf("Want: kernel.Want(d%d.Key), ", n)
			of := fmt.Sprintf(" Of: func(c *kernel.Context) any { return d%d.Key.Of(c) },", n)
			fake := fmt.Sprintf("_, p := f%d.New()", n)
			if len(dispatch) > 0 {
				fake = fmt.Sprintf("f, p := f%d.New()", n)
			}
			fmt.Fprintf(&imports, "\td%d %q\n\tf%d %q\n", n, pkg, n, pkg+"/fake")
			if adapter := callbackAdapter(pkg); adapter != "" {
				as := fmt.Sprintf("r%d", n)
				of = fmt.Sprintf(" Of: func(c *kernel.Context) any { return r%d.Serve(d%d.Key.Of(c)) },", n, n)
				if sd.Classes[name].Provider == "bound" {
					want = ""
				}
				switch name {
				case "metrics", "tracer": // the proxy answers both itself
					as, need, of = "_", "", ""
				case "llm": // and these for the runs that it serves
					as, of = "_", ""
				}
				if name == "tenants" { // the mint of the run is Tenants below, and its tenant has a record
					fake = fmt.Sprintf("_, p := f%d.NewDirectory(seed.Tenant)", n)
				}
				if name == "secrets" { // the one fake that holds secrets of the seed
					fake = fmt.Sprintf(`f, p := f%d.New()
				f.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{Scope: id}, true })
				for name, value := range seed.Secrets {
					f.Seed(seed.Tenant, id, "", name, []byte(value))
				}`, n)
				}
				fmt.Fprintf(&imports, "\t%s %q\n", as, adapter)
			}
			fmt.Fprintf(&callbacks, `		{Definition: %q, %s%sHooks: []kernel.HookUse{%s},%s
			Fake: func(id string, seed launch.Seed) (kernel.Plugin, map[string]remotesuite.Dispatch) {
				%s
				return p, map[string]remotesuite.Dispatch{%s}
			}},
`, name, need, want, strings.Join(hooks, ", "), of, fake, strings.Join(dispatch, ", "))
		}
	}
	return fmt.Appendf(nil, `// Code generated by aiopsctl. DO NOT EDIT.

// The binary that drives a remote process (ADR-044 decisions 31 to 33): steps 4 and 5 of
// plugin check in the runtime remote, through internal/remotesuite.
package remote

import (
	"context"
	"os"
	"testing"
	"time"

	"%[1]s/internal/remotesuite"
	composition "%[1]s/sdk/def/composition/v0"
	compositionfake "%[1]s/sdk/def/composition/v0/fake"
	launch "%[1]s/sdk/def/launch/v0"
	launchfake "%[1]s/sdk/def/launch/v0/fake"
	metrics "%[1]s/sdk/def/metrics/v0"
	pii "%[1]s/sdk/def/pii/v0"
	piifake "%[1]s/sdk/def/pii/v0/fake"
	sidecarsfake "%[1]s/sdk/def/sidecars/v0/fake"
	tenants "%[1]s/sdk/def/tenants/v0"
	tenantsfake "%[1]s/sdk/def/tenants/v0/fake"
	"%[1]s/sdk/gate"
	"%[1]s/sdk/kernel"
	"%[1]s/sdk/testkit/kerneltest"
%[2]s)

var binary = remotesuite.Binary{
	Root: func(t testing.TB) (*kernel.Root, time.Duration) {
		var load time.Duration
		root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { load = c.LoadDeadline }))
		return root, load
	},
	Sidecars: func(id, address, attempt string) kernel.Plugin {
		s, p := sidecarsfake.New()
		s.Set(id, address, attempt)
		return p
	},
	Launch: func(home string, entry func(kept []byte) (launch.HandshakeEntry, error)) kernel.Plugin {
		l, p := launchfake.New()
		l.Flags, l.HandshakeFn = map[string]string{"home": home}, entry
		return p
	},
	Fakes: func(id string) []kernel.Plugin {
		h, _ := tenants.FromContext(tenantsfake.As(context.Background(), id))
		_, scrub := piifake.New()
		return []kernel.Plugin{scrub, kernel.Define(kernel.Plugin{ID: tenantsfake.Plugin.ID, Provides: []kernel.AnyKey{tenants.MintKey},
			Apply: func(c *kernel.Context, _ any) error { return tenants.MintKey.Provide(c, mint{h}) }})}
	},
	Contribs: []remotesuite.Contrib{
%[3]s	},
	Callbacks: []remotesuite.Callback{
%[4]s	},
}

// mint gives the handle of the one tenant of the run, whichever tenant the proxy asks for.
type mint struct{ h tenants.Handle }

func (m mint) Mint(string) (tenants.Handle, error) { return m.h, nil }

// everyRow has each row enabled for the tenant of the run.
type everyRow struct{}

func (everyRow) Enabled(context.Context, string) bool { return true }

// owner is the owner of one gate, and the check of it.
type owner struct {
	plugin kernel.Plugin
	hook   string
	check  remotesuite.Dispatch
}

// asks is an owner of g, which provides key, that asks its listeners about a for the tenant. A
// listener that errs or that gives no verdict fails the check.
func asks[A any, V comparable](key kernel.AnyKey, tenant string, g *gate.Gate[A, V], a A) owner {
	var k gate.Checker[A, V]
	rows, _ := compositionfake.New()
	rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	return owner{hook: g.Name(), plugin: kernel.Define(kernel.Plugin{ID: "owner of " + g.Name(), Provides: []kernel.AnyKey{key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply:  func(c *kernel.Context, _ any) error { k = g.Bind(c, everyRow{}, rows); return nil }}),
		check: func(ctx context.Context, _ string) (any, error) {
			var said any
			d := k.Check(tenantsfake.As(ctx, tenant), []kernel.Audience{kernel.Unscoped}, a)
			for _, v := range d.Votes {
				if v.Err != nil {
					return nil, v.Err
				}
				said = d.Verdict
			}
			return said, nil
		}}
}

// owners mounts each owner. It declares the key and provides no value of it, so the fake of a
// registry stands beside it.
func owners(all ...owner) (kernel.Plugin, map[string]remotesuite.Dispatch) {
	checks := map[string]remotesuite.Dispatch{}
	for _, o := range all {
		checks[o.hook] = o.check
	}
	return kernel.Define(kernel.Plugin{ID: "the owner of " + all[0].hook, Apply: func(c *kernel.Context, _ any) error {
		for _, o := range all {
			if err := c.Plugin(o.plugin, nil).Await(c.Std()); err != nil {
				return err
			}
		}
		return nil
	}}), checks
}

func TestMain(m *testing.M) { os.Exit(binary.Main(m)) }

func TestActivation(t *testing.T) { binary.Activation(t) }

func TestSuites(t *testing.T) { binary.Suites(t) }
`, rootModule, imports.String(), contribs.String(), callbacks.String()), nil
}

// markedHooks are the hooks of sd on which a remote plugin may listen, sorted.
func markedHooks(sd boot.ServedDefinition) []string {
	return slices.DeleteFunc(sortedKeys(sd.Hooks), func(h string) bool { return sd.Hooks[h].Remote == "no" })
}

// lent reports whether sd, the definition name, is marked callback for a call in flight alone: no
// manifest takes its key, which is bound on the consumer side (ADR-066 decision 11).
func lent(name string, sd boot.ServedDefinition) bool {
	return sd.Remote == "callback" && sd.Classes[name].Consumer == "bound"
}

// callbackAdapter is the package of the wire form of the callbacks of pkg, a definition of
// sdk/def, and "" for a definition of another tree, whose value has its own.
func callbackAdapter(pkg string) string {
	if def, ok := strings.CutPrefix(pkg, rootModule+"/sdk/def/"); ok {
		return rootModule + "/sdk/remote/def/" + def
	}
	return ""
}

// goName is the Go name of a word of a hook name: seen is Seen, and first-seen FirstSeen.
func goName(word string) string {
	var b strings.Builder
	for _, w := range strings.Split(word, "-") {
		if w != "" {
			b.WriteString(strings.ToUpper(w[:1]) + w[1:])
		}
	}
	return b.String()
}

// defPackage is the Go package of the definition name at the major of version, which is
// what d serves of it: the package of d whose path ends in def/<name>/v<major> outside
// sdk/remote.
func defPackage(d boot.Distribution, name, version, what string) (string, error) {
	major, _, _ := strings.Cut(version, ".")
	suffix := "/def/" + name + "/v" + major
	i := slices.IndexFunc(d.Packages, func(p string) bool { return strings.HasSuffix(p, suffix) && !strings.Contains(p, "/sdk/remote/") })
	if i < 0 {
		return "", fmt.Errorf("the served major %s@%s is %s, and the manifest names no package that ends in %s", name, version, what, suffix)
	}
	return d.Packages[i], nil
}

// remoteMarks holds graph, the package graph of suites/runtime-remote.test, to the marks
// of the serves of d, which fail closed (ADR-044 decisions 32 and 37): of each served
// major marked contrib the binary links its suite and its adapter; of each marked callback
// its fake and, for one of sdk/def, its adapter; of each definition that the proxy fiber
// injects, which the requires of aiops/remote in d names, its fake; of each that marks a hook
// remote its adapter and the fake that is asked for it; and no package of a
// module that no graph of others, the other binaries of the release, links.
func remoteMarks(d boot.Distribution, graph []Package, others ...[]Package) error {
	links, mods := map[string]bool{}, map[string]bool{}
	for _, p := range graph {
		links[p.ImportPath] = true
	}
	for _, p := range slices.Concat(others...) {
		mods[p.Module.Path] = true
	}
	var errs []error
	need := func(pkg, why string) {
		if !links[pkg] {
			errs = append(errs, fmt.Errorf("%s.test: %s, and the binary links no %s (ADR-044 decision 32)", RemoteBinary, why, pkg))
		}
	}
	for _, name := range sortedKeys(d.Serves.Definitions) {
		for _, sd := range d.Serves.Definitions[name] {
			marked := markedHooks(sd)
			if sd.Remote == "no" && len(marked) == 0 || lent(name, sd) {
				continue
			}
			why, major := fmt.Sprintf("the served major %s@%s is marked %s", name, sd.Version, sd.Remote), strings.Split(sd.Version, ".")[0]
			switch pkg, err := defPackage(d, name, sd.Version, "marked "+sd.Remote); {
			case err != nil:
				errs = append(errs, err)
			case sd.Contrib():
				need(pkg+"/conformance", why)
				need(rootModule+"/sdk/remote/def/"+name+"/v"+major, why)
				if len(marked) > 0 {
					need(rootModule+"/sdk/def/pii/v0/fake", why+" with a hook marked remote")
				}
			default:
				need(pkg+"/fake", why)
				if adapter := callbackAdapter(pkg); adapter != "" {
					need(adapter, why)
				}
			}
		}
	}
	if p, ok := d.Plugins["aiops/remote"]; ok {
		m, err := boot.ReadManifest("aiops/remote", p.Manifest, boot.ManifestLenient)
		errs = append(errs, err)
		for _, name := range sortedKeys(m.Requires.Definitions) {
			if vs := m.Requires.Definitions[name]; len(vs) > 0 {
				pkg, err := defPackage(d, name, vs[len(vs)-1], "injected by the proxy fiber")
				if errs = append(errs, err); err == nil {
					need(pkg+"/fake", "the proxy fiber injects "+name)
				}
			}
		}
	}
	for _, p := range graph {
		if !p.Standard && !mods[p.Module.Path] {
			errs = append(errs, fmt.Errorf("%s.test: the binary links %s of the module %s, which no other binary of the release links (ADR-044 decision 32)", RemoteBinary, p.ImportPath, p.Module.Path))
		}
	}
	return errors.Join(errs...)
}

// remoteSuite writes, in both phases of a release build, the test file of
// suites/runtime-remote.test into the scratch module from the serves of the release, which
// the graph pkgs of its server and its licences l give as the manifest has them, and holds
// the graph of the binary to their marks. go lists that graph with -mod=readonly, which
// fails on a module whose go.sum line the pins lack, and the marks fail on a module that
// no other binary of the release links, so the build list of the binary is in the pins of
// the release (ADR-044 decisions 31 and 32). The second phase compiles it with the pack
// binaries (compileSuites).
func (b *build) remoteSuite(ctx context.Context, pkgs []Package, l Licences) error {
	man, err := Manifest{Graph: pkgs, Licences: l.Modules, Release: b.input, Contrib: b.contrib}.Write()
	var d boot.Distribution
	if err == nil {
		d, err = boot.ReadDistribution("the serves of the release", man)
	}
	var src []byte
	if err == nil {
		src, err = RemoteSuiteTest(d)
	}
	dir := filepath.Join(b.scratch, "suites", RemoteBinary)
	if err == nil {
		err = errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "remote_test.go"), src, 0o644))
	}
	var ctl, remote []Package
	if err == nil {
		ctl, err = b.graph(ctx, "./cmd/aiopsctl")
	}
	others := [][]Package{pkgs, ctl}
	for _, name := range SuiteBinaries() {
		var g []Package
		if err == nil {
			g, err = b.graph(ctx, "./suites/"+name, "-test")
		}
		if name == RemoteBinary {
			remote = g
		} else {
			others = append(others, g)
		}
	}
	if err != nil {
		return err
	}
	return remoteMarks(d, remote, others...)
}
