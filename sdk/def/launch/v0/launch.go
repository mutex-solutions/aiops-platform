// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ErrRefsUnchecked is why Admit rejects a candidate that mounts a row whose config holds
// a reference while no config-refs row can check it: none is ACTIVE in the root realm,
// or the candidate disables, removes or mounts config-refs again (ADR-059 decision 16).
var ErrRefsUnchecked = errors.New("launch: the references of the candidate cannot be checked")

// The launch keys: the six of 03-c3-kernel.md:63 and, from 0.3, the two consumer-bound
// keys of S2b. Each is provider-bound, so only the module-table entry that the
// distribution manifest lists, the launcher, may provide it (03-c3-kernel.md:63;
// 07-c4-plugin-sdk.md:555, :1359). The names and the major of the six are fixed by
// 03-c3-kernel.md:63; each of the two is named with the minor that adds it (ADR-063
// decision 57; ADR-041 decision 49).
var (
	// ProfileContextKey: class PC, provider-bound and consumer-bound
	// (03-c3-kernel.md:63; 07-c4-plugin-sdk.md:557): Commit sets what the tree runs,
	// so only the entries that the distribution manifest lists resolve the key
	// (ADR-059 decision 40).
	ProfileContextKey = kernel.NewKey[ProfileContext]("profileContext", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// CatalogKey: class P (03-c3-kernel.md:63).
	CatalogKey = kernel.NewKey[Catalog]("catalog", 0, kernel.ProviderBound())
	// CmdlineKey: class P (03-c3-kernel.md:63).
	CmdlineKey = kernel.NewKey[Cmdline]("cmdline", 0, kernel.ProviderBound())
	// ReadyKey: class P (03-c3-kernel.md:63).
	ReadyKey = kernel.NewKey[Ready]("ready", 0, kernel.ProviderBound())
	// KillSwitchesKey: class P (03-c3-kernel.md:63).
	KillSwitchesKey = kernel.NewKey[KillSwitches]("killSwitches", 0, kernel.ProviderBound())
	// AppExitKey: class PC, provider-bound and consumer-bound
	// (03-c3-kernel.md:63; 07-c4-plugin-sdk.md:557).
	AppExitKey = kernel.NewKey[AppExit]("appExit", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// RemoteHandshakeKey: provider-bound and consumer-bound (added at 0.3). It carries the
	// handshake entry of the gate and nothing else, the check of the plugin id read as part
	// of it, and the release manifest lists aiops/remote as its one consumer (ADR-063
	// decision 57, its note of 2026-12-05).
	RemoteHandshakeKey = kernel.NewKey[RemoteHandshake]("remoteHandshake", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// SidecarsRecheckKey: provider-bound and consumer-bound (added at 0.3). It carries the
	// call by which a provider of sidecars asks the kernel to run the availability check
	// of sidecars again and, from 0.4, the one by which it says which instances it holds
	// after a report, and the release manifest lists aiops/sidecars-static as its one
	// consumer (ADR-041 decisions 18 and 49, their notes of 2026-12-05 and 2026-12-06).
	SidecarsRecheckKey = kernel.NewKey[SidecarsRecheck]("sidecarsRecheck", 0, kernel.ProviderBound(), kernel.ConsumerBound())
)

// Digest is the digest over a composed tree (08-profiles-roadmap-adrs.md:184),
// the same 32 bytes as boot.Digest.
type Digest [32]byte

// Ref is a closed reference ${scheme:name} left in a config tree, unresolved:
// resolving is the job of config-refs (03-c3-kernel.md:68). Scheme is "env",
// "file", "secret" or "flag" (08-profiles-roadmap-adrs.md:162).
//
// Added at 0.7: Entry and Origin name the row of a "secret" reference, its module-table
// entry and the plugin id of its installed artifact, "" for none. The launcher alone sets
// them, and a "secret" reference with a zero Entry is refused (ADR-064 decision 38).
// Refused, when set, is why the launcher fails the reference without asking a resolver.
//
// Added at 0.9: Tenant is the tenant whose secret a "secret" reference names. tenant-trees sets
// it in the config of a copy in the tree of a tenant, and the zero handle, in every other row,
// is the tenant of the references of the process (ADR-065 decision 18).
type Ref struct {
	Scheme, Name string
	Entry        kernel.Entry
	Origin       string
	Refused      string
	Tenant       tenants.Handle
}

// String is the reference as a config file writes it, and never holds the row.
func (r Ref) String() string { return "${" + r.Scheme + ":" + r.Name + "}" }

// Row is one row of a composed tree, with the ten row fields minus the plugin
// config's YAML form (07-c4-plugin-sdk.md:1229; 00-decisions.md:475). Config is the
// parsed tree as plain Go values: nil, bool, int64, float64, string, Ref, []any
// and map[string]any; nothing else survives parsing (ADR-059 decision 6). Roles,
// Inject and Isolate are sorted sets, Intercept maps a key name to the intercept
// config of that key. A child of a group is a row of its own with the composed id
// "<group>:<id>" and Parent set (08-profiles-roadmap-adrs.md:159). Origin is the
// plugin id of the installed artifact whose bundle inserted the row, "" for none
// (ADR-060 decision 19); added at 0.2. Scoped is set on a row whose plugin's manifest says
// scope: [tenant], which the launcher alone reads: the row has no fiber at process scope,
// and tenant-trees mounts it once per tenant (ADR-065 decision 5); added at 0.9. So are
// Denied, set on a row of the committed composition that was enabled and that the admission
// disabled; Hooks, the hooks that the manifest of its plugin names, once for each stage, which
// is nil where none reads; Registers, the registries that the plugin contributes to, by key
// name; and Revision, a hash of Config. The provider of composition reads them (ADR-066 decision 6).
// EnabledBy and ConfigBy, added at 0.10, name the layers that set enabled and config
// (ADR-073 decision 21). They are zero when provenance is absent, and admission does not
// change them. They are not part of the digest or the row's serialized form.
// InsertedBy likewise names the layer that brought the row, even after both fields change.
type Row struct {
	ID         string
	Plugin     string // "<owner>/<name>", "core:group" or "core:include"
	Parent     string
	Config     any
	Enabled    bool
	Required   bool
	Group      bool
	Roles      []string
	Inject     []string
	Isolate    []string
	Intercept  map[string]any
	Origin     string
	Scoped     bool
	Denied     bool
	Hooks      []string
	Registers  []string
	Revision   string
	EnabledBy  Layer `json:"-" yaml:"-"`
	ConfigBy   Layer `json:"-" yaml:"-"`
	InsertedBy Layer `json:"-" yaml:"-"`
	// ConfigFields, added at 0.11, has the layer of each field at the top of the config once a patch used set, and
	// is nil before that, where ConfigBy stands for all of them (ADR-059, the addition of 2026-12-30).
	ConfigFields map[string]Layer `json:"-" yaml:"-"`
}

// Composition is one immutable composed tree: rows in final order, parents before
// children, and the digest of the tree. Lost, added at 0.9, are the ids of the rows that the
// profile enables of an installed artifact whose bundle did not compose, so that Rows has
// none of them. Uncomposed, added at 0.9, are the plugin ids, sorted, of those artifacts, whatever
// the profile says of their rows. AcceptLoss, added at 0.9, is for reload to set on a candidate: the definitions
// whose rows an operator accepts to lose, which Admit and BeginSwap then let go undrained
// (ADR-066 decision 17). No composition that the launcher returns has it.
type Composition struct {
	Rows       []Row
	Digest     Digest
	Lost       []string
	Uncomposed []string
	AcceptLoss []string
}

// Layer says where one composed layer came from (08-profiles-roadmap-adrs.md:111).
type Layer struct {
	Number int    // 1 bundle, 2 profile, 3 site, 4 patch
	Source string // "bundle:<name>", "profile:<name>", "site" or "patch:<path>"
	File   string
}

// Denial is one row the gate refused (03-c3-kernel.md:358).
type Denial struct {
	Row    string
	Check  string // the unmet check of the ten
	Reason string
}

// Admission is the result of admitting a candidate: the denied rows. At boot a denied
// optional row is detached as disabled; reload rejects a generation that has one
// (ADR-059 decision 15). A denied required row is listed in Denied too, and Admit
// also returns an error for it (03-c3-kernel.md:358, :1361). Losses, added at 0.9, are the
// providers that the candidate takes away under its AcceptLoss, each with what it said.
type Admission struct {
	Denied []Denial
	Losses []DrainedAnswer
}

// Action is what a Plan does to one row.
type Action string

// The four actions of a plan (03-c3-kernel.md:378).
const (
	ActionCreate    Action = "create"
	ActionUpdate    Action = "update"
	ActionRemove    Action = "remove"
	ActionUnchanged Action = "unchanged"
)

// PlanEntry is the change of one row between two compositions. Changed names the
// row fields that differ and ConfigPaths the dotted config paths that differ, so
// a volatile-only update is told from a restart (07-c4-plugin-sdk.md:1374).
type PlanEntry struct {
	ID          string
	Action      Action
	Changed     []string
	ConfigPaths []string
}

// Signed says who vouched for one composition (ProfileContext.Signed; added at 0.9).
type Signed struct {
	Distribution string            // the digest of the signed distribution manifest that the process runs
	Signers      map[string]string // by the id of each installed artifact that the composition pins or has a row of, as Catalog.Signer names it
}

// Plan is the diff between two compositions by row id, sorted by id, and the
// restart closure (03-c3-kernel.md:378).
type Plan struct {
	From, To Digest
	Entries  []PlanEntry
	Closure  []string
}

// RequiredSet is the required set of the process: the ids of the rows that must be
// ACTIVE and the key names that must each have an ACTIVE provider, both sorted
// (00-decisions.md:492; 08-profiles-roadmap-adrs.md:451-459). It is boot.RequiredSet
// with the role filter applied.
type RequiredSet struct {
	Rows []string
	Keys []string
}

// RowState is the state of one mounted row, as RequiredSet.Unmet reads it.
type RowState struct {
	ID     string
	Plugin string // "<owner>/<name>"
	State  kernel.State
}

// Unmet lists what of the set is not ACTIVE, sorted: "row:<id>" for a required row
// that is absent or not ACTIVE, and "key:<name>" for a required key that no ACTIVE
// row provides. provides gives the key names a plugin provides (Catalog.Lookup). It
// is the one reading of "the required set is ACTIVE" (03-c3-kernel.md:67, :392) that
// readiness and reload share.
func (s RequiredSet) Unmet(rows []RowState, provides func(plugin string) []string) []string {
	var out []string
	active := map[string]bool{}
	served := map[string]bool{}
	for _, r := range rows {
		if r.State != kernel.Active {
			continue
		}
		active[r.ID] = true
		for _, k := range provides(r.Plugin) {
			served[k] = true
		}
	}
	for _, id := range s.Rows {
		if !active[id] {
			out = append(out, "row:"+id)
		}
	}
	for _, k := range s.Keys {
		if !served[k] {
			out = append(out, "key:"+k)
		}
	}
	slices.Sort(out)
	return out
}

// ProfileContext is the profileContext service: the profile locations and
// layers (plugin-system-2026-11.md §5) and, by ADR-059 decision 7, the compose,
// admit and plan steps that reload calls (03-c3-kernel.md:84, :376-378). The
// methods other than Compose, Admit and Plan are docs-silent minimums.
type ProfileContext interface {
	// Profile is the name of the profile the process runs (07-c4-plugin-sdk.md:1353).
	Profile() string
	// Role is the role of the process; rows of other roles are never mounted
	// (07-c4-plugin-sdk.md:1360).
	Role() string
	// Layers lists the layers of the committed composition, in layer order.
	Layers() []Layer
	// Compose composes layers 0 to 4 into a candidate, pure
	// (03-c3-kernel.md:376). It touches no running fiber.
	Compose(ctx context.Context) (Composition, error)
	// Admit runs the gate, the bindings and the static graph over a candidate
	// (03-c3-kernel.md:377), and checks the config of every row that the candidate
	// mounts with a new row (created, enabled, changed, or held by a changed group):
	// with the plugin's Decode, or, for a config that holds a reference, with the dry
	// run of config-refs, which returns no value (ADR-059 decision 16). It touches no
	// running fiber. An error rejects the generation; a reference that does not
	// resolve, or any reference while config-refs is not ACTIVE (ErrRefsUnchecked), is
	// one. So is, from 0.7, a candidate that takes away the provider of a durable-class
	// key whose Drained() is not true (ErrNotDrained; ADR-064 decision 30).
	Admit(ctx context.Context, c Composition) (Admission, error)
	// Plan diffs two compositions by row id and computes the restart closure,
	// pure (03-c3-kernel.md:378).
	Plan(ctx context.Context, from, to Composition) (Plan, error)
	// Committed is the composition the process runs: the one boot composed until
	// Commit says another. reload plans from it. Committed, Commit, Required and
	// RequiredOf are the v0 shape (ADR-059 decision 40).
	Committed() Composition
	// Commit records c as the composition the tree runs: Committed returns it and
	// Required is its required set from then on. c is one that Compose returned.
	// reload calls it after a generation passed its verdict, and after a rollback
	// with the composition it restored (ADR-059 decision 15); the committer of S4a
	// replaces that caller. It returns an error for a composition that this launcher
	// did not compose, or has forgotten, and then changes nothing.
	Commit(c Composition) error
	// Required is the required set of the committed composition for the process role:
	// the distribution's rows and keys plus the rows that a layer marked required
	// (00-decisions.md:492). readiness and reload judge by it.
	Required() RequiredSet
	// RequiredOf is the required set of c for the process role, by the rule of
	// Required, which is RequiredOf(Committed()). reload judges a candidate by it
	// before it commits the candidate. c is one that Commit would take; for another it
	// returns an error.
	RequiredOf(c Composition) (RequiredSet, error)
	// Drained asks each registered Drained() of a durable-class key that the committed
	// composition provides, one answer per key and row (added at 0.7; ADR-064 decision 30).
	Drained(ctx context.Context) []DrainedAnswer
	// BeginSwap checks the Drained() of every durable-class key whose provider to changes,
	// and arms the disposers of those registrations, each of which then asks once more
	// after its provider quiesced. An error, which matches ErrNotDrained where a provider
	// answered false, failed or registered none, arms nothing. The caller applies the
	// batch and then calls end once, which disarms them. applied says that the batch was
	// committed: end then waits, until ctx ends, for the disposer of each provider that
	// to replaces, and returns ErrNotDrained when one gave an answer that is not true, or
	// none. After a batch that was refused, which disposed nothing, end returns nil
	// (added at 0.7; ADR-064 decision 30).
	BeginSwap(ctx context.Context, from, to Composition) (end func(applied bool) error, err error)
	// Waits is, by row ID, why a row waits for the durable leader, as ModuleSchemas.Waits
	// said last. reload names the reason of a row in its verdict, and fails a generation
	// that restarted the row of the leader when that row is ACTIVE and has a reason that it
	// did not have before (added at 0.7).
	Waits() map[string]string
	// Signed says who vouched for c, a composition that Compose returned, committed or not:
	// the committer writes it to the audit chain with each verdict (added at 0.9; ADR-065
	// decision 9). An artifact whose record does not read has the signer "".
	Signed(c Composition) (Signed, error)
	// Toolbox returns the launcher's toolbox (added at 0.2; ADR-061 decision 33). The
	// release manifest lists aiops/operations as a consumer of profileContext for it;
	// every other consumer reaches it too, so it is that plugin's by review.
	Toolbox() Toolbox
}

// RoleAll is the role of a process that mounts every row: "--role all mounts every
// row" (03-c3-kernel.md:547). Any other role mounts the rows whose roles list names
// it.
const RoleAll = "all"

// CatalogEntry is what the launcher knows of one plugin of the module table and
// its manifest (07-c4-plugin-sdk.md:1339; boot.ModuleEntry without the value).
type CatalogEntry struct {
	ID       string // "<owner>/<name>"
	Module   string
	Version  string   // of the plugin, as its manifest states it
	Provides []string // key names
	Needs    []string // key names
	// Volatile lists the config paths of the plugin that a change commits in place,
	// with no restart (07-c4-plugin-sdk.md:1374; ADR-059 decision 10: listed in the
	// module table entry until S2a derives them from the config type). A path is
	// dotted: each segment names a map key, a segment "*" matches any key or list
	// index, and a path covers its whole subtree. A key that holds a dot or is "*"
	// cannot be named: only an ancestor path covers it.
	Volatile []string
}

// Catalog is the catalog service: the module table and manifests
// (plugin-system-2026-11.md §5). The docs give no methods; this is the minimum
// that plugin-manager needs to list and inspect (03-c3-kernel.md:71) and the
// loader to resolve the key names of a row. It holds no kernel.Plugin value: a
// holder of one runs code under that entry's bindings (03-c3-kernel.md:80), so the
// launcher gives the module table's values to the loader alone, in its config
// (ADR-059 decision 41).
type Catalog interface {
	// Entries lists every entry, sorted by id.
	Entries() []CatalogEntry
	// Lookup returns the entry of a plugin id: one of Entries, or that of a remote plugin
	// that is installed, which Entries does not list, with no Module and with the needs of
	// the code that runs it among its own.
	Lookup(id string) (CatalogEntry, bool)
	// Signer returns who vouched for the installed artifact id that the committed
	// composition runs, as its verified record names it: the id of a key, or "unsigned" for
	// one that trust.yaml let in without. It is "" for an id that no artifact has, which the
	// distribution itself brings (added at 0.9).
	Signer(id string) string
	// Content returns the content of each bundle that the committed composition has an enabled row of,
	// sorted by owner: the files that the bundle carries beside bundle.yaml, and for an installed
	// artifact those of its content layer, as install unpacked them. It reads them at each call. An
	// artifact whose kept files are no longer those that install verified has Err in place of files
	// (added at 0.9; 07-c4-plugin-sdk.md section 7.1, "Bundle content").
	Content() []Carried
	// Key returns the key that a row names by string in inject, isolate and
	// intercept (07-c4-plugin-sdk.md:1244, :1347): the kernel addresses keys by
	// value and has no lookup by name, so the launcher fills this read-only table
	// from the definitions of the module table. The name is the key's Name. ok is
	// false for a name the table does not hold.
	Key(name string) (kernel.AnyKey, bool)
}

// Carried is the content of one bundle (Catalog.Content).
type Carried struct {
	Owner string            // the name of the bundle, or the plugin id of the installed artifact
	Files map[string][]byte // by path, with slashes
	Err   error
}

// EnvPrefix is the prefix of the only environment names that Cmdline.Env serves:
// "`env:` reads only names with the prefix `AIOPS_REF_`"
// (08-profiles-roadmap-adrs.md:162; ADR-059 decision 42).
const EnvPrefix = "AIOPS_REF_"

// Cmdline is the cmdline service: argv, the working directory, the environment of
// aiopsctl and the standard streams (plugin-system-2026-11.md §5; ADR-061 decisions 13
// and 34).
type Cmdline interface {
	// Args is the argument vector, program name excluded.
	Args() []string
	// Flag returns the value of a named flag, which is what the ${flag:name}
	// reference reads (03-c3-kernel.md:68).
	Flag(name string) (string, bool)
	// Env returns the value of an environment variable of the process, which is what
	// the ${env:name} reference reads (03-c3-kernel.md:68). It serves only names with
	// EnvPrefix: any other name is not set (08-profiles-roadmap-adrs.md:162).
	Env(name string) (string, bool)
	// Stdin, Stdout and Stderr are the streams of the process in every binary, and a
	// test's buffers under the fake (added at 0.2).
	Stdin() io.Reader
	Stdout() io.Writer
	Stderr() io.Writer
	// Dir is the working directory and Environ the environment of the process, each
	// "NAME=value", which the cli row copies into each invocation. Only the launcher of
	// aiopsctl fills them; in aiops both are empty, so no server row reads the environment
	// through cmdline (added at 0.2).
	Dir() string
	Environ() []string
}

// Ready is the readiness latch (03-c3-kernel.md:67; 07-c4-plugin-sdk.md:1348).
// readiness sets it when the required set is ACTIVE and drops it while a provider
// restarts in place.
type Ready interface {
	Set()
	Drop()
	IsReady() bool
	// Booted is closed once the tree has settled and the run-time required audit has
	// passed: the end of boot, after which the cli row dispatches (added at 0.2). It
	// is never closed in a process that stops before.
	Booted() <-chan struct{}
}

// Names of the kill switches (08-profiles-roadmap-adrs.md:126).
const (
	AgentsPaused      = "agents-paused"
	TelemetryDisabled = "telemetry-disabled"
)

// KillSwitches is the killSwitches service: named switches read from the
// environment, read-only (plugin-system-2026-11.md §5).
type KillSwitches interface {
	// On reports whether the named switch is on; an unknown name is off.
	On(name string) bool
}

// ExitReason says why a process exit is requested.
type ExitReason string

// The reasons: the three cases in which the process is replaced rather than
// restarted in place (03-c3-kernel.md:372), and the end of the one command that
// aiopsctl runs (added at 0.2; ADR-061 decision 13).
const (
	ExitDisposeLeak ExitReason = "dispose-leak"   // a process-scope fiber leaked past its drain or dispose deadline
	ExitRestoreFail ExitReason = "restore-fail"   // a restore failed
	ExitGaveUp      ExitReason = "restart-giveup" // restart-policy gave up on an infrastructure provider
	ExitCommand     ExitReason = "command"        // the command returned; Code is its exit code
)

// ExitRequest asks the launcher to end the process. Code is read only with the reason
// ExitCommand: the launcher stops under its shutdown bound and returns it, and it is 0,
// 1 or 2; any other code with that reason is a launcher failure (added at 0.2).
type ExitRequest struct {
	Reason ExitReason
	Detail string // free text for the log, for example the key or fiber
	Code   int
}

// RemoteHandshake is the remoteHandshake service (added at 0.3): the handshake entry of
// the gate, which the proxy plugin reaches through it, since a plugin imports no boot
// (ADR-063 decisions 16 and 57; ADR-041 decision 35, the addition of 2026-12-05 on group
// 2). boot provides it from its own code, in a server and in the check binary.
type RemoteHandshake interface {
	// Entry returns the handshake entry of the remote row whose plugin.yaml install kept,
	// kept: the bytes that the factory of the module table was given. A kept file that the
	// manifest reader does not read makes no entry.
	Entry(kept []byte) (HandshakeEntry, error)
}

// HandshakeEntry is the handshake entry on one remote row: every clause of checks 3 and
// 9 on what a connection to its instance brings, and the check of Identify.plugin on the
// grammar of the manifest reader (ADR-063 decision 57, its note of 2026-12-05). A denial
// has a method GateCheck() int that names check 3 or check 9, and its text holds nothing
// that the peer sent but numbers (ADR-061 decisions 52 and 61).
type HandshakeEntry interface {
	// ValidID checks Identify.plugin on the grammar of the manifest reader.
	ValidID(id string) error
	// Verdict judges the majors of the two Hello messages and Identify: its manifest
	// digest and its definition versions, each name@major.minor.
	Verdict(kernelMajors, pluginMajors []uint32, digest string, definitions []string) error
	// Register judges a Register of definition: a contribution when hook is empty, and
	// else a listener on hook at stage.
	Register(definition, hook, stage string) error
	// Callback judges a Callback of definition.
	Callback(definition string) error
}

// SidecarsRecheck is the sidecarsRecheck service (added at 0.3; ADR-041 decision 49).
type SidecarsRecheck interface {
	// Recheck notifies the key sidecars alone: the kernel runs the availability check of
	// each consumer of sidecars again. It returns an error that matches
	// kernel.ErrInactive once the launcher is released.
	Recheck() error
	// Reported says which instances the provider holds as not ready after a report, each
	// with the time of that report on the provider's clock, whole at each call: an
	// instance that has left the map is held no longer. The launcher names each, with that
	// time, among what a row whose plugin is that instance waits for, as a remote row's
	// is (added at 0.4; ADR-041 decision 18, "The report", its note of 2026-12-06). It
	// returns an error that matches kernel.ErrInactive once the launcher is released.
	Reported(held map[string]time.Time) error
}

// AppExit is the appExit service: request a process exit, with the code of a command
// (plugin-system-2026-11.md §5). The launcher owns signals and bounded shutdown
// (03-c3-kernel.md:63), so a request is not an exit: it never returns an exit code.
type AppExit interface {
	RequestExit(r ExitRequest)
}
