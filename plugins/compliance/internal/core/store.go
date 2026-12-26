// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// schema is version 1. A finding has one row, whose id is the digest of what it is about, so the
// same result of a later push finds it. says holds only what a reader may see. A row of
// risk_decision is one step of a decision, and none is ever changed. listing is the last push of
// each scope of a scanner, with the scope _index for its index. The views are what the dashboards
// read, of the tenant default alone (ADR-064, the addition on the reader login).
const schema = `CREATE TABLE control (
	tenant_id text NOT NULL,
	version integer NOT NULL,
	id text NOT NULL,
	title text NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, version, id)
);
CREATE TABLE control_result (
	tenant_id text NOT NULL,
	control_id text NOT NULL,
	version integer NOT NULL,
	state text NOT NULL,
	open integer NOT NULL,
	accepted integer NOT NULL,
	since timestamptz NOT NULL,
	evaluated_at timestamptz NOT NULL,
	incident_id text NOT NULL,
	PRIMARY KEY (tenant_id, control_id)
);
CREATE TABLE finding (
	tenant_id text NOT NULL,
	id text NOT NULL,
	cluster text NOT NULL,
	scanner text NOT NULL,
	rule text NOT NULL,
	control_id text NOT NULL,
	base text NOT NULL,
	scope text NOT NULL,
	resource text NOT NULL,
	entity text NOT NULL,
	says text NOT NULL,
	severity text NOT NULL,
	state text NOT NULL,
	close_reason text NOT NULL,
	opened_at timestamptz NOT NULL,
	seen_at timestamptz NOT NULL,
	closed_at timestamptz,
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX finding_open ON finding (tenant_id, state, cluster, scanner, base, id) WHERE state <> 'closed';
CREATE INDEX finding_control ON finding (tenant_id, control_id, id);
CREATE TABLE listing (
	tenant_id text NOT NULL,
	cluster text NOT NULL,
	scanner text NOT NULL,
	scope text NOT NULL,
	taken_at timestamptz NOT NULL,
	listed_at timestamptz,
	passed text NOT NULL,
	PRIMARY KEY (tenant_id, cluster, scanner, scope)
);
CREATE TABLE risk_decision (
	tenant_id text NOT NULL,
	key text NOT NULL,
	decision_id text NOT NULL,
	step text NOT NULL,
	finding_id text NOT NULL,
	approval_id text NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, key),
	UNIQUE (tenant_id, approval_id, step)
);
CREATE INDEX risk_decision_finding ON risk_decision (tenant_id, finding_id, key);
CREATE TABLE posture_snapshot (
	tenant_id text NOT NULL,
	day text NOT NULL,
	version integer NOT NULL,
	passed integer NOT NULL,
	evaluated integer NOT NULL,
	accepted integer NOT NULL,
	taken_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, day)
);
CREATE VIEW finding_view WITH (security_barrier) AS SELECT id, cluster, scanner, rule, control_id, scope, resource, says, severity, state, close_reason, opened_at, seen_at, closed_at FROM finding WHERE tenant_id = 'default';
CREATE VIEW control_view WITH (security_barrier) AS SELECT r.control_id, r.version, c.title, c.doc::json ->> 'statement' AS statement, c.doc::json ->> 'why' AS why, c.doc::json ->> 'fix' AS fix, r.state, r.open, r.accepted, r.since, r.evaluated_at, r.incident_id
	FROM control_result r LEFT JOIN control c ON c.tenant_id = r.tenant_id AND c.id = r.control_id AND c.version = r.version WHERE r.tenant_id = 'default';
CREATE VIEW posture_view WITH (security_barrier) AS SELECT day, version, passed, evaluated, accepted, taken_at FROM posture_snapshot WHERE tenant_id = 'default';`

// The states of a finding. One that is excepted is closed for a reader. It stays apart for as long as
// the scanner excepts it, since the control that it failed is not mended.
const isOpen, isExcepted, isClosed = "open", "excepted", "closed"

type (
	none struct{}
	ofID struct {
		ID string `sql:"id"`
	}
	controlRow struct {
		Version int32  `sql:"version"`
		ID      string `sql:"id"`
		Title   string `sql:"title"`
		Doc     string `sql:"doc"`
	}
	ofVersion struct {
		Version int32 `sql:"version"`
	}
	resultRow struct {
		Control   string    `sql:"control_id"`
		Version   int32     `sql:"version"`
		State     string    `sql:"state"`
		Open      int32     `sql:"open"`
		Accepted  int32     `sql:"accepted"`
		Since     time.Time `sql:"since"`
		Evaluated time.Time `sql:"evaluated_at"`
		Incident  string    `sql:"incident_id"` // that was opened for it and not resolved, "" for none
	}
	findingRow struct {
		ID       string     `sql:"id"`
		Cluster  string     `sql:"cluster"`
		Scanner  string     `sql:"scanner"`
		Rule     string     `sql:"rule"`
		Control  string     `sql:"control_id"`
		Base     string     `sql:"base"`  // the scope less its kind of resource
		Scope    string     `sql:"scope"` // of the last push that had it
		Resource string     `sql:"resource"`
		Entity   string     `sql:"entity"`
		Says     string     `sql:"says"`
		Severity string     `sql:"severity"`
		State    string     `sql:"state"`
		Reason   string     `sql:"close_reason"`
		Opened   time.Time  `sql:"opened_at"`
		Seen     time.Time  `sql:"seen_at"`
		Closed   *time.Time `sql:"closed_at"`
	}
	// The filters of a list of findings, each with the id that the page follows.
	inBase struct {
		State   string `sql:"state"`
		Cluster string `sql:"cluster"`
		Scanner string `sql:"scanner"`
		Base    string `sql:"base"`
		After   string `sql:"id"`
	}
	ofScanner struct {
		State   string `sql:"state"`
		Cluster string `sql:"cluster"`
		Scanner string `sql:"scanner"`
		After   string `sql:"id"`
	}
	inState struct {
		State string `sql:"state"`
		After string `sql:"id"`
	}
	ofControl struct {
		Control string `sql:"control_id"`
		After   string `sql:"id"`
	}
	after struct {
		After string `sql:"id"`
	}
	ofScope struct {
		Cluster string `sql:"cluster"`
		Scanner string `sql:"scanner"`
		Scope   string `sql:"scope"`
	}
	ofSource struct {
		Cluster string `sql:"cluster"`
		Scanner string `sql:"scanner"`
		After   string `sql:"scope"`
	}
	listingRow struct {
		Cluster string     `sql:"cluster"`
		Scanner string     `sql:"scanner"`
		Scope   string     `sql:"scope"`
		Taken   time.Time  `sql:"taken_at"`
		Listed  *time.Time `sql:"listed_at"` // of the index: the last that was complete
		Passed  string     `sql:"passed"`    // how many resources pass each rule of a control, as JSON
	}
	decisionRow struct {
		Key      string `sql:"key"` // the id, which begins with the time, and the step
		ID       string `sql:"decision_id"`
		Step     string `sql:"step"`
		Finding  string `sql:"finding_id"`
		Approval string `sql:"approval_id"`
		Doc      string `sql:"doc"`
	}
	afterKey struct {
		Key string `sql:"key"`
	}
	ofFinding struct {
		Finding string `sql:"finding_id"`
	}
	ofTicket struct {
		Approval string `sql:"approval_id"`
	}
	snapshotRow struct {
		Day       string    `sql:"day"`
		Version   int32     `sql:"version"`
		Passed    int32     `sql:"passed"`
		Evaluated int32     `sql:"evaluated"`
		Accepted  int32     `sql:"accepted"`
		Taken     time.Time `sql:"taken_at"`
	}
)

// page is how many rows one query reads of a table that has no bound.
const page = 1000

func eq(columns ...string) (out []sql.Filter) {
	for _, c := range columns {
		out = append(out, sql.Filter{Column: c, Op: sql.FilterEqual})
	}
	return out
}

func follows(column string, by ...sql.Filter) []sql.Filter {
	return append(by, sql.Filter{Column: column, Op: sql.FilterGreater})
}

func byID() []sql.Order { return []sql.Order{{Column: "id"}} }

var (
	putControl    = sql.Upsert[controlRow, none]("put_control", "control", []string{"version", "id"})
	countControls = sql.Count[ofVersion]("count_controls", "control", eq("version"))
	putResult     = sql.Upsert[resultRow, none]("put_result", "control_result", []string{"control_id"})
	listResults   = sql.List[none, resultRow]("list_results", "control_result", nil, []sql.Order{{Column: "control_id"}}, page)

	putFinding   = sql.Upsert[findingRow, none]("put_finding", "finding", []string{"id"})
	getFinding   = sql.Get[ofID, findingRow]("get_finding", "finding", []string{"id"})
	openInBase   = sql.List[inBase, findingRow]("open_in_base", "finding", follows("id", eq("state", "cluster", "scanner", "base")...), byID(), page)
	openOfSource = sql.List[ofScanner, findingRow]("open_of_source", "finding", follows("id", eq("state", "cluster", "scanner")...), byID(), page)
	openFindings = sql.List[inState, findingRow]("open_findings", "finding", follows("id", eq("state")...), byID(), page)
	ofOneControl = sql.List[ofControl, findingRow]("findings_of_control", "finding", follows("id", eq("control_id")...), byID(), page)
	allFindings  = sql.List[after, findingRow]("all_findings", "finding", follows("id"), byID(), page)

	putListing  = sql.Upsert[listingRow, none]("put_listing", "listing", []string{"cluster", "scanner", "scope"})
	getListing  = sql.Get[ofScope, listingRow]("get_listing", "listing", []string{"cluster", "scanner", "scope"})
	dropListing = sql.Delete[ofScope, none]("drop_listing", "listing", []string{"cluster", "scanner", "scope"})
	ofOneSource = sql.List[ofSource, listingRow]("listings_of_source", "listing", follows("scope", eq("cluster", "scanner")...), []sql.Order{{Column: "scope"}}, page)
	allListings = sql.List[none, listingRow]("all_listings", "listing", nil, []sql.Order{{Column: "cluster"}, {Column: "scanner"}, {Column: "scope"}}, maxListings)

	addDecision     = sql.Insert[decisionRow, none]("add_decision", "risk_decision")
	stepsOfTicket   = sql.List[ofTicket, decisionRow]("steps_of_ticket", "risk_decision", eq("approval_id"), []sql.Order{{Column: "key"}}, page)
	stepsOfFinding  = sql.List[ofFinding, decisionRow]("steps_of_finding", "risk_decision", eq("finding_id"), []sql.Order{{Column: "key", Desc: true}}, 2*page)
	lastSteps       = sql.List[none, decisionRow]("last_steps", "risk_decision", nil, []sql.Order{{Column: "key", Desc: true}}, 2*page)
	stepsThatFollow = sql.List[afterKey, decisionRow]("steps_that_follow", "risk_decision", follows("key"), []sql.Order{{Column: "key"}}, page)

	putSnapshot   = sql.Upsert[snapshotRow, none]("put_snapshot", "posture_snapshot", []string{"day"})
	lastSnapshots = sql.List[none, snapshotRow]("last_snapshots", "posture_snapshot", nil, []sql.Order{{Column: "day", Desc: true}}, maxDays)
)

// maxDays is how far Trend goes back, and maxListings how many scopes of all scanners of a tenant
// count.
//
// ponytail: 10,000 scopes, each a namespace of a cluster, read in one page. Pages by cluster when a
// tenant has more.
const maxDays, maxListings = 400, 10_000

// kindEvaluate is the job that evaluates the controls of a tenant.
const kindEvaluate = "evaluate"

// Durable is what the row owns.
func Durable() durable.Spec {
	return durable.Spec{JobKinds: []durable.JobKind{{Name: kindEvaluate, Class: durable.QueueCompliance}},
		Schema: &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{putControl, countControls, putResult, listResults, putFinding, getFinding, openInBase, openOfSource, openFindings, ofOneControl, allFindings,
				putListing, getListing, dropListing, ofOneSource, allListings, addDecision, stepsOfTicket, stepsOfFinding, lastSteps, stepsThatFollow, putSnapshot, lastSnapshots}}},
	}
}

// every calls fn with each row of a list that is read by pages, where next makes the input of the
// page that follows a row.
func every[In, Out any](ctx context.Context, tx sql.Tx, op sql.Operation[In, Out], in In, next func(Out) In, fn func(Out) error) error {
	for {
		rows, err := sql.ExecList(ctx, tx, op, in)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := fn(r); err != nil {
				return err
			}
		}
		if len(rows) < page {
			return nil
		}
		in = next(rows[len(rows)-1])
	}
}

// digest is one value for each list of parts.
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// shown is what a reader sees of the row. The filter is asked again, since a later catalogue may
// know more of a rule than the one that wrote the row.
func (r *row) shown(f findingRow, accepted bool) compliance.Finding {
	control := r.cat.Of(f.Scanner, f.Rule)
	out := compliance.Finding{ID: f.ID, Cluster: f.Cluster, Scanner: f.Scanner, Rule: f.Rule, Control: control, Title: r.cat.Title(control), Text: r.cat.Text(f.Scanner, f.Rule, f.Says),
		Resource: f.Resource, Severity: f.Severity, Open: f.State == isOpen, Reason: compliance.Reason(f.Reason), Accepted: accepted, Opened: f.Opened.UTC(), Seen: f.Seen.UTC()}
	if f.Closed != nil {
		out.Closed = f.Closed.UTC()
	}
	out.Entity, _ = entity.Parse(f.Entity)
	return out
}

func (d decisionRow) decision() (out compliance.Decision, err error) {
	if err := json.Unmarshal([]byte(d.Doc), &out); err != nil {
		return out, fmt.Errorf("compliance: the decision %s does not read: %w", d.ID, err)
	}
	return out, nil
}
