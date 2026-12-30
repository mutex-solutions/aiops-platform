// SPDX-License-Identifier: Apache-2.0

package casefile_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/plugins/casefile"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// A database of 0.1.x has version 1 of the schema and the same catalog. The view keeps what
// the reader had, and adds the evidence and only the suspect the investigation was given.
func TestADatabaseOfTheFirstReleaseKeepsItsInvestigations(t *testing.T) {
	ctx := t.Context()
	module, err := plugin.DurableModule(casefile.Plugin)
	must(t, err)
	ms, err := driver.ParseMigrations(module.Migrations)
	must(t, err)
	if len(ms) < 2 {
		t.Fatalf("the row has %d migrations, want at least two", len(ms))
	}
	catalog := module.Catalog.(sql.Catalog)
	digest, err := catalog.Digest()
	must(t, err)
	if digest != "0a7505e9393938aab04ba4850bfae62b953fa7fca5b683c30c6a61e398abf371" {
		t.Fatalf("the catalog has the digest %s, not that of 0.1.x", digest)
	}
	db := sqlfake.New(t)
	provision := func(version int) {
		t.Helper()
		_, got, err := db.ProvisionSchema(ctx, sqlfake.SchemaRequest{Name: "casefile", Migrations: ms[:version], Catalog: catalog, CatalogDigest: digest})
		if err != nil || got != version {
			t.Fatalf("provisioning version %d gives version %d, %v", version, got, err)
		}
		db.Fake.Version = version
	}
	provision(1)

	admin, err := pgx.Connect(ctx, db.DSN)
	if err != nil {
		t.Fatal("could not connect to seed the database")
	}
	defer admin.Close(ctx)
	const id = "incident-1"
	_, err = admin.Exec(ctx, `INSERT INTO casefile.incident
		(tenant_id, id, correlation_key, kind, open, state, title, summary, pillar, priority, basis, severity, criticality,
		investigate_policy, merged_into_id, change_id, alerts, firing, events, runs, opened_at, updated_at, held_at)
		SELECT tenant, $1, $2, 'service', true, 'open', title, 'The queue filled.', 'incident', 'P3', 'Several alerts', 'warning', '',
		'automatic', '', '', 0, 0, 0, runs, timestamptz '2026-12-24T10:00:00Z', timestamptz '2026-12-24T10:05:00Z', timestamptz '2026-12-24T10:05:00Z'
		FROM (VALUES ('default', 'Queue full', 3), ('acme', 'Another queue', 1)) AS x(tenant, title, runs)`, id, cart)
	must(t, err)
	const evidence = `[{"result":"r1","shows":"the queue grew","found":true}]`
	for _, x := range []struct {
		tenant   string
		n        int
		run, doc string
	}{
		{"default", 1, "run-1", `{"id":"run-1","state":"complete","asked":"2026-12-24T10:01:00Z","started":"2026-12-24T10:02:00Z",
			"ended":"2026-12-24T10:03:00Z","harness":"investigate","steps":3,"flags":["unresolved"],"contract":"rca/v1","text":"The queue filled.",
			"alertsAfter":2,"changesAfter":1,
			"rca":{"summary":"The queue filled.","cause":"Slow writes","followUps":["Check the disk"]}}`},
		{"default", 2, "run-2", `{"id":"run-2","state":"complete","asked":"2026-12-24T10:03:00Z","text":"The writes got slower.",
			"rca":{"summary":"Slow writes","cause":"A change","evidence":` + evidence + `,"suspectChangeId":"change-1","suspectListed":true}}`},
		{"default", 3, "run-3", `{"id":"run-3","state":"complete","asked":"2026-12-24T10:04:00Z","text":"The writes are still slow.",
			"rca":{"summary":"Slow writes","cause":"Unclear","evidence":` + evidence + `,"suspectChangeId":"change-2"}}`},
		{"acme", 1, "other-run", `{"id":"other-run","state":"complete","asked":"2026-12-24T10:02:00Z","text":"Another queue filled.",
			"rca":{"summary":"Another queue filled.","evidence":` + evidence + `,"suspectChangeId":"other-change","suspectListed":true}}`},
	} {
		_, err := admin.Exec(ctx, `INSERT INTO casefile.investigation
			(tenant_id, incident_id, n, run_id, state, job_id, attempts, step_seq, alerts_after, changes_after, doc)
			VALUES ($1, $2, $3, $4, 'complete', '', 1, 0, 2, 1, $5)`, x.tenant, id, x.n, x.run, x.doc)
		must(t, err)
	}

	login, err := db.BootstrapRole(driver.PrincipalReaderLogin)
	must(t, err)
	cfg, err := pgx.ParseConfig(db.DSN)
	if err != nil {
		t.Fatal("could not configure the reader login")
	}
	cfg.User, cfg.Password = login, ""
	cfg.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec // the view has a different result shape after the upgrade
	reader, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("could not connect as the reader login")
	}
	defer reader.Close(ctx)
	read := func(version int) (columns []string, out [][]any) {
		t.Helper()
		rows, err := reader.Query(ctx, `SELECT * FROM casefile.investigation_view ORDER BY incident_id, n`)
		if err != nil {
			t.Fatalf("the reader of version %d: %v", version, err)
		}
		defer rows.Close()
		for _, col := range rows.FieldDescriptions() {
			columns = append(columns, col.Name)
		}
		for rows.Next() {
			values, err := rows.Values()
			must(t, err)
			out = append(out, values)
		}
		must(t, rows.Err())
		return columns, out
	}
	columns, before := read(1)
	wantColumns := []string{"incident_id", "n", "run_id", "state", "asked_at", "started_at", "ended_at", "harness", "steps", "flags",
		"summary", "cause", "follow_ups", "text", "alerts_after", "changes_after"}
	if !slices.Equal(columns, wantColumns) {
		t.Fatalf("the view of 0.1.x has columns %v, want %v", columns, wantColumns)
	}
	wantRuns := []string{"run-1", "run-2", "run-3"}
	if len(before) != len(wantRuns) {
		t.Fatalf("the reader of version 1 sees %d investigations, want %d of the default tenant", len(before), len(wantRuns))
	}
	for i, run := range wantRuns {
		if before[i][0] != id || before[i][2] != run {
			t.Errorf("row %d of version 1 is %v / %v, want %s / %s", i+1, before[i][0], before[i][2], id, run)
		}
	}

	provision(2)
	upgraded, after := read(2)
	if want := append(wantColumns, "evidence", "suspect_change_id"); !slices.Equal(upgraded, want) {
		t.Fatalf("the upgraded view has columns %v, want %v", upgraded, want)
	}
	if len(after) != len(before) {
		t.Fatalf("the reader of version 2 sees %d investigations, want %d of the default tenant", len(after), len(before))
	}
	wantEvidence := []map[string]any{{"result": "r1", "shows": "the queue grew", "found": true}}
	for i, suspect := range []any{nil, "change-1", nil} {
		if got := after[i][:len(columns)]; !reflect.DeepEqual(got, before[i]) {
			t.Errorf("the old columns of %s are %v, want %v", wantRuns[i], got, before[i])
		}
		if got := after[i][len(columns)+1]; got != suspect {
			t.Errorf("the suspect of %s is %v, want %v", wantRuns[i], got, suspect)
		}
		got := after[i][len(columns)]
		if i == 0 {
			if got != nil {
				t.Errorf("the evidence of %s is %v, want NULL", wantRuns[i], got)
			}
			continue
		}
		var citations []map[string]any
		if text, ok := got.(string); !ok || json.Unmarshal([]byte(text), &citations) != nil || !reflect.DeepEqual(citations, wantEvidence) {
			t.Errorf("the evidence of %s is %v, want %s", wantRuns[i], got, evidence)
		}
	}
	var readsTable bool
	must(t, reader.QueryRow(ctx, `SELECT has_table_privilege('casefile.investigation', 'SELECT')`).Scan(&readsTable))
	if readsTable {
		t.Error("the reader may read the table behind the upgraded view")
	}

	s := newSiteWith(t, db)
	in, err := s.inc.Get(s.as("default"), id)
	must(t, err)
	if in.ID != id || in.Key.String() != cart || in.Title != "Queue full" || in.State != incidents.Open {
		t.Errorf("the incident after the upgrade is %+v", in)
	}
	var runs []string
	for _, run := range in.Runs {
		runs = append(runs, run.ID)
	}
	if !slices.Equal(runs, []string{"run-3", "run-2", "run-1"}) {
		t.Errorf("the incident has the runs %v after the upgrade, want run-3, run-2, run-1", runs)
	} else if run := in.Runs[2]; run.State != incidents.RunComplete || run.Text != "The queue filled." {
		t.Errorf("the first investigation after the upgrade is %+v", run)
	}
	other, err := s.inc.Get(s.as("acme"), id)
	must(t, err)
	if other.Title != "Another queue" || len(other.Runs) != 1 || other.Runs[0].ID != "other-run" {
		t.Errorf("the other tenant's incident after the upgrade is %+v", other)
	}
}
