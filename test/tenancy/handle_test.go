// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// schema is one that the release makes.
type schema struct {
	platform []string // the tables that hold rows of no tenant
	library  bool     // a library's migrator makes its tables, and no policy is on them (ADR-064 decision 27)
}

// schemas are those of the modules of the release and of the definitions that own one, and the
// plugins that declare one, all read from what the release embeds.
func schemas(t testing.TB) (out map[string]schema, plugins []string) {
	t.Helper()
	out = map[string]schema{events.OutboxName: {platform: events.Outbox.PlatformTables}, audit.ChainsName: {platform: audit.Chains.PlatformTables}}
	for _, m := range dist.Modules() {
		man, err := boot.ReadManifest("plugin.yaml of "+m.Plugin.ID, m.Manifest, boot.ManifestLenient)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range man.Durable {
			d, _ := v.(map[string]any)
			if d["kind"] != "schema" {
				continue
			}
			name, err := driver.DerivedName(man.ID)
			if err != nil {
				t.Fatal(err)
			}
			own := schema{library: d["migrator"] == true}
			tables, _ := d["platformTables"].([]any)
			for _, table := range tables {
				own.platform = append(own.platform, fmt.Sprint(table))
			}
			out[name] = own
			plugins = append(plugins, man.ID)
		}
	}
	return out, plugins
}

// shared are the tables of the platform that name a tenant by design: which tenants may use a workspace is
// read before there is a tenant (06-c3-chatops-oncall.md section 4).
var shared = []string{"chat_surface_slack.installation_grant"}

// N3. The release runs with every plugin that has tables. Each table that holds rows of tenants
// then has one of acme and a stray one of no tenant, and no role of the site that may read the
// table sees a row of it in a transaction with no handle. Under the handle of acme the same
// role sees the row of acme alone, so the count of none is that of the policy.
//
// The tables are read from the catalog of the database and the schemas from the manifests of the
// release, so a table that a later plugin brings is one of them. What sees more is held to its
// place: a maintenance role to the tables of its own provider, which sweeps and relays for every
// tenant, and the tables of River, on which no policy is, to the role of the queue and their owner.
func TestNoHandleSeesZeroRows(t *testing.T) {
	s := newSite(t)
	want, plugins := schemas(t)
	profile, enable, files := []string{"aiops-core", "aiops-base", "aiops-selfhost"}, "", map[string]string{}
	var shipped string // the rows that the profile has already
	for _, bundle := range profile {
		b, err := os.ReadFile("../../dist/bundles/" + bundle + "/bundle.yaml")
		if err != nil {
			t.Fatal(err)
		}
		shipped += string(b)
	}
	for _, id := range plugins {
		if strings.Contains(shipped, "plugin: "+id+"\n") || strings.Contains(shipped, "plugin: "+id+",") {
			continue
		}
		// The bundle of the plugin itself holds its row, disabled and with a config that it takes.
		_, name, _ := strings.Cut(id, "/")
		row, err := os.ReadFile(filepath.Join("..", "..", "plugins", name, "bundle.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		profile, enable = append(profile, name), enable+"- {id: "+name+", enabled: true}\n"
		files["bundles/"+name+"/bundle.yaml"] = string(row)
	}
	files["profiles/release/profile.yaml"] = "bundles: [" + strings.Join(profile, ", ") + "]\n"
	p := s.shipped("release", enable, files)
	s.until("the schemas of the release", `SELECT n.nspname::text FROM pg_namespace n
		WHERE n.nspname !~ '^pg_' AND n.nspname NOT IN ('information_schema', 'public') AND EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace = n.oid AND c.relkind = 'r')
		ORDER BY n.nspname::text COLLATE "C"`, slices.Sorted(maps.Keys(want))...)
	s.until("the saga of the first boot", sagas, "default"+made)
	p.ready("tenant-directory")
	p.stop()

	ctx := t.Context()
	conn, err := pgx.Connect(ctx, s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)                                                                  // the rows and the constraints that they would break
	if _, err := tx.Exec(ctx, "SET LOCAL session_replication_role = replica"); err != nil { // no foreign key is checked
		t.Fatal(err)
	}
	roles := names(t, tx, "SELECT rolname FROM pg_roles WHERE starts_with(rolname, $1) ORDER BY 1", s.db.RolePrefix)
	infrastructure := participants(t)
	probed := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		for _, table := range names(t, tx, "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY 1", name) {
			at := pgx.Identifier{name, table}.Sanitize()
			tenant := len(names(t, tx, "SELECT attname FROM pg_attribute WHERE attrelid = $1::regclass AND attname = 'tenant_id' AND NOT attisdropped", at)) == 1
			switch {
			case table == driver.VersionTable || slices.Contains(want[name].platform, table):
				if tenant && !slices.Contains(shared, name+"."+table) {
					t.Errorf("%s holds the rows of tenants and is declared as one of the platform", at)
				}
				continue
			case want[name].library:
				own, err := driver.RoleName(s.db.RolePrefix, driver.RoleKindPlugin, name)
				owner, oerr := driver.BootstrapRole(s.db.RolePrefix, driver.PrincipalMigrationOwner)
				if err := errors.Join(err, oerr); err != nil {
					t.Fatal(err)
				}
				for _, role := range readers(t, tx, roles, at) {
					if role != own && role != owner {
						t.Errorf("the role %s reads %s, which has no policy", role, at)
					}
				}
				continue
			case !tenant:
				t.Errorf("%s has no tenant_id and is not declared as a table of the platform", at)
				continue
			}
			for n, id := range []string{"acme", ""} {
				if err := seed(ctx, tx, at, id, n+1); err != nil {
					t.Fatalf("a row of %q in %s: %v", id, at, err)
				}
			}
			reads := 0
			for _, role := range readers(t, tx, roles, at) {
				if maintenance, _ := driver.RoleName(s.db.RolePrefix, driver.RoleKindMaintenance, name); role == maintenance {
					if !infrastructure[name] {
						t.Errorf("the role %s sees the rows of every tenant in %s, whose plugin has no sqlDriver", role, at)
					}
					continue
				}
				if all, _ := count(t, tx, role, at, ""); all != 0 {
					t.Errorf("with no handle the role %s sees %d rows of %s", role, all, at)
				}
				if all, own := count(t, tx, role, at, "acme"); own != 1 || all != 1 {
					t.Errorf("under acme the role %s sees %d rows of %s, %d of them of acme; want the one of acme", role, all, at, own)
				}
				reads++
			}
			if reads == 0 {
				t.Errorf("no role of the site reads %s, so nothing was shown of it", at)
			}
			probed[name+"."+table] = true
		}
	}
	t.Logf("%d tables: %s", len(probed), strings.Join(slices.Sorted(maps.Keys(probed)), ", "))
	for _, table := range []string{"tenant_directory.tenant_index", "tenant_directory.tenant_binding", "audit_chain.audit_event", "events_outbox.outbox", "secrets.secret", "kv_postgres.entries"} {
		if !probed[table] {
			t.Errorf("%s was not probed", table)
		}
	}
}

// participants are the schemas of the plugins that may have sqlDriver, by the signed manifest.
func participants(t testing.TB) map[string]bool {
	t.Helper()
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	man, err := boot.ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, b := range man.Bindings().Consumers {
		for _, id := range b.Plugins {
			if name, err := driver.DerivedName(id); err == nil && b.Key == driver.DriverKey.Name() {
				out[name] = true
			}
		}
	}
	return out
}

// names is the one text column of a query.
func names(t testing.TB, tx pgx.Tx, query string, args ...any) []string {
	t.Helper()
	rows, err := tx.Query(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readers are those of the roles that may read a table.
func readers(t testing.TB, tx pgx.Tx, roles []string, at string) []string {
	t.Helper()
	return names(t, tx, "SELECT r FROM unnest($1::text[]) r WHERE has_table_privilege(r, $2, 'SELECT') ORDER BY 1", roles, at)
}

// seed puts one row of the tenant id into a table, whatever its columns are: n tells it from
// the others in every column that has to have a value.
func seed(ctx context.Context, tx pgx.Tx, at, id string, n int) error {
	rows, err := tx.Query(ctx, "SELECT 'ALTER TABLE ' || $1 || ' DROP CONSTRAINT ' || quote_ident(conname) FROM pg_constraint WHERE conrelid = $1::regclass AND contype = 'c'", at)
	if err != nil {
		return err
	}
	drops, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, drop := range drops {
		if _, err := tx.Exec(ctx, drop); err != nil {
			return err
		}
	}
	rows, err = tx.Query(ctx, `SELECT a.attname::text, t.typname::text FROM pg_attribute a JOIN pg_type t ON t.oid = a.atttypid
		WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped AND a.attnotnull AND a.attgenerated = '' AND a.attidentity = '' AND a.attname <> 'tenant_id'`, at)
	if err != nil {
		return err
	}
	type column struct{ Name, Type string }
	columns, err := pgx.CollectRows(rows, pgx.RowToStructByPos[column])
	if err != nil {
		return err
	}
	into, values := []string{"tenant_id"}, []string{"$1"}
	for _, c := range columns {
		value, known := map[string]string{"text": fmt.Sprintf("'seed-%d'", n), "int2": fmt.Sprint(n), "int4": fmt.Sprint(n), "int8": fmt.Sprint(n), "numeric": fmt.Sprint(n),
			"bool": "false", "bytea": fmt.Sprintf("decode(repeat('%02d', 32), 'hex')", n), "timestamptz": "now()", "date": "current_date",
			"uuid": "gen_random_uuid()", "json": "'{}'", "jsonb": "'{}'", "_text": "'{}'"}[c.Type]
		if !known {
			return fmt.Errorf("the column %s has the type %s, for which this test has no value: add one", c.Name, c.Type)
		}
		into, values = append(into, pgx.Identifier{c.Name}.Sanitize()), append(values, value)
	}
	tag, err := tx.Exec(ctx, "INSERT INTO "+at+" ("+strings.Join(into, ", ")+") VALUES ("+strings.Join(values, ", ")+")", id)
	if err == nil && tag.RowsAffected() != 1 {
		err = errors.New("the row was not written")
	}
	return err
}

// count is how many rows of a table the role sees under the tenant, and how many of them are of
// that tenant.
func count(t testing.TB, tx pgx.Tx, role, at, tenant string) (all, own int) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), tx, func(tx pgx.Tx) error { // a savepoint, whose end takes both settings back
		if _, err := tx.Exec(t.Context(), "SELECT set_config('role', $1, true), set_config('aiops.tenant', $2, true)", role, tenant); err != nil {
			return err
		}
		if err := tx.QueryRow(t.Context(), "SELECT count(*), count(*) FILTER (WHERE tenant_id = $1) FROM "+at, tenant).Scan(&all, &own); err != nil {
			return err
		}
		return pgx.ErrTxCommitRollback // so back to the savepoint
	}); err != nil && !errors.Is(err, pgx.ErrTxCommitRollback) {
		t.Fatalf("the role %s in %s: %v", role, at, err)
	}
	return all, own
}
