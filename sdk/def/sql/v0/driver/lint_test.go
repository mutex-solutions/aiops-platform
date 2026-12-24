// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// The lint of the schema acme__ledger: one finding, on the line and with the text given,
// for each statement of the first table, and none for those of the second.
func TestLintMigration(t *testing.T) {
	for _, tc := range []struct {
		src, says string
		line      int
	}{
		{"CREATE TABLE other.t (id text)", "names other.t,", 1},
		{"CREATE TABLE IF NOT EXISTS other . t (id text)", "names other.t,", 1},
		{`CREATE TABLE "Other"."T" (id text)`, "names Other.T,", 1},
		{"CREATE TABLE OTHER.T (id text)", "names other.t,", 1},
		{"-- one\n/* two\n */ ALTER TABLE ONLY other.t ADD c text", "names other.t,", 3},
		{"CREATE TABLE t (id text REFERENCES other.o (id))", "names other.o,", 1},
		{"CREATE TABLE t (id text, c other.kind)", "names other.kind,", 1},
		{"CREATE TABLE t (LIKE other.o)", "names other.o,", 1},
		{"CREATE TABLE t (id text DEFAULT other.f())", "names other.f,", 1},
		{"CREATE INDEX i ON other.t (id)", "names other.t,", 1},
		{"CREATE INDEX i ON t (id other.ops)", "names other.ops,", 1},
		{"DROP TABLE a, other.t CASCADE", "names other.t,", 1},
		{"TRUNCATE other.t", "names other.t,", 1},
		{"INSERT INTO other.t (id) VALUES (1)", "names other.t,", 1},
		{"INSERT INTO t SELECT * FROM events.events", "names events.events,", 1},
		{"INSERT INTO t SELECT a.id FROM a, events.events", "names events.events,", 1},
		{"UPDATE t SET id = 1 FROM a JOIN other.o ON o.id = a.id", "names other.o,", 1},
		{"DELETE FROM t USING other.o WHERE o.id = t.id", "names other.o,", 1},
		{"MERGE INTO other.t USING s ON s.id = t.id WHEN MATCHED THEN DELETE", "names other.t,", 1},
		{"SELECT 'x'::other.kind", "names other.kind,", 1},
		{"SELECT CAST(id AS other.kind) FROM t", "names other.kind,", 1},
		{"SELECT id OPERATOR(other.+) 1 FROM t", "names other,", 1},
		{"SELECT extract(epoch FROM a.at) FROM other.a", "names other.a,", 1},
		{"COMMENT ON COLUMN other.t.c IS 'x'", "names other.t.c,", 1},
		{"GRANT SELECT ON other.t TO PUBLIC", "names other.t,", 1},
		{"GRANT SELECT (id) ON t, public.v TO PUBLIC", "names public.v,", 1},
		{"SELECT * FROM information_schema.tables", "names information_schema.tables,", 1},
		{"CREATE SCHEMA other", "names the schema other,", 1},
		{"DROP SCHEMA IF EXISTS acme__ledger, other", "names the schema other,", 1},
		{"ALTER TABLE t SET SCHEMA other", "names the schema other,", 1},
		{"GRANT USAGE ON SCHEMA other TO r", "names the schema other,", 1},
		{"ALTER DEFAULT PRIVILEGES IN SCHEMA other REVOKE ALL ON TABLES FROM r", "names the schema other,", 1},
		{"CREATE EXTENSION x SCHEMA other", "names the schema other,", 1},
		{"DO $$ BEGIN CREATE EXTENSION IF NOT EXISTS x WITH SCHEMA other CASCADE; END $$", "names the schema other,", 1},
		{"ALTER EXTENSION x ADD SCHEMA other", "names the schema other,", 1},
		{"SET search_path = other, pg_catalog", "puts in the search path the schema other,", 1},
		{"SET LOCAL search_path TO 'other'", "puts in the search path the schema other,", 1},
		{"CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $x$\nBEGIN\n\tINSERT INTO other.t VALUES (new.id);\n\tRETURN new;\nEND $x$", "names other.t,", 3},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT count(*) FROM other.t'", "names other.t,", 1},
		{"DO $$ BEGIN EXECUTE 'DROP TABLE other.t'; END $$", "names other.t,", 1},
		{"DO LANGUAGE plpgsql $$ BEGIN PERFORM other.f(); END $$", "names other.f,", 1},
		{"CREATE POLICY p ON t USING (true)", "writes a policy", 1},
		{"ALTER POLICY p ON t RENAME TO q", "writes a policy", 1},
		{"DROP POLICY aiops_tenant_isolation ON t", "writes a policy", 1},
		{"ALTER TABLE t ENABLE ROW LEVEL SECURITY", "alters row-level security", 1},
		{"ALTER TABLE t NO FORCE ROW\nLEVEL SECURITY", "alters row-level security", 1},
		{"DO $$ BEGIN\nALTER TABLE t DISABLE ROW LEVEL SECURITY; END $$", "alters row-level security", 2},
	} {
		ds := driver.LintMigration("acme__ledger", tc.src)
		if len(ds) != 1 || ds[0].Line != tc.line || !strings.Contains(ds[0].Text, tc.says) {
			t.Errorf("%s\n%+v, want one finding on line %d that says %q", tc.src, ds, tc.line, tc.says)
		}
	}
	for _, src := range []string{
		"",
		"-- other.t\n/* other.t /* other.t */ other.t */ SELECT 'other.t', E'it\\'s other.t', $$other.t$$, 'a''other.t', 1.5, $1",
		`CREATE TABLE acme__ledger.t (id pg_catalog.text, "other.t" text); CREATE TABLE "acme__ledger".u (id int)`,
		"SELECT e.id, entry.note FROM entry e, entry WHERE e.id = entry.id AND e.at = ANY (SELECT x.at FROM t AS x)",
		"SELECT t.id FROM acme__ledger.s, acme__ledger.t WHERE s.id = t.id",
		"SELECT extract(epoch FROM t.at), substring(t.note FROM t.at FOR 2), trim(both FROM t.note) FROM t WHERE t.id IS NOT DISTINCT FROM t.at",
		"INSERT INTO t AS o (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET id = excluded.id WHERE o.id < excluded.id",
		"WITH w AS (SELECT 1 AS id) UPDATE t SET id = w.id FROM w WHERE w.id = t.id",
		"ALTER TABLE t ALTER COLUMN id TYPE bigint USING t.id::bigint",
		"COMMENT ON COLUMN t.id IS 'x'; ALTER SEQUENCE s OWNED BY t.id",
		"CREATE TABLE t (id text) WITH (toast.autovacuum_enabled = false)",
		"CREATE TABLE p (schema text, policy text); UPDATE p SET schema = 'x', policy = 'y'",
		"DO $$ BEGIN CREATE EXTENSION x SCHEMA acme__ledger VERSION '1'; UPDATE p SET id = 1 WHERE p.schema = other; END $$",
		"SET LOCAL aiops.batch = '1'; SET search_path TO acme__ledger, pg_catalog, pg_temp; CREATE SCHEMA IF NOT EXISTS acme__ledger",
		`CREATE FUNCTION acme__ledger.f(a t.id%TYPE) RETURNS trigger LANGUAGE plpgsql SET search_path = '' AS $f$
<<body>>
DECLARE r record; v t.id%TYPE;
BEGIN
	SELECT id INTO v FROM t WHERE t.id = f.a AND t.id = body.v;
	FOR r IN SELECT id FROM t LOOP new.id := r.id; SELECT 1 INTO r.id; END LOOP;
	UPDATE t SET id = old.id;
	RETURN new;
END $f$; CREATE TRIGGER g BEFORE UPDATE OF id ON t FOR EACH ROW EXECUTE FUNCTION f()`,
	} {
		if ds := driver.LintMigration("acme__ledger", src); len(ds) != 0 {
			t.Errorf("%s\n%+v, want no finding", src, ds)
		}
	}
	// Each finding once, in the order of the statements.
	ds := driver.LintMigration("acme__ledger", "SELECT 1;\nDROP TABLE a.x, a.x;\nDROP TABLE b.y;")
	if len(ds) != 2 || ds[0].Line != 2 || ds[1].Line != 3 {
		t.Errorf("two findings: %+v", ds)
	}
	// Text that is no whole SQL ends without a panic.
	for _, src := range []string{"'", `"`, "$", "$$", "$a$ x", "/*", "--", ".", "a.", "a.b.", "SET search_path =", "CREATE SCHEMA", "\"\"", "e'\\"} {
		_ = driver.LintMigration("acme__ledger", src)
		_ = driver.LintMigration("acme__ledger", "DO $$"+src+"$$")
	}
}
