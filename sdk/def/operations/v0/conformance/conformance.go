// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the operations definition: what the operations
// row and the fake must both do (07-c4-plugin-sdk.md §8.2; ADR-061 decision 18). Its
// cases set up and observe a home only through the methods of operations.Operations
// and their results, Home above all, and read no file of the home; the state a case
// starts from is a Setup, which each subject's Mount makes. The obligations half holds
// a provider to key generate, the forms and refusals of trust add, dist sign and dist
// use on the images of a registry, the profile commands on the launcher's toolbox, the
// outcomes they answer, plugin pack, sign, push, inspect and verify of the pack of the
// suite and their refusals, and plugin install, enable, disable and remove with the
// outcome of their submission and what they refuse, plugin purge, agent render and agent check
// on an agent profile of the toolbox, the index commands and the specs that an index resolves,
// the read-only site inventory and review, row settings and secret destinations, and dist build through the toolbox. The guard half holds it to the write lock and the
// snapshot: a write after an interrupted one restores first, a second writer fails
// after its bound naming the holder, concurrent writers lose nothing; and to what it
// refuses once released, with no side door; at suite revision 8, Start and RenewKernel
// of 0.5 among them, and from suite revision 9 to 18 the cases of remote code of 0.5,
// each as the operations row passes it. Each case has an id, the first word of its
// name. The package imports the standard library, sdk/kernel and definitions only.
package conformance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Setup is the state a case starts from, which Mount makes for its subject.
type Setup struct {
	// LockWait is the bound a second writer waits for the write lock of the home.
	LockWait time.Duration
	// Held, when set, is the command recorded by a holder of the write lock of the
	// home, which holds it for the whole case.
	Held string
	// Interrupted makes the home what a trust add that was killed after its rename
	// left: a home with no trust.yaml before it, a trust.yaml with one signer for
	// left/* after it, and the snapshot of that write.
	Interrupted bool
	// Shipped and Rendered are what the launcher's toolbox answers, the toolbox of the
	// row and the config of the fake: the shipped files by path, and the result of
	// Render for each profile. use sets Shipped of the suite, and Rendered of the suite
	// for each profile that a case's Rendered does not name.
	Shipped  map[string][]byte
	Rendered map[string]launch.Rendered
	// PatchRender applies a case's modeled caller patch to what the toolbox renders.
	PatchRender func(launch.RenderRequest, launch.Rendered) launch.Rendered
	// Site is the inventory that the fake is configured to answer.
	Site func(context.Context, operations.SiteRequest) (operations.Site, error)
	// Settings are the schemas and manifest destinations of the plugins of the settings fixture.
	Settings map[string]SettingPlugin
	// Reviews is what the fake answers of each spec.
	Reviews map[string]operations.Review
	// Images are the images of the registry of the case, by repository: each is tagged
	// dist and carries its distribution manifest as a referrer with no bundle, as the
	// builder leaves it beside the image. use sets Images of the suite.
	Images map[string][]byte
	// Artifact is what the fake packs. use sets the suite's unless a case names one.
	Artifact operations.Inspected

	// Template is what the toolbox's Template answers for the Go template of echoers,
	// by path. use sets the suite's.
	Template map[string][]byte
	// PyTemplate is what the toolbox's Template answers for the Python template of
	// echoers, by path; nil until the template lands with T4 (G4-D51). use sets the
	// suite's.
	PyTemplate map[string][]byte
	// Plugin is what the toolbox finds in the plugin of plugin check or plugin pack:
	// ReadManifest answers its summary, PackSummary unless a case sets one, Suite
	// fails the obligations of echoers in Failed, and the plugin's own tests skip the
	// tests in Skipped; Generate, Vet and Gate find nothing; and Release answers a
	// release whose serves hold the key echoers under echoers, which step 5 reads.
	Plugin Plugin
	// Verdict is what the toolbox's Gate answers at plugin install, and Result the final
	// result with which a process that runs the profile answers a submission to its plugin manager;
	// with no Result no process runs.
	Verdict launch.Verdict
	Result  *wire.Result
	// Process, when set, is how a process that runs the profile answers a submission in
	// place of Result (ADR-062 decision 11): operations.SubmitRefused, an error line
	// before an id; NoFinalResult, the id of each submission and then the end of the
	// connection, with an await of it answered unknown; VerdictUnknown, the id and then
	// nothing within Wait; ReasonNoAnswer, no connection within ConnectWait.
	Process string
	// Purge, when set, is how a process that runs dev answers a plugin purge of a scope
	// (ADR-062 decision 29). With Result or Process alone a process runs too: to a purge,
	// ReasonNoAnswer is no connection within ConnectWait, VerdictUnknown nothing within Wait,
	// and any other is unavailable.
	Purge func(scope string, cleared []string) (*wire.Purged, *wire.Error)
	// Judge is what the agent's binary of the toolbox says against a configuration, "" for one
	// that it accepts.
	Judge func(config string) string
	// Built is what the toolbox's builder answers for dist build. use sets the suite's.
	Built launch.Built
	// Remote are the remote artifacts that the home holds, by plugin id, with the pair of
	// the kernel (suite revision 8).
	Remote map[string]Remote
}

// Remote is a remote artifact of the home of a case, as install of remote code leaves it
// (ADR-047 decision 35): installed into each profile of Profiles, with its row enabled
// in each of Enabled, its unit, its line of the endpoint table and its pin, but for what
// a No field removes; Tampered makes its unit file one byte off what install renders.
type Remote struct {
	Profiles, Enabled         []string
	NoUnit, NoEndpoint, NoPin bool
	Tampered                  bool
}

// Runtime is what the container runtime answers to a subject, the toolbox of the row and
// the config of the fake (suite revision 8): None, that the host has none; Kernel, the
// kernel container of the home, "" for none; Running, the plugin ids whose unit runs;
// Systemd, those whose target is systemd; and that a stop, or the start of a restart,
// fails.
type Runtime struct {
	None                    bool
	Kernel                  string
	Running, Systemd        []string
	StopFails, RestartFails bool
}

// Built is what the builder of the suite builds, and the rows that plugin smoke boots:
// one ACTIVE, one that waits for a key and one FAILED.
var Built = launch.Built{Image: "/site/build/image", Manifest: []byte("distVersion: 1\n"), Aiopsctl: "/site/build/aiopsctl/aiopsctl",
	Rows: []launch.RowWait{{ID: "clock", State: kernel.Active}, {ID: "echo:echo", State: kernel.Pending, WaitsFor: []string{"echoers"}},
		{ID: "echo:broken", State: kernel.Failed}}}

// Pack is the plugin directory of the cases of the artifact, by path: a pack whose
// bundle inserts one row, disabled, with content and a fixture (ADR-047 decision 1).
var Pack = map[string][]byte{
	"plugin.yaml": []byte("manifestVersion: \"1.0\"\nid: acme/connector-x\nversion: 0.1.0\ntitle: Acme connector for X\nlicense: Apache-2.0\n" +
		"publisher: {id: acme}\nstability: experimental\nscope: [process]\nruntimes: []\nrequires: {definitions: {}}\n" +
		"source: https://example.com/src\nsupport: {url: \"https://example.com/help\"}\n" +
		"integrates: [{system: x, versions: \">=1\", tested: [\"1.0\"], credential: read-only}]\n"),
	"bundle.yaml":                 []byte("- insert: [{id: logs, plugin: aiops/echoer, roles: [api], enabled: false, config: {endpoint: 'http://x.example.test'}}]\n"),
	"content/runbooks/restart.md": []byte("# Restart\n"),
	"content/labels.yaml":         []byte("service: x\n"),
	"fixtures/echo.json":          []byte("{}\n"),
}

// PackSummary is the summary of the manifest of Pack.
var PackSummary = launch.ManifestSummary{ID: "acme/connector-x", Version: "0.1.0", Definitions: map[string][]string{}}

// Artifact is what inspect reads of the artifact of Pack, its digest aside.
var Artifact = operations.Inspected{ID: "acme/connector-x", Version: "0.1.0",
	Rows:    []operations.Row{{ID: "logs", Plugin: "aiops/echoer", Config: map[string]any{"endpoint": "http://x.example.test"}}},
	Content: []string{"labels.yaml", "runbooks/restart.md"}}

// Images are the images of the suite, each with its distribution manifest.
var Images = map[string][]byte{"site": []byte("distVersion: 1\n"), "foreign": []byte("distVersion: 2\n"), "unsigned": []byte("distVersion: 3\n")}

// Plugin is what plugin check finds in a Go plugin that contributes to echoers.
type Plugin struct {
	Summary         launch.ManifestSummary
	Failed, Skipped []string
}

// Template is the Go template of echoers of the suite.
var Template = map[string][]byte{"plugin.go": []byte("package echo\n"), "internal/echo/echo.go": []byte("package echo\n")}

// PyTemplate is the Python template of echoers of the suite, whose files are those of the
// template and the example of T4 (ADR-061 decision 51; G4-D26 and G4-D51), as a stand-in
// of the toolbox's: plugin.toml, the package's declarations, its test, the dependency files
// and the build file of the image, by path.
var PyTemplate = map[string][]byte{
	"plugin.toml":                        []byte("manifestVersion = \"1.0\"\nid = \"acme/echo\"\n"),
	"echo/__main__.py":                   []byte("from aiops_sdk import serve\n"),
	"tests/test_echo.py":                 []byte("from aiops_sdk.testing import host\n"),
	"requirements.txt":                   []byte("aiops-sdk==0.0.0\n"),
	"requirements-test.txt":              []byte("aiops-sdk[testing]==0.0.0\n"),
	"constraints.txt":                    []byte("# the run-time pins of the plugin\n"),
	"constraints-test.txt":               []byte("# the pins of its test runner\n"),
	"Containerfile":                      []byte("FROM scratch\n"),
	"NOTICE":                             []byte("aiops-sdk\n"),
	"THIRD_PARTY_LICENSES/expat-COPYING": []byte("MIT\n"),
	"bundle.yaml":                        []byte("- insert: [{id: echo, plugin: acme/echo, enabled: false}]\n"),
}

// Echo is the plugin of the suite: acme/echo, in process, contributing to echoers.
var Echo = launch.ManifestSummary{ID: "acme/echo", Version: "0.1.0", Runtimes: []string{"inproc"},
	Registers: []string{"echoers"}, Definitions: map[string][]string{"echoers": {"0.2"}},
	Manifest: []byte(`{"configSchema":{},"durable":[],"hooks":[],"id":"acme/echo","license":"Apache-2.0","manifestVersion":"1.0","provides":[],"publisher":{"id":"acme"},"registers":[{"key":"echoers","major":0}],"requires":{"definitions":{"echoers":["0.2"]},"pluginApi":"0.4"},"runtimes":["inproc"],"scope":["process"],"stability":"experimental","title":"Acme echoer","uses":[],"version":"0.1.0"}`)}

// EchoRemote is the remote plugin of the suite, acme/echo-remote, which contributes to
// echoers as remote code (suite revision 8); RemoteRow is its row once installed, and
// RemotePlugin its plugin directory, by path.
var EchoRemote = launch.ManifestSummary{ID: "acme/echo-remote", Version: "0.1.0", Runtimes: []string{"remote"},
	Registers: []string{"echoers"}, Definitions: map[string][]string{"echoers": {"0.2"}}, Entrypoint: "./echo-remote"}

const RemoteRow = "echo-remote:echo"

var RemotePlugin = map[string][]byte{
	"plugin.yaml": []byte("manifestVersion: \"1.0\"\nid: acme/echo-remote\nversion: 0.1.0\ntitle: Acme remote echoer\nlicense: Apache-2.0\n" +
		"publisher: {id: acme}\nstability: experimental\nscope: [process]\nruntimes: [remote]\nentrypoint: ./echo-remote\n" +
		"requires: {definitions: {echoers: [\"0.2\"]}}\n"),
	"bundle.yaml":   []byte("- insert: [{id: echo, plugin: acme/echo-remote, enabled: false}]\n"),
	"Containerfile": []byte("FROM scratch\nCOPY echo-remote /echo-remote\nWORKDIR /\n"),
}

// Shipped are the shipped profiles of the suite, cli, dev and ops, which renders no row.
var Shipped = map[string][]byte{"profiles/cli/profile.yaml": []byte("bundles: [aiops-core, aiops-cli]\n"),
	"profiles/dev/profile.yaml": []byte("bundles: [aiops-core]\n"), "profiles/ops/profile.yaml": []byte("bundles: [aiops-core]\n")}

// Rendered is what the toolbox of the suite renders: cli with one departure from the
// release bindings and one dump, and dev with a required row, the one provider of a
// bound key, the row of the pack, from suite revision 8 the row of the remote plugin,
// and a warning, which refuses nothing.
var Rendered = map[string]launch.Rendered{"cli": {Departures: []string{"the site adds consumers of appExit: acme/x"},
	Dumps: map[string]string{"--dump": "the dump of cli\n"}, Distribution: "sha256:ab"},
	"dev": {Composition: launch.Composition{Rows: []launch.Row{{ID: "loader", Plugin: "aiops/loader", Required: true},
		{ID: "store", Plugin: "acme/store"}, {ID: Row, Plugin: "aiops/echoer", Origin: "acme/connector-x"},
		{ID: RemoteRow, Plugin: EchoRemote.ID, Origin: EchoRemote.ID}}},
		Keys:        []launch.KeyProviders{{Name: "toy.policy", Provider: "bound", Consumer: "open", Rows: []string{"store"}}},
		Diagnostics: []launch.Diagnostic{{Check: "compose", File: "profiles/dev/aiops.patch.yml", Line: 1, Text: "a departure of no effect", Warning: true}}}}

// Row is the row of the pack once installed, under the group of its name.
const Row = "connector-x:logs"

// Passed is a final result that shows plugin enable of Row.
var Passed = &wire.Result{ID: 7, Source: "aiopsctl plugin enable", Status: reload.Passed, Generation: 2, Digest: "ab",
	Report: wire.Report{Pass: true, Rows: []wire.Row{{ID: Row, Outcome: "pass", State: "ACTIVE"}}}}

// Subject is a mounted provider of operations.Key.
type Subject struct {
	Root     *kernel.Root
	Provider *kernel.Fiber // ACTIVE; the suite releases the provider by disposing it
	Home     string        // the home of the case, absolute; it exists only where Setup asks for a state
	Dir      string        // an existing directory outside the home, for key files
	Registry string        // the host of a registry that holds the images of Setup
	// Runtime sets what the container runtime answers from then on: the zero Runtime,
	// with no kernel container and no unit running, until a case sets one. Units returns
	// the actions of the toolbox's Unit so far, in order, each "<action> <plugin id>"
	// (suite revision 8).
	Runtime func(Runtime)
	Units   func() []string
	// Serve serves the index document at the path document, and the signature beside it, as they
	// are at each request, under a URL of the name, which it returns: the same for each document
	// served under that name, and one that index add takes (added at 0.8).
	Serve func(name, document string) string
	// Attestation returns the digest of the bundle that holds the conformance attestation of the
	// artifact at spec, as plugin sign wrote it, which the entry of an index states (added at 0.8).
	Attestation func(spec string) string
	// HomeFiles, where the subject holds files, records an opaque observation of them
	// so a read can be checked for writes not visible through Home.
	HomeFiles func() string
}

// Mount mounts a provider of operations.Key on a root of its own, its home in the
// state of s.
type Mount func(t *testing.T, s Setup) Subject

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "operations", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "operations.O1 key generate writes a pair once, with the password of the environment", func(t *testing.T) {
			u := use(t, mount, Setup{})
			prefix := filepath.Join(u.s.Dir, "author")
			w, err := u.ops.GenerateKey(t.Context(), operations.KeyRequest{Caller: u.caller(), Prefix: prefix})
			if err != nil || !slices.Equal(w.Paths, []string{prefix + ".key", prefix + ".pub"}) {
				t.Fatalf("GenerateKey = %v, %v; want %s.key and %s.pub", w, err, prefix, prefix)
			}
			if _, err := u.ops.GenerateKey(t.Context(), operations.KeyRequest{Caller: u.caller(), Prefix: prefix}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("a second pair on one prefix: %v, want ErrRefused", err)
			}
			_, err = u.ops.GenerateKey(t.Context(), operations.KeyRequest{Caller: operations.Caller{}, Prefix: prefix + "2"})
			if !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), operations.KeyPasswordVar) {
				t.Errorf("no password in the environment: %v, want ErrUsage naming %s", err, operations.KeyPasswordVar)
			}
			if _, err := u.ops.GenerateKey(t.Context(), operations.KeyRequest{Caller: u.caller(), Prefix: "relative"}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a relative prefix: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O71 key show prints the fingerprint of a public or private key, the key id of trust", func(t *testing.T) {
			u := use(t, mount, Setup{})
			pub := u.key("a")
			u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
			id := u.home().Signers[0].KeyID
			if len(id) != 44 {
				t.Fatalf("the signer key id is %q", id)
			}
			q := operations.KeyShowRequest{Key: pub}
			if k, err := u.ops.ShowKey(t.Context(), q); err != nil || k.Fingerprint != id {
				t.Errorf("ShowKey of the public key = %+v, %v; want fingerprint %s without a password", k, err, id)
			}
			q = operations.KeyShowRequest{Caller: u.caller(), Key: private(pub)}
			if k, err := u.ops.ShowKey(t.Context(), q); err != nil || k.Fingerprint != id {
				t.Errorf("ShowKey of the private key = %+v, %v; want fingerprint %s with the password", k, err, id)
			}
			q = operations.KeyShowRequest{Key: private(pub)}
			if _, err := u.ops.ShowKey(t.Context(), q); !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), operations.KeyPasswordVar) {
				t.Errorf("ShowKey of a private key with no password: %v; want ErrUsage naming %s", err, operations.KeyPasswordVar)
			}
			bad := operations.Caller{Env: env(map[string]string{operations.KeyPasswordVar: "wrong"})}
			if _, err := u.ops.ShowKey(t.Context(), operations.KeyShowRequest{Caller: bad, Key: private(pub)}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("ShowKey with another password: %v; want ErrRefused", err)
			}
			badFile := filepath.Join(u.s.Dir, "none.pub")
			if err := os.WriteFile(badFile, []byte("not a key"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := u.ops.ShowKey(t.Context(), operations.KeyShowRequest{Key: badFile}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("ShowKey of a file that is no key: %v; want ErrRefused", err)
			}
			if _, err := u.ops.ShowKey(t.Context(), operations.KeyShowRequest{Key: filepath.Join(u.s.Dir, "missing.pub")}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("ShowKey of a missing file: %v; want ErrRefused", err)
			}
		})

		rec.Run(t, "operations.O72 site reads installed rows, caller patches and trust without exposing config values or writing", func(t *testing.T) {
			site(t, mount)
		})
		rec.Run(t, "operations.O73 review shows a trusted pack without config values and hides an unsigned publisher", func(t *testing.T) {
			review(t, mount)
		})
		rec.Run(t, "operations.O74 install pins the reviewed digest and reports each stage through a pass or a rollback", func(t *testing.T) {
			stagedInstall(t, mount)
		})
		rec.Run(t, "operations.O75 a person can switch two rows of a pack in one generation, with the limits of that caller", func(t *testing.T) {
			switchTogether(t, mount)
		})
		rec.Run(t, "operations.O76 settings hide a marked literal and keep unset schema fields visible", func(t *testing.T) {
			readSettings(t, mount)
		})
		rec.Run(t, "operations.O77 configure sets, replaces and unsets, and refuses the second writer", func(t *testing.T) {
			writeSettings(t, mount)
		})
		rec.Run(t, "operations.O78 settings refuse env and file references and a marked field that is not a secret reference", func(t *testing.T) {
			refuseSettings(t, mount)
		})
		rec.Run(t, "operations.O79 settings respect field layers and the rows that take two people", func(t *testing.T) {
			guardSettings(t, mount)
		})
		rec.Run(t, "operations.O80 settings keep and restore profile departures, and forget the keep", func(t *testing.T) {
			backSettings(t, mount)
		})
		rec.Run(t, "operations.O81 wants names rows and addresses and changes its digest when an address changes", func(t *testing.T) {
			wantSecrets(t, mount)
		})

		rec.Run(t, "operations.O2 trust add appends a signer with sorted sets", func(t *testing.T) {
			u := use(t, mount, Setup{})
			a, b := u.key("a"), u.key("b")
			ch := u.trust(operations.TrustRequest{KeyFile: a, IDs: []string{"acme/x", "acme/*", "acme/x"}, Runtimes: []string{"remote", "inproc"}, Signed: []string{"identities"}})
			if ch.Outcome != operations.NotRunning || !slices.Contains(ch.Written, filepath.Join(u.s.Home, "trust.yaml")) {
				t.Errorf("trust add = %+v; want trust.yaml written and the outcome not-running", ch)
			}
			u.trust(operations.TrustRequest{KeyFile: b, IDs: []string{"beta/*"}})
			h := u.home()
			if len(h.Signers) != 2 || len(h.Signers[0].KeyID) != 44 || h.Signers[0].KeyID == h.Signers[1].KeyID {
				t.Fatalf("signers %+v; want two, each with its key id", h.Signers)
			}
			want := []operations.Signer{{KeyID: h.Signers[0].KeyID, IDs: []string{"acme/*", "acme/x"}, Runtimes: []string{"inproc", "remote"}, Signed: []string{"identities"}},
				{KeyID: h.Signers[1].KeyID, IDs: []string{"beta/*"}}}
			if !reflect.DeepEqual(norm(h.Signers), norm(want)) || !slices.Equal(h.Distributions, []string{operations.Release}) {
				t.Errorf("home %+v; want signers %+v and the default root alone", h, want)
			}
		})

		rec.Run(t, "operations.O3 trust add of a distribution keeps the default root", func(t *testing.T) {
			u := use(t, mount, Setup{})
			a, b := u.key("a"), u.key("b")
			u.trust(operations.TrustRequest{KeyFile: a, Distribution: true})
			u.trust(operations.TrustRequest{KeyFile: b, Distribution: true})
			u.trust(operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}})
			h := u.home()
			if len(h.Distributions) != 3 || h.Distributions[0] != operations.Release || h.Distributions[1] != h.Signers[0].KeyID || h.Distributions[2] == h.Distributions[1] {
				t.Fatalf("distributions %v with signer %+v; want release, then the key of a, then that of b", h.Distributions, h.Signers)
			}
			u.refused(operations.TrustRequest{KeyFile: a, Distribution: true}, "a distribution key listed twice")
		})

		rec.Run(t, "operations.O4 each refused form of trust add writes nothing", func(t *testing.T) {
			u := use(t, mount, Setup{})
			a := u.key("a")
			u.trust(operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}})
			for _, c := range []struct {
				why string
				r   operations.TrustRequest
			}{
				{"a bare wildcard", operations.TrustRequest{KeyFile: a, IDs: []string{"*"}}},
				{"a wildcard inside a name", operations.TrustRequest{KeyFile: a, IDs: []string{"acme/ech*"}}},
				{"an owner alone", operations.TrustRequest{KeyFile: a, IDs: []string{"acme"}}},
				{"an id that is not kebab-case", operations.TrustRequest{KeyFile: a, IDs: []string{"Acme/x"}}},
				{"the owner aiops", operations.TrustRequest{KeyFile: a, IDs: []string{"aiops/x"}}},
				{"the owner contrib", operations.TrustRequest{KeyFile: a, IDs: []string{"contrib/*"}}},
				{"the runtime wasm", operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}, Runtimes: []string{"wasm"}}},
				{"an unknown runtime", operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}, Runtimes: []string{"jvm"}}},
				{"a signed entry that is no key or hook", operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}, Signed: []string{"no such key!"}}},
				{"neither ids nor a distribution", operations.TrustRequest{KeyFile: a}},
				{"ids and a distribution", operations.TrustRequest{KeyFile: a, IDs: []string{"acme/*"}, Distribution: true}},
				{"runtimes on a distribution", operations.TrustRequest{KeyFile: a, Runtimes: []string{"inproc"}, Distribution: true}},
				{"a private key file", operations.TrustRequest{KeyFile: strings.TrimSuffix(a, ".pub") + ".key", IDs: []string{"acme/*"}}},
				{"a key file that does not exist", operations.TrustRequest{KeyFile: filepath.Join(u.s.Dir, "none.pub"), IDs: []string{"acme/*"}}},
			} {
				u.refused(c.r, c.why)
			}
		})

		rec.Run(t, "operations.O5 no home is a usage error, and a missing home reads empty", func(t *testing.T) {
			u := use(t, mount, Setup{})
			if h := u.home(); len(h.Signers) != 0 || !slices.Equal(h.Distributions, []string{operations.Release}) || len(h.Records) != 0 ||
				h.Current != "" || h.Snapshot {
				t.Errorf("a home that does not exist reads %+v; want it empty, with the default root", h)
			}
			a := u.key("a")
			calls := map[string]error{}
			_, calls["Home"] = u.ops.Home(t.Context(), operations.HomeRequest{Caller: u.caller()})
			_, calls["AddTrust"] = u.ops.AddTrust(t.Context(), operations.TrustRequest{Caller: u.caller(), KeyFile: a, IDs: []string{"acme/*"}})
			_, calls["UseDist"] = u.ops.UseDist(t.Context(), operations.UseRequest{Caller: u.caller(), Image: u.image("site")})
			_, calls["InitProfile"] = u.ops.InitProfile(t.Context(), operations.ProfileRequest{Caller: u.caller(), Profile: "cli"})
			_, calls["SanitizeProfile"] = u.ops.SanitizeProfile(t.Context(), operations.ProfileRequest{Caller: u.caller()})
			for name, err := range calls {
				if !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), operations.HomeVar) {
					t.Errorf("%s with no home: %v, want ErrUsage naming %s", name, err, operations.HomeVar)
				}
			}
		})

		rec.Run(t, "operations.O6 dist sign and dist use record a distribution and its image", func(t *testing.T) {
			u := use(t, mount, Setup{})
			pub := u.key("site")
			u.trust(operations.TrustRequest{KeyFile: pub, Distribution: true})
			img := u.image("site")
			w, err := u.ops.SignDist(t.Context(), operations.SignDistRequest{Caller: u.caller(), Image: img, Key: private(pub)})
			if err != nil || len(w.Paths) == 0 || slices.ContainsFunc(w.Paths, func(p string) bool { return !strings.HasPrefix(p, u.s.Registry+"/site@sha256:") }) {
				t.Fatalf("SignDist = %v, %v; want the referrers it pushed, by digest", w, err)
			}
			ch, err := u.ops.UseDist(t.Context(), operations.UseRequest{Caller: u.caller(), Home: u.s.Home, Image: img})
			if err != nil || ch.Outcome != operations.RestartRequired || ch.Reason != operations.ReasonImage {
				t.Fatalf("UseDist = %+v, %v; want restart-required for the reason image", ch, err)
			}
			sum := sha256.Sum256(Images["site"])
			d := "sha256:" + hex.EncodeToString(sum[:])
			h := u.home()
			want := []operations.Record{{Digest: d, Kind: "distribution", Signer: h.Distributions[1]}}
			if !reflect.DeepEqual(h.Records, want) || h.Current != d || !strings.HasPrefix(h.Image, u.s.Registry+"/site@sha256:") {
				t.Errorf("records %+v, current %q and image %q; want %+v, %s and the image by digest", h.Records, h.Current, h.Image, want, d)
			}
		})

		rec.Run(t, "operations.O7 dist use refuses what no trusted key verifies, and writes nothing", func(t *testing.T) {
			u := use(t, mount, Setup{})
			site, other := u.key("site"), u.key("other")
			u.trust(operations.TrustRequest{KeyFile: site, Distribution: true})
			before := u.home()
			u.signed("foreign", other)
			for why, img := range map[string]string{"an unsigned image": u.image("unsigned"), "an image signed by an untrusted key": u.image("foreign"),
				"an image the registry does not hold": u.s.Registry + "/none:dist"} {
				if _, err := u.ops.UseDist(t.Context(), operations.UseRequest{Caller: u.caller(), Home: u.s.Home, Image: img}); !errors.Is(err, operations.ErrRefused) {
					t.Errorf("%s: %v, want ErrRefused", why, err)
				}
			}
			if after := u.home(); !reflect.DeepEqual(after, before) {
				t.Errorf("a refused dist use changed the home: %+v, was %+v", after, before)
			}
			img := u.image("site")
			wrong := operations.Caller{Env: env(map[string]string{operations.KeyPasswordVar: "not the password"})}
			if _, err := u.ops.SignDist(t.Context(), operations.SignDistRequest{Caller: wrong, Image: img, Key: private(site)}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("dist sign with a wrong password: %v, want ErrRefused", err)
			}
			if _, err := u.ops.SignDist(t.Context(), operations.SignDistRequest{Image: img, Key: private(site)}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("dist sign with no password in the environment: %v, want ErrUsage", err)
			}
			if _, err := u.ops.SignDist(t.Context(), operations.SignDistRequest{Caller: u.caller(), Image: u.s.Registry + "/none:dist", Key: private(site)}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("dist sign of an image the registry does not hold: %v, want ErrRefused", err)
			}
		})

		rec.Run(t, "operations.O8 profile init copies a shipped profile once", func(t *testing.T) {
			u := use(t, mount, Setup{})
			ch := u.profile(u.ops.InitProfile, "cli")
			p := filepath.Join(u.s.Home, "profiles", "cli", "profile.yaml")
			if !slices.Equal(ch.Written, []string{p}) || ch.Outcome != operations.NotRunning || !hasNote(ch, "copied") {
				t.Errorf("profile init cli = %+v; want %s written, a note that says so, and not-running", ch, p)
			}
			if h := u.home(); !slices.Equal(h.Profiles, []string{"cli"}) {
				t.Errorf("profiles %v; want cli", h.Profiles)
			}
			if ch := u.profile(u.ops.InitProfile, "cli"); len(ch.Written) != 0 || ch.Outcome != "" || !hasNote(ch, "kept") {
				t.Errorf("a second profile init cli = %+v; want nothing written or submitted and a note that the profile is kept", ch)
			}
			before := u.home()
			for p, want := range map[string]error{"nope": operations.ErrRefused, "": operations.ErrUsage, "..": operations.ErrUsage, "a/b": operations.ErrUsage} {
				if _, err := u.ops.InitProfile(t.Context(), operations.ProfileRequest{Caller: u.caller(), Home: u.s.Home, Profile: p}); !errors.Is(err, want) {
					t.Errorf("profile init %q: %v, want %v", p, err, want)
				}
			}
			if after := u.home(); !reflect.DeepEqual(after, before) {
				t.Errorf("a refused profile init changed the home: %+v, was %+v", after, before)
			}
		})

		rec.Run(t, "operations.O9 render and verify answer what the toolbox renders", func(t *testing.T) {
			u := use(t, mount, Setup{})
			q := launch.RenderRequest{Home: u.s.Home, Profile: "cli", Dumps: []string{"--dump"}}
			r, err := u.ops.Render(t.Context(), operations.RenderRequest{Caller: u.caller(), RenderRequest: q})
			if err != nil || !reflect.DeepEqual(r, Rendered["cli"]) {
				t.Errorf("Render = %+v, %v; want %+v", r, err, Rendered["cli"])
			}
			q.Home = ""
			if _, err := u.ops.Render(t.Context(), operations.RenderRequest{Caller: u.caller(), RenderRequest: q}); err != nil {
				t.Errorf("Render with no home, which composes the shipped profiles alone: %v", err)
			}
			v, err := u.ops.VerifyProfile(t.Context(), operations.RenderRequest{Caller: u.caller(), RenderRequest: launch.RenderRequest{Home: u.s.Home}})
			if err != nil || !slices.Equal(v.Departures, Rendered["cli"].Departures) {
				t.Errorf("VerifyProfile = %+v, %v; want the departures of cli", v, err)
			}
			q.Home = "relative"
			if _, err := u.ops.Render(t.Context(), operations.RenderRequest{Caller: u.caller(), RenderRequest: q}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("Render of a relative home: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O10 profile sanitize of a profile that composes changes nothing", func(t *testing.T) {
			u := use(t, mount, Setup{})
			u.profile(u.ops.InitProfile, "cli")
			before := u.home()
			if ch := u.profile(u.ops.SanitizeProfile, ""); len(ch.Written) != 0 || ch.Outcome != "" || len(ch.Notes) == 0 {
				t.Errorf("profile sanitize = %+v; want nothing written or submitted, and a note that says so", ch)
			}
			if after := u.home(); !reflect.DeepEqual(after, before) {
				t.Errorf("profile sanitize changed the home: %+v, was %+v", after, before)
			}
		})

		rec.Run(t, "operations.O11 pack, sign and push an artifact that inspect and verify read", func(t *testing.T) {
			u := use(t, mount, Setup{})
			dir := u.plugin()
			out := filepath.Join(dir, "artifact")
			if w, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil || !slices.Equal(w.Paths, []string{out}) {
				t.Fatalf("Pack = %v, %v; want the layout %s", w, err, out)
			}
			in := u.inspect(out)
			pub := u.key("author")
			u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
			if _, err := u.verify(out); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("verify of an unsigned artifact: %v, want ErrRefused", err)
			}
			if w, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: private(pub)}); err != nil || !slices.Equal(w.Paths, []string{out}) {
				t.Fatalf("Sign = %v, %v; want the layout %s", w, err, out)
			}
			u.verified(out, in.Digest)
			repo := u.s.Registry + "/connector-x"
			p, err := u.ops.Push(t.Context(), operations.PushRequest{Caller: u.caller(), Out: out, Registry: repo})
			if err != nil || p.Spec != "oci://"+repo+"@"+in.Digest {
				t.Fatalf("Push = %+v, %v; want the spec by the digest %s", p, err, in.Digest)
			}
			for _, spec := range []string{p.Spec, "oci://" + repo + ":0.1.0"} {
				if got := u.inspect(spec); !reflect.DeepEqual(got, in) {
					t.Errorf("inspect %s = %+v; want %+v, as of the layout", spec, got, in)
				}
				u.verified(spec, in.Digest)
			}
		})

		rec.Run(t, "operations.O12 pack, sign, inspect and verify refuse", func(t *testing.T) {
			u := use(t, mount, Setup{})
			dir := u.plugin()
			out := filepath.Join(dir, "artifact")
			if _, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil {
				t.Fatal(err)
			}
			if _, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("pack into a layout that is not empty: %v, want ErrRefused", err)
			}
			if _, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: "relative"}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("pack into a relative layout: %v, want ErrUsage", err)
			}
			if err := os.Remove(filepath.Join(dir, "bundle.yaml")); err != nil {
				t.Fatal(err)
			}
			if _, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: filepath.Join(dir, "other")}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("pack of a directory with no bundle.yaml: %v, want ErrRefused", err)
			}
			if _, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: filepath.Join(dir, "none")}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("inspect of a layout that does not exist: %v, want ErrRefused", err)
			}
			author, other := u.key("author"), u.key("other")
			wrong := operations.Caller{Env: env(map[string]string{operations.KeyPasswordVar: "not the password"})}
			if _, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: wrong, Out: out, Key: private(author)}); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("sign with a wrong password: %v, want ErrRefused", err)
			}
			u.trust(operations.TrustRequest{KeyFile: author, IDs: []string{"acme/*"}})
			u.trust(operations.TrustRequest{KeyFile: other, IDs: []string{"beta/*"}})
			if _, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: private(other)}); err != nil {
				t.Fatal(err)
			}
			if _, err := u.verify(out); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("verify of an artifact signed by a key trust.yaml lists for other ids: %v, want ErrRefused", err)
			}
		})

		rec.Run(t, "operations.O13 plugin new writes the template into a new directory, once", func(t *testing.T) {
			u := use(t, mount, Setup{})
			dir := filepath.Join(u.s.Dir, "echo")
			q := operations.NewRequest{Caller: u.caller(), Registry: "echoers", ID: "acme/echo", Lang: "go", Dir: dir}
			w, err := u.ops.New(t.Context(), q)
			want := []string{filepath.Join(dir, "internal/echo/echo.go"), filepath.Join(dir, "plugin.go")}
			if err != nil || !slices.Equal(w.Paths, want) {
				t.Fatalf("New = %v, %v; want %v", w.Paths, err, want)
			}
			if _, err := u.ops.New(t.Context(), q); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("plugin new into a directory that holds a plugin: %v, want ErrRefused", err)
			}
			for why, r := range map[string]operations.NewRequest{
				"a registry with no template": {Registry: "tools", ID: "acme/x", Lang: "go", Dir: filepath.Join(u.s.Dir, "x")},
				"a language with no template": {Registry: "echoers", ID: "acme/y", Lang: "rust", Dir: filepath.Join(u.s.Dir, "y")},
			} {
				r.Caller = u.caller()
				if w, err := u.ops.New(t.Context(), r); !errors.Is(err, operations.ErrRefused) || len(w.Paths) != 0 {
					t.Errorf("%s: %v, %v; want ErrRefused and nothing written", why, w, err)
				}
			}
			if _, err := u.ops.New(t.Context(), operations.NewRequest{Caller: u.caller(), Registry: "echoers", ID: "acme/z", Lang: "go", Dir: "z"}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a relative directory: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O14 plugin check reports eight steps and the attestation it would sign", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: Echo, Skipped: []string{"TestTwoTenants"}}})
			r := u.check()
			want := []string{operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass,
				operations.StepPass, operations.StepNotApplicable, operations.StepPass, operations.StepNotApplicable}
			if got := outcomes(r); !slices.Equal(got, want) || !r.Passed() {
				t.Fatalf("steps %v, want %v", got, want)
			}
			var st struct {
				Type    string `json:"_type"`
				Subject []struct{ Name string }
				Pred    struct {
					Definitions map[string]struct {
						Version string
						Suite   int
						Halves  []string
					}
					NotRun   []string
					Runtimes []string
				} `json:"predicate"`
			}
			if err := json.Unmarshal(r.Attestation, &st); err != nil {
				t.Fatalf("the attestation %s: %v", r.Attestation, err)
			}
			echo := st.Pred.Definitions["echoers"]
			if st.Type != "https://in-toto.io/Statement/v1" || len(st.Subject) != 1 || st.Subject[0].Name != "acme/echo@0.1.0" ||
				echo.Version != "0.2" || echo.Suite != 1 || !slices.Equal(echo.Halves, []string{"obligations"}) ||
				!slices.Equal(st.Pred.NotRun, []string{"TestTwoTenants"}) || !slices.Equal(st.Pred.Runtimes, []string{"inproc"}) {
				t.Errorf("the attestation %s; want acme/echo@0.1.0 with echoers 0.2, suite 1, the obligations, TestTwoTenants not run and the runtimes inproc", r.Attestation)
			}
		})

		rec.Run(t, "operations.O15 a failed step stops plugin check with one line per obligation", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: Echo, Failed: []string{"echoers/reply", "echoers/stable"}}})
			r := u.check()
			want := []string{operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass,
				operations.StepFail, operations.StepSkipped, operations.StepSkipped, operations.StepSkipped}
			if got := outcomes(r); !slices.Equal(got, want) || r.Passed() || r.Attestation != nil {
				t.Fatalf("steps %v and attestation %s; want %v and none", got, r.Attestation, want)
			}
			var ids []string
			for _, d := range r.Steps[4].Diagnostics {
				ids = append(ids, d.Check)
			}
			if !slices.Equal(ids, []string{"echoers/reply", "echoers/stable"}) {
				t.Errorf("step 5 says %+v; want one line per failed obligation, by its id", r.Steps[4].Diagnostics)
			}
			if _, err := u.ops.Check(t.Context(), operations.CheckRequest{Caller: u.caller(), Dir: "plugin"}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a relative directory: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O16 plugin install keeps the artifact, locks a pack and submits", func(t *testing.T) {
			u := use(t, mount, Setup{})
			spec := u.signedPack()
			in := u.inspect(spec)
			q := operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: spec}
			ch, err := u.ops.Install(t.Context(), q)
			if err != nil || ch.Outcome != operations.NotRunning || !hasNote(ch, "copied") {
				t.Fatalf("Install = %+v, %v; want not-running, with the shipped dev copied first", ch, err)
			}
			h := u.homeOf("dev")
			lock := slices.IndexFunc(h.Locked, func(l operations.Locked) bool { return l.ID == in.ID && l.Digest == in.Digest })
			if !slices.Equal(h.Bundles, []string{"aiops-core", in.ID}) || len(h.Locked) != 1 || lock < 0 ||
				!slices.ContainsFunc(h.Records, func(r operations.Record) bool { return r.Digest == in.Digest && r.ID == in.ID }) {
				t.Errorf("after install: %+v; want the bundle last, one lock entry and the record of %s", h, in.Digest)
			}
			if _, err := u.ops.Install(t.Context(), q); !errors.Is(err, operations.ErrRefused) || !reflect.DeepEqual(u.homeOf("dev"), h) {
				t.Errorf("a second install of %s: %v; want ErrRefused and nothing written", in.ID, err)
			}
		})

		rec.Run(t, "operations.O17 plugin install writes nothing on a denial, rebuild-required or a pack into cli", func(t *testing.T) {
			deny := launch.Verdict{Clauses: []launch.Clause{{Check: 2, Outcome: launch.OutcomeDeny, Reason: "requires echoers 0.3"}}}
			for why, c := range map[string]struct {
				s       Setup
				profile string
				want    error
			}{
				"a denial":         {Setup{Verdict: deny}, "dev", operations.ErrRefused},
				"rebuild-required": {Setup{Verdict: launch.Verdict{RebuildRequired: true}}, "dev", operations.ErrRebuildRequired},
				"a pack into cli":  {Setup{}, "cli", operations.ErrRefused},
			} {
				u := use(t, mount, c.s)
				spec := u.signedPack()
				before := u.homeOf(c.profile)
				ch, err := u.ops.Install(t.Context(), operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: c.profile, Spec: spec})
				if !errors.Is(err, c.want) || !reflect.DeepEqual(u.homeOf(c.profile), before) || why == "a denial" && len(ch.Verdict.Clauses) != 1 {
					t.Errorf("%s: %+v, %v; want %v, the verdict, and nothing written", why, ch, err, c.want)
				}
				// The lines a site adds to the plugins of its dist.yaml (08:397, :401).
				if l := ch.DistLines; why == "rebuild-required" && (len(l) != 2 || l[0] != "plugins:" || !strings.HasPrefix(l[1], "  - {module: ") || !strings.Contains(l[1], ", sum: ")) {
					t.Errorf("rebuild-required: the dist.yaml lines %q; want plugins: and one {module, version, sum} of its module", l)
				}
			}
		})

		rec.Run(t, "operations.O18 plugin enable and disable write a departure from the bundle layers and submit, and disable refuses what the manager cannot", func(t *testing.T) {
			u := use(t, mount, Setup{Result: Passed})
			ch, err := u.ops.Enable(t.Context(), u.row(Row))
			if err != nil || ch.Result == nil || ch.Result.Status != reload.Passed || ch.Result.Generation != 2 || !u.homeOf("dev").Enabled[Row] {
				t.Fatalf("Enable = %+v, %v; want the passed result and the departure", ch, err)
			}
			for _, row := range []string{"loader", "store"} { // a required row; the one provider of a bound key
				before := u.homeOf("dev")
				if _, err := u.ops.Disable(t.Context(), u.row(row)); !errors.Is(err, operations.ErrRefused) || !reflect.DeepEqual(u.homeOf("dev"), before) {
					t.Errorf("disable %s: %v; want ErrRefused and nothing written", row, err)
				}
			}
			// The bundle layers leave the row disabled, so disable drops the departure, and
			// writes none of its own (08:375). The result still holds the row ACTIVE: a
			// pass that does not show the change keeps the files and fails.
			ch, err = u.ops.Disable(t.Context(), u.row(Row))
			if _, ok := u.homeOf("dev").Enabled[Row]; !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || ok {
				t.Errorf("disable with the row still ACTIVE: %+v, %v; want ErrSubmission with the departure dropped", ch, err)
			}
			// A second one has nothing to write, and the process is given the layers all the same.
			if ch, err = u.ops.Disable(t.Context(), u.row(Row)); !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || len(ch.Written) != 0 {
				t.Errorf("a disable with nothing to write: %+v, %v; want the result of a submission", ch, err)
			}
		})

		rec.Run(t, "operations.O19 a result that does not pass restores the files, and plugin remove detaches", func(t *testing.T) {
			u := use(t, mount, Setup{Result: &wire.Result{ID: 8, Status: reload.RolledBack, Generation: 3}})
			before := u.home()
			if ch, err := u.ops.Enable(t.Context(), u.row(Row)); !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || !reflect.DeepEqual(u.home(), before) {
				t.Errorf("enable rolled back: %+v, %v; want ErrSubmission and the home restored", ch, err)
			}
			u = use(t, mount, Setup{})
			if err := u.install(u.signedPack(), "dev"); err != nil {
				t.Fatal(err)
			}
			q := operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: "acme/connector-x"}
			if ch, err := u.ops.Remove(t.Context(), q); err != nil || ch.Outcome != operations.NotRunning {
				t.Errorf("Remove = %+v, %v; want not-running", ch, err)
			}
			if h := u.homeOf("dev"); !slices.Equal(h.Bundles, []string{"aiops-core"}) || len(h.Locked) != 0 {
				t.Errorf("after remove: %+v; want the bundle and the lock entry gone", h)
			}
			if _, err := u.ops.Remove(t.Context(), q); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("remove of what is not installed: %v, want ErrRefused", err)
			}
		})
		rec.Run(t, "operations.O20 dist build answers what the toolbox builds and refuses a relative path", func(t *testing.T) {
			u := use(t, mount, Setup{})
			q := operations.BuildRequest{Caller: u.caller(), BuildRequest: launch.BuildRequest{DistYAML: filepath.Join(u.s.Dir, "dist.yaml"),
				ModCache: filepath.Join(u.s.Dir, "modcache"), Builder: "local"}}
			if got, err := u.ops.Build(t.Context(), q); err != nil || !reflect.DeepEqual(got, Built) {
				t.Errorf("Build = %+v, %v; want %+v", got, err, Built)
			}
			q.DistYAML = "dist.yaml"
			if _, err := u.ops.Build(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a relative dist.yaml: %v, want ErrUsage", err)
			}
			if h := u.home(); h.Current != "" || len(h.Records) != 0 {
				t.Errorf("dist build wrote the home: %+v", h)
			}
		})
		rec.Run(t, "operations.O21 plugin remove takes an installed artifact only, and drops the enabled departures of its rows", func(t *testing.T) {
			u := use(t, mount, Setup{})
			if err := u.install(u.signedPack(), "dev"); err != nil {
				t.Fatal(err)
			}
			if _, err := u.ops.Enable(t.Context(), u.row(Row)); err != nil {
				t.Fatal(err)
			}
			before := u.homeOf("dev")
			if err := u.remove("dev", "aiops-core"); !errors.Is(err, operations.ErrRefused) || !reflect.DeepEqual(u.homeOf("dev"), before) {
				t.Errorf("remove of aiops-core, a bundle that is no installed artifact: %v; want ErrRefused and nothing written", err)
			}
			if err := u.remove("dev", "acme/connector-x"); err != nil {
				t.Fatal(err)
			}
			if en, ok := u.homeOf("dev").Enabled[Row]; ok {
				t.Errorf("after remove the departure {id: %s, enabled: %v} stays; want it dropped, so a later install leaves the row disabled", Row, en)
			}
		})
		rec.Run(t, "operations.O22 a site holds one digest of a plugin id", func(t *testing.T) {
			u := use(t, mount, Setup{})
			v1 := u.signedPack()
			if err := os.WriteFile(filepath.Join(filepath.Dir(v1), "content", "labels.yaml"), []byte("service: y\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			v2 := filepath.Join(u.s.Dir, "v2")
			u.packed(filepath.Dir(v1), v2, filepath.Join(u.s.Dir, "author.key"))
			d1, d2 := u.inspect(v1).Digest, u.inspect(v2).Digest
			if err := u.install(v1, "dev"); err != nil || d1 == d2 {
				t.Fatalf("install of %s: %v; and %s, want another digest for other content", d1, err, d2)
			}
			before := u.home()
			if err := u.install(v2, "ops"); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), d1) || !strings.Contains(err.Error(), "dev") ||
				!reflect.DeepEqual(u.home(), before) {
				t.Errorf("install of %s while dev holds %s: %v; want ErrRefused naming dev and %s, and nothing written", d2, d1, err, d1)
			}
			if err := u.install(v1, "ops"); err != nil {
				t.Errorf("install into ops of the digest that dev holds: %v", err)
			}
			for _, p := range []string{"dev", "ops"} {
				if err := u.remove(p, "acme/connector-x"); err != nil {
					t.Fatalf("remove from %s: %v", p, err)
				}
			}
			if err := u.install(v2, "dev"); err != nil {
				t.Errorf("install of %s once no profile names acme/connector-x: %v", d2, err)
			}
		})
		rec.Run(t, "operations.O23 plugin smoke answers the rows the toolbox booted and fails one that is neither ACTIVE nor waiting", func(t *testing.T) {
			u := use(t, mount, Setup{})
			q := operations.BuildRequest{Caller: u.caller(), BuildRequest: launch.BuildRequest{Plugin: filepath.Join(u.s.Dir, "plugin"),
				Against: "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32), ModCache: filepath.Join(u.s.Dir, "modcache"), Builder: "local"}}
			got, err := u.ops.Smoke(t.Context(), q)
			if !reflect.DeepEqual(got, Built) || !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "echo:broken") || strings.Contains(err.Error(), "echo:echo ") {
				t.Errorf("Smoke = %+v, %v; want %+v and a refusal naming echo:broken alone", got, err, Built)
			}
			q.Plugin = "plugin"
			if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a relative plugin directory: %v, want ErrUsage", err)
			}
			q.Plugin, q.Against = filepath.Join(u.s.Dir, "plugin"), "oci://registry.test/aiops/release:latest"
			if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a release named by a tag, not by digest (08:401): %v, want ErrUsage", err)
			}
			if h := u.home(); h.Current != "" || len(h.Records) != 0 {
				t.Errorf("plugin smoke wrote the home: %+v", h)
			}
		})
		rec.Run(t, "operations.O24 plugin enable and disable write nothing while the profile does not compose", func(t *testing.T) {
			dev := Rendered["dev"]
			dev.Diagnostics = append(slices.Clone(dev.Diagnostics), launch.Diagnostic{Check: "compose", File: "profiles/dev/aiops.patch.yml", Line: 2, Text: "acme/gone is no plugin"})
			u := use(t, mount, Setup{Rendered: map[string]launch.Rendered{"dev": dev}})
			for name, m := range map[string]func(context.Context, operations.RowRequest) (operations.Change, error){"enable": u.ops.Enable, "disable": u.ops.Disable} {
				before := u.homeOf("dev")
				if _, err := m(t.Context(), u.row(Row)); !errors.Is(err, operations.ErrRefused) || !reflect.DeepEqual(u.homeOf("dev"), before) {
					t.Errorf("%s %s of a profile that does not compose: %v; want ErrRefused and nothing written", name, Row, err)
				}
			}
		})
		rec.Run(t, "operations.O25 plugin remove refuses to take away every enabled provider of a bound or a required key", func(t *testing.T) {
			bound, required := Rendered["dev"], Rendered["dev"] // the rows of the pack, none the last provider of a key alone
			bound.Composition.Rows = append(slices.Clone(bound.Composition.Rows), launch.Row{ID: "connector-x:metrics", Plugin: "aiops/echoer", Origin: "acme/connector-x"})
			bound.Keys = append(slices.Clone(bound.Keys), launch.KeyProviders{Name: "toy.sink", Provider: "bound", Consumer: "open", Rows: []string{Row, "connector-x:metrics"}})
			required.Keys = append(slices.Clone(required.Keys), launch.KeyProviders{Name: "toy.logs", Provider: "open", Consumer: "open", Rows: []string{Row}})
			required.Required.Keys = []string{"toy.logs"}
			for key, dev := range map[string]launch.Rendered{"toy.sink": bound, "toy.logs": required} {
				u := use(t, mount, Setup{Rendered: map[string]launch.Rendered{"dev": dev}})
				if err := u.install(u.signedPack(), "dev"); err != nil {
					t.Fatal(err)
				}
				before := u.homeOf("dev")
				if err := u.remove("dev", "acme/connector-x"); !errors.Is(err, operations.ErrRefused) || !strings.Contains(fmt.Sprint(err), key) || !reflect.DeepEqual(u.homeOf("dev"), before) {
					t.Errorf("remove of the last providers of %s: %v; want ErrRefused naming the key, and nothing written", key, err)
				}
			}
		})
		rec.Run(t, "operations.O26 a submission with no final result keeps or restores the files, and a write the wire does not carry is not submitted", func(t *testing.T) {
			for _, c := range []struct{ process, says string }{{operations.SubmitRefused, "refused"}, {operations.NoFinalResult, "no-final-result"},
				{operations.VerdictUnknown, "verdict-unknown"}, {operations.ReasonNoAnswer, "restart-required"}} {
				u := use(t, mount, Setup{Process: c.process})
				before, q := u.homeOf("dev"), u.row(Row)
				q.ConnectWait, q.Wait = time.Second, time.Second
				ch, err := u.ops.Enable(t.Context(), q)
				refused, after := c.process == operations.SubmitRefused, u.homeOf("dev")
				switch {
				case !errors.Is(err, operations.ErrSubmission) || !strings.Contains(err.Error(), ": "+c.says+":"):
					t.Errorf("%s: %+v, %v; want ErrSubmission saying %s", c.process, ch, err, c.says)
				case refused && (ch.Error == nil || !reflect.DeepEqual(after, before)), !refused && !after.Enabled[Row]:
					t.Errorf("%s: %+v, the departure of %s %v; want the error line and the files restored, or the files kept", c.process, ch, Row, after.Enabled[Row])
				case c.process == operations.NoFinalResult && len(ch.IDs) != 2, c.process == operations.VerdictUnknown && len(ch.IDs) != 1,
					c.process == operations.ReasonNoAnswer && (ch.Outcome != operations.RestartRequired || ch.Reason != operations.ReasonNoAnswer):
					t.Errorf("%s: %+v; want the id of each submission, or restart-required for no-answer", c.process, ch)
				}
			}
			u := use(t, mount, Setup{Result: Passed})
			if ch := u.trust(operations.TrustRequest{KeyFile: u.key("a"), IDs: []string{"acme/*"}}); ch.Outcome != operations.RestartRequired ||
				ch.Reason != operations.ReasonNotSubmitted || len(u.home().Signers) != 1 {
				t.Errorf("trust add while a process runs dev: %+v; want restart-required, not-submitted, and the signer kept", ch)
			}
		})
		rec.Run(t, "operations.O27 plugin install refuses an artifact of the name of one the profile holds under another owner, and writes nothing", func(t *testing.T) {
			u := use(t, mount, Setup{})
			if err := u.install(u.signedPack(), "dev"); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(u.s.Dir, "beta")
			for name, data := range Pack { // Pack under the owner beta: the group connector-x again (ADR-047 decision 17)
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(data), "acme/connector-x", "beta/connector-x")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			pub, out := u.key("beta"), filepath.Join(dir, "artifact")
			u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"beta/*"}})
			u.packed(dir, out, private(pub))
			if in, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: out}); err != nil || in.ID != "beta/connector-x" {
				t.Fatalf("inspect of the pack of beta/connector-x = %+v, %v; want that id", in, err)
			}
			before := u.homeOf("dev")
			err := u.install(out, "dev")
			if !errors.Is(err, operations.ErrRefused) || !strings.Contains(fmt.Sprint(err), "acme/connector-x") || !reflect.DeepEqual(u.homeOf("dev"), before) {
				t.Errorf("install of beta/connector-x into dev, which holds acme/connector-x: %v; want ErrRefused naming acme/connector-x, and nothing written", err)
			}
		})

		rec.Run(t, "operations.O39 plugin inspect of remote code answers the image reference by digest", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			u.s.Runtime(Runtime{})
			spec := u.remote(true)
			in, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: spec})
			if repo := u.s.Registry + "/echo-remote"; err != nil || in.ID != EchoRemote.ID || !slices.Equal(in.Runtimes, []string{"remote"}) || !strings.HasPrefix(in.Image, repo+"@sha256:") {
				t.Errorf("inspect %s = %+v, %v; want the image %s@sha256:<digest>", spec, in, err, repo)
			}
			layout := filepath.Join(u.s.Dir, "remote-artifact")
			local, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: layout})
			_, image, _ := strings.Cut(in.Image, "@")
			if err != nil || local.ID != EchoRemote.ID || !slices.Equal(local.Runtimes, []string{"remote"}) || !strings.HasPrefix(image, "sha256:") || local.Image != image {
				t.Errorf("inspect %s = %+v, %v; want the image %s alone, as image.json names it for a local path", layout, local, err, image)
			}
		})

		rec.Run(t, "operations.O28 Home reads what the home holds of each remote plugin and the fingerprint of the kernel", func(t *testing.T) {
			id, other, dev := EchoRemote.ID, "acme/other-remote", []string{"dev"}
			u := use(t, mount, Setup{Remote: map[string]Remote{id: {Profiles: dev, Enabled: dev}, other: {Profiles: []string{"ops"}, NoEndpoint: true, NoPin: true}}})
			r := u.home().Remote
			a, b := r.IDs[id], r.IDs[other]
			if r.Kernel == "" || len(r.IDs) != 2 || !a.Unit || a.Endpoint == "" || a.Pin == "" || a.Pin == r.Kernel || !b.Unit || b.Endpoint != "" || b.Pin != "" {
				t.Errorf("Home.Remote = %+v; want the kernel's fingerprint, the unit, the endpoint and the pin of %s, and the unit alone of %s", r, id, other)
			}
			if h := u.homeOf("dev"); !slices.Contains(h.Bundles, id) || !h.Enabled[RemoteRow] {
				t.Errorf("dev = %+v; want %s installed and %s enabled", h, id, RemoteRow)
			}
			if r := use(t, mount, Setup{}).home().Remote; r.Kernel != "" || len(r.IDs) != 0 {
				t.Errorf("Home.Remote of a home with no remote code = %+v, want nothing", r)
			}
		})

		rec.Run(t, "operations.O29 plugin start refuses an id with no unit, a unit that install does not render, no runtime and no home, and writes and starts nothing", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			for why, c := range map[string]struct {
				r    Remote
				rt   Runtime
				want error
			}{
				"no unit":                             {Remote{Profiles: dev, NoUnit: true, NoPin: true}, Runtime{Kernel: "kernel"}, operations.ErrRefused},
				"a unit that install does not render": {Remote{Profiles: dev, Tampered: true, NoPin: true}, Runtime{Kernel: "kernel"}, operations.ErrRefused},
				"no container runtime":                {Remote{Profiles: dev, NoPin: true}, Runtime{None: true}, launch.ErrNoRuntime},
				"no unit and no container runtime":    {Remote{Profiles: dev, NoUnit: true, NoPin: true}, Runtime{None: true}, launch.ErrNoRuntime},
			} {
				u := use(t, mount, Setup{Remote: installed(c.r)})
				u.s.Runtime(c.rt)
				before := u.home()
				if _, err := u.start(id); !errors.Is(err, c.want) || !reflect.DeepEqual(u.home(), before) || slices.Contains(u.s.Units(), "start "+id) {
					t.Errorf("%s: %v, the runtime called %q; want %v, nothing written and nothing started", why, err, u.s.Units(), c.want)
				}
			}
			u := use(t, mount, Setup{})
			u.s.Runtime(Runtime{})
			if _, err := u.start("acme/none"); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("start of an id that the home does not hold: %v, want ErrRefused", err)
			}
			if _, err := u.ops.Start(t.Context(), operations.StartRequest{Caller: u.caller(), ID: id}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("start with no home: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O30 plugin start runs the unit and attaches the kernel container once, and a second start starts nothing", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			u := use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
			u.s.Runtime(Runtime{Kernel: "kernel"})
			s, err := u.start(id)
			if err != nil || s.ID != id || s.Outcome != "started" || !strings.Contains(s.Image, "@sha256:") || s.Target != "compose" ||
				s.Kernel != "attached" || s.KernelContainer != "kernel" || len(s.Change.Written) != 0 {
				t.Errorf("Start = %+v, %v; want started by digest on compose, the kernel container attached, and nothing written", s, err)
			}
			if s, err := u.start(id); err != nil || s.Outcome != "running" || s.Kernel != "already-attached" {
				t.Errorf("a second Start = %+v, %v; want running and already-attached", s, err)
			}
			u = use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
			u.s.Runtime(Runtime{})
			if s, err := u.start(id); err != nil || s.Outcome != "started" || s.Kernel != "none" {
				t.Errorf("Start with no kernel container = %+v, %v; want started and none", s, err)
			}
			// A kernel container that started after the instance is attached by the same
			// command, and the target is the one found on the host (ADR-061 decision 48).
			u = use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}, Systemd: []string{id}})
			if s, err := u.start(id); err != nil || s.Outcome != "running" || s.Kernel != "attached" || s.Target != "systemd" {
				t.Errorf("Start of a running unit of the systemd target = %+v, %v; want running, attached and systemd", s, err)
			}
		})

		rec.Run(t, "operations.O31 plugin start writes a pin and an endpoint that the home lacks under the lock, and restarts an instance that ran", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			lacks := installed(Remote{Profiles: dev, Enabled: dev, NoPin: true, NoEndpoint: true})
			u := use(t, mount, Setup{Remote: lacks})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
			s, err := u.start(id)
			if r := u.home().Remote.IDs[id]; err != nil || s.Outcome != "restarted" || len(s.Change.Written) == 0 || r.Pin == "" || r.Endpoint == "" || !restarted(u.s.Units(), id) {
				t.Errorf("Start = %+v, %v, the home %+v, the runtime %q; want restarted, a stop and then a start, with a pin and an endpoint written", s, err, r, u.s.Units())
			}
			u = use(t, mount, Setup{Remote: lacks, Held: "aiopsctl plugin enable", LockWait: 50 * time.Millisecond})
			u.s.Runtime(Runtime{Kernel: "kernel"})
			before := u.home()
			if _, err := u.start(id); !errors.Is(err, operations.ErrLocked) || !reflect.DeepEqual(u.home(), before) || slices.Contains(u.s.Units(), "start "+id) {
				t.Errorf("Start while another writer holds the lock: %v; want ErrLocked, nothing written and nothing started", err)
			}
		})

		rec.Run(t, "operations.O32 plugin enable of a remote row whose endpoint or pin the home lacks is refused, and writes and submits nothing", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			for why, r := range map[string]Remote{"no endpoint": {Profiles: dev, NoEndpoint: true}, "no pin": {Profiles: dev, NoPin: true}} {
				u := use(t, mount, Setup{Result: Passed, Remote: installed(r)})
				before := u.homeOf("dev")
				if ch, err := u.ops.Enable(t.Context(), u.row(RemoteRow)); !errors.Is(err, operations.ErrRefused) || ch.Result != nil || !reflect.DeepEqual(u.homeOf("dev"), before) {
					t.Errorf("enable with %s: %+v, %v; want ErrRefused, no submission and nothing written", why, ch, err)
				}
			}
		})

		rec.Run(t, "operations.O33 plugin disable of the last enabled row of a remote plugin deletes its pin, submits, and then stops its unit", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			both := []string{"dev", "ops"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			// ops renders the row of the remote plugin enabled, for a case whose ops enables it.
			opsEnabled := map[string]launch.Rendered{"ops": {Composition: launch.Composition{Rows: []launch.Row{{ID: RemoteRow, Plugin: id, Origin: id, Enabled: true}}}}}
			running := Runtime{Kernel: "kernel", Running: []string{id}}
			u := use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(running)
			ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow))
			if units := u.s.Units(); err != nil || ch.Unit.Outcome != operations.UnitStopped || u.home().Remote.IDs[id].Pin != "" ||
				len(units) == 0 || units[len(units)-1] != "stop "+id {
				t.Errorf("Disable = %+v, %v, the runtime called %q; want the pin deleted and the unit stopped last", ch.Unit, err, units)
			}
			// A submission that is rolled back restores the pin and stops nothing.
			u = use(t, mount, Setup{Result: &wire.Result{ID: 8, Status: reload.RolledBack, Generation: 3}, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(running)
			before := u.home().Remote
			if _, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home().Remote, before) ||
				slices.Contains(u.s.Units(), "stop "+id) {
				t.Errorf("Disable rolled back: %v, the runtime called %q; want ErrSubmission, the pin back and no stop", err, u.s.Units())
			}
			// A stop that fails, or no runtime, keeps the change with the pin deleted.
			for why, rt := range map[string]Runtime{"a stop that fails": {Running: running.Running, StopFails: true}, "no container runtime": {None: true}} {
				u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
				u.s.Runtime(rt)
				ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow))
				if _, on := u.homeOf("dev").Enabled[RemoteRow]; !errors.Is(err, operations.ErrNotStopped) || ch.Unit.Outcome != operations.UnitNotStopped ||
					ch.Unit.Reason == "" || !unitCommand(ch.Unit.Command, "stop", ch.Unit.Target) || on || u.home().Remote.IDs[id].Pin != "" {
					t.Errorf("%s: %+v, %v; want ErrNotStopped with a reason and the stop of the unit, the change kept and the pin deleted", why, ch.Unit, err)
				}
			}
			u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(Runtime{Running: []string{id}, StopFails: true, Systemd: []string{id}})
			if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); !errors.Is(err, operations.ErrNotStopped) ||
				ch.Unit.Outcome != operations.UnitNotStopped || ch.Unit.Target != "systemd" || !unitCommand(ch.Unit.Command, "stop", "systemd") {
				t.Errorf("Disable on the systemd target with a stop that fails = %+v, %v; want not-stopped with the stop of the unit on systemd", ch.Unit, err)
			}
			u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(Runtime{})
			if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); err != nil || ch.Unit.Outcome != operations.UnitNotRunning {
				t.Errorf("Disable of a unit that does not run = %+v, %v; want not-running", ch.Unit, err)
			}
			// An enabled row of another profile keeps the pin and the unit.
			u = use(t, mount, Setup{Result: Passed, Rendered: opsEnabled, Remote: installed(Remote{Profiles: both, Enabled: both})})
			u.s.Runtime(running)
			pin := u.home().Remote.IDs[id].Pin
			if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); err != nil || ch.Unit.Outcome != operations.UnitLeft ||
				u.home().Remote.IDs[id].Pin != pin || slices.Contains(u.s.Units(), "stop "+id) {
				t.Errorf("Disable while ops enables the row = %+v, %v; want left, the pin kept and no stop", ch.Unit, err)
			}
		})

		rec.Run(t, "operations.O34 plugin remove of a remote plugin stops its unit and deletes its files, and leaves a unit that another profile enables", func(t *testing.T) {
			id := EchoRemote.ID
			dev := []string{"dev"}
			both := []string{"dev", "ops"}
			installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
			// ops renders the row of the remote plugin enabled, for a case whose ops enables it.
			opsEnabled := map[string]launch.Rendered{"ops": {Composition: launch.Composition{Rows: []launch.Row{{ID: RemoteRow, Plugin: id, Origin: id, Enabled: true}}}}}
			remove := func(u *user) (operations.Change, error) {
				return u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id})
			}
			running := Runtime{Kernel: "kernel", Running: []string{id}}
			u := use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(running)
			ch, err := remove(u)
			if r := u.home().Remote; err != nil || ch.Unit.Outcome != operations.UnitStopped || len(r.IDs) != 0 || r.Kernel != "" || !slices.Contains(u.s.Units(), "stop "+id) {
				t.Errorf("Remove = %+v, %v, the home %+v; want the unit stopped, and its files and the kernel's pair, of the last remote plugin, deleted", ch.Unit, err, r)
			}
			u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(Runtime{Running: running.Running, StopFails: true})
			if ch, err := remove(u); !errors.Is(err, operations.ErrNotStopped) || ch.Unit.Outcome != operations.UnitNotStopped ||
				ch.Unit.Reason == "" || !unitCommand(ch.Unit.Command, "stop", ch.Unit.Target) || slices.Contains(u.homeOf("dev").Bundles, id) {
				t.Errorf("Remove with a stop that fails = %+v, %v; want ErrNotStopped with the stop of the unit and the change kept", ch.Unit, err)
			}
			u = use(t, mount, Setup{Result: Passed, Rendered: opsEnabled, Remote: installed(Remote{Profiles: both, Enabled: both})})
			u.s.Runtime(running)
			before := u.home().Remote.IDs[id]
			if ch, err := remove(u); err != nil || ch.Unit.Outcome != operations.UnitLeft || u.home().Remote.IDs[id] != before || slices.Contains(u.s.Units(), "stop "+id) {
				t.Errorf("Remove while ops enables the row = %+v, %v; want left, with the unit, the endpoint and the pin kept and no stop", ch.Unit, err)
			}
		})

		rec.Run(t, "operations.O35 plugin renew-kernel makes a new kernel pair, restarts each unit that runs and changes no pin", func(t *testing.T) {
			id := EchoRemote.ID
			other := "acme/other-remote"
			dev := []string{"dev"}
			two := map[string]Remote{id: {Profiles: dev}, other: {Profiles: []string{"ops"}}}
			renew := func(u *user) (operations.Renewed, error) {
				return u.ops.RenewKernel(t.Context(), operations.RenewKernelRequest{Caller: u.caller(), Home: u.s.Home})
			}
			u := use(t, mount, Setup{Remote: two})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
			before := u.home().Remote
			r, err := renew(u)
			after := u.home().Remote
			var got []string
			for _, x := range r.Units {
				got = append(got, x.ID+" "+x.Outcome)
			}
			if want := []string{id + " restarted", other + " not-running"}; err != nil || r.Fingerprint == "" || r.Fingerprint == before.Kernel ||
				after.Kernel != r.Fingerprint || len(r.Change.Written) == 0 || !slices.Equal(got, want) || !reflect.DeepEqual(after.IDs, before.IDs) {
				t.Errorf("RenewKernel = %+v, %v, the home %+v, was %+v; want a new fingerprint, %q, and every pin as it was", r, err, after, before, want)
			}
			if slices.Contains(u.s.Units(), "start "+other) || !restarted(u.s.Units(), id) {
				t.Errorf("RenewKernel started %s, which did not run, or did not stop and then start %s: %q", other, id, u.s.Units())
			}
			u = use(t, mount, Setup{Remote: two})
			u.s.Runtime(Runtime{Running: []string{id}, RestartFails: true})
			before = u.home().Remote
			r, err = renew(u)
			if !errors.Is(err, operations.ErrNotRestarted) || len(r.Units) == 0 || r.Units[0].Outcome != operations.UnitNotRestarted ||
				r.Units[0].Reason == "" || r.Units[0].Command == "" || u.home().Remote.Kernel == before.Kernel {
				t.Errorf("RenewKernel with a restart that fails = %+v, %v; want ErrNotRestarted, the unit not-restarted with a reason and a command, and the new pair kept", r, err)
			}
			u = use(t, mount, Setup{Remote: two})
			u.s.Runtime(Runtime{Running: []string{id}, StopFails: true})
			before = u.home().Remote
			r, err = renew(u)
			if !errors.Is(err, operations.ErrNotRestarted) || len(r.Units) == 0 || r.Units[0].Outcome != operations.UnitNotRestarted ||
				r.Units[0].Reason == "" || !unitCommand(r.Units[0].Command, "restart", r.Units[0].Target) || u.home().Remote.Kernel == before.Kernel ||
				slices.Contains(u.s.Units(), "start "+id) || !slices.Contains(u.s.Units(), "stop "+id) {
				t.Errorf("RenewKernel with a stop of the restart that fails = %+v, %v, the runtime called %q; want ErrNotRestarted, the unit not-restarted with the restart to run, the new pair kept and no start", r, err, u.s.Units())
			}
			for why, c := range map[string]struct {
				s    Setup
				rt   Runtime
				want error
			}{
				"no remote artifact":   {Setup{}, Runtime{}, operations.ErrRefused},
				"no container runtime": {Setup{Remote: two}, Runtime{None: true}, launch.ErrNoRuntime},
			} {
				u := use(t, mount, c.s)
				u.s.Runtime(c.rt)
				before := u.home()
				if _, err := renew(u); !errors.Is(err, c.want) || !reflect.DeepEqual(u.home(), before) {
					t.Errorf("%s: %v; want %v and nothing written", why, err, c.want)
				}
			}
			if _, err := u.ops.RenewKernel(t.Context(), operations.RenewKernelRequest{Caller: u.caller()}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("RenewKernel with no home: %v, want ErrUsage", err)
			}
		})

		rec.Run(t, "operations.O36 plugin new refuses a remote form of a registry with no remote contribution, a runtime outside its flag and Python in process, and writes nothing", func(t *testing.T) {
			u := use(t, mount, Setup{})
			for why, r := range map[string]operations.NewRequest{
				"a remote form of commands": {Registry: "commands", ID: "acme/c", Lang: "go", Runtime: "remote"},
				"the runtime wasm":          {Registry: "echoers", ID: "acme/w", Lang: "go", Runtime: "wasm"},
				"Python in process":         {Registry: "echoers", ID: "acme/p", Lang: "python", Runtime: "inproc"},
			} {
				r.Caller, r.Dir = u.caller(), filepath.Join(u.s.Dir, r.Registry+"-"+r.Lang+"-"+r.Runtime)
				if w, err := u.ops.New(t.Context(), r); !errors.Is(err, operations.ErrRefused) || len(w.Paths) != 0 {
					t.Errorf("%s: %v, %v; want ErrRefused and nothing written", why, w, err)
				}
				if _, err := os.Stat(r.Dir); err == nil {
					t.Errorf("%s wrote %s", why, r.Dir)
				}
			}
		})

		rec.Run(t, "operations.O37 plugin check of remote code with no container runtime reports step 7 not run and names it, with no attestation, and a check 9 denial fails it", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			u.s.Runtime(Runtime{None: true})
			r := u.check()
			want := []string{operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass,
				operations.StepNotApplicable, operations.StepNotRun, operations.StepNotApplicable}
			if got := outcomes(r); !slices.Equal(got, want) || !slices.Equal(r.NotRun, []int{7}) || r.Attestation != nil || !r.Passed() {
				t.Errorf("plugin check = %q, NotRun %v, attestation %s; want %q, step 7 named, no attestation, and no step failed", got, r.NotRun, r.Attestation, want)
			}
			// A remote manifest that provides a key is denied with check 9 on the manifest
			// alone (ADR-061 decision 53).
			provides := EchoRemote
			provides.Provides = []string{"echoers"}
			u = use(t, mount, Setup{Plugin: Plugin{Summary: provides}})
			u.s.Runtime(Runtime{None: true})
			r = u.check()
			if s := r.Steps[6]; s.Outcome != operations.StepFail || len(r.NotRun) != 0 || r.Passed() ||
				!slices.ContainsFunc(s.Diagnostics, func(d launch.Diagnostic) bool { return d.Check == "9" && !d.Warning }) {
				t.Errorf("plugin check of a remote manifest that provides a key: step 7 %+v, NotRun %v; want it failed with check 9", s, r.NotRun)
			}
		})

		rec.Run(t, "operations.O38 plugin verify of remote code with no container runtime runs neither the step image nor suites, and does not pass", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			u.s.Runtime(Runtime{})
			spec := u.remote(true)
			u.s.Runtime(Runtime{None: true})
			v, err := u.verify(spec)
			var got []string
			for _, s := range v.Steps {
				got = append(got, s.Name+" "+s.Outcome)
			}
			if want := []string{"signature pass", "attestation pass", "image not-run", "suites not-run"}; err != nil || v.Passed || !slices.Equal(got, want) {
				t.Errorf("verify = %q, passed %v, %v; want %q and no pass", got, v.Passed, err, want)
			}
			// An artifact with no verified signature runs neither step (ADR-020 decision 45).
			u = use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			u.s.Runtime(Runtime{})
			if v, err := u.verify(u.remote(false)); !errors.Is(err, operations.ErrRefused) || len(v.Steps) != 0 {
				t.Errorf("verify of an unsigned remote artifact = %+v, %v; want ErrRefused and no step", v, err)
			}
		})

		rec.Run(t, "operations.O40 plugin smoke of remote code with no repository, or one with a tag, is a usage error that calls no part of the toolbox", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			u.s.Runtime(Runtime{Kernel: "kernel"})
			q := operations.BuildRequest{Caller: u.caller(), BuildRequest: launch.BuildRequest{Plugin: u.remotePlugin(),
				Against: "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32), ModCache: filepath.Join(u.s.Dir, "modcache")}}
			if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), "--repository") {
				t.Errorf("smoke with no repository: %v; want ErrUsage naming --repository", err)
			}
			q.Repository = u.s.Registry + "/echo-remote:0.1.0"
			if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("smoke with a repository that holds a tag: %v; want ErrUsage", err)
			}
			q.Repository, q.ModCache = u.s.Registry+"/echo-remote", ""
			q.Against = "oci://" + u.s.Registry + "/smoke-release@sha256:" + strings.Repeat("ab", 32)
			if _, err := u.ops.Smoke(t.Context(), q); errors.Is(err, operations.ErrUsage) {
				t.Errorf("smoke of remote code with no module cache: %v; want no usage error", err)
			}
			if units := u.s.Units(); len(units) != 0 {
				t.Errorf("smoke with a usage error called the runtime: %q", units)
			}
		})

		rec.Run(t, "operations.O41 plugin disable and plugin remove of a remote plugin whose submission keeps the change with no confirmed result, and whose stop fails, give ErrSubmission and ErrNotStopped", func(t *testing.T) {
			id := EchoRemote.ID
			installed := map[string]Remote{id: {Profiles: []string{"dev"}, Enabled: []string{"dev"}}}
			for _, method := range []string{"Disable", "Remove"} {
				u := use(t, mount, Setup{Process: operations.ReasonNoAnswer, Remote: installed})
				u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}, StopFails: true})
				var ch operations.Change
				var err error
				if method == "Disable" {
					q := u.row(RemoteRow)
					q.ConnectWait, q.Wait = time.Second, time.Second
					ch, err = u.ops.Disable(t.Context(), q)
				} else {
					ch, err = u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id, ConnectWait: time.Second, Wait: time.Second})
				}
				if !errors.Is(err, operations.ErrSubmission) || !errors.Is(err, operations.ErrNotStopped) || ch.Outcome != operations.RestartRequired ||
					ch.Unit.Outcome != operations.UnitNotStopped || !unitCommand(ch.Unit.Command, "stop", ch.Unit.Target) || u.home().Remote.IDs[id].Pin != "" {
					t.Errorf("%s with no answer and a stop that fails: %+v, %v; want ErrSubmission and ErrNotStopped, not-stopped with the stop of the unit, and the pin deleted", method, ch, err)
				}
			}
		})

		rec.Run(t, "operations.O42 plugin remove of a remote plugin whose submission is rolled back keeps its files and its pin and stops nothing", func(t *testing.T) {
			id := EchoRemote.ID
			installed := map[string]Remote{id: {Profiles: []string{"dev"}, Enabled: []string{"dev"}}}
			u := use(t, mount, Setup{Result: &wire.Result{ID: 8, Status: reload.RolledBack, Generation: 3}, Remote: installed})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
			before := u.home().Remote
			_, err := u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id})
			if !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home().Remote, before) || slices.Contains(u.s.Units(), "stop "+id) ||
				!strings.Contains(err.Error(), "rolled back") {
				t.Errorf("Remove rolled back: %v, the runtime called %q; want ErrSubmission, the files and the pin kept and no stop", err, u.s.Units())
			}
		})
		rec.Run(t, "operations.O46 plugin remove of a remote plugin from a profile that does not install it stops nothing after a pin was deleted", func(t *testing.T) {
			id, dev := EchoRemote.ID, []string{"dev"}
			u := use(t, mount, Setup{Result: Passed, Remote: map[string]Remote{id: {Profiles: dev, Enabled: dev}}})
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
			if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); err != nil || ch.Unit.Outcome != operations.UnitStopped || u.home().Remote.IDs[id].Pin != "" {
				t.Fatalf("Disable = %+v, %v; want the pin deleted and the unit stopped", ch.Unit, err)
			}
			u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
			before, units := u.home(), slices.Clone(u.s.Units())
			ch, err := u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "ops", ID: id})
			if !errors.Is(err, operations.ErrRefused) || ch.Unit != (operations.UnitDone{}) || !reflect.DeepEqual(u.s.Units(), units) || !reflect.DeepEqual(u.home(), before) {
				t.Errorf("Remove from ops after the pin was deleted = %+v, %v, the runtime called %q; want ErrRefused, no unit action and no stop", ch, err, u.s.Units())
			}
		})
		rec.Run(t, "operations.O47 Home.locked holds the entry of remote code installed into a profile", func(t *testing.T) {
			id := EchoRemote.ID
			locked := func(h operations.Home) operations.Locked {
				t.Helper()
				i := slices.IndexFunc(h.Locked, func(l operations.Locked) bool { return l.ID == id })
				if i < 0 {
					t.Fatalf("Locked %+v; want the entry of %s", h.Locked, id)
				}
				return h.Locked[i]
			}
			u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
			if err := u.install(u.remote(true), "dev"); err != nil {
				t.Fatalf("install remote code: %v", err)
			}
			if l := locked(u.homeOf("dev")); !strings.HasPrefix(l.Digest, "sha256:") {
				t.Errorf("installed remote code lock entry = %+v; want its digest", l)
			}
			v := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}, Remote: map[string]Remote{id: {Profiles: []string{"dev"}}}})
			if l := locked(v.homeOf("dev")); !strings.HasPrefix(l.Digest, "sha256:") {
				t.Errorf("remote home lock entry = %+v; want its digest", l)
			}
		})
		rec.Run(t, "operations.O48 the notes of a write that was not kept name no work the restore undid", func(t *testing.T) {
			rejected := func() Setup {
				return Setup{Result: &wire.Result{ID: 8, Status: reload.RolledBack, Generation: 3}}
			}
			u := use(t, mount, rejected())
			before := u.home()
			ch, err := u.ops.Enable(t.Context(), u.row(Row))
			if !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home(), before) || hasNote(ch, "copied") {
				t.Errorf("Enable rolled back = %+v, %v; want ErrSubmission, the home restored and no note of a copied profile", ch, err)
			}
			u = use(t, mount, rejected())
			spec := u.signedPack()
			before = u.home()
			ch, err = u.ops.Install(t.Context(), operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: spec})
			if !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home(), before) || hasNote(ch, "copied") {
				t.Errorf("Install rolled back = %+v, %v; want ErrSubmission, the home restored and no note of a copied profile", ch, err)
			}
		})
		rec.Run(t, "operations.O49 profile sanitize returns no note that no layer stops the profile when its write fails", func(t *testing.T) {
			const holder = "a holder of the suite"
			u := use(t, mount, Setup{Held: holder, LockWait: 50 * time.Millisecond})
			before := u.home()
			ch, err := u.ops.SanitizeProfile(t.Context(), operations.ProfileRequest{Caller: u.caller(), Home: u.s.Home})
			if !errors.Is(err, operations.ErrLocked) || !strings.Contains(err.Error(), holder) || !reflect.DeepEqual(u.home(), before) || hasNote(ch, "no layer file") {
				t.Errorf("SanitizeProfile while the lock is held = %+v, %v; want ErrLocked naming %q, nothing written and no note that no layer stops the profile", ch, err, holder)
			}
		})
		rec.Run(t, "operations.O50 trust add refuses a relative key file", func(t *testing.T) {
			u := use(t, mount, Setup{})
			before := u.home()
			_, err := u.ops.AddTrust(t.Context(), operations.TrustRequest{Caller: u.caller(), Home: u.s.Home, KeyFile: "relative", IDs: []string{"acme/*"}})
			if !errors.Is(err, operations.ErrUsage) || !reflect.DeepEqual(u.home(), before) {
				t.Errorf("trust add of a relative key file: %v; want ErrUsage and nothing written", err)
			}
		})
		rec.Run(t, "operations.O51 trust add refuses a public key with trailing text or PEM headers", func(t *testing.T) {
			u := use(t, mount, Setup{})
			const pub = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEDPUA/g3IPqH6QTcfQ0jRwcMFM0tN\n7yQPBey7pje6bz/JcApeDVyUU/8pRp2KZLPoQlYINAMey7QYvuqN7/5CSg==\n-----END PUBLIC KEY-----\n"
			lines := strings.Split(strings.TrimSpace(pub), "\n")
			for i, c := range []struct {
				why  string
				data string
			}{
				{"trailing text", pub + "trailing text\n"},
				{"PEM headers", lines[0] + "\nComment: acme\n\n" + strings.Join(lines[1:], "\n") + "\n"},
			} {
				f := filepath.Join(u.s.Dir, fmt.Sprintf("bad-key-%d.pub", i))
				if err := os.WriteFile(f, []byte(c.data), 0o644); err != nil {
					t.Fatal(err)
				}
				before := u.home()
				_, err := u.ops.AddTrust(t.Context(), operations.TrustRequest{Caller: u.caller(), Home: u.s.Home, KeyFile: f, IDs: []string{"acme/*"}})
				if !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "one PEM block") || !reflect.DeepEqual(u.home(), before) {
					t.Errorf("trust add of a public key with %s: %v; want ErrRefused naming one PEM block and nothing written", c.why, err)
				}
			}
		})
		rec.Run(t, "operations.O52 each request path refuses a relative path as the row does", func(t *testing.T) {
			u := use(t, mount, Setup{})
			against := filepath.Join(u.s.Dir, "against.yaml")
			if err := os.WriteFile(against, []byte("distVersion: 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			abs := filepath.Join(u.s.Dir, "out")
			for _, c := range []struct {
				what string
				call func() error
			}{
				{"sign layout", func() error {
					_, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: u.caller(), Out: "relative", Key: filepath.Join(u.s.Dir, "key")})
					return err
				}},
				{"sign key file", func() error {
					_, err := u.ops.Sign(t.Context(), operations.SignRequest{Caller: u.caller(), Out: abs, Key: "relative"})
					return err
				}},
				{"key show key file", func() error {
					_, err := u.ops.ShowKey(t.Context(), operations.KeyShowRequest{Caller: u.caller(), Key: "relative"})
					return err
				}},
				{"pack plugin directory", func() error {
					_, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: "relative", Out: abs})
					return err
				}},
				{"pushes layout", func() error {
					_, err := u.ops.Push(t.Context(), operations.PushRequest{Caller: u.caller(), Out: "relative", Registry: u.s.Registry + "/x"})
					return err
				}},
				{"inspect spec", func() error {
					_, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: "relative"})
					return err
				}},
				{"verify spec", func() error {
					_, err := u.ops.Verify(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: "relative", Home: u.s.Home})
					return err
				}},
				{"install spec", func() error {
					_, err := u.ops.Install(t.Context(), operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Spec: "relative"})
					return err
				}},
				{"gate spec", func() error {
					_, err := u.ops.Gate(t.Context(), operations.GateRequest{Caller: u.caller(), Spec: "relative", Against: against})
					return err
				}},
				{"gate against", func() error {
					_, err := u.ops.Gate(t.Context(), operations.GateRequest{Caller: u.caller(), Spec: "oci://" + u.s.Registry + "/x@sha256:" + strings.Repeat("ab", 32), Against: "relative"})
					return err
				}},
				{"check against", func() error {
					_, err := u.ops.Check(t.Context(), operations.CheckRequest{Caller: u.caller(), Dir: u.s.Dir, Against: "relative"})
					return err
				}},
				{"check seed", func() error {
					_, err := u.ops.Check(t.Context(), operations.CheckRequest{Caller: u.caller(), Dir: u.s.Dir, Seed: "relative"})
					return err
				}},
				{"pack seed", func() error {
					_, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: u.s.Dir, Out: abs, Seed: "relative"})
					return err
				}},
				{"verify seed", func() error {
					_, err := u.ops.Verify(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: "oci://" + u.s.Registry + "/x@sha256:" + strings.Repeat("ab", 32), Home: u.s.Home, Seed: "relative"})
					return err
				}},
				{"build module cache", func() error {
					_, err := u.ops.Build(t.Context(), operations.BuildRequest{Caller: u.caller(), BuildRequest: launch.BuildRequest{DistYAML: filepath.Join(u.s.Dir, "dist.yaml"), ModCache: "relative"}})
					return err
				}},
				{"dist sign key file", func() error {
					_, err := u.ops.SignDist(t.Context(), operations.SignDistRequest{Caller: u.caller(), Image: u.image("site"), Key: "relative"})
					return err
				}},
				{"settings home", func() error {
					_, err := u.ops.Settings(t.Context(), operations.SettingsRequest{Home: "relative", Profile: "dev", Row: Row})
					return err
				}},
				{"wants home", func() error {
					_, err := u.ops.Wants(t.Context(), operations.WantsRequest{Home: "relative", Profile: "dev", ID: Artifact.ID})
					return err
				}},
				{"configure home", func() error {
					_, err := u.ops.Configure(t.Context(), operations.ConfigureRequest{Home: "relative", Profile: "dev", On: true,
						Rows: []operations.RowConfig{{Row: Row, Digest: strings.Repeat("a", 64)}}})
					return err
				}},
				{"forget home", func() error {
					return u.ops.Forget(t.Context(), operations.ForgetRequest{Home: "relative", Profile: "dev", Keep: strings.Repeat("a", 64)})
				}},
			} {
				if err := c.call(); !errors.Is(err, operations.ErrUsage) {
					t.Errorf("%s of a relative path: %v; want ErrUsage", c.what, err)
				}
			}
		})
		rec.Run(t, caseNewRefusals, func(t *testing.T) { newRefusals(t, mount) })

		rec.Run(t, caseReportManifest, func(t *testing.T) { manifestInReport(t, mount) })

		rec.Run(t, casePurgeConfirm, func(t *testing.T) { purgeConfirm(t, mount) })
		rec.Run(t, casePurgeAnswer, func(t *testing.T) { purgeAnswer(t, mount) })
		rec.Run(t, casePurgeProcess, func(t *testing.T) { purgeProcess(t, mount) })
		rec.Run(t, casePurgeCleared, func(t *testing.T) { purgeCleared(t, mount) })
		rec.Run(t, caseQueue, func(t *testing.T) { queued(t, mount) })
		rec.Run(t, casePurger, func(t *testing.T) { purger(t, mount) })
		rec.Run(t, caseIncoming, func(t *testing.T) { incoming(t, mount) })
		rec.Run(t, casePurgeRefused, func(t *testing.T) { purgeRefused(t, mount) })

		rec.Run(t, "operations.O57 plugin check, pack and smoke refuse a seed for code that is not remote", func(t *testing.T) {
			u := use(t, mount, Setup{Plugin: Plugin{Summary: Echo}})
			dir, seed := u.plugin(), filepath.Join(u.s.Dir, "seed.json")
			if err := os.WriteFile(seed, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if r, err := u.ops.Check(t.Context(), operations.CheckRequest{Caller: u.caller(), Dir: dir, Seed: seed}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("Check of in-process code with a seed: %+v, %v; want ErrUsage", r, err)
			}
			if w, err := u.ops.Pack(t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: filepath.Join(u.s.Dir, "artifact"), Seed: seed}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("Pack of in-process code with a seed: %+v, %v; want ErrUsage", w, err)
			}
			q := operations.BuildRequest{Caller: u.caller(), Seed: seed, BuildRequest: launch.BuildRequest{Plugin: dir, ModCache: u.s.Dir,
				Against: "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32), Builder: "local"}}
			if b, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("Smoke of in-process code with a seed: %+v, %v; want ErrUsage", b, err)
			}
		})

		rec.Run(t, caseAgentConfigs, func(t *testing.T) { agentConfigs(t, mount) })
		rec.Run(t, caseAgentRefusals, func(t *testing.T) { agentRefusals(t, mount) })
		rec.Run(t, caseIndexAdd, func(t *testing.T) { indexAdd(t, mount) })
		rec.Run(t, caseIndexCompose, func(t *testing.T) { indexCompose(t, mount) })
		rec.Run(t, caseIndexVerifies, func(t *testing.T) { indexVerifies(t, mount) })
		rec.Run(t, caseIndexTwo, func(t *testing.T) { indexTwo(t, mount) })
		rec.Run(t, caseIndexInstall, func(t *testing.T) { indexInstall(t, mount) })
		rec.Run(t, caseIndexTakedown, func(t *testing.T) { indexTakedown(t, mount) })
		rec.Run(t, caseIndexVerify, func(t *testing.T) { indexVerify(t, mount) })
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "operations.G1 a write after an interrupted one restores first", func(t *testing.T) {
			u := use(t, mount, Setup{Interrupted: true})
			if h := u.home(); !h.Snapshot || len(h.Signers) != 1 || !slices.Equal(h.Signers[0].IDs, []string{"left/*"}) {
				t.Fatalf("the interrupted home reads %+v; want its snapshot and the signer it left", h)
			}
			ch := u.trust(operations.TrustRequest{KeyFile: u.key("a"), IDs: []string{"acme/*"}})
			if !slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, "restored") }) {
				t.Errorf("notes %q; want one that says the snapshot was restored", ch.Notes)
			}
			if h := u.home(); h.Snapshot || len(h.Signers) != 1 || !slices.Equal(h.Signers[0].IDs, []string{"acme/*"}) {
				t.Errorf("home %+v; want the interrupted write undone, then the signer of acme/*", h)
			}
		})

		rec.Run(t, "operations.G1b profile init after an interrupted write restores first", func(t *testing.T) {
			u := use(t, mount, Setup{Interrupted: true})
			ch := u.profile(u.ops.InitProfile, "cli")
			if !hasNote(ch, "restored") {
				t.Errorf("notes %q; want one that says the snapshot was restored", ch.Notes)
			}
			if h := u.home(); h.Snapshot || len(h.Signers) != 0 || !slices.Equal(h.Profiles, []string{"cli"}) {
				t.Errorf("home %+v; want the interrupted write undone, then the profile cli", h)
			}
		})

		rec.Run(t, "operations.G2 a second writer fails after its bound, naming the holder", func(t *testing.T) {
			const holder = "a holder of the suite"
			u := use(t, mount, Setup{Held: holder, LockWait: 50 * time.Millisecond})
			before := u.home() // a read takes no lock
			_, err := u.ops.AddTrust(t.Context(), operations.TrustRequest{Caller: u.caller(), Home: u.s.Home, KeyFile: u.key("a"), IDs: []string{"acme/*"}})
			if !errors.Is(err, operations.ErrLocked) || !strings.Contains(err.Error(), holder) {
				t.Errorf("a write while the lock is held: %v, want ErrLocked naming %q", err, holder)
			}
			if after := u.home(); !reflect.DeepEqual(after, before) {
				t.Errorf("a writer that did not get the lock changed the home: %+v", after)
			}
		})

		rec.Run(t, "operations.G3 concurrent writers lose nothing", func(t *testing.T) {
			u := use(t, mount, Setup{LockWait: time.Minute})
			keys := []string{u.key("a"), u.key("b"), u.key("c"), u.key("d")}
			var wg sync.WaitGroup
			errs := make([]error, len(keys))
			for i, k := range keys {
				wg.Go(func() {
					_, errs[i] = u.ops.AddTrust(t.Context(), operations.TrustRequest{Caller: u.caller(), Home: u.s.Home, KeyFile: k, IDs: []string{"owner" + string(rune('a'+i)) + "/*"}})
				})
			}
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Fatal(err)
			}
			if h := u.home(); len(h.Signers) != len(keys) {
				t.Errorf("signers %+v; want one per writer", h.Signers)
			}
		})

		rec.Run(t, "operations.G4 after release every method fails with ErrInactive", func(t *testing.T) {
			u := use(t, mount, Setup{})
			a := u.key("a")
			deftest.Dispose(t, u.s.Root, u.s.Provider)
			ctx, c := t.Context(), u.caller()
			calls := map[string]error{}
			_, calls["Home"] = u.ops.Home(ctx, operations.HomeRequest{Caller: c, Home: u.s.Home})
			_, calls["Site"] = u.ops.Site(ctx, operations.SiteRequest{Caller: c, Home: u.s.Home, Profile: "dev"})
			_, calls["Review"] = u.ops.Review(ctx, operations.ReviewRequest{Caller: c, Home: u.s.Home, Profile: "dev", Spec: "oci://" + u.s.Registry + "/x:0.1.0"})
			_, calls["Settings"] = u.ops.Settings(ctx, operations.SettingsRequest{Caller: c, Home: u.s.Home, Profile: "dev", Row: Row})
			_, calls["Wants"] = u.ops.Wants(ctx, operations.WantsRequest{Caller: c, Home: u.s.Home, Profile: "dev", ID: Artifact.ID})
			_, calls["Configure"] = u.ops.Configure(ctx, operations.ConfigureRequest{Caller: c, Home: u.s.Home, Profile: "dev"})
			calls["Forget"] = u.ops.Forget(ctx, operations.ForgetRequest{Caller: c, Home: u.s.Home, Profile: "dev", Keep: strings.Repeat("a", 64)})
			_, calls["AddTrust"] = u.ops.AddTrust(ctx, operations.TrustRequest{Caller: c, Home: u.s.Home, KeyFile: a, IDs: []string{"acme/*"}})
			_, calls["GenerateKey"] = u.ops.GenerateKey(ctx, operations.KeyRequest{Caller: c, Prefix: filepath.Join(u.s.Dir, "late")})
			_, calls["ShowKey"] = u.ops.ShowKey(ctx, operations.KeyShowRequest{Caller: c, Key: a})
			_, calls["SignDist"] = u.ops.SignDist(ctx, operations.SignDistRequest{Caller: c, Image: u.image("site"), Key: private(a)})
			_, calls["UseDist"] = u.ops.UseDist(ctx, operations.UseRequest{Caller: c, Home: u.s.Home, Image: u.image("site")})
			q := operations.RenderRequest{Caller: c, RenderRequest: launch.RenderRequest{Home: u.s.Home, Profile: "cli"}}
			_, calls["Render"] = u.ops.Render(ctx, q)
			_, calls["VerifyProfile"] = u.ops.VerifyProfile(ctx, q)
			_, calls["InitProfile"] = u.ops.InitProfile(ctx, operations.ProfileRequest{Caller: c, Home: u.s.Home, Profile: "cli"})
			_, calls["SanitizeProfile"] = u.ops.SanitizeProfile(ctx, operations.ProfileRequest{Caller: c, Home: u.s.Home})
			out := filepath.Join(u.s.Dir, "artifact")
			_, calls["Pack"] = u.ops.Pack(ctx, operations.PackRequest{Caller: c, Dir: u.s.Dir, Out: out})
			_, calls["Sign"] = u.ops.Sign(ctx, operations.SignRequest{Caller: c, Out: out, Key: private(a)})
			_, calls["Push"] = u.ops.Push(ctx, operations.PushRequest{Caller: c, Out: out, Registry: u.s.Registry + "/x"})
			_, calls["Inspect"] = u.ops.Inspect(ctx, operations.SpecRequest{Caller: c, Spec: out})
			_, calls["Verify"] = u.ops.Verify(ctx, operations.SpecRequest{Caller: c, Spec: out, Home: u.s.Home})
			_, calls["New"] = u.ops.New(ctx, operations.NewRequest{Caller: c, Registry: "echoers", ID: "acme/echo", Lang: "go", Dir: filepath.Join(u.s.Dir, "late")})
			_, calls["Check"] = u.ops.Check(ctx, operations.CheckRequest{Caller: c, Dir: u.s.Dir})
			_, calls["Gate"] = u.ops.Gate(ctx, operations.GateRequest{Caller: c, Spec: out, Against: out})
			_, calls["Install"] = u.ops.Install(ctx, operations.InstallRequest{Caller: c, Home: u.s.Home, Profile: "dev", Spec: out})
			_, calls["Enable"] = u.ops.Enable(ctx, u.row(Row))
			_, calls["Disable"] = u.ops.Disable(ctx, u.row(Row))
			_, calls["Remove"] = u.ops.Remove(ctx, operations.RemoveRequest{Caller: c, Home: u.s.Home, Profile: "dev", ID: "acme/x"})
			_, calls["Purge"] = u.ops.Purge(ctx, operations.PurgeRequest{Caller: c, Home: u.s.Home, Profile: "dev", Scope: "acme/x", Confirm: true})
			_, calls["Build"] = u.ops.Build(ctx, operations.BuildRequest{Caller: c, BuildRequest: launch.BuildRequest{DistYAML: filepath.Join(u.s.Dir, "dist.yaml"), Builder: "local"}})
			_, calls["Smoke"] = u.ops.Smoke(ctx, operations.BuildRequest{Caller: c, BuildRequest: launch.BuildRequest{Plugin: u.s.Dir,
				Against: "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32), ModCache: u.s.Dir, Builder: "local"}})
			// Suite revision 8: the methods of 0.5.
			_, calls["Agent"] = u.ops.Agent(ctx, operations.AgentRequest{Caller: c, Profile: AgentProfile, Points: []operations.AgentPoint{{Tier: "A", OS: "linux", Arch: "amd64"}}})
			_, calls["Start"] = u.ops.Start(ctx, operations.StartRequest{Caller: c, Home: u.s.Home, ID: EchoRemote.ID})
			_, calls["RenewKernel"] = u.ops.RenewKernel(ctx, operations.RenewKernelRequest{Caller: c, Home: u.s.Home})
			_, calls["AddIndex"] = u.ops.AddIndex(ctx, operations.IndexRequest{Caller: c, Home: u.s.Home, Name: "late", URL: "https://example.org/index.json", KeyFile: a, IDs: []string{"acme/*"}})
			_, calls["ComposeIndex"] = u.ops.ComposeIndex(ctx, operations.ComposeIndexRequest{Caller: c, Dir: u.s.Dir, Check: true})
			_, calls["SignIndex"] = u.ops.SignIndex(ctx, operations.SignIndexRequest{Caller: c, Document: out, Key: private(a)})
			_, calls["VerifyIndex"] = u.ops.VerifyIndex(ctx, operations.VerifyIndexRequest{Caller: c, Document: out, Key: a})
			_, calls["Search"] = u.ops.Search(ctx, operations.SearchRequest{Caller: c, Home: u.s.Home})
			_, calls["Settle"] = u.ops.Settle(ctx, operations.SettleRequest{Caller: c, Home: u.s.Home})
			_, calls["Resolve"] = u.ops.Resolve(ctx, operations.SpecRequest{Caller: c, Home: u.s.Home, Spec: "acme/x@0.1.0"})
			methods := reflect.TypeFor[operations.Operations]()
			for i := range methods.NumMethod() {
				name := methods.Method(i).Name
				if _, ok := calls[name]; !ok {
					t.Errorf("%s has no release guard case", name)
				}
			}
			for name, err := range calls {
				if !errors.Is(err, kernel.ErrInactive) {
					t.Errorf("%s after release: %v, want ErrInactive", name, err)
				}
			}
		})

		rec.Run(t, "operations.G5 no side door", func(t *testing.T) {
			u := use(t, mount, Setup{})
			if doors := deftest.SideDoors[operations.Operations](u.ops); len(doors) > 0 {
				t.Errorf("the provided value has methods outside operations.Operations: %v", doors)
			}
		})
	})
}

// user is a consumer of operations.Key on a mounted provider.
type user struct {
	t   *testing.T
	s   Subject
	ops operations.Operations
}

func use(t *testing.T, mount Mount, s Setup) *user {
	t.Helper()
	if s.LockWait == 0 {
		s.LockWait = time.Minute
	}
	rendered := maps.Clone(Rendered)
	maps.Copy(rendered, s.Rendered)
	s.Shipped, s.Rendered, s.Images, s.Template, s.PyTemplate, s.Built = Shipped, rendered, Images, Template, PyTemplate, Built
	if s.Artifact.ID == "" {
		s.Artifact = Artifact
	}
	if s.Plugin.Summary.ID == "" {
		s.Plugin.Summary = PackSummary
	}
	u := &user{t: t, s: mount(t, s)}
	_, _, u.ops = deftest.Consume(t, u.s.Root, operations.Key)
	return u
}

const password = "the suite's password"

// unitCommand holds a command to the stop or restart of the unit of a remote plugin id
// on its target (ADR-061 decisions 49 and 73; ADR-054 decision 15): the verb, the unit
// name, and the program of the target, without naming a runtime of its own.
func unitCommand(cmd, verb, target string) bool {
	f := strings.Fields(cmd)
	if len(f) != 3 || f[1] != verb || !strings.HasPrefix(f[2], "remote-plugin-") {
		return false
	}
	hash := f[2][strings.LastIndex(f[2], "-")+1:]
	if len(hash) != 16 || strings.Trim(hash, "0123456789abcdef") != "" {
		return false
	}
	switch target {
	case "systemd":
		return f[0] == "systemctl"
	case "compose":
		return f[0] != "aiopsctl" && f[0] != "systemctl"
	}
	return false
}

// restarted reports whether the actions of the runtime stop the unit of id and start it
// after that stop, which a restart is: an instance that was never stopped keeps the key
// that it was started with (ADR-061 decisions 45 and 73).
func restarted(units []string, id string) bool {
	i := slices.Index(units, "stop "+id)
	return i >= 0 && slices.Contains(units[i+1:], "start "+id)
}

func env(m map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) { v, ok := m[name]; return v, ok }
}

func (u *user) caller() operations.Caller {
	return operations.Caller{Env: env(map[string]string{operations.KeyPasswordVar: password})}
}

// key generates the pair Dir/name and returns its public key file.
func (u *user) key(name string) string {
	u.t.Helper()
	w, err := u.ops.GenerateKey(u.t.Context(), operations.KeyRequest{Caller: u.caller(), Prefix: filepath.Join(u.s.Dir, name)})
	if err != nil {
		u.t.Fatal(err)
	}
	return w.Paths[1]
}

func private(pub string) string { return strings.TrimSuffix(pub, ".pub") + ".key" }

// image returns the reference of the image of the suite in the repository name.
func (u *user) image(name string) string { return u.s.Registry + "/" + name + ":dist" }

// signed signs the image name with the private key of pub.
func (u *user) signed(name, pub string) {
	u.t.Helper()
	if _, err := u.ops.SignDist(u.t.Context(), operations.SignDistRequest{Caller: u.caller(), Image: u.image(name), Key: private(pub)}); err != nil {
		u.t.Fatal(err)
	}
}

// plugin writes the files of Pack under Dir/plugin and returns that directory.
func (u *user) plugin() string {
	u.t.Helper()
	dir := filepath.Join(u.s.Dir, "plugin")
	for name, data := range Pack {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			u.t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			u.t.Fatal(err)
		}
	}
	return dir
}

// inspect inspects spec and holds what it reads to Artifact, with a digest and no
// signer.
func (u *user) inspect(spec string) operations.Inspected {
	u.t.Helper()
	in, err := u.ops.Inspect(u.t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: spec})
	if err != nil {
		u.t.Fatalf("inspect %s: %v", spec, err)
	}
	got := in
	got.Digest, got.Runtimes = "", nil
	if !strings.HasPrefix(in.Digest, "sha256:") || len(in.Runtimes) > 0 || !reflect.DeepEqual(got, Artifact) {
		u.t.Errorf("inspect %s = %+v; want %+v with a digest, no runtime and no signer", spec, in, Artifact)
	}
	return in
}

func (u *user) verify(spec string) (operations.Verified, error) {
	return u.ops.Verify(u.t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: spec, Home: u.s.Home})
}

// verified holds a verify of spec to the digest, the signer that trust.yaml lists
// first, a signature and an attestation that pass, and a verdict that is every step's.
func (u *user) verified(spec, digest string) {
	u.t.Helper()
	v, err := u.verify(spec)
	if err != nil {
		u.t.Fatalf("verify %s: %v", spec, err)
	}
	passed := len(v.Steps) == 3
	for i, s := range v.Steps {
		passed = passed && s.Outcome == "pass"
		if want := []string{"signature", "attestation", "suites"}[min(i, 2)]; s.Name != want || i < 2 && s.Outcome != "pass" {
			u.t.Errorf("verify %s: step %d is %+v; want %s, and the first two passing", spec, i, s, want)
		}
	}
	if v.Digest != digest || v.Signer != u.home().Signers[0].KeyID || v.Passed != passed {
		u.t.Errorf("verify %s = %+v; want the digest %s, the signer of acme/* and the verdict of its steps", spec, v, digest)
	}
}

// signedPack packs Pack, signs it with the key of an author whom trust.yaml lists for
// acme/*, and returns its layout.
func (u *user) signedPack() string {
	u.t.Helper()
	out := filepath.Join(u.plugin(), "artifact")
	pub := u.key("author")
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
	u.packed(filepath.Dir(out), out, private(pub))
	return out
}

// packed packs the plugin directory dir into the layout out and signs it with the
// private key file key.
func (u *user) packed(dir, out, key string) {
	u.t.Helper()
	if _, err := u.ops.Pack(u.t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil {
		u.t.Fatal(err)
	}
	if _, err := u.ops.Sign(u.t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: key}); err != nil {
		u.t.Fatal(err)
	}
}

// install installs spec into the profile p, and remove removes the plugin id from it.
func (u *user) install(spec, p string) error {
	_, err := u.ops.Install(u.t.Context(), operations.InstallRequest{Caller: u.caller(), Home: u.s.Home, Profile: p, Spec: spec})
	return err
}

func (u *user) remove(p, id string) error {
	_, err := u.ops.Remove(u.t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: p, ID: id})
	return err
}

// row is a request for the row id of dev.
func (u *user) row(id string) operations.RowRequest {
	return operations.RowRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Row: id}
}

// homeOf is Home for the profile p.
func (u *user) homeOf(p string) operations.Home {
	u.t.Helper()
	h, err := u.ops.Home(u.t.Context(), operations.HomeRequest{Caller: u.caller(), Home: u.s.Home, Profile: p})
	if err != nil {
		u.t.Fatal(err)
	}
	return h
}

func (u *user) home() operations.Home { u.t.Helper(); return u.homeOf("") }

func (u *user) trust(r operations.TrustRequest) operations.Change {
	u.t.Helper()
	r.Caller, r.Home = u.caller(), u.s.Home
	ch, err := u.ops.AddTrust(u.t.Context(), r)
	if err != nil {
		u.t.Fatalf("trust add %+v: %v", r, err)
	}
	return ch
}

// refused holds a trust add to ErrRefused and to a home that it leaves as it was.
func (u *user) refused(r operations.TrustRequest, why string) {
	u.t.Helper()
	before := u.home()
	r.Caller, r.Home = u.caller(), u.s.Home
	if _, err := u.ops.AddTrust(u.t.Context(), r); !errors.Is(err, operations.ErrRefused) {
		u.t.Errorf("%s: %v, want ErrRefused", why, err)
	}
	if after := u.home(); !reflect.DeepEqual(after, before) {
		u.t.Errorf("%s changed the home: %+v, was %+v", why, after, before)
	}
}

// profile runs m, InitProfile or SanitizeProfile, on the profile p of the home.
func (u *user) profile(m func(context.Context, operations.ProfileRequest) (operations.Change, error), p string) operations.Change {
	u.t.Helper()
	ch, err := m(u.t.Context(), operations.ProfileRequest{Caller: u.caller(), Home: u.s.Home, Profile: p})
	if err != nil {
		u.t.Fatalf("profile %q: %v", p, err)
	}
	return ch
}

// check writes the plugin of plugin check, Dir/plugin with its plugin.yaml and its
// bundle.yaml, and runs plugin check on it.
func (u *user) check() operations.CheckReport {
	u.t.Helper()
	dir := filepath.Join(u.s.Dir, "plugin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		u.t.Fatal(err)
	}
	// In-process code, packed by step 7 from the root of its module, and remote code from
	// its build file (ADR-047 decision 24).
	for name, body := range map[string]string{"plugin.yaml": "id: acme/echo\n", "bundle.yaml": "- insert: []\n", "go.mod": "module example.test/echo\n", "Containerfile": "FROM scratch\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			u.t.Fatal(err)
		}
	}
	r, err := u.ops.Check(u.t.Context(), operations.CheckRequest{Caller: u.caller(), Dir: dir})
	if err != nil {
		u.t.Fatalf("Check: %v", err)
	}
	for i, s := range r.Steps {
		if s.N != i+1 || s.Name != operations.Steps[i] {
			u.t.Errorf("step %d is %d %q; want %d %q", i+1, s.N, s.Name, i+1, operations.Steps[i])
		}
	}
	return r
}

func outcomes(r operations.CheckReport) []string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Outcome)
	}
	return out
}

func hasNote(ch operations.Change, word string) bool {
	return slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, word) })
}

// norm reads an absent set and an empty one alike.
func norm(ss []operations.Signer) []operations.Signer {
	out := slices.Clone(ss)
	for i := range out {
		for _, p := range []*[]string{&out[i].IDs, &out[i].Runtimes, &out[i].Signed} {
			if len(*p) == 0 {
				*p = nil
			}
		}
	}
	return out
}

// The cases of operations 0.6, whose names RunPending uses until each joins Run (ADR-063
// decision 29). A mark names the case by the same name.
const (
	caseNewRefusals    = "operations.O43 plugin new refuses Python in process, a Python form of a registry not marked contrib, and a language with no template, and writes nothing"
	caseNewPython      = "operations.O44 plugin new writes the Python template of echoers, with and without --runtime remote"
	caseReportManifest = "operations.O45 plugin check carries the manifest as read in its report"
)

// newRefusals is plugin new's refusals of 0.6 (ADR-061 decision 50; G4-D49): Python in
// process, a Python form of a registry not marked contrib and a language with no
// template, each with nothing written.
func newRefusals(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	for why, c := range map[string]struct {
		r    operations.NewRequest
		text string
	}{
		"Python in process":           {operations.NewRequest{Registry: "echoers", ID: "acme/py", Lang: "python", Runtime: "inproc"}, "in process"},
		"a Python form of commands":   {operations.NewRequest{Registry: "commands", ID: "acme/cmd", Lang: "python", Runtime: "remote"}, "not marked contrib"},
		"a language with no template": {operations.NewRequest{Registry: "echoers", ID: "acme/rs", Lang: "rust"}, "go and python"},
	} {
		c.r.Caller, c.r.Dir = u.caller(), filepath.Join(u.s.Dir, "new-"+c.r.Lang+"-"+runtimeName(c.r.Runtime))
		w, err := u.ops.New(t.Context(), c.r)
		if !errors.Is(err, operations.ErrRefused) || len(w.Paths) != 0 || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: New = %v, %v; want ErrRefused with %q and nothing written", why, w.Paths, err, c.text)
		}
		if _, err := os.Stat(c.r.Dir); err == nil {
			t.Errorf("%s wrote %s", why, c.r.Dir)
		}
	}
}

// newPythonTemplate is plugin new of a Python plugin of echoers, with the runtime that
// the language defaults to and with remote: the template of the suite written into the
// directory. The template lands with T4.
func newPythonTemplate(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	for _, runtime := range []string{"", "remote"} {
		dir := filepath.Join(u.s.Dir, "echo-python-"+runtimeName(runtime))
		r := operations.NewRequest{Caller: u.caller(), Registry: "echoers", ID: "acme/echo-python", Lang: "python", Runtime: runtime, Dir: dir}
		w, err := u.ops.New(t.Context(), r)
		var want []string
		for p := range PyTemplate {
			want = append(want, filepath.Join(dir, filepath.FromSlash(p)))
		}
		slices.Sort(want)
		if err != nil || !slices.Equal(w.Paths, want) {
			t.Fatalf("plugin new of Python at runtime %q = %v, %v; want the template's paths %v", runtime, w.Paths, err, want)
		}
	}
}

// manifestInReport is step 1's manifest carried in the report (ADR-048 decision 41;
// G4-D43), in the form of the summary that the toolbox's ReadManifest answers.
func manifestInReport(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{Plugin: Plugin{Summary: Echo, Skipped: []string{"TestTwoTenants"}}})
	r := u.check()
	if got := string(r.Manifest); got != string(Echo.Manifest) {
		t.Errorf("the report's manifest as read = %s; want %s", got, Echo.Manifest)
	}
}

// runtimeName is r, or "default" for an empty runtime, for the directory of a case.
func runtimeName(r string) string {
	if r == "" {
		return "default"
	}
	return r
}
