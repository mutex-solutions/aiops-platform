// SPDX-License-Identifier: Apache-2.0

package dashboards

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/dist"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// site is a database as durable makes it for the shipped plugins, with rows of the tenant default and
// others of acme, and the reader login.
type site struct {
	*testing.T
	db     *sqlfake.Bundle
	reader *pgx.Conn
	syncAt time.Time
}

func newSite(t *testing.T) *site {
	t.Helper()
	ctx, s := t.Context(), &site{T: t, db: sqlfake.New(t), syncAt: time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)}
	for _, m := range dist.Modules() {
		own := plugin.DurableOf(m.Plugin).Schema
		if own == nil || !slices.ContainsFunc(own.Migrations, func(x durable.Migration) bool { return strings.Contains(x.SQL, "CREATE VIEW") }) {
			continue
		}
		name, err := driver.DerivedName(m.Plugin.ID)
		if err != nil {
			t.Fatal(err)
		}
		q := sqlfake.SchemaRequest{Name: name, PlatformTables: own.PlatformTables}
		for _, x := range own.Migrations {
			q.Migrations = append(q.Migrations, driver.Migration{Version: x.Version, Mark: driver.Mark(x.Kind), SQL: x.SQL})
		}
		if _, _, err := s.db.ProvisionSchema(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	admin, err := pgx.Connect(ctx, s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	for _, tenant := range []string{"default", "acme"} {
		s.fills(admin, tenant)
	}
	login, err := s.db.BootstrapRole(driver.PrincipalReaderLogin)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.User, cfg.Password = login, ""
	if s.reader, err = pgx.ConnectConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.reader.Close(context.Background()) })
	return s
}

// fills writes what a plugin writes, with the documents of the definitions in their own form.
func (s *site) fills(admin *pgx.Conn, tenant string) {
	s.Helper()
	doc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			s.Fatal(err)
		}
		return string(b)
	}
	target, err := entity.Parse("workload:eu-1/shop/Deployment/cart")
	if err != nil {
		s.Fatal(err)
	}
	syncTargets := []entity.Ref{target}
	for _, name := range []string{"namespace:eu-1/shop", "cluster:eu-1"} {
		ref, err := entity.Parse(name)
		if err != nil {
			s.Fatal(err)
		}
		syncTargets = append(syncTargets, ref)
	}
	now := time.Now().UTC().Truncate(time.Second)
	citation := incidents.Evidence{Result: "r1", Found: true, Tool: "tool-change-lookup",
		Shows: "storefront synced 4f2c1d9a to eu-1/shop at " + s.syncAt.Format(time.RFC3339)}
	run := incidents.Run{ID: "r-1", State: incidents.RunComplete, Asked: now.Add(-50 * time.Minute), Started: now.Add(-49 * time.Minute), Ended: now.Add(-45 * time.Minute), Harness: "native", Steps: 7,
		Flags: []string{"unresolved"}, Text: "{...}", RCA: json.RawMessage(doc(incidents.RCA{Summary: "The disk of " + tenant + " is full.", Cause: "A log grew.",
			Evidence: []incidents.Evidence{citation}, SuspectChangeID: "ext-3", SuspectListed: true, FollowUps: []string{"Rotate it"}}))}
	waits := incidents.Run{ID: "r-2", State: incidents.RunWaiting, Asked: now, Waits: "no slot is free"}
	unlisted := incidents.Run{ID: "r-3", State: incidents.RunComplete, Asked: now, Ended: now, RCA: json.RawMessage(doc(incidents.RCA{SuspectChangeID: "ext-3"}))}
	plan := changes.Plan{Executor: "kubernetes", Action: "rollout-restart", Target: target, Tier: 1, Rollback: changes.Noop}
	digest := plan.Digest()
	// The plan of c-1 holds a zero character, of which PostgreSQL makes no text: no view reads it as JSON.
	control := compliance.Control{ID: "workload-04", Title: "Containers run as no root", Statement: "No container runs as root", Why: "Root reaches the node", Fix: "Set runAsNonRoot"}
	hour, day := now.Add(-time.Hour), now.Add(-24*time.Hour)
	for _, x := range []struct {
		into string
		args []any
	}{
		{"casefile.incident", []any{"i-1", "service:prod/shop/cart", "", true, "escalated", "The cart of " + tenant + " is down", "Every request fails", "incident", "P1", "critical", "critical", "high", "", "", "c-1", 3, 2, 3, 1, hour, now, nil, now}},
		{"casefile.incident", []any{"i-2", "service:prod/shop/pay", "", false, "resolved", "Payments are slow", "", "incident", "P3", "warning", "warning", "", "", "i-1", "", 1, 0, 1, 0, day, hour, hour, hour}},
		{"casefile.incident_event", []any{"i-1", 1, hour, incidents.TopicOpened, "", "service", "The incident opens", "{}"}},
		{"casefile.incident_event", []any{"i-1", 2, now, incidents.KindNote, "issuer#amy", "", "amy was paged", "{}"}},
		{"casefile.incident_change", []any{"i-1", "c-1", "completed", "ab", now}},
		{"casefile.investigation", []any{"i-1", 1, "r-1", "complete", "j", 1, 7, 1, 1, doc(run)}},
		{"casefile.investigation", []any{"i-1", 2, "r-2", "waiting", "j", 0, 0, 0, 0, doc(waits)}},
		{"casefile.investigation", []any{"i-1", 3, "r-3", "complete", "j", 1, 0, 0, 0, doc(unlisted)}},
		{"change_hub.change_record", []any{"c-1", "completed", "", "cleared", "t-1", "", "issuer#amy", 1, digest[:], "", now, now, now, hour, now}},
		{"change_hub.change_record", []any{"c-2", "pending_approval", "", "", "t-2", "", "issuer#amy", 1, digest[:], "", now, now, now, now, now}},
		{"change_hub.change_plan", []any{"c-1", digest[:], strings.Replace(doc(plan), "{", `{"note":"\u0000",`, 1), "", plan.Executor, plan.Action, target.String()}},
		{"change_hub.change_plan", []any{"c-2", digest[:], doc(plan), "", plan.Executor, plan.Action, target.String()}},
		{"change_hub.change_receipt", []any{"c-1", "k", doc(changes.Receipt{Ref: "rev-2"}), now.Add(-30 * time.Minute)}},
		{"change_hub.external_change", []any{"ext-1", "gitops", "shop", "abc", "degraded", "automation", "synced by a push", doc([]entity.Ref{target}), hour}},
		{"change_hub.external_change", []any{"ext-2", "gitops", "none", "abc", "synced", "unknown", "", "null", day}},
		{"change_hub.external_change", []any{"ext-3", "argo-cd", "storefront", "4f2c1d9a", "synced", "automation", "successfully synced", doc(syncTargets), s.syncAt}},
		{"compliance.control", []any{1, control.ID, control.Title, doc(control)}},
		{"compliance.control_result", []any{control.ID, 1, "failed", 1, 1, day, now, "i-2"}},
		{"compliance.finding", []any{"f-1", "eu-1", "kyverno", "run-as-non-root", control.ID, "", "shop", "Deployment/cart", target.String(), "A container runs as root", "high", "open", "", day, now, nil}},
		{"compliance.finding", []any{"f-2", "eu-1", "kyverno", "run-as-non-root", control.ID, "", "shop", "Deployment/pay", target.String(), "A container runs as root", "high", "closed", "fixed", day, now, hour}},
		{"compliance.posture_snapshot", []any{day.Format(time.DateOnly), 1, 9, 12, 1, day}},
		{"compliance.posture_snapshot", []any{now.Format(time.DateOnly), 1, 10, 12, 1, now}},
		{"fleet.agent", []any{"a-1", "node-1", "m", "host", "active", "{}", day, day}},
		{"fleet.agent_status", []any{"a-1", "lapsed", "{}", hour, false, "{}", "v1.21.3", "FAILED", "a pipeline does not load", "", "", "", "", "", nil}},
	} {
		at := []string{"$1"}
		for i := range x.args {
			at = append(at, fmt.Sprintf("$%d", i+2))
		}
		if _, err := admin.Exec(s.Context(), "INSERT INTO "+x.into+" VALUES ("+strings.Join(at, ", ")+")", append([]any{tenant}, x.args...)...); err != nil {
			s.Fatalf("%s: %v", x.into, err)
		}
	}
}

// rows runs a query as the reader and returns its rows as text.
func (s *site) rows(query string) (out []string, columns []string, err error) {
	rows, err := s.reader.Query(s.Context(), query)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for _, f := range rows.FieldDescriptions() {
		columns = append(columns, f.Name)
	}
	for rows.Next() {
		v, err := rows.Values()
		if err != nil {
			return nil, nil, err
		}
		out = append(out, fmt.Sprintf("%v", v))
	}
	return out, columns, rows.Err()
}

// Each view that a shipped plugin has is one of the tenant default alone, also for a session that says that it
// is of another tenant, and gives the reader no way to the rows of that one (ADR-064, the addition on the
// reader login).
func TestEachViewIsOfTheTenantDefaultOnDSN(t *testing.T) {
	s := newSite(t)
	views, _, err := s.rows("SELECT n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'v' AND n.nspname NOT IN ('pg_catalog', 'information_schema') ORDER BY 1")
	if err != nil || len(views) != 9 {
		t.Fatalf("the views are %v, %v", views, err)
	}
	seen := func(tenant string, some bool) {
		if _, err := s.reader.Exec(t.Context(), "SELECT set_config('aiops.tenant', $1, false)", tenant); err != nil {
			t.Fatal(err)
		}
		for _, v := range views {
			got, _, err := s.rows("SELECT * FROM " + strings.Trim(v, "[]"))
			if err != nil || (len(got) > 0) != some || strings.Contains(fmt.Sprint(got), "acme") {
				t.Errorf("as %q the reader sees in %s %v, %v", tenant, v, got, err)
			}
		}
	}
	seen("default", true)
	seen("acme", false)
	seen("", false)
}

// plain puts values for the variables of a dashboard and, with macros, SQL for those of the data source, as
// the browser and the server do.
func plain(q string, macros bool) string {
	q = regexp.MustCompile(`\$\{(\w+):sqlstring\}`).ReplaceAllStringFunc(q, func(v string) string {
		return map[string]string{"${incident:sqlstring}": "'i-1'", "${change:sqlstring}": "''", "${control:sqlstring}": "'all'"}[v]
	})
	if macros {
		q = regexp.MustCompile(`\$__timeGroupAlias\((.+?), '1d', 0\)`).ReplaceAllString(q, `date_trunc('day', $1) AS "time"`)
		for {
			i := strings.Index(q, "$__timeFilter(")
			if i < 0 {
				break
			}
			j, depth := i+len("$__timeFilter("), 1
			for ; depth > 0; j++ {
				depth += map[byte]int{'(': 1, ')': -1}[q[j]]
			}
			q = q[:i] + "(" + q[i+len("$__timeFilter("):j-1] + ") BETWEEN now() - interval '7 days' AND now() + interval '1 minute'" + q[j:]
		}
	}
	return q
}

// Each panel and each variable on the kernel runs as the reader login does it, and shows what is there.
func TestEachPanelReadsTheViewsOnDSN(t *testing.T) {
	s := newSite(t)
	all := boards(t)
	for _, d := range all {
		for what, q := range d.queries() {
			got, columns, err := s.rows(plain(q, true))
			if err != nil || len(got) == 0 {
				t.Errorf("%s: %q gives %d rows, %v\n%s", d.file, what, len(got), err, plain(q, true))
				continue
			}
			if strings.Contains(fmt.Sprint(got), "acme") {
				t.Errorf("%s: %q shows another tenant: %v", d.file, what, got)
			}
			for i, p := range d.Panels { // a column with a link, a colour or a width is there
				for _, m := range regexp.MustCompile(`"id":\s*"byName",\s*"options":\s*"([^"]+)"`).FindAllStringSubmatch(section(t, d.text, i), -1) {
					if p.Title == what && p.Type == "table" && !slices.Contains(columns, m[1]) {
						t.Errorf("%s: %q has no column %q", d.file, what, m[1])
					}
				}
			}
		}
	}
	for _, c := range []struct{ uid, panel, want string }{
		{"aiops-incidents", "Open now", "[1]"},
		{"aiops-incidents", "Median time to resolve", "[82800]"},
		{"aiops-incident", "State", "[escalated]"},
		{"aiops-incident", "Alerts firing", "[2 of 3]"},
		{"aiops-incident", "Analysis", `The disk of default is full. A log grew. ["Rotate it"] ["unresolved"] 2`},
		{"aiops-incident", "Analysis", "no slot is free"},
		{"aiops-incident", "Timeline", "amy was paged"},
		{"aiops-incident", "Changes", "[c-1 completed cleared rollout-restart platform t-1"},
		{"aiops-changes", "Cleared the condition", "[1 of 1]"},
		{"aiops-changes", "Ledger", "[ext-1 degraded  shop abc synced by a push workload:eu-1/shop/Deployment/cart gitops automation"},
		{"aiops-findings", "Score", "[83.33"},
		{"aiops-findings", "Controls", "Set runAsNonRoot"},
		{"aiops-findings", "Findings", "fixed"},
		{"aiops-fleet", "Agents", "a pipeline does not load"},
	} {
		got, _, err := s.rows(plain(all[c.uid].queries()[c.panel], true))
		if text := fmt.Sprint(got); err != nil || !strings.Contains(text, c.want) {
			t.Errorf("%s %q shows %s, %v, without %q", c.uid, c.panel, text, err, c.want)
		}
	}
	s.citedSync(all["aiops-incident"].queries()["Analysis"], all["aiops-changes"].queries()["Ledger"])
}

func (s *site) citedSync(analysis, ledger string) {
	s.Helper()
	analysis, ledger = plain(analysis, true), plain(ledger, true)
	var id, evidence, what, on string
	var at time.Time
	query := `SELECT "Suspect change", "Evidence", "Suspect details", "Suspect targets", "Suspect at" FROM (` + analysis + `) x WHERE "Run" = 'r-1'`
	if err := s.reader.QueryRow(s.Context(), query).Scan(&id, &evidence, &what, &on, &at); err != nil {
		s.Fatal(err)
	}
	var citations []incidents.Evidence
	if err := json.Unmarshal([]byte(evidence), &citations); err != nil {
		s.Fatal(err)
	}
	if len(citations) != 1 || !citations[0].Found || citations[0].Shows != "storefront synced 4f2c1d9a to eu-1/shop at "+s.syncAt.Format(time.RFC3339) || id != "ext-3" || !at.Equal(s.syncAt) {
		s.Errorf("analysis cites %+v and shows change %q at %v, want the sync at %v", citations, id, at, s.syncAt)
	}
	var ledgerWhat, ledgerOn string
	var ledgerAt time.Time
	query = `SELECT "What", "On", "At" FROM (` + ledger + `) x WHERE "Change" = 'ext-3'`
	if err := s.reader.QueryRow(s.Context(), query).Scan(&ledgerWhat, &ledgerOn, &ledgerAt); err != nil {
		s.Fatal(err)
	}
	if what != ledgerWhat || on != ledgerOn || !at.Equal(ledgerAt) || !strings.Contains(what, "storefront 4f2c1d9a") || !strings.Contains(on, "namespace:eu-1/shop") || !strings.Contains(on, "cluster:eu-1") {
		s.Errorf("analysis and ledger show %q / %q at %v and %q / %q at %v, want the same app, revision, destination and time", what, on, at, ledgerWhat, ledgerOn, ledgerAt)
	}
	got, _, err := s.rows(`SELECT "Suspect change" IS NULL, "Suspect details" IS NULL FROM (` + analysis + `) x WHERE "Run" = 'r-3'`)
	if err != nil || !slices.Equal(got, []string{"[true true]"}) {
		s.Errorf("the unlisted suspect is not hidden: %v, %v", got, err)
	}
}

// section is the text of the panel i.
func section(t *testing.T, text string, i int) string {
	t.Helper()
	var d struct{ Panels []json.RawMessage }
	if err := json.Unmarshal([]byte(text), &d); err != nil {
		t.Fatal(err)
	}
	return string(d.Panels[i])
}
