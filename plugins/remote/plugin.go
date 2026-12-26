// SPDX-License-Identifier: Apache-2.0

// Package remote is the proxy plugin aiops/remote of the release module table, whose
// code runs every locked remote plugin: one plugin value per locked remote id, built
// from the plugin.yaml that install kept, counts as aiops/remote for the binding lists
// (ADR-063 decisions 10, 12 and 41; ADR-044 decision 39). It has no row of its own and
// is in no shipped bundle. It is the first consumer of sidecars (ADR-063 decision 39).
//
// Its seam is Over, which takes the dial of its connections from its caller, as
// kernelside.Over does (ADR-044 decision 32), and the check runner passes a dial of its
// own. Proxy, the factory of the module table, and Factory, which the test distribution
// calls with shorter Timings, build the same value with kernelside.Dial and take no
// connection (the owner answers of 2026-12-05 on group 2, answers G2-Q4, G2-Q12 and
// G2-QA, under ADR-041 decision 35). Each takes the limits of the run beside the manifest,
// the load deadline and the bounds of telemetry, which its caller reads after --limits takes
// effect (ADR-041 decision 16, its addition of 2026-12-14). The logic is in plugins/remote/internal/proxy, which the three
// reach through one builder: Over with the Timings of a release, and Factory with those it
// is given, which Over does not take.
package remote

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/remote/internal/proxy"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteapproval "github.com/mutex-solutions/aiops-platform/sdk/remote/def/approval/v0"
	remoteaudit "github.com/mutex-solutions/aiops-platform/sdk/remote/def/audit/v0"
	remoteblob "github.com/mutex-solutions/aiops-platform/sdk/remote/def/blob/v0"
	remotechanges "github.com/mutex-solutions/aiops-platform/sdk/remote/def/changes/v0"
	remotecredentials "github.com/mutex-solutions/aiops-platform/sdk/remote/def/credentials/v0"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0/runs"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotenotifiers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/notifiers/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	remotesignals "github.com/mutex-solutions/aiops-platform/sdk/remote/def/signals/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	remotetenants "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tenants/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
)

// ID is the plugin id of the proxy plugin.
const ID = "aiops/remote"

// Config is the config of the defined value, which has none: the config of a row is
// that of the manifest that the row's value is built from.
type Config struct{}

// Plugin is the defined value of the proxy plugin, with its fixed needs: sidecars,
// which tells it the endpoint of the instance; cmdline, from which it reads the home
// (ADR-041 decision 35, the addition of 2026-12-05 on group 2); remoteHandshake, the
// handshake entry of the gate, whose one consumer it is (ADR-063 decision 57); tenantMint,
// for the tenant of each callback (ADR-063 decision 40, its addition of 2026-12-23); and the
// kernel's logger. It wants metrics, for the series of what it drops. Its entry is the one that the binding lists name.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sidecars.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.RemoteHandshakeKey),
		kernel.Need(tenants.MintKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
})

// Callback is a definition marked callback that the values of the proxy may serve beside
// those of the release (callbacks), with the hooks marked remote that it owns (answers
// G2-QA and G2-Q7). Of reads the value of the key, which may implement
// remote.CallbackServer and remote.ListenServer.
type Callback = proxy.Callback

// Timings is the construction data of the proxy and of the kernel side (ADR-041 decision
// 16), whose zero value is a release's, for a caller of Factory that imports no package of
// the module sdk/remote (ADR-054 decision 57).
type Timings = kernelside.Timings

// Dial is the dial of the seam: it connects to the instance at endpoint, which sidecars
// gave, with the plugin id and the paths of the files under the home (answer G2-Q4).
type Dial = func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error)

// Over is the seam of the proxy (ADR-044 decision 32; answers G2-Q4 and G2-QA): the
// value of the remote plugin whose plugin.yaml install kept is manifest, which reaches
// its instance through dial and may serve the callbacks and the hooks of served besides
// the registries of the table of the generated adapters and the callbacks of the release.
// It takes the limits of the run beside the manifest (ADR-041 decision 16, its addition of
// 2026-12-14), and its proxy runs with the Timings of a release. The one instance gets the calls for
// every tenant of the suites, where that of Factory gets those of the tenant of its connection alone.
func Over(manifest []byte, limits launch.RemoteLimits, dial Dial, served []Callback) (kernel.Plugin, error) {
	return build(manifest, limits, nil, dial, served, kernelside.Timings{}, true)
}

// Factory returns a factory of the form that Registry.Remote takes, whose values dial
// with kernelside.Dial and run with the Timings t, and may serve the callbacks and the
// hooks of served beside the callbacks of the release (answers G2-Q12 and G2-QA). The
// function takes the limits of the run beside the manifest (ADR-041 decision 16, its
// addition of 2026-12-14; ADR-064 decision 39). Factory takes
// no connection, so it is no seam: the test distribution sets Registry.Remote to it with
// shorter Timings. The optional report function belongs to one mount: it
// takes the proxy's reason, or the empty string to clear it (ADR-061 decision 61).
func Factory(t kernelside.Timings, served []Callback) func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
	return func(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
		return build(manifest, limits, report, func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
			return kernelside.Dial(ctx, endpoint, files, t)
		}, served, t, false)
	}
}

// Proxy is the factory of the module table: it turns the plugin.yaml that install kept
// of a locked remote plugin into that plugin's value (ADR-044 decision 39). It takes the
// limits of the run beside the manifest, as the module table's consumer gives them (ADR-041
// decision 16, its addition of 2026-12-14). It is Factory with the zero Timings, those of a
// release, and no callback beside the release's.
func Proxy(manifest []byte, limits launch.RemoteLimits, report func(string)) (kernel.Plugin, error) {
	return Factory(kernelside.Timings{}, nil)(manifest, limits, report)
}

// build decodes manifest into the plugin.Manifest of FromManifest with go-yaml, as boot's
// strict reader admitted it before the factory runs (answer G2-Q15), and makes the value
// on the contribution set of the adapter table, of the callbacks of the release and of
// served, whose entry of a definition takes the place of the release's: the check runner
// serves its fakes through the wire forms of its own file (ADR-064 decision 39).
func build(manifest []byte, limits launch.RemoteLimits, report func(string), dial Dial, served []Callback, t kernelside.Timings, anyTenant bool) (kernel.Plugin, error) {
	var m plugin.Manifest
	if err := yaml.Unmarshal(manifest, &m); err != nil {
		return kernel.Plugin{}, fmt.Errorf("%s: the kept plugin.yaml: %w", ID, err)
	}
	var set plugin.ContributionSet
	known := new(runs.Table) // what the harness of this plugin serves now, for its callbacks
	table := adapters(known)
	for _, a := range table {
		set.Registries = append(set.Registries, a.Key)
	}
	calls := append(callbacks(known), listeners()...)
	for _, k := range served {
		calls = append(slices.DeleteFunc(calls, func(c Callback) bool { return c.Definition == k.Definition }), k)
	}
	for _, k := range calls {
		set.Callbacks = append(set.Callbacks, k.Need, k.Want)
		set.Hooks = append(set.Hooks, k.Hooks...)
	}
	return proxy.New(Plugin, manifest, m, set, proxy.Options{Dial: dial, Timings: t, Limits: limits, Report: report,
		Adapters: table, Callbacks: calls, Release: release(), AnyTenant: anyTenant})
}

// release is the release of the kernel, which the kernel's Hello carries in its
// diagnostics (ADR-041 decision 2): the version of the module of the release as the
// build information of the binary records it, the main module or a dependency. A build
// in its own tree that stamps the VCS records a pseudo-version, "(devel)" stands where
// no VCS information is stamped, as in a test binary or with -buildvcs=false, and it is
// empty where the build information holds no module of the release.
func release() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, m := range append([]*debug.Module{&bi.Main}, bi.Deps...) {
			if m.Path == "github.com/mutex-solutions/aiops-platform" {
				return m.Version
			}
		}
	}
	return ""
}

// adapters is the table of the generated adapters, written by hand (answer G2-Q14): one
// entry for each sdk/remote/def/<name>/v<N>, the registry key of its definition, the
// constructor of its kernel half, through which the proxy registers each contribution
// of a remote plugin with the dispatcher of its served version, and the label of that
// registration. A harness opens each of its runs in known, by which its callbacks find them.
func adapters(known *runs.Table) []proxy.Adapter {
	return []proxy.Adapter{
		{Definition: remoteechoers.Definition, Key: echoers.Key, Label: echoers.Label,
			Register: func(c *kernel.Context, name string, _ []byte, call remote.Invoker, effect uint64) error {
				return echoers.Key.Of(c).Register(c, name, remoteechoers.NewEchoer(call, effect))
			}},
		{Definition: remotestampers.Definition, Key: stampers.Key, Label: stampers.Label,
			Register: func(c *kernel.Context, name string, _ []byte, call remote.Invoker, effect uint64) error {
				return stampers.Key.Of(c).Register(c, name, remotestampers.NewStamper(call, effect))
			}},
		{Definition: remotenotifiers.Definition, Key: notifiers.Key, Label: notifiers.Label,
			Register: func(c *kernel.Context, name string, spec []byte, call remote.Invoker, effect uint64) error {
				o, n, err := remotenotifiers.NewNotifier(call, effect, spec)
				if err != nil {
					return err
				}
				return notifiers.Key.Of(c).Register(c, name, o, n)
			}},
		{Definition: remotesignals.Definition, Key: signals.Key, Label: signals.Label,
			Register: func(c *kernel.Context, name string, spec []byte, call remote.Invoker, effect uint64) error {
				i, err := remotesignals.NewIngest(call, effect, spec)
				if err != nil {
					return err
				}
				return signals.Key.Of(c).Register(c, name, i)
			}},
		{Definition: remotetools.Definition, Key: tools.Key, Label: tools.Label,
			Register: func(c *kernel.Context, name string, spec []byte, call remote.Invoker, effect uint64) error {
				o, t, err := remotetools.NewTool(call, effect, spec)
				if err != nil {
					return err
				}
				return tools.Key.Of(c).Register(c, name, o, t)
			}},
		{Definition: remoteharnesses.Definition, Key: harnesses.Key, Label: harnesses.Label,
			Register: func(c *kernel.Context, name string, spec []byte, call remote.Invoker, effect uint64) error {
				reg := harnesses.Key.Of(c)
				h, err := remoteharnesses.NewHarness(call, effect, spec, known, reg.Views)
				if err != nil {
					return err
				}
				return reg.Register(c, name, h)
			}},
	}
}

// callbacks is the table of the callbacks that the release serves, written by hand: one
// entry for each definition of sdk/def marked callback (ADR-064 decision 39). kv and blob
// may be a need or a want; secrets, tenants and audit are provider-bound, so never a want; and
// metrics and tracer are never a need, so an instance never waits for its telemetry. credentials
// is neither, since its key is bound to the dispatcher of executors: its callback gives the lease
// of a call in flight of the row, which the kernel half of a remote executor opens (P2), so until
// then it answers each handle as one of a call that ended (ADR-066 decision 11). llm and tools are a
// need, so a harness waits for both, and their callbacks are answered by the views of the runs in known
// and not by the values of the keys: a plugin that serves no run gets nothing by either (ADR-051
// decision 9).
func callbacks(known *runs.Table) []Callback {
	lent := new(remotecredentials.Calls)
	return []Callback{
		{Definition: "kv", Need: kernel.Need(kv.Key), Want: kernel.Want(kv.Key),
			Of: func(c *kernel.Context) any { return remotekv.Serve(kv.Key.Of(c)) }},
		{Definition: "blob", Need: kernel.Need(blob.Key), Want: kernel.Want(blob.Key),
			Of: func(c *kernel.Context) any { return remoteblob.Serve(blob.Key.Of(c)) }},
		{Definition: "secrets", Need: kernel.Need(secrets.Key),
			Of: func(c *kernel.Context) any { return remotesecrets.Serve(secrets.Key.Of(c)) }},
		{Definition: "tenants", Need: kernel.Need(tenants.Key),
			Of: func(c *kernel.Context) any { return remotetenants.Serve(tenants.Key.Of(c)) }},
		{Definition: "audit", Need: kernel.Need(audit.Key),
			Of: func(c *kernel.Context) any { return remoteaudit.Serve(audit.Key.Of(c)) }},
		{Definition: "llm", Need: kernel.Need(llm.Key), Of: func(*kernel.Context) any { return known.Models() }},
		{Definition: "tools", Need: kernel.Need(tools.Key), Of: func(*kernel.Context) any { return known.Tools() }},
		{Definition: "credentials", Of: func(*kernel.Context) any { return lent.Serve() }},
		{Definition: "metrics", Want: kernel.Want(metrics.Key)},
		{Definition: "tracer", Want: kernel.Want(tracer.Key)},
	}
}

// listeners is the table of the hooks of the release on which a remote plugin may listen, written
// by hand: one entry for each definition of sdk/def that marks a hook remote (ADR-066 decision 7).
// A listener needs pii, whose Scrub each text passes before it crosses, so where nothing scrubs
// the row waits and the gate denies.
func listeners() []Callback {
	on := func(definition string, serve func(pii.PII) remote.ListenServer, hooks ...kernel.HookUse) Callback {
		return Callback{Definition: definition, Hooks: hooks, Listens: kernel.Need(pii.Key),
			Of: func(c *kernel.Context) any { return serve(pii.Key.Of(c)) }}
	}
	return []Callback{
		on("approval", remoteapproval.Listeners, approval.Gates.Use("window"), approval.Gates.Use("policy")),
		on("changes", remotechanges.Listeners, changes.PreDispatch.Use("window"), changes.PreDispatch.Use("policy")),
		on("notifiers", remotenotifiers.Listeners, notifiers.PreSend.Use("window"), notifiers.PreSend.Use("policy")),
	}
}
