// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"fmt"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// schema is version 1 (06-c3-chatops-oncall.md section 8.2). A page is live while its provider has to be
// asked about it or told something, owes says what it was not told yet, and looks how often it was told that
// in vain. held_at is written by who changes a row and holds it until the end of the transaction. watch is the dead-man watch: one row for
// each tenant.
const schema = `CREATE TABLE provider_binding (
	tenant_id text NOT NULL,
	match text NOT NULL,
	provider text NOT NULL,
	policy text NOT NULL,
	page_min_priority text NOT NULL,
	bound_by text NOT NULL,
	bound_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, match)
);
CREATE TABLE page (
	tenant_id text NOT NULL,
	incident_id text NOT NULL,
	provider text NOT NULL,
	policy text NOT NULL,
	provider_page_ref text NOT NULL,
	status text NOT NULL,
	live boolean NOT NULL,
	owes text NOT NULL,
	looks integer NOT NULL,
	attempts integer NOT NULL,
	correlation_key text NOT NULL,
	pillar text NOT NULL,
	priority text NOT NULL,
	asked_at timestamptz NOT NULL,
	sent_at timestamptz,
	acked_by text NOT NULL,
	acked_via text NOT NULL,
	held_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, incident_id, provider)
);
CREATE INDEX page_live ON page (tenant_id, incident_id) WHERE live;
CREATE TABLE watch (
	tenant_id text NOT NULL,
	id text NOT NULL,
	beat_at timestamptz,
	missed boolean NOT NULL,
	told boolean NOT NULL,
	target text NOT NULL,
	held_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);`

type (
	none    struct{}
	ofMatch struct {
		Match string `sql:"match"`
	}
	bindingRow struct {
		Match       string    `sql:"match"`
		Provider    string    `sql:"provider"`
		Policy      string    `sql:"policy"`
		MinPriority string    `sql:"page_min_priority"`
		By          string    `sql:"bound_by"`
		At          time.Time `sql:"bound_at"`
	}
	ofIncident struct {
		Incident string `sql:"incident_id"`
	}
	liveAfter struct {
		Incident string `sql:"incident_id"`
		Live     bool   `sql:"live"`
	}
	pageHeld struct {
		Incident string    `sql:"incident_id"`
		Provider string    `sql:"provider"`
		Held     time.Time `sql:"held_at"`
	}
	pageRow struct {
		Incident string     `sql:"incident_id"`
		Provider string     `sql:"provider"`
		Policy   string     `sql:"policy"`
		Ref      string     `sql:"provider_page_ref"`
		Status   string     `sql:"status"`
		Live     bool       `sql:"live"`
		Owes     string     `sql:"owes"`
		Looks    int32      `sql:"looks"`
		Attempts int32      `sql:"attempts"`
		Key      string     `sql:"correlation_key"`
		Pillar   string     `sql:"pillar"`
		Priority string     `sql:"priority"`
		Asked    time.Time  `sql:"asked_at"`
		Sent     *time.Time `sql:"sent_at"`
		By       string     `sql:"acked_by"`
		Via      string     `sql:"acked_via"`
		Held     time.Time  `sql:"held_at"`
	}
	ofID struct {
		ID string `sql:"id"`
	}
	watchHeld struct {
		ID   string    `sql:"id"`
		Held time.Time `sql:"held_at"`
	}
	watchRow struct {
		ID     string     `sql:"id"`
		Beat   *time.Time `sql:"beat_at"`
		Missed bool       `sql:"missed"`
		Told   bool       `sql:"told"`
		Target string     `sql:"target"`
		Held   time.Time  `sql:"held_at"`
	}
)

// most bounds the bindings of a tenant, and listed how many live pages one query reads.
const most, listed = 1000, 200

func eq(columns ...string) (out []sql.Filter) {
	for _, c := range columns {
		out = append(out, sql.Filter{Column: c, Op: sql.FilterEqual})
	}
	return out
}

var (
	putBinding   = sql.Upsert[bindingRow, none]("put_binding", "provider_binding", []string{"match"})
	dropBinding  = sql.Delete[ofMatch, none]("drop_binding", "provider_binding", []string{"match"})
	listBindings = sql.List[none, bindingRow]("list_bindings", "provider_binding", nil, []sql.Order{{Column: "match"}}, most)

	addPage   = sql.Insert[pageRow, none]("add_page", "page")
	holdPage  = sql.Update[pageHeld, pageRow]("hold_page", "page", []string{"incident_id", "provider"}, []string{"held_at"})
	setPage   = sql.Update[pageRow, none]("set_page", "page", []string{"incident_id", "provider"}, []string{"provider_page_ref", "status", "live", "owes", "looks", "attempts", "sent_at", "acked_by", "acked_via"})
	listPages = sql.List[ofIncident, pageRow]("list_pages", "page", eq("incident_id"), []sql.Order{{Column: "provider"}}, listed)
	livePages = sql.List[liveAfter, pageRow]("live_pages", "page", append(eq("live"), sql.Filter{Column: "incident_id", Op: sql.FilterGreater}), []sql.Order{{Column: "incident_id"}, {Column: "provider"}}, listed)

	addWatch  = sql.Insert[watchRow, none]("add_watch", "watch")
	getWatch  = sql.Get[ofID, watchRow]("get_watch", "watch", []string{"id"})
	holdWatch = sql.Update[watchHeld, watchRow]("hold_watch", "watch", []string{"id"}, []string{"held_at"})
	setWatch  = sql.Update[watchRow, none]("set_watch", "watch", []string{"id"}, []string{"beat_at", "missed", "told", "target"})
)

// The kinds of jobs (03-c3-kernel.md section 8.2). Those of one page are unique on the incident.
const (
	kindPage   = "page"   // have the provider accept the page of an incident
	kindSettle = "settle" // tell the provider that a page is acknowledged or resolved
	kindNote   = "note"   // one line on the timeline
	kindTurn   = "turn"   // who is on call, where the live pages stand, and whether a beat came
	kindLook   = "look"   // where the live pages stand, half a minute after a turn
)

// Durable is what the row owns.
func Durable() durable.Spec {
	return durable.Spec{KV: true,
		JobKinds: []durable.JobKind{{Name: kindPage, Class: durable.QueueNotify}, {Name: kindSettle, Class: durable.QueueNotify}, {Name: kindNote, Class: durable.QueueNotify},
			{Name: kindTurn, Class: durable.QueueReconcile}, {Name: kindLook, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{putBinding, dropBinding, listBindings, addPage, holdPage, setPage, listPages, livePages, addWatch, getWatch, holdWatch, setWatch}}}}
}

func (b bindingRow) binding() oncallproviders.Binding {
	return oncallproviders.Binding{Match: b.Match, Provider: b.Provider, Policy: b.Policy, MinPriority: b.MinPriority}
}

func (p pageRow) page() oncallproviders.Page {
	out := oncallproviders.Page{Incident: p.Incident, Provider: p.Provider, Policy: p.Policy, Ref: p.Ref, Status: oncallproviders.Status(p.Status), Attempts: int(p.Attempts), Asked: p.Asked.UTC(), AckedBy: p.By, AckedVia: oncallproviders.Via(p.Via)}
	if p.Sent != nil {
		out.Sent = p.Sent.UTC()
	}
	return out
}

func (p pageRow) ref() oncallproviders.PageRef {
	return oncallproviders.PageRef{IncidentID: p.Incident, Ref: p.Ref}
}

// owed is what the provider of a page in the state of p has to know.
func (p pageRow) owed() string {
	return map[string]string{string(oncallproviders.Acked): owesAck, string(oncallproviders.Resolved): owesResolve}[p.Status]
}

func (p pageRow) event(by string, via oncallproviders.Via) (oncallproviders.PageEvent, error) {
	key, err := entity.Parse(p.Key)
	if err != nil {
		return oncallproviders.PageEvent{}, fmt.Errorf("paging: the key of the incident %s does not read: %w", p.Incident, err)
	}
	return oncallproviders.PageEvent{Incident: p.Incident, Key: key, Pillar: p.Pillar, Priority: p.Priority, Provider: p.Provider, By: by, Via: via}, nil
}

// absent takes the error of an operation that found no row for no error.
func absent[T any](v T, err error) (T, bool, error) {
	if errors.Is(err, sql.ErrNotFound) {
		return v, false, nil
	}
	return v, err == nil, err
}
