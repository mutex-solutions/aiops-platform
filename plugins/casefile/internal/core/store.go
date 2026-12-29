// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// schema is version 1. correlation has one row for each key that was ever used, which says the open
// incident on it: who opens or ends an incident holds that row, so no key has two, and the index
// incident_open holds it too. holder says where an alert is, by its fingerprint. incident_change is
// what is known of a change that landed on the incident, one that a person asked for or one that a
// sender told of. incident_event is the timeline, of which no row is ever changed. The views are what
// the dashboards read, of the tenant default alone (ADR-064, the addition on the reader login).
const schema = `CREATE TABLE correlation (
	tenant_id text NOT NULL,
	key text NOT NULL,
	held_at timestamptz NOT NULL,
	incident_id text NOT NULL DEFAULT '',
	PRIMARY KEY (tenant_id, key)
);
CREATE TABLE incident (
	tenant_id text NOT NULL,
	id text NOT NULL,
	correlation_key text NOT NULL,
	kind text NOT NULL,
	open boolean NOT NULL,
	state text NOT NULL,
	title text NOT NULL,
	summary text NOT NULL,
	pillar text NOT NULL,
	priority text NOT NULL,
	basis text NOT NULL,
	severity text NOT NULL,
	criticality text NOT NULL,
	investigate_policy text NOT NULL,
	merged_into_id text NOT NULL,
	change_id text NOT NULL,
	alerts integer NOT NULL,
	firing integer NOT NULL,
	events integer NOT NULL,
	runs integer NOT NULL,
	opened_at timestamptz NOT NULL,
	updated_at timestamptz NOT NULL,
	closed_at timestamptz,
	held_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX incident_open ON incident (tenant_id, correlation_key) WHERE open;
CREATE INDEX incident_kind ON incident (tenant_id, kind) WHERE open;
CREATE INDEX incident_state ON incident (tenant_id, state, id);
CREATE TABLE incident_alert (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	fingerprint text NOT NULL,
	signal_id text NOT NULL,
	firing boolean NOT NULL,
	joined_at timestamptz NOT NULL,
	seen_at timestamptz NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, fingerprint)
);
CREATE INDEX incident_alert_joined ON incident_alert (tenant_id, incident_id, joined_at, fingerprint);
CREATE TABLE holder (
	tenant_id text NOT NULL,
	fingerprint text NOT NULL,
	incident_id text NOT NULL,
	signal_id text NOT NULL,
	seen_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, fingerprint)
);
CREATE TABLE incident_entity (
	tenant_id text NOT NULL,
	entity text NOT NULL,
	incident_id text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, entity, incident_id)
);
CREATE INDEX incident_entity_incident ON incident_entity (tenant_id, incident_id, entity);
CREATE TABLE incident_change (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	ref text NOT NULL,
	state text NOT NULL,
	digest text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, ref)
);
CREATE INDEX incident_change_digest ON incident_change (tenant_id, digest, incident_id, ref);
CREATE INDEX incident_change_ref ON incident_change (tenant_id, ref, incident_id);
CREATE TABLE incident_event (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	seq integer NOT NULL,
	at timestamptz NOT NULL,
	kind text NOT NULL,
	actor text NOT NULL,
	rule text NOT NULL,
	text text NOT NULL,
	detail text NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, seq)
);
CREATE TABLE investigation (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	n integer NOT NULL,
	run_id text NOT NULL,
	state text NOT NULL,
	job_id text NOT NULL,
	attempts integer NOT NULL,
	step_seq bigint NOT NULL,
	alerts_after integer NOT NULL,
	changes_after integer NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, n)
);
CREATE TABLE artifact (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	id text NOT NULL,
	kind text NOT NULL,
	at timestamptz NOT NULL,
	doc text NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, id)
);
CREATE VIEW incident_view WITH (security_barrier) AS SELECT id, correlation_key, open, state, title, summary, pillar, priority, basis, severity, criticality, merged_into_id, alerts, firing, runs, opened_at, updated_at, closed_at
	FROM incident WHERE tenant_id = 'default';
CREATE VIEW incident_event_view WITH (security_barrier) AS SELECT incident_id, seq, at, kind, actor, rule, text FROM incident_event WHERE tenant_id = 'default';
CREATE VIEW incident_change_view WITH (security_barrier) AS SELECT incident_id, ref AS change_id, at FROM incident_change WHERE tenant_id = 'default';
CREATE VIEW investigation_view WITH (security_barrier) AS SELECT incident_id, n, run_id, state, (d ->> 'asked')::timestamptz AS asked_at, (d ->> 'started')::timestamptz AS started_at, (d ->> 'ended')::timestamptz AS ended_at,
	coalesce(d ->> 'harness', '') AS harness, coalesce((d ->> 'steps')::integer, 0) AS steps, coalesce(d ->> 'flags', '[]') AS flags, d -> 'rca' ->> 'summary' AS summary, d -> 'rca' ->> 'cause' AS cause,
	coalesce(d -> 'rca' ->> 'followUps', '[]') AS follow_ups, coalesce(d ->> 'text', d ->> 'digest', d ->> 'failure', d ->> 'waits', '') AS text, alerts_after, changes_after
	FROM (SELECT i.*, doc::json AS d FROM investigation i WHERE tenant_id = 'default') x;`

// investigationEvidence adds the citations and the suspect only when it was on the run's candidate list.
const investigationEvidence = `CREATE OR REPLACE VIEW investigation_view WITH (security_barrier) AS SELECT incident_id, n, run_id, state, (d ->> 'asked')::timestamptz AS asked_at, (d ->> 'started')::timestamptz AS started_at, (d ->> 'ended')::timestamptz AS ended_at,
	coalesce(d ->> 'harness', '') AS harness, coalesce((d ->> 'steps')::integer, 0) AS steps, coalesce(d ->> 'flags', '[]') AS flags, d -> 'rca' ->> 'summary' AS summary, d -> 'rca' ->> 'cause' AS cause,
	coalesce(d -> 'rca' ->> 'followUps', '[]') AS follow_ups, coalesce(d ->> 'text', d ->> 'digest', d ->> 'failure', d ->> 'waits', '') AS text, alerts_after, changes_after,
	d -> 'rca' ->> 'evidence' AS evidence, CASE WHEN d -> 'rca' ->> 'suspectListed' = 'true' THEN nullif(d -> 'rca' ->> 'suspectChangeId', '') END AS suspect_change_id
	FROM (SELECT i.*, doc::json AS d FROM investigation i WHERE tenant_id = 'default') x;`

type (
	none struct{}
	ofID struct {
		ID string `sql:"id"`
	}
	inState struct {
		Incident string `sql:"incident_id"`
		State    string `sql:"state"`
		Ref      string `sql:"ref"` // the changes after it
	}
	ofIncident struct {
		Incident string `sql:"incident_id"`
	}
	keyHeld struct {
		Key  string    `sql:"key"`
		Held time.Time `sql:"held_at"`
	}
	ofKey struct {
		Key string `sql:"key"`
	}
	keyRow struct {
		Key      string `sql:"key"`
		Incident string `sql:"incident_id"`
	}
	held struct {
		ID   string    `sql:"id"`
		Held time.Time `sql:"held_at"`
	}
	incidentRow struct {
		ID          string     `sql:"id"`
		Key         string     `sql:"correlation_key"`
		Kind        string     `sql:"kind"`
		Open        bool       `sql:"open"`
		State       string     `sql:"state"`
		Title       string     `sql:"title"`
		Summary     string     `sql:"summary"`
		Pillar      string     `sql:"pillar"`
		Priority    string     `sql:"priority"`
		Basis       string     `sql:"basis"`
		Severity    string     `sql:"severity"`
		Criticality string     `sql:"criticality"`
		Policy      string     `sql:"investigate_policy"`
		Into        string     `sql:"merged_into_id"`
		Change      string     `sql:"change_id"`
		Alerts      int32      `sql:"alerts"`
		Firing      int32      `sql:"firing"`
		Events      int32      `sql:"events"`
		Runs        int32      `sql:"runs"`
		Opened      time.Time  `sql:"opened_at"`
		Updated     time.Time  `sql:"updated_at"`
		Closed      *time.Time `sql:"closed_at"`
		Held        time.Time  `sql:"held_at"`
	}
	ofKind struct {
		Kind string `sql:"kind"`
		Open bool   `sql:"open"`
	}
	before struct {
		ID string `sql:"id"`
	}
	beforeInState struct {
		ID    string `sql:"id"`
		State string `sql:"state"`
	}
	beforeOpen struct {
		ID   string `sql:"id"`
		Open bool   `sql:"open"`
	}
	ofAlert struct {
		Incident    string `sql:"incident_id"`
		Fingerprint string `sql:"fingerprint"`
	}
	alertRow struct {
		Incident    string    `sql:"incident_id"`
		Fingerprint string    `sql:"fingerprint"`
		Signal      string    `sql:"signal_id"`
		Firing      bool      `sql:"firing"`
		Joined      time.Time `sql:"joined_at"`
		Seen        time.Time `sql:"seen_at"`
		Doc         string    `sql:"doc"`
	}
	afterAlert struct {
		Incident    string `sql:"incident_id"`
		Fingerprint string `sql:"fingerprint"`
	}
	ofFingerprint struct {
		Fingerprint string `sql:"fingerprint"`
	}
	holderRow struct {
		Fingerprint string    `sql:"fingerprint"`
		Incident    string    `sql:"incident_id"`
		Signal      string    `sql:"signal_id"` // the last one of the alert
		Seen        time.Time `sql:"seen_at"`
	}
	entityRow struct {
		Entity   string    `sql:"entity"`
		Incident string    `sql:"incident_id"`
		At       time.Time `sql:"at"`
	}
	onEntity struct {
		Entity   string `sql:"entity"`
		Incident string `sql:"incident_id"`
	}
	afterEntity struct {
		Incident string `sql:"incident_id"`
		Entity   string `sql:"entity"`
	}
	ofChange struct {
		Incident string `sql:"incident_id"`
		Ref      string `sql:"ref"`
	}
	ofDigest struct {
		Digest string `sql:"digest"`
	}
	ofRef struct {
		Ref string `sql:"ref"`
	}
	changeRow struct {
		Incident string    `sql:"incident_id"`
		Ref      string    `sql:"ref"`
		State    string    `sql:"state"`  // where the change stood when it was last looked at, "" for one of a sender
		Digest   string    `sql:"digest"` // of its plan, in hex
		At       time.Time `sql:"at"`
	}
	afterLine struct {
		Incident string `sql:"incident_id"`
		Seq      int32  `sql:"seq"`
	}
	linesOf struct {
		Incident string `sql:"incident_id"`
		Kind     string `sql:"kind"`
	}
	lineRow struct {
		Incident string    `sql:"incident_id"`
		Seq      int32     `sql:"seq"`
		At       time.Time `sql:"at"`
		Kind     string    `sql:"kind"`
		Actor    string    `sql:"actor"`
		Rule     string    `sql:"rule"`
		Text     string    `sql:"text"`
		Detail   string    `sql:"detail"`
	}
	ofRun struct {
		Incident string `sql:"incident_id"`
		N        int32  `sql:"n"`
	}
	runRow struct {
		Incident string `sql:"incident_id"`
		N        int32  `sql:"n"`
		ID       string `sql:"run_id"`
		State    string `sql:"state"`
		Job      string `sql:"job_id"`
		Attempts int32  `sql:"attempts"`
		Step     int64  `sql:"step_seq"` // the last one that was looked at
		Alerts   int32  `sql:"alerts_after"`
		Changes  int32  `sql:"changes_after"`
		Doc      string `sql:"doc"`
	}
	artifactRow struct {
		Incident string    `sql:"incident_id"`
		ID       string    `sql:"id"`
		Kind     string    `sql:"kind"`
		At       time.Time `sql:"at"`
		Doc      string    `sql:"doc"`
	}
)

// page is how many rows one query reads, and newest is above every id of an incident.
const (
	page   = 1000
	newest = "z"
)

func eq(columns ...string) (out []sql.Filter) {
	for _, c := range columns {
		out = append(out, sql.Filter{Column: c, Op: sql.FilterEqual})
	}
	return out
}

func than(column string, op sql.FilterOp, by ...sql.Filter) []sql.Filter {
	return append(by, sql.Filter{Column: column, Op: op})
}

var (
	holdKey = sql.Upsert[keyHeld, keyRow]("hold_key", "correlation", []string{"key"})
	getKey  = sql.Get[ofKey, keyRow]("get_key", "correlation", []string{"key"})
	setKey  = sql.Update[keyRow, none]("set_key", "correlation", []string{"key"}, []string{"incident_id"})

	addIncident  = sql.Insert[incidentRow, none]("add_incident", "incident")
	getIncident  = sql.Get[ofID, incidentRow]("get_incident", "incident", []string{"id"})
	holdIncident = sql.Update[held, incidentRow]("hold_incident", "incident", []string{"id"}, []string{"held_at"})
	setIncident  = sql.Update[incidentRow, none]("set_incident", "incident", []string{"id"}, []string{"open", "state", "priority", "basis", "severity", "criticality", "merged_into_id", "change_id",
		"alerts", "firing", "events", "runs", "updated_at", "closed_at"})
	countKind   = sql.Count[ofKind]("count_kind", "incident", eq("kind", "open"))
	listAll     = sql.List[before, incidentRow]("list_incidents", "incident", than("id", sql.FilterLess), []sql.Order{{Column: "id", Desc: true}}, page)
	listInState = sql.List[beforeInState, incidentRow]("list_incidents_in", "incident", than("id", sql.FilterLess, eq("state")...), []sql.Order{{Column: "id", Desc: true}}, page)
	listOpen    = sql.List[beforeOpen, incidentRow]("list_open_incidents", "incident", than("id", sql.FilterLess, eq("open")...), []sql.Order{{Column: "id", Desc: true}}, page)

	putAlert   = sql.Upsert[alertRow, none]("put_alert", "incident_alert", []string{"incident_id", "fingerprint"})
	getAlert   = sql.Get[ofAlert, alertRow]("get_alert", "incident_alert", []string{"incident_id", "fingerprint"})
	lastAlerts = sql.List[ofIncident, alertRow]("last_alerts", "incident_alert", eq("incident_id"), []sql.Order{{Column: "joined_at", Desc: true}, {Column: "fingerprint"}}, incidents.MaxMembers)
	allAlerts  = sql.List[afterAlert, alertRow]("all_alerts", "incident_alert", than("fingerprint", sql.FilterGreater, eq("incident_id")...), []sql.Order{{Column: "fingerprint"}}, page)
	putHolder  = sql.Upsert[holderRow, none]("put_holder", "holder", []string{"fingerprint"})
	getHolder  = sql.Get[ofFingerprint, holderRow]("get_holder", "holder", []string{"fingerprint"})

	putEntity  = sql.Upsert[entityRow, none]("put_entity", "incident_entity", []string{"entity", "incident_id"})
	entitiesOf = sql.List[afterEntity, onEntity]("entities_of", "incident_entity", than("entity", sql.FilterGreater, eq("incident_id")...), []sql.Order{{Column: "entity"}}, page)
	dropEntity = sql.Delete[onEntity, none]("drop_entity", "incident_entity", []string{"entity", "incident_id"})
	onOneOf    = sql.List[onEntity, onEntity]("incidents_on", "incident_entity", than("incident_id", sql.FilterGreater, eq("entity")...), []sql.Order{{Column: "incident_id"}}, page)

	putChange  = sql.Upsert[changeRow, none]("put_change", "incident_change", []string{"incident_id", "ref"})
	getChange  = sql.Get[ofChange, changeRow]("get_change", "incident_change", []string{"incident_id", "ref"})
	changesOn  = sql.List[ofIncident, changeRow]("changes_on", "incident_change", eq("incident_id"), []sql.Order{{Column: "at", Desc: true}, {Column: "ref"}}, page)
	withDigest = sql.List[ofDigest, changeRow]("changes_of_digest", "incident_change", eq("digest"), []sql.Order{{Column: "incident_id"}, {Column: "ref"}}, page)
	changesIn  = sql.List[inState, changeRow]("changes_in", "incident_change", than("ref", sql.FilterGreater, eq("incident_id", "state")...), []sql.Order{{Column: "ref"}}, page)
	withRef    = sql.List[ofRef, changeRow]("changes_of_ref", "incident_change", eq("ref"), []sql.Order{{Column: "incident_id"}}, page)

	addLine   = sql.Insert[lineRow, none]("add_line", "incident_event")
	listLines = sql.List[afterLine, lineRow]("list_lines", "incident_event", than("seq", sql.FilterGreater, eq("incident_id")...), []sql.Order{{Column: "seq"}}, page)
	linesOfA  = sql.List[linesOf, lineRow]("lines_of_kind", "incident_event", eq("incident_id", "kind"), []sql.Order{{Column: "seq", Desc: true}}, page)

	putRun   = sql.Upsert[runRow, none]("put_investigation", "investigation", []string{"incident_id", "n"})
	getRun   = sql.Get[ofRun, runRow]("get_investigation", "investigation", []string{"incident_id", "n"})
	listRuns = sql.List[ofIncident, runRow]("list_investigations", "investigation", eq("incident_id"), []sql.Order{{Column: "n", Desc: true}}, 100)

	putArtifact = sql.Upsert[artifactRow, none]("put_artifact", "artifact", []string{"incident_id", "id"})
)

// kindInvestigate is the job of one investigation (03-c3-kernel.md section 8.2).
const kindInvestigate = "investigate"

// kindWithdraw is the job that takes a change back which waited on an incident that was merged.
const kindWithdraw = "withdraw"

// Durable is what the row owns.
func Durable() durable.Spec {
	return durable.Spec{JobKinds: []durable.JobKind{{Name: kindInvestigate, Class: durable.QueueInvestigate}, {Name: kindWithdraw, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{Version: 2, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}, {Version: 2, Kind: durable.MigrationExpand, SQL: investigationEvidence}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{holdKey, getKey, setKey, addIncident, getIncident, holdIncident, setIncident, countKind, listAll, listInState, listOpen,
				putAlert, getAlert, lastAlerts, allAlerts, putHolder, getHolder, putEntity, entitiesOf, dropEntity, onOneOf, putChange, getChange, changesOn, changesIn, withDigest, withRef, addLine, listLines, linesOfA,
				putRun, getRun, listRuns, putArtifact}}}}
}

// plain is s as a column takes it: text, with no zero byte, and at most so many bytes long.
func plain(s string, most int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
	if len(s) > most {
		s = strings.ToValidUTF8(s[:most], "")
	}
	return s
}

// line is plain on one line.
func line(s string, most int) string { return plain(strings.Join(strings.Fields(s), " "), most) }

func many(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// text is v as JSON with U+FFFD in the place of each zero character: the answer of a model may hold one,
// and PostgreSQL makes no text of it, so one answer would fail the views for all.
func text(v any) (string, error) {
	b, err := json.Marshal(v)
	var out strings.Builder
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] != '\\':
			out.WriteByte(b[i])
		case strings.HasPrefix(string(b[i:min(i+6, len(b))]), `\u0000`):
			out.WriteString(`\ufffd`)
			i += 5
		default: // an escape, of a backslash too
			out.Write(b[i : i+2])
			i++
		}
	}
	return out.String(), err
}

func (x incidentRow) incident() (in incidents.Incident, err error) {
	in.ID = x.ID
	if in.Key, err = entity.Parse(x.Key); err != nil {
		err = fmt.Errorf("casefile: the key of the incident %s does not read: %w", x.ID, err)
	}
	return in, err
}

func (x incidentRow) record() (incidents.Record, error) {
	in, err := x.incident()
	r := incidents.Record{Incident: in, State: incidents.State(x.State), Title: x.Title, Summary: x.Summary, Pillar: x.Pillar, Priority: x.Priority, Basis: x.Basis, Severity: x.Severity,
		Criticality: x.Criticality, Policy: x.Policy, Into: x.Into, Change: x.Change, Total: int(x.Alerts), Firing: int(x.Firing), Opened: x.Opened.UTC(), Updated: x.Updated.UTC()}
	if x.Closed != nil {
		r.Closed = x.Closed.UTC()
	}
	return r, err
}

func (x alertRow) alert() (a incidents.Alert, err error) {
	if err = json.Unmarshal([]byte(x.Doc), &a); err != nil {
		return a, fmt.Errorf("casefile: the alert %s does not read: %w", x.Fingerprint, err)
	}
	a.Fingerprint, a.Signal, a.Firing, a.Joined, a.Seen = x.Fingerprint, x.Signal, x.Firing, x.Joined.UTC(), x.Seen.UTC()
	return a, nil
}

func (x lineRow) entry() (e incidents.Entry, err error) {
	e = incidents.Entry{Seq: int(x.Seq), At: x.At.UTC(), Kind: x.Kind, Actor: x.Actor, Rule: x.Rule, Text: x.Text}
	if err = json.Unmarshal([]byte(x.Detail), &e.Detail); err != nil {
		err = fmt.Errorf("casefile: the line %d of the incident %s does not read: %w", x.Seq, x.Incident, err)
	}
	return e, err
}

func (x runRow) run() (r incidents.Run, err error) {
	if err = json.Unmarshal([]byte(x.Doc), &r); err != nil {
		return r, fmt.Errorf("casefile: the investigation %s does not read: %w", x.ID, err)
	}
	r.ID, r.State, r.AlertsAfter, r.ChangesAfter = x.ID, incidents.RunState(x.State), int(x.Alerts), int(x.Changes)
	return r, nil
}

// absent takes the error of a Get that found nothing for no error.
func absent[T any](v T, err error) (T, bool, error) {
	if errors.Is(err, sql.ErrNotFound) {
		return v, false, nil
	}
	return v, err == nil, err
}
