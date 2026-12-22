// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

// Provider names the two roles of a plugin that provides the definition of a namespace
// (ADR-064 decision 23).
type Provider struct{ Role, MaintenanceRole string }

// ApplyNamespace creates a definition-owned namespace, or brings it to the version of ns,
// in the three steps of ADR-064 decision 12: a role transaction makes the writer role and
// lets the migration owner enter it, one migration transaction for each version makes the
// tables and, as the writer role, the functions, and a role transaction takes the writer
// role from the owner again. The last step also ends a run that stopped before it, so a
// call after a crash leaves nobody who can enter the writer role. A namespace that a newer
// binary has taken further is left as it is (decision 21). durable and sqlfake share it.
func ApplyNamespace(ctx context.Context, m MigrationSQL, prefix string, ns durable.Namespace) (version int, err error) {
	w, err := writerOf(prefix, ns)
	if err != nil {
		return 0, err
	}
	digest, err := ns.Digest()
	if err != nil {
		return 0, err
	}
	for i, step := range ns.Steps {
		if err := checkStep(step); err != nil {
			return 0, fmt.Errorf("namespace %s, version %d: %w", ns.Name, i+1, err)
		}
	}
	spec := SchemaSpec{Name: ns.Name, Role: w.role, PlatformTables: ns.PlatformTables}
	entered := false
	err = m.MigrationTx(ctx, ns.Name, func(tx pgx.Tx) (err error) {
		if tx == nil { // the in-memory SQL fake
			version = ns.Version
			return nil
		}
		if entered, err = w.entered(ctx, tx); err != nil {
			return err
		}
		version, err = recordedVersion(ctx, PGXSession(tx), spec, ns.Version, digest)
		return err
	})
	if err == nil && version < ns.Version {
		err = w.enter(ctx, m)
		entered = entered || err == nil
	}
	for err == nil && version < ns.Version {
		if err = m.MigrationTx(ctx, ns.Name, func(tx pgx.Tx) error { return w.apply(ctx, tx, spec, ns, version+1, digest) }); err == nil {
			version++
		}
	}
	if entered {
		err = errors.Join(err, w.leave(ctx, m))
	}
	return version, err
}

// checkStep holds a version to what each of its files may do: the tables are made as any
// migration, and only functions are made as the writer role.
func checkStep(step durable.NamespaceStep) error {
	if err := CheckMigrationSQL(step.Tables, nil); err != nil {
		return err
	}
	for _, st := range splitStatements(stripSQL(step.Functions)) {
		toks := sqlTokens(st)
		if len(toks) != 0 && !slices.Equal(toks[:min(4, len(toks))], []string{"create", "or", "replace", "function"}) {
			return fmt.Errorf("%w: the functions of a namespace hold a statement that is no CREATE OR REPLACE FUNCTION: %.40s", ErrMigration, strings.TrimSpace(st))
		}
	}
	return nil
}

// writer is the writer role of a namespace and the owner that enters it to make functions.
type writer struct{ prefix, role, owner, schema string }

func writerOf(prefix string, ns durable.Namespace) (w writer, err error) {
	if err := ns.Validate(); err != nil {
		return w, err
	}
	w.prefix, w.schema = prefix, ns.Name
	if w.role, err = RoleName(prefix, RoleKindWriter, ns.Name); err != nil {
		return w, err
	}
	w.owner, err = BootstrapRole(prefix, PrincipalMigrationOwner)
	return w, err
}

// entered reports whether the owner can enter the writer role.
func (w writer) entered(ctx context.Context, tx pgx.Tx) (member bool, err error) {
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_auth_members m JOIN pg_roles w ON w.oid = m.roleid
		JOIN pg_roles o ON o.oid = m.member WHERE w.rolname = $1 AND o.rolname = $2)`, w.role, w.owner).Scan(&member)
	return member, err
}

func (w writer) enter(ctx context.Context, m MigrationSQL) error {
	return m.RoleTx(ctx, func(tx pgx.Tx) error {
		exists, err := roleExists(ctx, tx, w.role)
		if err != nil {
			return err
		}
		s := PGXSession(tx)
		if !exists {
			if err := s.Exec(ctx, "CREATE ROLE "+quoteIdent(w.role)+" NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"); err != nil {
				return err
			}
		}
		return w.tell(ctx, s, "GRANT "+quoteIdent(w.role)+" TO "+quoteIdent(w.owner)+" WITH INHERIT FALSE, SET TRUE, ADMIN FALSE")
	})
}

// leave takes the writer role from the owner, also when ctx has ended meanwhile.
func (w writer) leave(ctx context.Context, m MigrationSQL) error {
	return Finish(ctx, func(ctx context.Context) error {
		return m.RoleTx(ctx, func(tx pgx.Tx) error {
			return w.tell(ctx, PGXSession(tx), "REVOKE "+quoteIdent(w.role)+" FROM "+quoteIdent(w.owner))
		})
	})
}

// tell runs the last statements of a transaction and notifies the version channel, as every
// role and migration transaction of the leader does (ADR-064 decision 8).
func (w writer) tell(ctx context.Context, s Session, stmts ...string) error {
	for _, st := range stmts {
		if err := s.Exec(ctx, st); err != nil {
			return err
		}
	}
	return s.Exec(ctx, NotifyVersionSQL, VersionChannel, w.schema)
}

// apply makes one version in a migration transaction of the owner. The maintenance roles of
// the providers that hold rights now get their policy on a table that the version adds.
func (w writer) apply(ctx context.Context, tx pgx.Tx, spec SchemaSpec, ns durable.Namespace, version int, digest string) error {
	s, step := PGXSession(tx), ns.Steps[version-1]
	policies, err := s.Policies(ctx, ns.Name)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if strings.HasPrefix(p.Name, w.prefix+string(RoleKindMaintenance)+"_") && !slices.Contains(spec.MaintenanceRoles, p.Name) {
			spec.MaintenanceRoles = append(spec.MaintenanceRoles, p.Name)
		}
	}
	if err := runFile(ctx, s, spec, step.Tables); err != nil {
		return fmt.Errorf("apply version %d of namespace %s: %w", version, ns.Name, err)
	}
	if err := protect(ctx, s, spec); err != nil {
		return fmt.Errorf("version %d of namespace %s: %w", version, ns.Name, err)
	}
	versionTable, err := VersionTableStatements(ns.Name, w.role)
	if err != nil {
		return err
	}
	tables, err := s.Tables(ctx, ns.Name)
	if err != nil {
		return err
	}
	schema, role, owner := quoteIdent(ns.Name), quoteIdent(w.role), quoteIdent(w.owner)
	stmts := []string{
		versionTable[0], // the grant that follows it is for the role of a provider
		"GRANT USAGE, CREATE ON SCHEMA " + schema + " TO " + role,
	}
	for _, table := range slices.Sorted(maps.Keys(ns.WriterRights)) {
		// A right may be on a table that a later version makes.
		if version == ns.Version || slices.ContainsFunc(tables, func(t TableState) bool { return t.Name == table }) {
			stmts = append(stmts, "GRANT "+ns.WriterRights[table]+" ON "+schema+"."+quoteIdent(table)+" TO "+role)
		}
	}
	// The policy binds the writer role. runFile has it refused where it would filter, and
	// PostgreSQL plans the body of a function when it makes it.
	stmts = append(stmts, "SET LOCAL row_security = on", "SET LOCAL ROLE "+role, inBlock(step.Functions),
		"REVOKE ALL ON ALL FUNCTIONS IN SCHEMA "+schema+" FROM PUBLIC",
		"GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA "+schema+" TO "+owner+" WITH GRANT OPTION",
		"SET LOCAL ROLE "+owner, "REVOKE CREATE ON SCHEMA "+schema+" FROM "+role)
	for _, st := range stmts {
		if err := s.Exec(ctx, st); err != nil {
			return fmt.Errorf("version %d of namespace %s: %w", version, ns.Name, err)
		}
	}
	if err := record(ctx, s, spec, version, digest); err != nil {
		return err
	}
	return w.tell(ctx, s)
}

// GrantNamespace gives a provider what ns lays down for its two roles, and its maintenance
// role the policy that admits it for every tenant, in one migration transaction. It adds
// and never takes: a provider keeps what a newer binary granted.
func GrantNamespace(ctx context.Context, m MigrationSQL, prefix string, ns durable.Namespace, p Provider) error {
	w, err := writerOf(prefix, ns)
	if err != nil {
		return err
	}
	return w.change(ctx, m, func(tx pgx.Tx, s Session) error {
		tables, err := s.Tables(ctx, ns.Name)
		if err != nil {
			return err
		}
		policies, err := s.Policies(ctx, ns.Name)
		if err != nil {
			return err
		}
		var stmts []string
		for _, r := range []struct {
			role   string
			rights durable.ProviderRights
		}{{p.Role, ns.Caller}, {p.MaintenanceRole, ns.Maintain}} {
			role, err := ident(r.role)
			if err != nil {
				return err
			}
			schema := quoteIdent(ns.Name)
			stmts = append(stmts, "GRANT USAGE ON SCHEMA "+schema+" TO "+role)
			for _, f := range r.rights.Execute {
				stmts = append(stmts, "GRANT EXECUTE ON FUNCTION "+schema+"."+f+" TO "+role)
			}
			for _, table := range slices.Sorted(maps.Keys(r.rights.Tables)) {
				stmts = append(stmts, "GRANT "+r.rights.Tables[table]+" ON "+schema+"."+quoteIdent(table)+" TO "+role)
			}
		}
		for _, t := range tables {
			// One that is there is left alone, since making it locks the table.
			if want := maintenancePolicy(p.MaintenanceRole); t.RowSecurity && !t.Partition && !policyPresent(policies, t.Name, want) {
				st, err := CreatePolicySQL(ns.Name, t.Name, want)
				if err != nil {
					return err
				}
				stmts = append(stmts, st)
			}
		}
		return w.tell(ctx, s, stmts...)
	})
}

// RevokeNamespace takes from a provider every right and policy that it holds in the
// namespace, in one migration transaction, whichever version gave them. A role that is
// gone holds nothing. Like ApplyNamespace it ends a run that stopped before its last step.
func RevokeNamespace(ctx context.Context, m MigrationSQL, prefix string, ns durable.Namespace, p Provider) error {
	w, err := writerOf(prefix, ns)
	if err != nil {
		return err
	}
	entered := false
	err = w.change(ctx, m, func(tx pgx.Tx, s Session) (err error) {
		if entered, err = w.entered(ctx, tx); err != nil {
			return err
		}
		policies, err := s.Policies(ctx, ns.Name)
		if err != nil {
			return err
		}
		var stmts []string
		schema := quoteIdent(ns.Name)
		for _, name := range []string{p.Role, p.MaintenanceRole} {
			role, err := ident(name)
			if err != nil {
				return err
			}
			if exists, err := roleExists(ctx, tx, name); err != nil {
				return err
			} else if !exists {
				continue
			}
			for _, on := range []string{"ALL TABLES IN SCHEMA ", "ALL FUNCTIONS IN SCHEMA ", "SCHEMA "} {
				stmts = append(stmts, "REVOKE ALL ON "+on+schema+" FROM "+role)
			}
			for _, pol := range policies {
				if pol.Name == name {
					stmts = append(stmts, "DROP POLICY "+role+" ON "+schema+"."+quoteIdent(pol.Table))
				}
			}
		}
		return w.tell(ctx, s, stmts...)
	})
	if entered {
		err = errors.Join(err, w.leave(ctx, m))
	}
	return err
}

// deadlocks bounds how often change runs a transaction that PostgreSQL ended.
const deadlocks = 5

// change runs fn in one migration transaction of the namespace. A policy is made and
// dropped under a lock on its table, taken table by table while the relay and the callers
// of another provider work, so the two can wait for each other: PostgreSQL then ends one
// transaction, and this one runs again.
func (w writer) change(ctx context.Context, m MigrationSQL, fn func(pgx.Tx, Session) error) (err error) {
	for range deadlocks {
		err = m.MigrationTx(ctx, w.schema, func(tx pgx.Tx) error {
			if tx == nil { // the in-memory SQL fake
				return nil
			}
			return fn(tx, PGXSession(tx))
		})
		if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "40P01" { // deadlock_detected
			return err
		}
	}
	return err
}

func roleExists(ctx context.Context, tx pgx.Tx, role string) (exists bool, err error) {
	err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists)
	return exists, err
}
