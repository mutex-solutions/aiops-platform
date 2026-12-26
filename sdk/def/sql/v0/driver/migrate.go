// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

type Mark string

const (
	Expand   Mark = "expand"
	Contract Mark = "contract"
)

type Migration struct {
	Version int
	Mark    Mark
	Name    string
	SQL     string
}

var migrationNameRE = regexp.MustCompile(`^([0-9]+)_(expand|contract)(?:_([a-z0-9_]+))?\.sql$`)

func ParseMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("%w: read migrations: %v", ErrMigration, err)
	}
	var out []Migration
	seen := map[int]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := migrationNameRE.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("%w: %s is not named <version>_<expand|contract>[_<name>].sql", ErrMigration, e.Name())
		}
		v, err := strconv.Atoi(m[1])
		if err != nil || v < 1 {
			return nil, fmt.Errorf("%w: %s has invalid version %q", ErrMigration, e.Name(), m[1])
		}
		if seen[v] {
			return nil, fmt.Errorf("%w: version %d is repeated", ErrMigration, v)
		}
		seen[v] = true
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("%w: read %s: %v", ErrMigration, e.Name(), err)
		}
		text := string(b)
		if err := CheckMigrationSQL(text, nil); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrMigration, e.Name(), err)
		}
		out = append(out, Migration{Version: v, Mark: Mark(m[2]), Name: e.Name(), SQL: text})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("%w: versions are not contiguous from 1: %d is at position %d", ErrMigration, m.Version, i+1)
		}
	}
	return out, nil
}

func CheckMigrationSQL(src string, ownedRoles []string) error {
	stmts := splitStatements(stripSQL(src))
	for _, st := range stmts {
		toks := sqlTokens(st)
		for i := 0; i+1 < len(toks); i++ {
			if toks[i] == "reset" && toks[i+1] == "role" {
				return fmt.Errorf("%w: migration runs RESET ROLE", ErrMigration)
			}
			// A statement that writes rows has a SET of its own, of a column that role may name.
			if !slices.Contains([]string{"insert", "update", "merge", "with"}, toks[0]) && (toks[i] == "set" && toks[i+1] == "role" ||
				toks[i] == "set" && (toks[i+1] == "local" || toks[i+1] == "session") && i+2 < len(toks) && toks[i+2] == "role") {
				return fmt.Errorf("%w: migration switches role", ErrMigration)
			}
			if toks[i] == "session" && toks[i+1] == "authorization" {
				return fmt.Errorf("%w: migration sets session authorization", ErrMigration)
			}
		}
		if len(toks) >= 2 && (toks[0] == "create" || toks[0] == "alter" || toks[0] == "drop") &&
			(toks[1] == "role" || toks[1] == "user" || toks[1] == "group") {
			return fmt.Errorf("%w: migration runs role DDL", ErrMigration)
		}
		if len(toks) > 2 && toks[0] == "alter" && toks[1] == "table" {
			tableAt := 2
			if tableAt+1 < len(toks) && toks[tableAt] == "if" && toks[tableAt+1] == "exists" {
				tableAt += 2
			}
			if tableAt < len(toks) && toks[tableAt] == "only" {
				tableAt++
			}
			table := toks[2]
			if tableAt < len(toks) {
				table = toks[tableAt]
			}
			table = strings.Trim(table, `"`)
			for i := 2; i+1 < len(toks); i++ {
				if toks[i] == "no" && i+4 < len(toks) && toks[i+1] == "force" && toks[i+2] == "row" && toks[i+3] == "level" && toks[i+4] == "security" {
					return fmt.Errorf("%w: migration runs NO FORCE ROW LEVEL SECURITY on table %s", ErrMigration, table)
				}
				if toks[i] == "disable" && i+3 < len(toks) && toks[i+1] == "row" && toks[i+2] == "level" && toks[i+3] == "security" {
					return fmt.Errorf("%w: migration runs DISABLE ROW LEVEL SECURITY on table %s", ErrMigration, table)
				}
			}
		}
		if len(toks) > 0 && toks[0] == "grant" {
			to, on := -1, -1
			for i, t := range toks {
				if t == "to" && to < 0 {
					to = i
				}
				if t == "on" && on < 0 {
					on = i
				}
			}
			if to > 1 && (on < 0 || on > to) {
				for _, r := range strings.Split(stmtRoleList(toks[1:to]), ",") {
					r = strings.Trim(strings.TrimSpace(r), `"`)
					if r != "" && !slices.Contains(ownedRoles, r) {
						return fmt.Errorf("%w: migration grants role %q it does not own", ErrMigration, r)
					}
				}
			}
		}
	}
	return nil
}

func stmtRoleList(toks []string) string { return strings.Join(toks, " ") }

func stripSQL(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "--"):
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case strings.HasPrefix(s[i:], "/*"):
			depth := 1
			i += 2
			for i < len(s) && depth > 0 {
				if strings.HasPrefix(s[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(s[i:], "*/") {
					depth--
					i += 2
				} else {
					i++
				}
			}
			b.WriteByte(' ')
		case s[i] == '\'':
			i++
			for i < len(s) {
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			b.WriteString(" '' ")
		case s[i] == '"':
			i++
			for i < len(s) && s[i] != '"' {
				i++
			}
			if i < len(s) {
				i++
			}
			b.WriteString(" ident ")
		case s[i] == '$':
			j := i + 1
			for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9') {
				j++
			}
			if j < len(s) && s[j] == '$' {
				tag := s[i : j+1]
				if end := strings.Index(s[j+1:], tag); end >= 0 {
					i = j + 1 + end + len(tag)
					b.WriteString(" '' ")
					continue
				}
			}
			b.WriteByte(s[i])
			i++
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

func splitStatements(s string) []string {
	return strings.Split(s, ";")
}

func sqlTokens(st string) []string {
	st = strings.ToLower(st)
	var out []string
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range st {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '"' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

type SchemaSpec struct {
	Name           string
	Role           string
	PlatformTables []string
	// MaintenanceRoles are those that a policy admits for every tenant: the one of a
	// participant, or those of the providers on a definition-owned namespace.
	MaintenanceRoles []string
	OwnedRoles       []string
}

type ApplyOptions struct {
	CatalogDigest string
}

type Session interface {
	Exec(ctx context.Context, query string, args ...any) error
	AppliedVersion(ctx context.Context, schema string) (version int, digest string, ok bool, err error)
	Tables(ctx context.Context, schema string) ([]TableState, error)
	Policies(ctx context.Context, schema string) ([]PolicyState, error)
	// Functions reports whether the schema holds a function or a procedure.
	Functions(ctx context.Context, schema string) (bool, error)
	// Views returns the views of the schema, and none on a server that has no role reader. One that reads a
	// table with no tenant policy, or calls a function of a plugin, is ErrRLS.
	Views(ctx context.Context, schema, reader string) ([]string, error)
}

// Source is what makes the versions of a schema: SQL files, or the static migrator of a
// library (ADR-064 decision 27). Digest is the digest of the schema's catalog.
type Source struct {
	Version  int
	Digest   string
	Files    []Migration      // one for each version, without a Migrator
	Migrator durable.Migrator // or nil
}

// ApplySchema brings a schema to the version that src declares, each version in one
// migration transaction of its own, which begin opens (ADR-064 decision 27). It returns
// the version and the digest that the last committed transaction left, also with the
// error of a later one, so a run that stops goes on from there. A schema that a newer
// binary has taken further is left as it is (decision 21). durable and sqlfake share it.
func ApplySchema(ctx context.Context, begin func(func(pgx.Tx) error) error, spec SchemaSpec, src Source) (version int, digest string, err error) {
	if files := len(src.Files); src.Migrator == nil && files != src.Version || src.Migrator != nil && files != 0 {
		return 0, "", fmt.Errorf("%w: schema %s declares version %d and has %d files", ErrMigration, spec.Name, src.Version, files)
	}
	for {
		var at int
		var recorded string
		static := &staticTx{}
		err := begin(func(tx pgx.Tx) (err error) {
			s := PGXSession(tx)
			static.tx = tx
			if src.Migrator == nil {
				_, err = ApplyMigrations(ctx, s, spec, src.Files, ApplyOptions{CatalogDigest: src.Digest})
			} else {
				_, err = ApplyStatic(ctx, s, spec, src.Version, src.Digest, func(v int) error {
					return src.Migrator(ctx, static, durable.MigrationStep{Schema: spec.Name, Role: spec.Role, Version: v})
				})
			}
			if err == nil {
				at, recorded, _, err = s.AppliedVersion(ctx, spec.Name)
			}
			return err
		})
		static.finish(err == nil)
		if err != nil {
			return version, digest, err
		}
		if version, digest = at, recorded; version >= src.Version {
			return version, digest, nil
		}
	}
}

// ApplyMigrations applies the next version of a schema made from SQL files and returns the
// version that the schema then has: a caller gives each version a migration transaction of
// its own and calls again until it is len(ms) (ADR-064 decision 27). The file reaches the
// rows of every tenant. The call ends with row-level security, its check and the data
// grants, at the last version as well, so that a role made since gets them. A schema past
// len(ms) is left as it is (decision 21).
func ApplyMigrations(ctx context.Context, s Session, spec SchemaSpec, ms []Migration, opts ApplyOptions) (int, error) {
	ver, err := recordedVersion(ctx, s, spec, len(ms), opts.CatalogDigest)
	if err != nil || ver > len(ms) {
		return ver, err
	}
	next := ver
	if ver < len(ms) {
		m := ms[ver]
		if m.Version != ver+1 {
			return ver, fmt.Errorf("%w: expected version %d, got %d", ErrMigration, ver+1, m.Version)
		}
		if err := CheckMigrationSQL(m.SQL, spec.OwnedRoles); err != nil {
			return ver, fmt.Errorf("%w: version %d: %v", ErrMigration, m.Version, err)
		}
		if err := makeVersionTable(ctx, s, spec); err != nil {
			return ver, err
		}
		if err := runFile(ctx, s, spec, m.SQL); err != nil {
			return ver, fmt.Errorf("apply migration %d: %w", m.Version, err)
		}
		next = m.Version
	}
	if err := protect(ctx, s, spec); err != nil {
		return ver, fmt.Errorf("version %d: %w", next, err)
	}
	if err := GrantSchema(ctx, s, spec); err != nil {
		return ver, err
	}
	if next == ver {
		return ver, nil
	}
	if err := record(ctx, s, spec, next, opts.CatalogDigest); err != nil {
		return ver, err
	}
	return next, s.Exec(ctx, NotifyVersionSQL, VersionChannel, spec.Name)
}

// ApplyStatic applies the next version of a schema that a static migrator makes and
// returns the version that the schema then has, as ApplyMigrations does: it calls step
// with that version and records it. The schema keeps what the migrator makes: no policy,
// catalog check or grant is written (ADR-064 decision 27). Only the declared version is
// notified, since no view waits for one on the way.
func ApplyStatic(ctx context.Context, s Session, spec SchemaSpec, version int, digest string, step func(version int) error) (int, error) {
	ver, err := recordedVersion(ctx, s, spec, version, digest)
	if err != nil || ver >= version {
		return ver, err
	}
	if err := makeVersionTable(ctx, s, spec); err != nil {
		return ver, err
	}
	if err := step(ver + 1); err != nil {
		return ver, fmt.Errorf("apply version %d: %w", ver+1, err)
	}
	if err := record(ctx, s, spec, ver+1, digest); err != nil {
		return ver, err
	}
	if ver+1 == version {
		return version, s.Exec(ctx, NotifyVersionSQL, VersionChannel, spec.Name)
	}
	return ver + 1, nil
}

// recordedVersion reads the version of a schema, 0 for none, and refuses a catalog that
// changed without one.
func recordedVersion(ctx context.Context, s Session, spec SchemaSpec, declared int, want string) (int, error) {
	if spec.Name == "" || spec.Role == "" {
		return 0, fmt.Errorf("%w: schema name and role are required", ErrMigration)
	}
	ver, digest, ok, err := s.AppliedVersion(ctx, spec.Name)
	if err != nil || !ok {
		return 0, err
	}
	if ver < 0 {
		return ver, fmt.Errorf("%w: schema %s has the recorded version %d", ErrMigration, spec.Name, ver)
	}
	if ver == declared && digest != "" && want != "" && digest != want {
		return ver, fmt.Errorf("%w: catalog digest of schema %s does not match the recorded one", ErrMigration, spec.Name)
	}
	return ver, nil
}

func makeVersionTable(ctx context.Context, s Session, spec SchemaSpec) error {
	stmts, err := VersionTableStatements(spec.Name, spec.Role)
	if err != nil {
		return err
	}
	for _, st := range stmts {
		if err := s.Exec(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

func record(ctx context.Context, s Session, spec SchemaSpec, version int, digest string) error {
	write, err := WriteVersionSQL(spec.Name)
	if err != nil {
		return err
	}
	return s.Exec(ctx, write, version, digest)
}

// runFile runs a file, which reads and writes the rows of every tenant. With row_security
// off PostgreSQL refuses a statement that a policy would filter, and runs it once FORCE is
// lifted from the tables, which protect writes again in the same transaction. That takes a
// lock on each table of the schema, so a file goes without it until PostgreSQL refuses: it
// alone knows what reads rows, such as the check of a new foreign key or the default of a
// new column. The refusal must reach the applier. A block or a function may catch it, and
// only those can, so a file has FORCE lifted from the start when it holds a statement on
// rows or a function, or when the schema holds a function that it may call. The end checks
// the deferred constraints, as no table that still has such a check to come can be altered.
func runFile(ctx context.Context, s Session, spec SchemaSpec, file string) error {
	if err := s.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return err
	}
	run := func() error {
		if err := s.Exec(ctx, inBlock(file)); err != nil {
			return err
		}
		return s.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE")
	}
	lift, err := s.Functions(ctx, spec.Name)
	if err != nil {
		return err
	}
	if !lift && !slices.ContainsFunc(sqlTokens(stripSQL(file)), func(t string) bool {
		return slices.Contains([]string{"select", "insert", "update", "delete", "merge", "do", "call", "function", "procedure", "routine"}, t)
	}) {
		if err := s.Exec(ctx, "SAVEPOINT aiops_file"); err != nil {
			return err
		}
		err := run()
		if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "42501" { // insufficient_privilege
			return err
		}
		if err := s.Exec(ctx, "ROLLBACK TO SAVEPOINT aiops_file"); err != nil {
			return err
		}
	}
	lifted, err := setForce(ctx, s, spec, " NO FORCE", func(t TableState) bool { return t.ForceRowSecurity })
	if err != nil {
		return err
	}
	if err := run(); err != nil {
		return err
	}
	// protect passes over a partition. One that had FORCE gets it back here, under the name
	// that the file left it.
	_, err = setForce(ctx, s, spec, " FORCE", func(t TableState) bool { return t.Partition && slices.Contains(lifted, t.ID) })
	return err
}

// setForce sets or lifts FORCE on the tables of the schema that which picks, and returns them.
func setForce(ctx context.Context, s Session, spec SchemaSpec, force string, which func(TableState) bool) (ids []uint32, err error) {
	tables, err := s.Tables(ctx, spec.Name)
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		if which(t) {
			if err := s.Exec(ctx, "ALTER TABLE "+quoteIdent(spec.Name)+"."+quoteIdent(t.Name)+force+" ROW LEVEL SECURITY"); err != nil {
				return nil, err
			}
			ids = append(ids, t.ID)
		}
	}
	return ids, nil
}

// protect writes row-level security on the tables of a schema and then checks them.
func protect(ctx context.Context, s Session, spec SchemaSpec) error {
	for _, end := range []func([]TableState, []PolicyState) error{
		func(ts []TableState, ps []PolicyState) error { return WriteRLS(ctx, s, spec, ts, ps) },
		func(ts []TableState, ps []PolicyState) error { return VerifyCatalog(spec, ts, ps) },
	} {
		tables, err := s.Tables(ctx, spec.Name)
		if err != nil {
			return err
		}
		policies, err := s.Policies(ctx, spec.Name)
		if err != nil {
			return err
		}
		if err := end(tables, policies); err != nil {
			return err
		}
	}
	return nil
}

// inBlock has PostgreSQL run the statements of a file inside one block, where it refuses
// each that would end the transaction. The quotes are random, so no file closes them.
func inBlock(file string) string {
	tag := rand.Text()
	return "DO $b" + tag + "$ BEGIN EXECUTE $f" + tag + "$" + file + "$f" + tag + "$; END $b" + tag + "$"
}

const (
	VersionTable   = "_aiops_schema_version"
	VersionChannel = "aiops_schema_version"
	TenantSetting  = "aiops.tenant"
	TenantPolicy   = "aiops_tenant_isolation"
)

const NotifyVersionSQL = `SELECT pg_notify($1, $2)`

func VersionTableStatements(schema, role string) ([]string, error) {
	qs, err := ident(schema)
	if err != nil {
		return nil, err
	}
	qr, err := ident(role)
	if err != nil {
		return nil, err
	}
	qt, _ := ident(VersionTable)
	return []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.%s (id integer PRIMARY KEY CHECK (id = 1), version integer NOT NULL, catalog_digest text NOT NULL)`, qs, qt),
		fmt.Sprintf(`GRANT SELECT ON TABLE %s.%s TO %s`, qs, qt, qr),
	}, nil
}

func WriteVersionSQL(schema string) (string, error) {
	qs, err := ident(schema)
	if err != nil {
		return "", err
	}
	qt, _ := ident(VersionTable)
	return fmt.Sprintf(`INSERT INTO %s.%s (id, version, catalog_digest) VALUES (1, $1, $2) ON CONFLICT (id) DO UPDATE SET version = EXCLUDED.version, catalog_digest = EXCLUDED.catalog_digest`, qs, qt), nil
}

func ReadVersionSQL(schema string) (string, error) {
	qs, err := ident(schema)
	if err != nil {
		return "", err
	}
	qt, _ := ident(VersionTable)
	return fmt.Sprintf(`SELECT version, catalog_digest FROM %s.%s WHERE id = 1`, qs, qt), nil
}

type TableState struct {
	ID               uint32 // the oid, which a rename keeps
	Name             string
	Partition        bool // of a table that carries the policies in its place
	HasTenantID      bool
	RowSecurity      bool
	ForceRowSecurity bool
}

type PolicyState struct {
	Table      string
	Name       string
	Command    string
	Permissive bool
	Roles      []string
	Using      string
	WithCheck  string
}

type Policy struct {
	Name       string
	Command    string
	Permissive bool
	Roles      []string
	Using      string
	WithCheck  string
}

const CatalogTablesQuery = `SELECT c.oid, c.relname, c.relispartition, c.relrowsecurity, c.relforcerowsecurity,
 EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)
 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relkind IN ('r','p')
 ORDER BY c.relname`

const CatalogPoliciesQuery = `SELECT c.relname, p.polname, p.polcmd::text, p.polpermissive,
 ARRAY(SELECT COALESCE(r.rolname, 'PUBLIC') FROM unnest(p.polroles) AS x(oid) LEFT JOIN pg_roles r ON r.oid = x.oid ORDER BY 1),
 COALESCE(pg_get_expr(p.polqual, p.polrelid), ''), COALESCE(pg_get_expr(p.polwithcheck, p.polrelid), '')
 FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 ORDER BY c.relname, p.polname`

// CatalogFunctionsQuery reports whether a schema holds a function or a procedure.
const CatalogFunctionsQuery = `SELECT EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1)`

// CatalogOpenViewsQuery returns the views of a schema that read a table with no forced row-level security, or
// that call a function which is not of PostgreSQL: it may read such a table as the owner of the schema.
// PostgreSQL records no dependency on what it pins, so the base tables of its catalog, which every login
// reads by itself, are not seen here.
const CatalogOpenViewsQuery = `SELECT ARRAY(SELECT DISTINCT c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 JOIN pg_rewrite r ON r.ev_class = c.oid JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
 LEFT JOIN pg_class t ON d.refclassid = 'pg_class'::regclass AND t.oid = d.refobjid AND t.oid <> c.oid
 WHERE n.nspname = $1 AND c.relkind = 'v' AND (d.refclassid IN ('pg_proc'::regclass, 'pg_operator'::regclass)
 OR NOT (t.relrowsecurity AND t.relforcerowsecurity) AND NOT (t.relkind = 'v' AND t.relnamespace = c.relnamespace)) ORDER BY 1)`

// CatalogViewsQuery returns the views of a schema where the server has the role.
const CatalogViewsQuery = `SELECT ARRAY(SELECT c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relkind = 'v' AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $2) ORDER BY 1)`

// TenantExpression is the tenant policy as PostgreSQL prints it. A transaction with no
// handle has the empty tenant, which is no tenant and equals no row's. A session of the reader login
// sets what it likes, and through a view it is of the tenant default whatever that is: the views read as
// the owner of the schema, so its own name is that of the session. No other role with that ending logs in.
const TenantExpression = `((tenant_id = NULLIF(current_setting('aiops.tenant'::text, true), ''::text)) AND ((tenant_id = 'default'::text) OR (SESSION_USER !~~ '%\_s\_reader\_login'::text)))`

func ExpectedPolicies(spec SchemaSpec, table string) []Policy {
	out := []Policy{{
		Name: TenantPolicy, Command: "*", Permissive: true, Roles: []string{"PUBLIC"},
		Using: TenantExpression, WithCheck: TenantExpression,
	}}
	for _, role := range spec.MaintenanceRoles {
		out = append(out, maintenancePolicy(role))
	}
	return out
}

// maintenancePolicy admits one maintenance role for every tenant. It has the name of the
// role, since a table of a definition-owned namespace carries one for each provider.
func maintenancePolicy(role string) Policy {
	return Policy{Name: role, Command: "*", Permissive: true, Roles: []string{role}, Using: "true", WithCheck: "true"}
}

func CreatePolicySQL(schema, table string, p Policy) (string, error) {
	qs, err := ident(schema)
	if err != nil {
		return "", err
	}
	qt, err := ident(table)
	if err != nil {
		return "", err
	}
	roles := make([]string, len(p.Roles))
	for i, r := range p.Roles {
		if r == "PUBLIC" {
			roles[i] = "PUBLIC"
			continue
		}
		q, err := ident(r)
		if err != nil {
			return "", err
		}
		roles[i] = q
	}
	return fmt.Sprintf(`CREATE POLICY %s ON %s.%s AS PERMISSIVE FOR ALL TO %s USING (%s) WITH CHECK (%s)`,
		quoteIdent(p.Name), qs, qt, strings.Join(roles, ", "), p.Using, p.WithCheck), nil
}

func quoteIdent(s string) string {
	if q, err := ident(s); err == nil {
		return q
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// GrantSchema grants only data access in the migration transaction. The version
// table stays owner-writable; maintenance cannot access platform tables. The reader login of the
// site may read each view of the schema and no table: a view reads as the owner of the schema, to
// whom the policy of the tables applies, and names the tenant default itself (ADR-064, the addition
// on the reader login).
func GrantSchema(ctx context.Context, s Session, spec SchemaSpec) error {
	tables, err := s.Tables(ctx, spec.Name)
	if err != nil {
		return err
	}
	schema := quoteIdent(spec.Name)
	for i, role := range append([]string{spec.Role}, spec.MaintenanceRoles...) {
		to := " TO " + quoteIdent(role)
		if err := s.Exec(ctx, "GRANT USAGE ON SCHEMA "+schema+to); err != nil {
			return err
		}
		for _, table := range tables {
			if table.Partition || table.Name == VersionTable || i > 0 && isPlatformTable(spec, table.Name) {
				continue
			}
			if err := s.Exec(ctx, "GRANT SELECT, INSERT, UPDATE, DELETE ON "+schema+"."+quoteIdent(table.Name)+to); err != nil {
				return err
			}
		}
		if err := s.Exec(ctx, "GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA "+schema+to); err != nil {
			return err
		}
	}
	prefix, ok := strings.CutSuffix(spec.Role, "p_"+spec.Name)
	reader, err := BootstrapRole(prefix, PrincipalReaderLogin)
	if !ok || err != nil {
		return nil // a role that is not of a site
	}
	views, err := s.Views(ctx, spec.Name, reader)
	if err != nil || len(views) == 0 {
		return err
	}
	for i, v := range views {
		views[i] = schema + "." + quoteIdent(v)
	}
	if err := s.Exec(ctx, "GRANT USAGE ON SCHEMA "+schema+" TO "+quoteIdent(reader)); err != nil {
		return err
	}
	return s.Exec(ctx, "GRANT SELECT ON "+strings.Join(views, ", ")+" TO "+quoteIdent(reader))
}

// WriteRLS protects every non-platform table, refusing foreign policies. The policy of the
// maintenance role stays on the tables of a plugin that is a participant no more: nothing
// is dropped before the purge, and an older binary, which finds the schema applied, still
// maintains them (ADR-064 decisions 21 and 28).
func WriteRLS(ctx context.Context, s Session, spec SchemaSpec, tables []TableState, policies []PolicyState) error {
	if err := refuseForeignPolicies(spec, tables, policies); err != nil {
		return err
	}
	qs, err := ident(spec.Name)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if exempt(spec, t) {
			continue
		}
		qt, err := ident(t.Name)
		if err != nil {
			return err
		}
		if !t.HasTenantID {
			return fmt.Errorf("%w: table %s lacks tenant_id", ErrRLS, t.Name)
		}
		if !t.RowSecurity {
			if err := s.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s.%s ENABLE ROW LEVEL SECURITY`, qs, qt)); err != nil {
				return err
			}
		}
		if !t.ForceRowSecurity {
			if err := s.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s.%s FORCE ROW LEVEL SECURITY`, qs, qt)); err != nil {
				return err
			}
		}
		for _, p := range ExpectedPolicies(spec, t.Name) {
			if policyPresent(policies, t.Name, p) {
				continue
			}
			stmt, err := CreatePolicySQL(spec.Name, t.Name, p)
			if err != nil {
				return err
			}
			if err := s.Exec(ctx, stmt); err != nil {
				return err
			}
		}
	}
	return nil
}

func isPlatformTable(spec SchemaSpec, table string) bool {
	return slices.Contains(spec.PlatformTables, table)
}

// exempt passes over the tables that get no policy: the platform tables, the version table
// and a partition. No role is granted a new partition, whose rows are reached through its
// parent, and one that was attached keeps the policies and FORCE that it had.
func exempt(spec SchemaSpec, t TableState) bool {
	return t.Partition || t.Name == VersionTable || isPlatformTable(spec, t.Name)
}

func refuseForeignPolicies(spec SchemaSpec, tables []TableState, policies []PolicyState) error {
	for _, p := range policies {
		if p.Table == VersionTable || isPlatformTable(spec, p.Table) {
			continue
		}
		ok := false
		own := spec
		if role, ok := formerMaintenance(spec); ok {
			own.MaintenanceRoles = []string{role}
		}
		for _, want := range ExpectedPolicies(own, p.Table) {
			if policyMatches(want, p) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("%w: table %s carries policy %s that the applier did not write", ErrRLS, p.Table, p.Name)
		}
	}
	return nil
}

// formerMaintenance names the maintenance role that a plugin had while it was a
// participant: the one of its plugin role's prefix and name (decision 23).
func formerMaintenance(spec SchemaSpec) (string, bool) {
	prefix, ok := strings.CutSuffix(spec.Role, "p_"+spec.Name)
	role, err := RoleName(prefix, RoleKindMaintenance, spec.Name)
	return role, len(spec.MaintenanceRoles) == 0 && ok && err == nil
}

func policyPresent(policies []PolicyState, table string, p Policy) bool {
	for _, got := range policies {
		if got.Table == table && policyMatches(p, got) {
			return true
		}
	}
	return false
}

func policyMatches(want Policy, got PolicyState) bool {
	return got.Name == want.Name && got.Command == want.Command && got.Permissive == want.Permissive &&
		slices.Equal(got.Roles, want.Roles) && got.Using == want.Using && got.WithCheck == want.WithCheck
}

// VerifyCatalog refuses a schema version whose non-platform table lacks tenant_id,
// row-level security, forced row-level security, or carries an unapproved policy
// (ADR-064 decision 27).
func VerifyCatalog(spec SchemaSpec, tables []TableState, policies []PolicyState) error {
	for _, t := range tables {
		if exempt(spec, t) {
			continue
		}
		if !t.HasTenantID {
			return fmt.Errorf("%w: table %s lacks tenant_id", ErrRLS, t.Name)
		}
		if !t.RowSecurity {
			return fmt.Errorf("%w: table %s lacks row-level security", ErrRLS, t.Name)
		}
		if !t.ForceRowSecurity {
			return fmt.Errorf("%w: table %s lacks FORCE ROW LEVEL SECURITY", ErrRLS, t.Name)
		}
		for _, p := range ExpectedPolicies(spec, t.Name) {
			if !policyPresent(policies, t.Name, p) {
				return fmt.Errorf("%w: table %s lacks policy %s", ErrRLS, t.Name, p.Name)
			}
		}
	}
	return refuseForeignPolicies(spec, tables, policies)
}
