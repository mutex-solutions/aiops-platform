// SPDX-License-Identifier: Apache-2.0

package durable

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the durable key, class `-`: open provider and consumer (ADR-064 decision 9).
var Key = kernel.NewKey[Durable]("durable", 0)

// PurgeKey is the durablePurge key, class C: consumer-bound, and open on the
// provider side (ADR-064 decision 9).
var PurgeKey = kernel.NewKey[Purge]("durablePurge", 0, kernel.ConsumerBound())

// Errors of the durable definition.
var (
	// ErrKindTaken reports a second reconciler declared for one kind while the first
	// registration is live (ADR-064 decision 9).
	ErrKindTaken = errors.New("durable: a reconciler is already declared for the kind")
	// ErrNoReconciler reports a purge of a kind with no declared reconciler; its
	// error names the kind (ADR-064 decision 9).
	ErrNoReconciler = errors.New("durable: no reconciler declared for the kind")
	// ErrInUse refuses a purge of a scope that has a row in the running composition, and
	// names the rows, or the installed artifacts whose rows nobody can read (ADR-042 decision 3).
	ErrInUse = errors.New("durable: the scope has a row in the running composition")
	// ErrNotRecorded refuses to clear a namespace that is not on record (added at 0.2).
	ErrNotRecorded = errors.New("durable: the registry holds no such namespace")
	// ErrNotLeading refuses a purge while the provider of the key does not lead, as in an
	// outage of its database; its error says why. Nothing was deleted, and the same call can be
	// made again.
	ErrNotLeading = errors.New("durable: this process does not lead now, so it reaches no store; try again once it leads")
	// ErrSpec reports a malformed durable declaration.
	ErrSpec = errors.New("durable: invalid declaration")
)

// Kind is the kind of a durable namespace, and the name of the definition key whose
// provider declares its reconciler (ADR-064 decision 9). External has neither: a plugin
// performs its own external steps and says so with Durable.Performed (ADR-042 decision 11).
type Kind string

const (
	KindKV       Kind = "kv"
	KindBlob     Kind = "blob"
	KindJobs     Kind = "jobs"
	KindEvents   Kind = "events"
	KindSecrets  Kind = "secrets"
	KindSidecars Kind = "sidecars"
	KindExternal Kind = "external"
)

// KindSchema and KindRoles are what durable drops itself, so no provider declares them: the
// schema of a plugin with its roles, or the roles of a plugin that owns no schema.
const (
	KindSchema Kind = "schema"
	KindRoles  Kind = "roles"
)

// Operation is what durable asks a reconciler to do for a scope and tenant.
type Operation string

const (
	// OpCreate creates or migrates the namespace of that kind for the scope.
	OpCreate Operation = "create"
	// OpPurge drops the namespace of that kind for the scope and tenant.
	OpPurge Operation = "purge"
)

// Reconciler creates or purges the namespace of one kind for a scope. When durable calls
// it, ctx carries the handle of the tenant concerned, minted through tenantMint (ADR-064
// decision 9). A create is asked for again after a restart, so it must be idempotent.
type Reconciler func(ctx context.Context, op Operation, scope string) error

// Durable is the durable key's service: the registry of namespaces per scope and tenant,
// which the durable leader keeps (ADR-064 decision 9). Only the leader serves it: the key
// is withheld while another process leads, and a consumer mounts again with each term.
type Durable interface {
	// Declare registers r as the reconciler of kind for the caller's fiber, as an
	// effect of c: the registration leaves with that fiber. It refuses a second
	// reconciler of one kind while the first is registered (ErrKindTaken), and a kind
	// whose key the consumer that resolved this value does not provide.
	Declare(c *kernel.Context, kind Kind, r Reconciler) error
	// Performed records that the consumer that resolved this value performed op on its
	// external namespaces names, for the tenant whose handle ctx carries: after OpCreate a
	// purge waits for them, and after OpPurge it does no more. The namespaces of a mounted
	// row are on record for the tenant of the site before any step. A name that its plugin
	// does not declare and a context with no tenant are ErrSpec (ADR-042 decision 11; 0.2).
	Performed(ctx context.Context, op Operation, names ...string) error
}

// Dropped is one namespace that a purge dropped: its kind and the name that the registry
// holds for it.
type Dropped struct {
	Kind Kind
	Name string
}

// Purge is what durablePurge serves: the consumer-bound entry point of a purge by scope and
// tenant. The open key durable does not serve it (ADR-064 decisions 9 and 32; ADR-042 decision 1).
type Purge interface {
	// Purge drops every namespace of scope, a plugin id or the id of an installed
	// artifact, for tenant, and returns what the registry held of them, nothing for a
	// scope that it does not know or has purged. It refuses a scope with a row in the
	// composition (ErrInUse), and a recorded kind with no reconciler or an external
	// namespace that is neither purged nor cleared, which it names (ErrNoReconciler), and one
	// while it does not lead (ErrNotLeading), and changes nothing then. After any other error the records
	// stay, and the same call finishes the purge. It ends with ctx (ADR-042 decisions 2 to 6).
	Purge(ctx context.Context, scope, tenant string) ([]Dropped, error)
	// Cleared records that an operator cleared the external namespaces names of scope and
	// tenant by hand, by whom and when, so that no purge waits for them. It refuses a scope
	// with a row in the composition (ErrInUse) and a name that is not on record
	// (ErrNotRecorded), and records nothing then (ADR-042 decision 11; added at 0.2).
	Cleared(ctx context.Context, scope, tenant, by string, names ...string) error
}

// MigrationKind marks one SQL migration file expand or contract (ADR-064
// decision 27). At S3 check 1 and the leader refuse a contract migration.
type MigrationKind string

const (
	MigrationExpand   MigrationKind = "expand"
	MigrationContract MigrationKind = "contract"
)

// Migration is one ordered migration file of a schema. SQL is the file's text,
// embedded in the plugin's package; the manifest entry carries its version and
// kind. Under ADR-064 decisions 27 and 28, launch.ModuleSchemas serves the files
// as an fs.FS to the durable leader, which applies each version in one migration
// transaction through migrationSql.
type Migration struct {
	Version int
	Kind    MigrationKind
	SQL     string
}

// MigrationStep is one version of a schema, applied in one migration transaction.
type MigrationStep struct {
	Schema  string // the derived schema; the search path is fixed to it
	Role    string // the plugin role durable created
	Version int    // the version that the migrator brings the schema to
}

// Migrator is the static migrator of a schema, the one exception for a provider
// whose tables are made by its own library, such as the jobs provider's River line
// (ADR-064 decision 27). durable calls it once per version, each time in a migration
// transaction of its own under the migration owner, since a library's line may hold
// versions that the database refuses in one transaction. It grants step.Role what the
// provider needs; it is linked into the module table and is not manifest data. sql.Tx
// keeps this package driver-free (ADR-064 decision 22).
type Migrator func(ctx context.Context, tx sql.Tx, step MigrationStep) error

// Schema is the schema a plugin owns (ADR-064 decisions 26 and 27). Its name is
// derived from the plugin id in boot and durable; the catalog holds its typed
// operations from sdk/def/sql/v0. Line is the migration line of the library whose
// migrator applies the schema, set exactly when Migrator is; Version is then a version
// of that line, and each of Migrations holds a version and a mark and no SQL.
type Schema struct {
	Version        int
	Line           string
	Migrations     []Migration
	Catalog        sql.Catalog
	PlatformTables []string
	Migrator       Migrator
}

// QueueClass is one of the eight queue classes of 03-c3-kernel.md §8.2
// (ADR-064 decision 11).
type QueueClass string

const (
	QueueIngest      QueueClass = "ingest"
	QueueNotify      QueueClass = "notify"
	QueueInvestigate QueueClass = "investigate"
	QueueRemediate   QueueClass = "remediate"
	QueueReconcile   QueueClass = "reconcile"
	QueueCompliance  QueueClass = "compliance"
	QueueDeliver     QueueClass = "deliver"
	QueueReport      QueueClass = "report"
)

func (q QueueClass) valid() bool {
	return slices.Contains([]QueueClass{QueueIngest, QueueNotify, QueueInvestigate, QueueRemediate, QueueReconcile, QueueCompliance, QueueDeliver, QueueReport}, q)
}

// JobKind is one job kind of the plugin's derived job-kind prefix, with its queue
// class (ADR-064 decision 11).
type JobKind struct {
	Name  string
	Class QueueClass
}

// Sidecar is one sidecar instance the plugin owns. Check 1 refuses the entry until the
// host sidecars provider reconciles it (S4b/S9b; ADR-064 decision 26).
type Sidecar struct{ Name string }

// External is one external step of the plugin: it creates and purges, outside the
// platform, what the name stands for (ADR-064 decision 26; ADR-042 decision 11).
type External struct{ Name string }

// DefinitionOwned declares a namespace owned by a definition, by reference to the
// definition's key: the name and SQL are fixed by that definition (ADR-064
// decision 26). Namespace is the value that the definition exports, from which Entries
// fills the name, the version and the digest of the manifest entry. Its first instance
// is the outbox of events (decision 12), in group 3.
type DefinitionOwned struct {
	Key       kernel.AnyKey
	Namespace Namespace
}

// Spec is the value of plugin.Spec.Durable: the namespaces a plugin declares
// (ADR-064 decision 26). The zero Spec declares nothing.
type Spec struct {
	Schema          *Schema
	KV              bool
	Blob            bool
	JobKinds        []JobKind
	Secrets         bool
	Sidecars        []Sidecar
	External        []External
	DefinitionOwned []DefinitionOwned
}

var (
	identRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	nameRE  = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
)

func validIdent(s string) bool { return len(s) > 0 && len(s) <= 63 && identRE.MatchString(s) }

// validate checks the declarations and returns the catalog digest when a schema is
// present.
func (s Spec) validate() (string, error) {
	bad := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("%w: %s", ErrSpec, fmt.Sprintf(format, a...))
	}
	var digest string
	if s.Schema != nil {
		sc := s.Schema
		if sc.Version < 1 {
			return bad("schema version %d is not positive", sc.Version)
		}
		if len(sc.Migrations) != sc.Version {
			return bad("schema version %d needs %d migrations, got %d", sc.Version, sc.Version, len(sc.Migrations))
		}
		if sc.Migrator == nil && sc.Line != "" {
			return bad("migration line %q without a migrator", sc.Line)
		}
		if sc.Migrator != nil && (len(sc.Line) > 63 || !nameRE.MatchString(sc.Line)) {
			return bad("migration line %q of the migrator is not a lowercase identifier", sc.Line)
		}
		for i, m := range sc.Migrations {
			if m.Version != i+1 {
				return bad("migration %d has version %d; versions are contiguous from 1", i, m.Version)
			}
			if m.Kind != MigrationExpand && m.Kind != MigrationContract {
				return bad("migration %d has no expand or contract mark", m.Version)
			}
			if sc.Migrator == nil && m.SQL == "" {
				return bad("migration %d holds no SQL", m.Version)
			}
			if sc.Migrator != nil && m.SQL != "" {
				return bad("migration %d holds SQL beside a migrator", m.Version)
			}
		}
		d, err := sc.Catalog.Digest()
		if err != nil {
			return bad("catalog: %v", err)
		}
		digest = d
		seen := map[string]bool{}
		for _, t := range sc.PlatformTables {
			if !validIdent(t) {
				return bad("platform table %q is not a lowercase SQL identifier of at most 63 bytes", t)
			}
			if seen[t] {
				return bad("platform table %q is repeated", t)
			}
			seen[t] = true
		}
	}
	jobs := make([]string, len(s.JobKinds))
	for i, j := range s.JobKinds {
		if jobs[i] = j.Name; !j.Class.valid() {
			return bad("job kind %q has unknown queue class %q", j.Name, j.Class)
		}
	}
	for what, names := range map[string][]string{
		"job kind": jobs,
		"sidecar":  names(s.Sidecars),
		"external": names(s.External),
	} {
		seen := map[string]bool{}
		for _, n := range names {
			if len(n) == 0 || len(n) > 63 || !nameRE.MatchString(n) {
				return bad("%s name %q is not a lowercase identifier", what, n)
			}
			if seen[n] {
				return bad("%s %q is repeated", what, n)
			}
			seen[n] = true
		}
	}
	for _, d := range s.DefinitionOwned {
		if d.Key == nil || d.Key.Name() == "" {
			return bad("definition-owned namespace has no definition key")
		}
		if err := d.Namespace.Validate(); err != nil {
			return "", err
		}
		if d.Namespace.Key.Name() != d.Key.Name() || d.Namespace.Key.Major() != d.Key.Major() {
			return bad("definition-owned namespace of %q refers to the namespace of %q", d.Key.Name(), d.Namespace.Key.Name())
		}
	}
	return digest, nil
}

func names[T ~struct{ Name string }](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = struct{ Name string }(x).Name
	}
	return out
}

// Entries returns the manifest's durable entries as plain data, sorted and
// validated (ADR-064 decisions 26 and 27). The manifest shape is finalized by the
// ADR-048 addition in group 1; this is the in-process shape boot's reader accepts.
func (s Spec) Entries() ([]any, error) {
	digest, err := s.validate()
	if err != nil {
		return nil, err
	}
	out := []any{}
	if s.Schema != nil {
		sc := s.Schema
		tables, migrations := make([]any, len(sc.PlatformTables)), make([]any, len(sc.Migrations))
		for i, m := range sc.Migrations {
			migrations[i] = map[string]any{"kind": string(m.Kind), "version": int64(m.Version)}
		}
		ts := slices.Clone(sc.PlatformTables)
		sort.Strings(ts)
		for i, t := range ts {
			tables[i] = t
		}
		e := map[string]any{
			"kind": "schema", "version": int64(sc.Version), "migrator": sc.Migrator != nil,
			"migrations": migrations, "catalog": digest, "platformTables": tables,
		}
		if sc.Migrator != nil {
			e["line"] = sc.Line
		}
		out = append(out, e)
	}
	if s.KV {
		out = append(out, map[string]any{"kind": "kv"})
	}
	if s.Blob {
		out = append(out, map[string]any{"kind": "blob"})
	}
	jobs := slices.Clone(s.JobKinds)
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Name < jobs[j].Name })
	for _, j := range jobs {
		out = append(out, map[string]any{"kind": "jobKind", "name": j.Name, "class": string(j.Class)})
	}
	if s.Secrets {
		out = append(out, map[string]any{"kind": "secretScope"})
	}
	for i, ns := range [][]string{names(s.Sidecars), names(s.External)} {
		sort.Strings(ns)
		for _, n := range ns {
			out = append(out, map[string]any{"kind": []string{"sidecar", "external"}[i], "name": n})
		}
	}
	defs := slices.Clone(s.DefinitionOwned)
	sort.Slice(defs, func(i, j int) bool { return defs[i].Key.Name() < defs[j].Key.Name() })
	for _, d := range defs {
		digest, err := d.Namespace.Digest()
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"kind": "definitionOwned", "key": d.Key.Name(),
			"name": d.Namespace.Name, "version": int64(d.Namespace.Version), "digest": digest})
	}
	return out, nil
}
