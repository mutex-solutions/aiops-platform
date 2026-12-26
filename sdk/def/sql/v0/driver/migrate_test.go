// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

func TestParseMigrationsMarksAndContiguity(t *testing.T) {
	fsys := fstest.MapFS{
		"0001_expand_init.sql":   {Data: []byte("CREATE TABLE t (tenant_id text);")},
		"0002_contract_drop.sql": {Data: []byte("DROP TABLE old;")},
		"README.md":              {Data: []byte("ignored")},
	}
	ms, err := driver.ParseMigrations(fsys)
	if err != nil {
		t.Fatalf("ParseMigrations = %v", err)
	}
	if len(ms) != 2 || ms[0].Version != 1 || ms[0].Mark != driver.Expand || ms[1].Version != 2 || ms[1].Mark != driver.Contract {
		t.Fatalf("migrations = %+v", ms)
	}
	for _, tc := range []fstest.MapFS{
		{"0001_init.sql": {Data: []byte("SELECT 1;")}},
		{"0001_expand_a.sql": {Data: []byte("SELECT 1;")}, "0003_expand_c.sql": {Data: []byte("SELECT 1;")}},
		{"0001_expand_a.sql": {Data: []byte("SELECT 1;")}, "0001_expand_b.sql": {Data: []byte("SELECT 2;")}},
	} {
		if _, err := driver.ParseMigrations(tc); !errors.Is(err, driver.ErrMigration) {
			t.Errorf("ParseMigrations(%v) = %v, want ErrMigration", tc, err)
		}
	}
}

func TestCheckMigrationSQLRefusesRoleEscapes(t *testing.T) {
	for _, src := range []string{
		"RESET ROLE; CREATE ROLE evil LOGIN;",
		"-- comment\nSET LOCAL ROLE other;",
		"GRANT other_role TO plugin_role;",
		"CREATE ROLE x;",
		"SET ROLE other",
		"CREATE TABLE t (tenant_id text); SET SESSION ROLE other;",
		"ALTER FUNCTION f() SET role TO other",
	} {
		if err := driver.CheckMigrationSQL(src, []string{"plugin_role"}); !errors.Is(err, driver.ErrMigration) {
			t.Errorf("CheckMigrationSQL(%q) = %v, want ErrMigration", src, err)
		}
	}
	for _, src := range []string{
		"-- RESET ROLE in a comment\nCREATE TABLE t (tenant_id text);",
		"SELECT 'RESET ROLE';",
		"GRANT SELECT ON TABLE t TO plugin_role;",
		"GRANT plugin_role TO other_role;",
		"ALTER TABLE members ADD COLUMN role text; UPDATE members SET role = 'viewer';",
		"INSERT INTO members VALUES ('a') ON CONFLICT (id) DO UPDATE SET role = EXCLUDED.role;",
	} {
		if err := driver.CheckMigrationSQL(src, []string{"plugin_role"}); err != nil {
			t.Errorf("CheckMigrationSQL(%q) = %v, want nil", src, err)
		}
	}
}

func TestCheckMigrationSQLRefusesWeakeningRLS(t *testing.T) {
	for _, tc := range []struct{ src, table string }{
		{"ALTER TABLE entries NO FORCE ROW LEVEL SECURITY;", "entries"},
		{"ALTER TABLE public.entries DISABLE ROW LEVEL SECURITY;", "public.entries"},
	} {
		err := driver.CheckMigrationSQL(tc.src, []string{"plugin_role"})
		if !errors.Is(err, driver.ErrMigration) || !strings.Contains(err.Error(), tc.table) {
			t.Errorf("CheckMigrationSQL(%q) = %v, want ErrMigration naming %s", tc.src, err, tc.table)
		}
	}
	for _, src := range []string{
		"ALTER TABLE entries ENABLE ROW LEVEL SECURITY; ALTER TABLE entries FORCE ROW LEVEL SECURITY;",
		"SELECT 'NO FORCE ROW LEVEL SECURITY';",
	} {
		if err := driver.CheckMigrationSQL(src, []string{"plugin_role"}); err != nil {
			t.Errorf("CheckMigrationSQL(%q) = %v, want nil", src, err)
		}
	}
}

func TestCheckMigrationSQLWeakeningRLSNamesTableAfterIfExists(t *testing.T) {
	err := driver.CheckMigrationSQL("ALTER TABLE IF EXISTS entries NO FORCE ROW LEVEL SECURITY;", []string{"plugin_role"})
	if !errors.Is(err, driver.ErrMigration) || !strings.Contains(err.Error(), "table entries") {
		t.Fatalf("CheckMigrationSQL = %v, want ErrMigration naming table entries", err)
	}
}

func TestVersionTableAndPolicySQL(t *testing.T) {
	stmts, err := driver.VersionTableStatements("kv_postgres", "plugin_role")
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 2 || !strings.Contains(stmts[0], `"kv_postgres"."_aiops_schema_version"`) ||
		!strings.Contains(stmts[1], "GRANT SELECT") {
		t.Fatalf("version statements = %q", stmts)
	}
	if _, err := driver.VersionTableStatements("bad;name", "r"); err == nil {
		t.Error("accepted bad schema identifier")
	}
	w, _ := driver.WriteVersionSQL("kv_postgres")
	if !strings.Contains(w, "$1") || !strings.Contains(w, "$2") || !strings.Contains(w, "ON CONFLICT") {
		t.Errorf("write version SQL = %s", w)
	}
	r, _ := driver.ReadVersionSQL("kv_postgres")
	if !strings.Contains(r, "SELECT version, catalog_digest") {
		t.Errorf("read version SQL = %s", r)
	}
	spec := driver.SchemaSpec{Name: "kv_postgres", Role: "plugin_role", MaintenanceRoles: []string{"maint_role"}}
	ps := driver.ExpectedPolicies(spec, "entries")
	if len(ps) != 2 || ps[0].Name != driver.TenantPolicy || ps[1].Name != "maint_role" {
		t.Fatalf("expected policies = %+v", ps)
	}
	stmt, err := driver.CreatePolicySQL("kv_postgres", "entries", ps[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stmt, "CREATE POLICY") || !strings.Contains(stmt, "USING ("+driver.TenantExpression+")") {
		t.Errorf("create policy SQL = %s", stmt)
	}
}

type fakeSession struct {
	version  int
	digest   string
	hasVer   bool
	tables   []driver.TableState
	policies []driver.PolicyState
	execs    []string

	functions bool
	readsRows string // a file that holds it is refused while a table has FORCE
}

func (f *fakeSession) Exec(_ context.Context, q string, args ...any) error {
	f.execs = append(f.execs, q)
	switch {
	case f.readsRows != "" && strings.Contains(q, f.readsRows) && slices.ContainsFunc(f.tables, func(t driver.TableState) bool { return t.ForceRowSecurity }):
		return &pgconn.PgError{Code: "42501"}
	case strings.Contains(q, "ENABLE ROW LEVEL SECURITY"):
		tbl := betweenTable(q)
		for i := range f.tables {
			if f.tables[i].Name == tbl {
				f.tables[i].RowSecurity = true
			}
		}
	case strings.Contains(q, "FORCE ROW LEVEL SECURITY"):
		tbl := betweenTable(q)
		for i := range f.tables {
			if f.tables[i].Name == tbl {
				f.tables[i].ForceRowSecurity = !strings.Contains(q, "NO FORCE")
			}
		}
	case strings.HasPrefix(q, "CREATE POLICY"):
		re := regexp.MustCompile(`CREATE POLICY "([^"]+)" ON "[^"]+"\."([^"]+)" .* TO ([^ ]+) USING \((.*)\) WITH CHECK \((.*)\)`)
		m := re.FindStringSubmatch(q)
		if m != nil {
			roles := []string{"PUBLIC"}
			if m[3] != "PUBLIC" {
				roles = []string{strings.Trim(m[3], `"`)}
			}
			f.policies = append(f.policies, driver.PolicyState{Table: m[2], Name: m[1], Command: "*", Permissive: true, Roles: roles, Using: m[4], WithCheck: m[5]})
		}
	case strings.Contains(q, "INSERT INTO") && strings.Contains(q, "catalog_digest"):
		f.hasVer = true
		if len(args) >= 2 {
			f.version = args[0].(int)
			f.digest = args[1].(string)
		}
	}
	return nil
}

func betweenTable(q string) string {
	re := regexp.MustCompile(`ALTER TABLE "[^"]+"\."([^"]+)"`)
	m := re.FindStringSubmatch(q)
	if m == nil {
		return ""
	}
	return m[1]
}

func (f *fakeSession) AppliedVersion(context.Context, string) (int, string, bool, error) {
	return f.version, f.digest, f.hasVer, nil
}
func (f *fakeSession) Tables(context.Context, string) ([]driver.TableState, error) {
	return append([]driver.TableState(nil), f.tables...), nil
}
func (f *fakeSession) Policies(context.Context, string) ([]driver.PolicyState, error) {
	return append([]driver.PolicyState(nil), f.policies...), nil
}

func (f *fakeSession) Functions(context.Context, string) (bool, error)         { return f.functions, nil }
func (f *fakeSession) Views(context.Context, string, string) ([]string, error) { return nil, nil }

func TestApplyMigrationsWritesRLSAndVersion(t *testing.T) {
	spec := driver.SchemaSpec{Name: "kv_postgres", Role: "plugin_role", MaintenanceRoles: []string{"maint_role"}}
	s := &fakeSession{tables: []driver.TableState{{Name: "entries", HasTenantID: true}, {Name: driver.VersionTable}}}
	ms := []driver.Migration{
		{Version: 1, Mark: driver.Expand, Name: "0001_expand_init.sql", SQL: "CREATE TABLE entries (tenant_id text);"},
	}
	ver, err := driver.ApplyMigrations(context.Background(), s, spec, ms, driver.ApplyOptions{CatalogDigest: "abc"})
	if err != nil {
		t.Fatalf("ApplyMigrations = %v", err)
	}
	if ver != 1 || s.version != 1 || s.digest != "abc" {
		t.Errorf("version = %d, session = %d/%q", ver, s.version, s.digest)
	}
	if len(s.policies) != 2 {
		t.Errorf("policies = %+v", s.policies)
	}
	if !slices.ContainsFunc(s.execs, func(q string) bool { return strings.Contains(q, ms[0].SQL) && strings.HasPrefix(q, "DO $") }) {
		t.Errorf("the file was not run inside a block: %q", s.execs)
	}
	// Applying the same version with the same digest again writes the grants alone, for a
	// role that was made since.
	s.execs = nil
	if ver, err := driver.ApplyMigrations(context.Background(), s, spec, ms, driver.ApplyOptions{CatalogDigest: "abc"}); err != nil || ver != 1 {
		t.Errorf("reapply = %d, %v", ver, err)
	}
	for _, q := range s.execs {
		if !strings.HasPrefix(q, "GRANT ") {
			t.Errorf("reapply executed %q", q)
		}
	}
	if len(s.execs) == 0 {
		t.Error("reapply granted nothing")
	}
}

// A file that touches rows gets the tables without FORCE, which the same transaction puts
// back, and so does one that PostgreSQL refuses for the policy, whatever its words. Any
// other takes no lock on them (ADR-064 decision 27).
func TestApplyMigrationsLiftsForceForAFileThatTouchesRows(t *testing.T) {
	spec := driver.SchemaSpec{Name: "ledger", Role: "aiops_p_ledger"}
	s := &fakeSession{tables: []driver.TableState{{Name: "entries", HasTenantID: true}}}
	ms := []driver.Migration{{SQL: "CREATE TABLE entries (tenant_id text)"}, {SQL: "ALTER TABLE entries ADD COLUMN note text"},
		{SQL: "UPDATE entries SET note = 'n'"}, {SQL: "DO $$ BEGIN PERFORM 1; END $$"},
		{SQL: "ALTER TABLE entries ADD FOREIGN KEY (tenant_id) REFERENCES owners"},
		{SQL: "ALTER TABLE entries ADD COLUMN n int DEFAULT n()"}}
	s.readsRows = "REFERENCES"
	for i := range ms {
		ms[i].Version, ms[i].Mark, s.execs = i+1, driver.Expand, nil
		s.functions = i == 5 // one may catch the refusal
		if v, err := driver.ApplyMigrations(t.Context(), s, spec, ms[:i+1], driver.ApplyOptions{}); v != i+1 || err != nil {
			t.Fatalf("version %d = %d, %v", i+1, v, err)
		}
		lifted := slices.ContainsFunc(s.execs, func(q string) bool { return strings.Contains(q, " NO FORCE ") })
		if want := i >= 2; lifted != want || !s.tables[0].ForceRowSecurity {
			t.Errorf("%q: FORCE lifted %t, want %t, and after it %t", ms[i].SQL, lifted, want, s.tables[0].ForceRowSecurity)
		}
	}
}

func TestVerifyCatalogRefusesMissingRLSAndForeignPolicy(t *testing.T) {
	spec := driver.SchemaSpec{Name: "kv_postgres", Role: "plugin_role"}
	good := []driver.TableState{{Name: "entries", HasTenantID: true, RowSecurity: true, ForceRowSecurity: true}}
	goodPolicies := []driver.PolicyState{{Table: "entries", Name: driver.TenantPolicy, Command: "*", Permissive: true,
		Roles: []string{"PUBLIC"}, Using: driver.TenantExpression, WithCheck: driver.TenantExpression}}
	if err := driver.VerifyCatalog(spec, good, goodPolicies); err != nil {
		t.Fatalf("VerifyCatalog(good) = %v", err)
	}
	for _, tc := range []struct {
		name string
		t    []driver.TableState
		p    []driver.PolicyState
		msg  string
	}{
		{"tenant_id", []driver.TableState{{Name: "entries", RowSecurity: true, ForceRowSecurity: true}}, goodPolicies, "lacks tenant_id"},
		{"rls", []driver.TableState{{Name: "entries", HasTenantID: true, ForceRowSecurity: true}}, goodPolicies, "lacks row-level security"},
		{"force", []driver.TableState{{Name: "entries", HasTenantID: true, RowSecurity: true}}, goodPolicies, "lacks FORCE"},
		{"policy", good, goodPolicies[:0], "lacks policy"},
		{"foreign", good, append(goodPolicies, driver.PolicyState{Table: "entries", Name: "rogue", Command: "*", Permissive: true, Roles: []string{"PUBLIC"}, Using: "true", WithCheck: "true"}), "did not write"},
	} {
		err := driver.VerifyCatalog(spec, tc.t, tc.p)
		if !errors.Is(err, driver.ErrRLS) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: VerifyCatalog = %v, want ErrRLS containing %q", tc.name, err, tc.msg)
		}
	}
	// Platform tables are skipped.
	platform := driver.SchemaSpec{Name: "s", Role: "r", PlatformTables: []string{"p"}}
	if err := driver.VerifyCatalog(platform, []driver.TableState{{Name: "p"}}, nil); err != nil {
		t.Errorf("platform table checked: %v", err)
	}
	_ = fmt.Sprint()
}

// ADR-064 decision 21: binary N-1 stays valid on schema N, and leaves it as it is.
func TestAppliersLeaveANewerSchema(t *testing.T) {
	s := &fakeSession{version: 2, digest: "newer", hasVer: true, tables: []driver.TableState{{Name: "entries"}}}
	spec := driver.SchemaSpec{Name: "ledger", Role: "plugin_role"}
	ms := []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: "CREATE TABLE entries (tenant_id text)"}}
	if v, err := driver.ApplyMigrations(t.Context(), s, spec, ms, driver.ApplyOptions{CatalogDigest: "older"}); v != 2 || err != nil {
		t.Errorf("ApplyMigrations = %d, %v; want 2 and no error", v, err)
	}
	if v, err := driver.ApplyStatic(t.Context(), s, spec, 1, "older", func(int) error { return errors.New("called") }); v != 2 || err != nil {
		t.Errorf("ApplyStatic = %d, %v; want 2 and no error", v, err)
	}
	if len(s.execs) != 0 {
		t.Errorf("an older binary wrote %q", s.execs)
	}
}

// One call of either applier is one version, so its caller gives each its own transaction.
func TestAppliersApplyOneVersionPerCall(t *testing.T) {
	spec := driver.SchemaSpec{Name: "ledger", Role: "plugin_role"}
	s := &fakeSession{}
	ms := []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: "SELECT 1"}, {Version: 2, Mark: driver.Expand, SQL: "SELECT 2"}}
	for want := 1; want <= 2; want++ {
		if v, err := driver.ApplyMigrations(t.Context(), s, spec, ms, driver.ApplyOptions{CatalogDigest: "d"}); v != want || s.version != want || err != nil {
			t.Fatalf("ApplyMigrations = %d, %v and version %d; want %d", v, err, s.version, want)
		}
	}
	s = &fakeSession{}
	var steps []int
	for want := 1; want <= 2; want++ {
		v, err := driver.ApplyStatic(t.Context(), s, spec, 2, "d", func(v int) error { steps = append(steps, v); return nil })
		if v != want || s.version != want || err != nil {
			t.Fatalf("ApplyStatic = %d, %v and version %d; want %d", v, err, s.version, want)
		}
	}
	if v, err := driver.ApplyStatic(t.Context(), s, spec, 2, "d", nil); v != 2 || err != nil {
		t.Errorf("ApplyStatic of an applied version = %d, %v", v, err)
	}
	if _, err := driver.ApplyStatic(t.Context(), s, spec, 2, "other", nil); !errors.Is(err, driver.ErrMigration) {
		t.Errorf("ApplyStatic of an applied version with another digest = %v, want ErrMigration", err)
	}
	if !slices.Equal(steps, []int{1, 2}) {
		t.Errorf("steps = %v", steps)
	}
}
