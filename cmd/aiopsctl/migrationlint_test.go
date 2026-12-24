// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lintedPlugin is a stateful plugin of another owner, acme/ledger, whose schema is
// acme__ledger. Its first file names objects of that schema alone, in every form that looks
// like the name of another one; each line of the second that ends in "-- finding" is one;
// and so is the second line of the third, which stands in no file.
var lintedPlugin = map[string]string{
	"plugin.yaml": `manifestVersion: "1.0"
id: acme/ledger
version: 0.1.0
title: Ledger
description: A plugin whose second migration leaves its schema.
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [inproc]
`,
	"plugin.go": `// Package ledger is the plugin acme/ledger.
package ledger

import (
	"example.com/acme/ledger/internal/schema"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Config is the row config.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     "acme/ledger",
	Inject: []kernel.Dep{kernel.Need(sql.Key)},
	Durable: durable.Spec{Schema: &durable.Schema{Version: 3, Migrations: []durable.Migration{
		{Version: 1, Kind: durable.MigrationExpand, SQL: schema.One}, {Version: 2, Kind: durable.MigrationExpand, SQL: schema.Two},
		{Version: 3, Kind: durable.MigrationExpand, SQL: schema.Three}}}},
	Apply: func(*kernel.Context, *Config) error { return nil },
})
`,
	"internal/schema/schema.go": "// Package schema holds the migrations.\npackage schema\n\n// One is the first migration.\nconst One = `" + `-- other.words of a comment; 'other.words'
CREATE TABLE entry (tenant_id text NOT NULL, id bigint GENERATED ALWAYS AS IDENTITY, note text DEFAULT 'other.words', at timestamptz);
CREATE TABLE acme__ledger.line (tenant_id pg_catalog.text NOT NULL, entry_id bigint, amount numeric CHECK (amount > 1.5));
CREATE INDEX line_entry ON line (entry_id);
INSERT INTO line (tenant_id, entry_id) SELECT e.tenant_id, e.id FROM entry AS e LEFT JOIN line l ON l.entry_id = e.id WHERE extract(epoch FROM e.at) > 0;
UPDATE line SET amount = 0 FROM entry WHERE entry.id = line.entry_id AND line.amount IS DISTINCT FROM entry.id;
COMMENT ON COLUMN entry.note IS 'the note of other.words';
DO $$
DECLARE r record;
BEGIN
	FOR r IN SELECT id FROM entry LOOP
		RAISE NOTICE 'other.words %', r.id;
	END LOOP;
END $$;
` + "`\n\n// Two is the second one.\nconst Two = `" + `ALTER TABLE entry ADD COLUMN owner text;
CREATE TABLE other.stolen (tenant_id text); -- finding
UPDATE line SET amount = 1
	FROM "Other Schema".entry o WHERE o.id = line.entry_id; -- finding
SELECT other.f(id) FROM entry; -- finding
DROP SCHEMA other CASCADE; -- finding
CREATE POLICY open ON entry USING (true); -- finding
ALTER TABLE entry DISABLE ROW LEVEL SECURITY; -- finding
DO $body$
BEGIN
	DELETE FROM other.stolen; -- finding
END $body$;
` + "`\n\n// Three is written in two parts, so no line of a file holds it.\nconst Three = \"SELECT 1;\\n\" + \"DROP TABLE other.stolen;\"\n",
}

// Step 3 of plugin check flags each statement of a migration that names an object outside
// the schema of the plugin or that alters row-level security or a policy, by its file and
// its line, and nothing else (ADR-064 decision 27). The driver of the definition refuses
// some of them when a site applies the file, and none of those that a schema owner may run.
func TestPluginCheckFlagsForeignSchemaAndPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip(standingRule)
	}
	repo := abs(t, filepath.Join("..", ".."))
	bin, home := builtAiopsctl(t, repo)
	dir := t.TempDir()
	if err := writeFiles(dir, lintedPlugin); err != nil {
		t.Fatal(err)
	}
	mod := "module example.com/acme/ledger\n\ngo 1.26.0\n"
	for _, m := range []string{"/sdk", "/sdk/kernel", "/sdk/testkit"} {
		mod += "\nrequire github.com/mutex-solutions/aiops-platform" + m + " v0.0.0\nreplace github.com/mutex-solutions/aiops-platform" + m + " => " + filepath.Join(repo, m) + "\n"
	}
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFiles(dir, map[string]string{"go.mod": mod, "go.sum": string(sum)}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "plugin", "check", "--write", "--json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+home, "GOPROXY=off", "GOSUMDB=off")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	_ = cmd.Run() // a check that finds something exits 1, and the report says what
	var rep struct {
		Steps []struct {
			Outcome     string
			Diagnostics []struct {
				File, Text string
				Line       int
				Warning    bool
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || len(rep.Steps) != 8 || rep.Steps[1].Outcome != stepPass {
		t.Fatalf("plugin check: %v\n%s\n%s", err, out.String(), errOut.String())
	}
	var want, got []int
	for i, line := range strings.Split(lintedPlugin["internal/schema/schema.go"], "\n") {
		if strings.HasSuffix(line, "-- finding") {
			want = append(want, i+1)
		}
	}
	ds := rep.Steps[2].Diagnostics
	if n := len(ds) - 1; n < 0 || ds[n].File != "" || !strings.HasPrefix(ds[n].Text, "0003_expand.sql:2: the migration names other.stolen,") {
		t.Errorf("step 3 does not end with the finding of the text that no file holds: %+v", ds)
	} else {
		ds = ds[:n]
	}
	for _, d := range ds {
		if d.Warning || d.File != "internal/schema/schema.go" || !strings.Contains(d.Text, "ADR-064 decision 27") {
			t.Errorf("another finding: %+v", d)
		}
		got = append(got, d.Line)
	}
	if rep.Steps[2].Outcome != "fail" || !slices.Equal(got, want) {
		t.Errorf("step 3 is %s and flags the lines %d, want %d: %+v", rep.Steps[2].Outcome, got, want, ds)
	}
}
