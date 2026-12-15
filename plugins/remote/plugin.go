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
// G2-QA, under ADR-041 decision 35). Each takes the load deadline of the run beside the
// manifest, which its caller reads after --limits takes effect (ADR-041 decision 16, its
// addition of 2026-12-14). The logic is in plugins/remote/internal/proxy, which the three
// reach through one builder: Over with the Timings of a release, and Factory with those it
// is given, which Over does not take.
package remote

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/remote/internal/proxy"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	stampers "github.com/mutex-solutions/aiops-platform/sdk/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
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
// handshake entry of the gate, whose one consumer it is (ADR-063 decision 57); and the
// kernel's logger. Its entry is the one that the binding lists name.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sidecars.Key), kernel.Need(launch.CmdlineKey), kernel.Need(launch.RemoteHandshakeKey),
		kernel.Need(kernel.LoggerKey)},
})

// Callback is a definition marked callback that the values of the proxy may serve, with
// the hooks marked remote that it owns (answers G2-QA and G2-Q7): the caller of Over or
// Factory passes the key of each, which no release module holds at S2b. Of reads the
// value of the key, which may implement remote.CallbackServer and remote.ListenServer.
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
// the registries of the table of the generated adapters. It takes the load deadline of
// the run beside the manifest (ADR-041 decision 16, its addition of 2026-12-14), and its
// proxy runs with the Timings of a release.
func Over(manifest []byte, load time.Duration, dial Dial, served []Callback) (kernel.Plugin, error) {
	return build(manifest, load, nil, dial, served, kernelside.Timings{})
}

// Factory returns a factory of the form that Registry.Remote takes, whose values dial
// with kernelside.Dial and run with the Timings t, and may serve the callbacks and the
// hooks of served (answers G2-Q12 and G2-QA). The function takes the load deadline of the
// run beside the manifest (ADR-041 decision 16, its addition of 2026-12-14). Factory takes
// no connection, so it is no seam: the test distribution sets Registry.Remote to it with
// shorter Timings. The optional report function belongs to one mount: it
// takes the proxy's reason, or the empty string to clear it (ADR-061 decision 61).
func Factory(t kernelside.Timings, served []Callback) func(manifest []byte, load time.Duration, report func(string)) (kernel.Plugin, error) {
	return func(manifest []byte, load time.Duration, report func(string)) (kernel.Plugin, error) {
		return build(manifest, load, report, func(ctx context.Context, endpoint string, files kernelside.Files) (*kernelside.Conn, error) {
			return kernelside.Dial(ctx, endpoint, files, t)
		}, served, t)
	}
}

// Proxy is the factory of the module table: it turns the plugin.yaml that install kept
// of a locked remote plugin into that plugin's value (ADR-044 decision 39). It takes the
// load deadline of the run beside the manifest, as the module table's consumer gives it
// (ADR-041 decision 16, its addition of 2026-12-14). It is Factory with the zero Timings,
// those of a release, and no callback.
func Proxy(manifest []byte, load time.Duration, report func(string)) (kernel.Plugin, error) {
	return Factory(kernelside.Timings{}, nil)(manifest, load, report)
}

// build decodes manifest into the plugin.Manifest of FromManifest with go-yaml, as boot's
// strict reader admitted it before the factory runs (answer G2-Q15), and makes the value
// on the contribution set of the adapter table and of served.
func build(manifest []byte, load time.Duration, report func(string), dial Dial, served []Callback, t kernelside.Timings) (kernel.Plugin, error) {
	var m plugin.Manifest
	if err := yaml.Unmarshal(manifest, &m); err != nil {
		return kernel.Plugin{}, fmt.Errorf("%s: the kept plugin.yaml: %w", ID, err)
	}
	var set plugin.ContributionSet
	table := adapters()
	for _, a := range table {
		set.Registries = append(set.Registries, a.Key)
	}
	for _, k := range served {
		set.Callbacks = append(set.Callbacks, k.Need, k.Want)
		set.Hooks = append(set.Hooks, k.Hooks...)
	}
	return proxy.New(Plugin, manifest, m, set, proxy.Options{Dial: dial, Timings: t, LoadDeadline: load, Report: report,
		Adapters: table, Callbacks: served, Release: release()})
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
// registration.
func adapters() []proxy.Adapter {
	return []proxy.Adapter{
		{Definition: remoteechoers.Definition, Key: echoers.Key, Label: echoers.Label,
			Register: func(c *kernel.Context, name string, call remote.Invoker, effect uint64) error {
				return echoers.Key.Of(c).Register(c, name, remoteechoers.NewEchoer(call, effect))
			}},
		{Definition: remotestampers.Definition, Key: stampers.Key, Label: stampers.Label,
			Register: func(c *kernel.Context, name string, call remote.Invoker, effect uint64) error {
				return stampers.Key.Of(c).Register(c, name, remotestampers.NewStamper(call, effect))
			}},
	}
}
