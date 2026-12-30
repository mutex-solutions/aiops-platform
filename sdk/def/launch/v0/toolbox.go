// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The toolbox of launch 0.2: what ProfileContext.Toolbox returns, the code beside the
// module table that the operations plugin reaches through profileContext (ADR-061
// decisions 21 and 33). This package holds every type the toolbox takes and returns,
// so boot implements and hands on the parts without importing what implements Tools,
// and a plugin uses them without importing boot. Every path in a request is absolute.

// ErrNotCarried is the error of a part of Tools that the binary does not link: every
// part in aiops, which links neither the builder nor what it links, nor the module zip.
var ErrNotCarried = errors.New("launch: this binary does not carry the tool")

// The errors of the parts that reach the container runtime (added at 0.5; ADR-061
// decisions 47, 84 and 85). Each text is the head of the reason that a command prints,
// and the part that returns one adds the program that it ran and the error, which no
// text of this package names.
var (
	// ErrNoRuntime: the host has no container runtime, or none that answers, or for
	// Unit no Compose.
	ErrNoRuntime = errors.New("no container runtime")
	// ErrNoImage: the kernel image of a run of Suite with RunnerImage set is not held
	// by the runtime, is named by a path, or cannot run the binary of the suites.
	ErrNoImage = errors.New("no kernel image")
	// ErrNoRun: the runner container of such a run exited with a status of 125 or
	// above, or left no report.
	ErrNoRun = errors.New("no suite run")
)

// Toolbox is the launcher's toolbox. Render, Gate, ReadManifest, ParseConfig, Shipped and Release
// are boot's; Tools are the parts that only aiopsctl links and hands to boot.
type Toolbox interface {
	// Render composes a named profile from a home, bundles and patch files, admits it
	// with this binary's module table and the signed manifest that boot trusts, and
	// returns the dumps asked for, the diagnostics and the verdict. Given a home, it
	// first refuses a home whose current distribution is not the one this binary
	// embeds (ADR-061 decision 26).
	Render(ctx context.Context, r RenderRequest) (Rendered, error)
	// Gate evaluates the clauses of one entry point of the gate on an artifact, against
	// a profile of a home or a published signed manifest (ADR-060 decision 17).
	Gate(ctx context.Context, r GateRequest) (Verdict, error)
	// ReadManifest is boot's reader of plugin.yaml in strict mode (ADR-048 decision 15).
	ReadManifest(ctx context.Context, r ManifestRequest) (ManifestSummary, []Diagnostic, error)
	// ParseConfig reads the config of a row under the rules of a layer, or with example as a JSON object, and returns
	// the tree that Row.Config holds. The error may have a method ConfigLine() int, the line in data (added at 0.11;
	// ADR-073 decision 15).
	ParseConfig(ctx context.Context, data []byte, example bool) (any, error)
	// Shipped returns the bundles and profiles that the binary embeds, by path.
	Shipped(ctx context.Context) (map[string][]byte, error)
	// Release returns the signed manifest that the binary embeds, or with against the
	// one at that path, with its instantiable plugins.
	Release(ctx context.Context, against string) (Release, error)
	// Run composes an agent profile, runs its rows in this process beside the rows of its
	// own, calls Use and stops them (added at 0.9; ADR-061 decision 89). Outside aiopsctl it
	// answers ErrNotCarried.
	Run(ctx context.Context, r RunRequest) error
	Tools
}

// Tools are the parts that only aiopsctl links. In aiops each returns an error that
// matches ErrNotCarried.
type Tools interface {
	// Build is the builder, on the image path or the local path; for smoke it also boots
	// the test-only profile and reads its row states.
	Build(ctx context.Context, r BuildRequest) (Built, error)
	// Generate is plugingen.
	Generate(ctx context.Context, r GenerateRequest) ([]Diagnostic, error)
	// Vet is the import analyzer and plugin vet.
	Vet(ctx context.Context, dir string) ([]Diagnostic, error)
	// Suite runs a suite: an embedded test binary, or a module compiled with the
	// toolchain.
	Suite(ctx context.Context, r SuiteRequest) (SuiteReport, error)
	// Template returns the files of a template, by path.
	Template(ctx context.Context, r TemplateRequest) (map[string][]byte, error)
	// Scenario runs a named, versioned scenario on a pack's rows replayed from its
	// fixtures.
	Scenario(ctx context.Context, r ScenarioRequest) (ScenarioReport, error)
	// Module reads the module of in-process code for the module layer and the SBOM of
	// plugin pack (ADR-047 decision 1): the h1 sum of its module zip and its build list.
	Module(ctx context.Context, r ModuleRequest) (Module, error)
	// Unit is one action on the unit of a remote plugin that install rendered (added at
	// 0.5; ADR-061 decision 47; ADR-047 decision 38).
	Unit(ctx context.Context, r UnitRequest) (UnitReport, error)
	// Image builds the plugin image of a plugin directory into an OCI image layout
	// (added at 0.5; ADR-047 decision 24).
	Image(ctx context.Context, r ImageRequest) (ImageLayout, error)
	// Boot boots a profile on the image of a release, in a container, reads its rows and
	// removes it (added at 0.5; ADR-061 decisions 47 and 55).
	Boot(ctx context.Context, r BootRequest) (BootState, error)
	// Store is one action on a test store of the test jobs (added at 0.7;
	// ADR-064 decision 36): "start" starts the store container, "stop" removes it, and
	// "clean" removes every store container and network that an interrupted run left.
	Store(ctx context.Context, r StoreRequest) (StoreState, error)
	// Agent has the agent's own binary validate configurations, and returns for each what
	// the agent said against it, "" for one that it accepts (added at 0.9; ADR-061 decision
	// 90). An error says that the agent did not judge.
	Agent(ctx context.Context, r AgentRequest) ([]string, error)
	// DenyList returns the words that the lint of an index refuses in a name, which this package
	// and the operations library do not hold, since the marks name upstreams (added at 0.9;
	// ADR-067 decision 16).
	DenyList(ctx context.Context) (DenyList, error)
}

// NoTools is the Tools of a binary that links none of them: every part answers
// ErrNotCarried.
type NoTools struct{}

var _ Tools = NoTools{}

func (NoTools) Build(context.Context, BuildRequest) (Built, error) { return Built{}, ErrNotCarried }
func (NoTools) Generate(context.Context, GenerateRequest) ([]Diagnostic, error) {
	return nil, ErrNotCarried
}
func (NoTools) Vet(context.Context, string) ([]Diagnostic, error) { return nil, ErrNotCarried }
func (NoTools) Suite(context.Context, SuiteRequest) (SuiteReport, error) {
	return SuiteReport{}, ErrNotCarried
}
func (NoTools) Template(context.Context, TemplateRequest) (map[string][]byte, error) {
	return nil, ErrNotCarried
}
func (NoTools) Scenario(context.Context, ScenarioRequest) (ScenarioReport, error) {
	return ScenarioReport{}, ErrNotCarried
}
func (NoTools) Module(context.Context, ModuleRequest) (Module, error) { return Module{}, ErrNotCarried }
func (NoTools) Unit(context.Context, UnitRequest) (UnitReport, error) {
	return UnitReport{}, ErrNotCarried
}
func (NoTools) Image(context.Context, ImageRequest) (ImageLayout, error) {
	return ImageLayout{}, ErrNotCarried
}
func (NoTools) Boot(context.Context, BootRequest) (BootState, error) {
	return BootState{}, ErrNotCarried
}
func (NoTools) Store(context.Context, StoreRequest) (StoreState, error) {
	return StoreState{}, ErrNotCarried
}

func (NoTools) Agent(context.Context, AgentRequest) ([]string, error) { return nil, ErrNotCarried }
func (NoTools) DenyList(context.Context) (DenyList, error)            { return DenyList{}, ErrNotCarried }

// Run is no part of Tools: with it a toolbox of a test that embeds NoTools runs no profile.
func (NoTools) Run(context.Context, RunRequest) error { return ErrNotCarried }

// Diagnostic is one finding. Check is a gate check, a step of plugin check or an
// obligation id; File and Line are where, when known.
type Diagnostic struct {
	Check   string
	File    string
	Line    int
	Text    string
	Warning bool
}

// The outcomes of a clause.
const (
	OutcomePass         = "pass"
	OutcomeDeny         = "deny"
	OutcomeNotEvaluated = "not-evaluated"
)

// Clause is the outcome of one clause of the gate: Check is 1 to 10, or 0 for the
// module table lookup that runs before them; Clause names the clause within the check,
// "" for the whole check.
type Clause struct {
	Check   int    `json:"check"`
	Clause  string `json:"clause"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

// Verdict is what one entry point of the gate decided. RebuildRequired is set where
// install of in-process code passed every clause it evaluates: the code takes a build.
type Verdict struct {
	Entry           string   `json:"entry"`
	Clauses         []Clause `json:"clauses"`
	RebuildRequired bool     `json:"rebuildRequired"`
}

// Bundle is the bundle of an installed artifact: its plugin id and bundle.yaml.
type Bundle struct {
	ID   string
	Data []byte
}

// RenderRequest is what Render composes. Home is "" for none, and then the shipped
// profiles are composed alone; Bundles is "" for the home's. Roles, Server and Dumps
// are the flags of profile render, each dump by its flag (--dump, --dump-hooks,
// --dump-config-schema). Append is the bundle of an artifact, appended to the profile's
// bundles as install appends it (ADR-047 decision 17); a zero ID appends none. Against is
// the path of a signed distribution manifest to render against instead of the embedded
// one, its module table read from the manifests it holds, "" for none: the flag --dist of
// profile render. Aside names layer files of the home, by slash path under it, that the
// render reads as absent, as profile sanitize sets them aside. A patch may be relative
// to Dir, the working directory of the command, and then keeps the name the operator
// wrote in the provenance of a dump, as S1's profile render did; every other path of
// the request is absolute.
type RenderRequest struct {
	Home, Profile, Bundles string
	Trust                  string // absolute trust.yaml override, or "" for the home's
	Patches                []string
	Roles                  []string
	Server                 bool
	Dumps                  []string
	Append                 Bundle
	Against                string
	Aside                  []string
	Dir                    string
}

// RunRequest is what Run runs (added at 0.9): Profile, a profile of kind agent, from the
// layers of Home over the shipped files, or the shipped files alone where Home is "". Use is
// called once, after every enabled row is ACTIVE, with a context of a fiber that needs
// Needs; it keeps nothing of it. The fiber is no entry of the module table, so a
// consumer-bound key is not served to it.
type RunRequest struct {
	Home, Profile string
	Needs         []kernel.Dep
	Use           func(ctx context.Context, c *kernel.Context) error
}

// AgentRequest is the agent's binary at the absolute path Binary, its version as
// <major>.<minor>, which the binary must report, and the configurations it validates
// (added at 0.9).
type AgentRequest struct {
	Binary, Version string
	Configs         []string
}

// DenyList is what no name holds, each word lowercase: Marks, the marks of the upstreams, and
// Tiers, the words of a product tier, which only the name of a plugin for another vendor's system
// must not hold (added at 0.9).
type DenyList struct{ Marks, Tiers []string }

// KeyProviders is one key of a rendered profile: its classes ("open" or "bound") and
// the enabled rows that provide it, sorted. Durable says that the signed manifest it was
// rendered with serves the key in a definition of the durable class, so that a swap of a
// provider asks for its Drained() (added at 0.7; ADR-064 decisions 6 and 30).
type KeyProviders struct {
	Name               string
	Provider, Consumer string
	Rows               []string
	Durable            bool
}

// Rendered is what Render returns. Diagnostics holds the lines that profile render
// prints: an error is a diagnostic that is not a warning, and the profile is refused
// when it holds one. Departures are the departures from the release bindings, and
// Distribution is the digest of the signed manifest it admitted with.
type Rendered struct {
	Composition  Composition
	Admission    Admission
	Required     RequiredSet
	Keys         []KeyProviders
	Departures   []string
	Dumps        map[string]string
	Diagnostics  []Diagnostic
	Distribution string
}

// GateRequest is one artifact at one entry point: "plugin check", "plugin gate
// --against" or "plugin install". Signer is the key id that the caller verified,
// "unsigned", or "" where the entry point verifies none. Home and Profile name the
// target profile of install; Against holds the bytes of a published signed manifest.
// Module is what module.json of in-process code records at install, its path, version
// and sum, which install writes into the record that boot judges; nil for a pack.
// Attestations are the predicate types that verified with the signer's key beside the
// conformance attestation, which install records too (added at 0.9; ADR-067 decision 18), and
// Index the index that the spec of an install came through (added at 0.9; decision 19).
type GateRequest struct {
	Entry                         string
	Manifest, Bundle, Attestation []byte
	Digest                        string
	Signer                        string
	Home, Profile                 string
	Trust                         string // absolute trust.yaml override at install, or "" for the home's
	Against                       []byte
	Module                        *Module
	Attestations                  []string
	Index                         string
}

// ManifestRequest names the directory of a plugin.yaml, and the release it is read
// against.
type ManifestRequest struct {
	Dir, Against string
}

// ManifestSummary holds fields of boot's own reading of a manifest, so that the reader
// stays boot's (ADR-048 decision 15). Definitions is requires.definitions, and
// Entrypoint the hand-written entrypoint of remote code, "" for none (added at 0.5;
// ADR-048 decisions 28 and 43). Manifest is the whole manifest as boot's strict reader
// read it, in the JSON form of G4-D43, so that a consumer that may not import boot
// receives the fields as read (added at 0.6; ADR-048 decision 41): the keys as
// plugin.yaml names them, an absent optional field left out — an empty string reads as
// absent — the sets sorted and configSchema as parsed.
type ManifestSummary struct {
	ID, Version                   string
	Runtimes, Provides, Registers []string
	Definitions                   map[string][]string
	Entrypoint                    string
	Manifest                      json.RawMessage
}

// Release is a signed distribution manifest: its digest, its bytes, and its
// instantiable plugins. Key is the release public key, PEM, that a release binary
// carries beside the manifest it embeds, its default distribution root (ADR-020
// decision 13); nil for another binary and for the manifest at another path.
type Release struct {
	Digest   string
	Manifest []byte
	Plugins  []ReleasePlugin
	Key      []byte
}

// ReleasePlugin is an instantiable plugin of a release: its id, the first entry of the
// examples of its configSchema, nil when it has none (ADR-047 decision 12), and the
// definitions of the registries it registers with, from its requires.definitions, which
// a pack of its rows feeds (07-c4-plugin-sdk.md:139).
type ReleasePlugin struct {
	ID      string
	Example any
	Feeds   map[string][]string
}

// BuildRequest is what the builder builds (ADR-044): dist.yaml, the module cache, the
// mirrors by prefix, the modules whose version may be raised and which builder runs,
// "image" or "local"; for smoke and verify the plugin directory, or the module path, version
// and sum, with the release it runs against.
//
// DSN is the test-store DSN that a stateful suite runs against, and S3 the URL of the
// object store beside it, http://<key id>:<secret>@<host>:<port>/<bucket>. The builder
// container has them as AIOPS_TEST_DSN and AIOPS_TEST_S3, each passed by the name of its
// variable, so that no command line holds a credential. Network is the run network that the
// builder container joins instead of --network none when DSN or S3 is set, never the
// kernel's store network (ADR-064 decision 37).
type BuildRequest struct {
	DistYAML, ModCache            string
	Mirrors                       map[string]string
	AllowBump                     []string
	Builder                       string
	Plugin                        string
	Module, Version, Sum, Against string
	DSN, S3, Network              string
}

// Built is what the builder wrote: the image, the signed manifest's bytes, the site's
// aiopsctl and the verdict, and for smoke each row with its state and what it waits
// for.
type Built struct {
	Image    string
	Manifest []byte
	Aiopsctl string
	Verdict  Verdict
	Rows     []RowWait
}

// RowWait is one row of a booted profile: its state and the keys it waits for.
type RowWait struct {
	ID       string
	State    kernel.State
	WaitsFor []string
}

// GenerateRequest is the directory that plugingen reads, and whether it writes.
type GenerateRequest struct {
	Dir   string
	Write bool
}

// SuiteRequest is the plugin directory, the definitions with their versions, the
// halves to run and the fixtures directory. With no definition it runs the plugin's own
// tests under -race, step 4 of plugin check, and reports them as one result with no
// name.
//
// Added at 0.5 (ADR-044 decision 33 and its notes; ADR-061 decisions 78 and 84):
// Runtime is the runtime that the suites run in, inproc where empty. With remote they
// run through the binary that drives a remote process, judged against the signed
// manifest at Against, the embedded one where empty: with Image empty on the entrypoint
// of the manifest in Dir, started as a local process (plugin check); with Image, the
// plugin image by digest, on the container of its unit in the throwaway home Home for
// the plugin id ID, dialled from a runner container of RunnerImage, the kernel image
// (plugin verify). Preflight, with RunnerImage, runs nothing: it makes the checks that
// come before the runner container starts, the binary carried, the reference of
// RunnerImage of a registry by digest, the image held under it and the binary fit to
// its platform, and answers an empty report or the error of the first that fails, so
// that plugin verify starts no unit for a run that cannot happen (ADR-061 decision 81).
//
// Seed is what the run gives the fakes behind the callbacks of a plugin of the runtime
// remote, a local process or a unit (added at 0.8; ADR-041, the addition of 2026-12-23 under decision 35).
type SuiteRequest struct {
	Dir         string
	Definitions map[string]string
	Halves      []string
	Fixtures    string
	Runtime     string
	Against     string
	Image       string
	RunnerImage string
	Home, ID    string
	Preflight   bool
	Seed        Seed
}

// Seed is the file of --seed of plugin check, pack, verify and smoke: the tenant under which the run serves the
// callbacks, "default" where it is empty, and the values, by name, that the fake of secrets
// holds in the scope of the plugin (added at 0.8).
type Seed struct {
	Tenant  string            `json:"tenant,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

// SuiteReport is per definition its suite revision, the halves that ran and each
// failed obligation by id; and the callbacks that a local process of the runtime remote
// made and the run answered, in their order (added at 0.8). A text of it may hold a value of
// the Seed, which the operations library takes out of its own report.
type SuiteReport struct {
	Definitions []SuiteResult
	Calls       []Call
}

// Call is one callback that a run answered with no error: the name of its definition, the
// tenant that it was served under, its method and the string fields of its request.
type Call struct {
	Definition, Tenant, Method string
	Args                       []string
}

// SuiteResult is the run of one definition's suite, or of the plugin's own tests: each
// failed obligation or test by its id, and each test that skipped by its name.
// OwnFailed holds the failures of the plugin's own tests, which run under -race,
// apart from Failed, which holds the failures of an activation of a remote process or
// of an obligation (added at 0.6; S2b report §4 (aq) 15).
type SuiteResult struct {
	Name      string
	Revision  int
	Halves    []string
	Failed    []string
	Skipped   []string
	OwnFailed []string
}

// TemplateRequest names a template: a registry or "connector", the plugin id, the
// language, whether the plugin is under contrib/ and, from 0.5, the runtime of the code,
// inproc or remote, the language's default where empty (ADR-061 decision 50).
type TemplateRequest struct {
	Registry, ID, Lang string
	Contrib            bool
	Runtime            string
}

// ScenarioRequest is the pack directory and the scenario's name.
type ScenarioRequest struct {
	Dir, Name string
}

// ScenarioReport is the scenario's name and version, the halves that ran and each
// failure.
type ScenarioReport struct {
	Name, Version string
	Halves        []string
	Failures      []string
}

// ModuleRequest names the root of the module of in-process code, the plugin directory,
// and the version it is packed at.
type ModuleRequest struct {
	Dir, Version string
}

// Module is a Go module: its path, its version and its h1 sum, as go mod download
// records them; in a build list a replaced module's version names its replacement, and
// a replacement by a directory has no sum. For the module of a ModuleRequest, Deps is
// the rest of its build list, as go list -m -json all reads it with the author's
// toolchain.
type Module struct {
	Path, Version, Sum string
	Deps               []Module
}

// UnitRequest is one Action on the unit of the plugin ID that install rendered under
// remote/units/<ID>/ of Home (added at 0.5; ADR-061 decision 47; ADR-047 decision 38):
//   - "state" reports the facts below and judges nothing;
//   - "pull" pulls the image of the unit by its digest;
//   - "start" reads a network of the unit name that exists, runs the fragment or asks
//     the service manager, checks the network and the container (ADR-047 decision 36),
//     and only then attaches the kernel container, in the order of ADR-047 decision 33;
//     a failed check returns a *UnitRefusal;
//   - "stop" stops and removes the container, detaches the kernel container and removes
//     the network (ADR-047 decision 37), and with RemoveImage the image of the unit
//     too, which plugin verify and plugin smoke set where pull found the image not held
//     (ADR-020 decision 34, "What it leaves").
type UnitRequest struct {
	Home, ID, Action string
	RemoveImage      bool
}

// UnitReport is what the container runtime reports of a unit, as facts (ADR-047
// decision 38, its note of 2026-12-07). Target is compose or systemd, where the service
// manager holds a unit of the name (ADR-061 decision 48). Kernels are the running
// containers with a read-write bind of <home>/run, by name, and Attached says whether
// one is a member of the network. Started is what start did, nil for another action, and
// Held, for pull, whether the runtime held the image of the unit under its reference by
// digest before the pull.
type UnitReport struct {
	Target    string
	Runtime   UnitRuntime
	Container *UnitContainer // nil where the runtime holds no container of the unit name
	Network   *UnitNetwork   // nil where it holds no network of the unit name
	Kernels   []string
	Attached  bool
	Started   *UnitStarted
	Held      bool
}

// UnitRuntime is the runtime that the part ran: the server component it reports by
// name, whether it runs as a user other than root, and its network backend where it
// reports one (ADR-047 decision 68).
type UnitRuntime struct {
	Engine, Backend string
	Rootless        bool
}

// UnitContainer is the container of the unit name: its image reference, the manifest
// digest of its image, and the references by digest under which the runtime holds that
// image where it reports them (ADR-047 decision 73); its user, binds, networks and
// published ports; the uid of its first process as the host sees it, -1 where the
// runtime does not report it; and its address on the network of the unit.
type UnitContainer struct {
	Name            string
	Running         bool
	Image, Digest   string
	Digests         []string
	User            string
	Binds           []Bind
	HostUID         int
	Networks, Ports []string
	Address         string
}

// Bind is one bind of a container: its source on the host, its target and whether it
// is read-only.
type Bind struct {
	Source, Target string
	ReadOnly       bool
}

// UnitNetwork is the network of the unit name: whether it is internal, the address that
// the host holds in it, "" for none, and its members by name; and, on a runtime that
// reports no address of the host, the fields that ADR-047 decision 68 reads in its
// place: the driver, IPv6, the resolver, the number of subnets and the options.
type UnitNetwork struct {
	Name           string
	Internal       bool
	HostAddress    string
	Members        []string
	Driver         string
	IPv6, Resolver bool
	Subnets        int
	Options        map[string]string
}

// UnitStarted is what start did: Instance is started, or running where a container of
// the unit ran, agreed with the unit and was left; Kernel is attached, already-attached
// or none, where no kernel container runs; and FromNone says whether the attach took the
// kernel container out of the no-network mode, after which the command waits (ADR-047
// decisions 45 and 51).
type UnitStarted struct {
	Instance, Kernel string
	FromNone         bool
}

// The points of a UnitRefusal, the checks of ADR-047 decisions 33, 36 and 68.
const (
	PointInternal    = "internal"     // the network is not internal
	PointHostAddress = "host-address" // the host holds an address in it
	PointMember      = "member"       // a member is neither the instance nor the kernel container
	PointImage       = "image"        // the image is not the digest of the unit
	PointUser        = "user"         // the user is not the user of the unit
	PointBinds       = "binds"        // the binds are not the one bind of the unit
	PointUID         = "uid"          // the host sees the first process as root or as the site user
	PointKernels     = "kernels"      // two running containers bind <home>/run
	PointNotUnit     = "not-unit"     // a container of the name runs and is not this unit
	PointRootless    = "rootless"     // the runtime is not rootless
	PointBackend     = "backend"      // its network backend is not the one read
	PointDriver      = "driver"       // the driver of the network is not bridge
	PointIPv6        = "ipv6"         // the network has IPv6
	PointResolver    = "resolver"     // the network has no resolver
	PointSubnets     = "subnets"      // the network has other than one subnet
	PointOptions     = "options"      // the network has an option
)

// UnitRefusal is a check of start that failed (G3-D39): the point, the network or
// container that it read, what the runtime reported there, names and numbers alone,
// and whether the run stopped the instance that it started, where it started one.
// Unreported says that the runtime does not report the point. It holds no text: the
// command words it (ADR-061 decision 45, its note of 2026-12-07).
type UnitRefusal struct {
	Point, Object       string
	Found               []string
	Stopped, Unreported bool
}

func (e *UnitRefusal) Error() string {
	return fmt.Sprintf("launch: unit refusal: %s of %s: %q, stopped %t, unreported %t", e.Point, e.Object, e.Found, e.Stopped, e.Unreported)
}

// ImageRequest is the plugin directory Dir, whose build file Image builds, and Out, the
// directory of the OCI image layout it writes, which does not exist or is empty.
type ImageRequest struct {
	Dir, Out string
}

// ImageLayout is the layout that Image wrote: the digest of its one image manifest and
// the platform, <os>/<arch>, of the image.
type ImageLayout struct {
	Layout, Digest, Platform string
}

// BootRequest is one Action of Boot (G3-D37): "start" pulls Image, the image of a
// release by digest, and boots Profile of Home on it in the container form of ADR-047
// decision 15, within Bound; "state" reads the rows of run/status.json; "stop" stops and
// removes what start made. Network is the store/run network that the kernel container
// joins, or empty for an internal network that start creates and stop removes, where the
// toolbox of aiopsctl also puts throwaway stores for the rows of aiops-base when RefsDir is
// empty too, and names their files (added on 2026-12-23; ADR-064 decision 36); DSN is
// passed to the kernel container as AIOPS_TEST_DSN where non-empty; RefsDir is an
// absolute directory of key and reference files, bound read-only at its own path and
// named to the kernel as --refs-dir where non-empty (ADR-064 decision 36). S3 is the URL
// of the object store beside DSN, passed as AIOPS_TEST_S3.
type BootRequest struct {
	Action, Image, Home, Profile string
	DSN, S3, Network, RefsDir    string
	Bound                        time.Duration
}

// BootState is the kernel container that start made, by name, and each row's state with
// the keys it waits for.
type BootState struct {
	Container string
	Rows      []RowWait
}

// The engines of a test store.
const (
	StoreDatabase = "database"     // also where StoreRequest.Engine is empty
	StoreObject   = "object-store" // an S3 endpoint
)

// StoreRequest is one action on the test store of Engine for the test jobs (added at
// 0.7; ADR-064 decision 36): "start" starts the container of Image (the register's
// image of that engine by digest where empty) on Network, an existing internal network, or
// one that it creates for the run where Network is empty, under Name where non-empty,
// publishes its port on the host loopback and waits until it is ready within Bound;
// "stop" and "clean" take the Owner returned by start and remove only resources
// labelled for that start. Container and network names alone never authorize removal. A
// start that is given the Owner of another joins it: the two go together.
type StoreRequest struct {
	Action, Engine  string
	Owner           string
	Image, Network  string
	Name, Container string
	NetworkCreated  bool
	Bound           time.Duration
}

// StoreState is the running test store that start made: the container and network
// names, whether the network was created by the start, the loopback address and port
// that it published, the DSN for a caller on the host and the DSN for a container
// attached to the same network, each the URL of the endpoint for an object store. For stop and clean every field is zero.
type StoreState struct {
	Owner              string
	Container, Network string
	NetworkCreated     bool
	Host, Port         string
	DSN, NetworkDSN    string
}
