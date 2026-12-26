// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// schema is version 1. Each table is one of the tenant of the handle. change_plan has every plan
// that a change had, of which digest names the one of now. The index on approval_id is what keeps
// one ticket from letting two changes through. external_change has what senders told of, and
// change_target every change that wrote, by each thing that it is on. change_view is what the dashboards
// read, the changes of both kinds of the tenant default (ADR-064, the addition on the reader login): it
// reads columns and no plan, since one document that PostgreSQL does not read would fail it for all.
const schema = `CREATE TABLE change_record (
	tenant_id text NOT NULL,
	id text NOT NULL,
	state text NOT NULL,
	reason text NOT NULL,
	verdict text NOT NULL,
	approval_id text NOT NULL,
	rollback_of text NOT NULL,
	requester text NOT NULL,
	tier int NOT NULL,
	digest bytea NOT NULL,
	token_id text NOT NULL,
	token_ends timestamptz NOT NULL,
	seen_at timestamptz NOT NULL,
	held_at timestamptz NOT NULL,
	created_at timestamptz NOT NULL,
	updated_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX change_record_state ON change_record (tenant_id, state, id);
CREATE INDEX change_record_rollback ON change_record (tenant_id, rollback_of, id);
CREATE INDEX change_record_ticket ON change_record (tenant_id, approval_id, id);
CREATE UNIQUE INDEX change_record_approved ON change_record (tenant_id, approval_id) WHERE state NOT IN ('planned', 'pending_approval', 'denied', 'expired');
CREATE TABLE change_plan (
	tenant_id text NOT NULL,
	change_id text NOT NULL,
	digest bytea NOT NULL,
	doc text NOT NULL,
	pre_state text NOT NULL,
	executor text NOT NULL,
	action text NOT NULL,
	target text NOT NULL,
	PRIMARY KEY (tenant_id, change_id, digest)
);
CREATE TABLE change_receipt (
	tenant_id text NOT NULL,
	change_id text NOT NULL,
	token_id text NOT NULL,
	doc text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, change_id, token_id)
);
CREATE TABLE verification (
	tenant_id text NOT NULL,
	change_id text NOT NULL,
	verdict text NOT NULL,
	reason text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, change_id)
);
CREATE TABLE external_change (
	tenant_id text NOT NULL,
	id text NOT NULL,
	source text NOT NULL,
	app text NOT NULL,
	revision text NOT NULL,
	outcome text NOT NULL,
	actor_kind text NOT NULL,
	summary text NOT NULL,
	targets text NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE change_target (
	tenant_id text NOT NULL,
	entity text NOT NULL,
	change_id text NOT NULL,
	external boolean NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, entity, change_id)
);
CREATE INDEX change_target_at ON change_target (tenant_id, entity, at DESC, change_id);
CREATE VIEW change_view WITH (security_barrier) AS SELECT x.*, coalesce(applied_at, created_at) AS at FROM (
	SELECT r.id, 'platform' AS source, p.executor AS actor, p.action AS summary, p.target AS targets, r.state, r.verdict, r.reason,
		r.requester, r.tier, r.approval_id, r.rollback_of, r.created_at, (SELECT min(w.at) FROM change_receipt w WHERE w.tenant_id = r.tenant_id AND w.change_id = r.id) AS applied_at, r.updated_at
	FROM change_record r LEFT JOIN change_plan p ON p.tenant_id = r.tenant_id AND p.change_id = r.id AND p.digest = r.digest WHERE r.tenant_id = 'default'
	UNION ALL SELECT id, source, actor_kind, btrim(concat_ws(' ', app, revision, summary)), (SELECT string_agg(t, ' ') FROM json_array_elements_text(CASE WHEN targets = 'null' THEN '[]' ELSE targets END::json) t), outcome, '', '',
		'', NULL, '', '', at, at, at FROM external_change WHERE tenant_id = 'default') x;`

type (
	none   struct{}
	record struct {
		ID         string    `sql:"id"`
		State      string    `sql:"state"`
		Reason     string    `sql:"reason"`
		Verdict    string    `sql:"verdict"`
		ApprovalID string    `sql:"approval_id"`
		RollbackOf string    `sql:"rollback_of"`
		Requester  string    `sql:"requester"`
		Tier       int32     `sql:"tier"`
		Digest     []byte    `sql:"digest"`
		TokenID    string    `sql:"token_id"`
		TokenEnds  time.Time `sql:"token_ends"`
		SeenAt     time.Time `sql:"seen_at"`
		HeldAt     time.Time `sql:"held_at"`
		CreatedAt  time.Time `sql:"created_at"`
		UpdatedAt  time.Time `sql:"updated_at"`
	}
	ofID struct {
		ID string `sql:"id"`
	}
	touched struct {
		ID     string    `sql:"id"`
		HeldAt time.Time `sql:"held_at"`
	}
	seen struct {
		ID      string    `sql:"id"`
		TokenID string    `sql:"token_id"`
		SeenAt  time.Time `sql:"seen_at"`
	}
	below struct {
		ID string `sql:"id"`
	}
	belowState struct {
		ID    string `sql:"id"`
		State string `sql:"state"`
	}
	belowRollback struct {
		ID         string `sql:"id"`
		RollbackOf string `sql:"rollback_of"`
	}
	onTicket struct {
		ApprovalID string `sql:"approval_id"`
		ID         string `sql:"id"` // the changes after it
	}
	planKey struct {
		ChangeID string `sql:"change_id"`
		Digest   []byte `sql:"digest"`
	}
	planRow struct {
		ChangeID string `sql:"change_id"`
		Digest   []byte `sql:"digest"`
		Doc      string `sql:"doc"`       // the plan without its pre-state
		PreState string `sql:"pre_state"` // of the last dispatch, "" for none
		Executor string `sql:"executor"`
		Action   string `sql:"action"`
		Target   string `sql:"target"`
	}
	ofChange struct {
		ChangeID string `sql:"change_id"`
	}
	receiptRow struct {
		ChangeID string    `sql:"change_id"`
		TokenID  string    `sql:"token_id"`
		Doc      string    `sql:"doc"`
		At       time.Time `sql:"at"`
	}
	verdictRow struct {
		ChangeID string    `sql:"change_id"`
		Verdict  string    `sql:"verdict"`
		Reason   string    `sql:"reason"`
		At       time.Time `sql:"at"`
	}
)

// page is how many changes one query of a list reads, and newest is above every id.
const (
	page   = 100
	newest = "z"
)

var (
	addChange = sql.Insert[record, none]("add_change", "change_record")
	getChange = sql.Get[ofID, record]("get_change", "change_record", []string{"id"})
	// holdChange holds the row to the end of the transaction, so what is read of it stays true.
	holdChange = sql.Update[touched, record]("hold_change", "change_record", []string{"id"}, []string{"held_at"})
	setChange  = sql.Update[record, none]("set_change", "change_record", []string{"id"}, []string{"state", "reason", "verdict", "approval_id", "tier", "digest", "token_id", "token_ends", "seen_at", "updated_at"})
	// seeCall finds the change only while the call of the token is open.
	seeCall       = sql.Update[seen, none]("see_call", "change_record", []string{"id", "token_id"}, []string{"seen_at"})
	listChanges   = sql.List[below, ofID]("list_changes", "change_record", []sql.Filter{{Column: "id", Op: sql.FilterLess}}, []sql.Order{{Column: "id", Desc: true}}, page)
	listInState   = sql.List[belowState, ofID]("list_changes_in", "change_record", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "id", Op: sql.FilterLess}}, []sql.Order{{Column: "id", Desc: true}}, page)
	listRollbacks = sql.List[belowRollback, ofID]("list_rollbacks", "change_record", []sql.Filter{{Column: "rollback_of", Op: sql.FilterEqual}, {Column: "id", Op: sql.FilterLess}}, []sql.Order{{Column: "id", Desc: true}}, page)
	listOnTicket  = sql.List[onTicket, ofID]("list_on_ticket", "change_record", []sql.Filter{{Column: "approval_id", Op: sql.FilterEqual}, {Column: "id", Op: sql.FilterGreater}}, []sql.Order{{Column: "id"}}, page)

	putPlan    = sql.Upsert[planRow, none]("put_plan", "change_plan", []string{"change_id", "digest"})
	getPlan    = sql.Get[planKey, planRow]("get_plan", "change_plan", []string{"change_id", "digest"})
	addReceipt = sql.Insert[receiptRow, none]("add_receipt", "change_receipt")
	getReceipt = sql.List[ofChange, receiptRow]("get_receipt", "change_receipt", []sql.Filter{{Column: "change_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "at", Desc: true}}, 1)
	addVerdict = sql.Insert[verdictRow, none]("add_verdict", "verification")
)

// The job kinds of the row (03-c3-kernel.md section 8.2).
const (
	AskKind    = "ask"    // asks for the approval of a change that has no ticket
	WatchKind  = "watch"  // finds the call that nobody can report on any more
	VerifyKind = "verify" // runs the checks after a write
)

// Durable is what the row declares to durable.
func Durable() durable.Spec {
	return durable.Spec{
		JobKinds: []durable.JobKind{{Name: AskKind, Class: durable.QueueReconcile}, {Name: WatchKind, Class: durable.QueueReconcile}, {Name: VerifyKind, Class: durable.QueueRemediate}},
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{addChange, getChange, holdChange, setChange, seeCall, listChanges, listInState, listRollbacks, listOnTicket,
				putPlan, getPlan, addReceipt, getReceipt, addVerdict, putExternal, getExternal, putTarget, dropTarget, listTargets, listLanded}},
		},
	}
}

// held is a change with what the ledger alone knows of it.
type held struct {
	changes.Change
	ticket string    // of its approval, "" for one that is still to be asked for
	token  string    // the nonce of the open token, "" for none
	ends   time.Time // of that token
	seen   time.Time // the last sign of life of the process that signed it
	back   bool      // it is taken back now, of which no ticket tells
}

func read(ctx context.Context, tx sql.Tx, id string, x record, err error) (c held, _ error) {
	if errors.Is(err, sql.ErrNotFound) {
		return c, fmt.Errorf("%w: %q", changes.ErrUnknown, id)
	}
	if err != nil {
		return c, err
	}
	c = held{ticket: x.ApprovalID, token: x.TokenID, ends: x.TokenEnds.UTC(), seen: x.SeenAt.UTC(), Change: changes.Change{ID: x.ID, State: changes.State(x.State), Reason: x.Reason,
		Verdict: changes.Verdict(x.Verdict), Requester: x.Requester, Tier: int(x.Tier), Created: x.CreatedAt.UTC(), Updated: x.UpdatedAt.UTC()}}
	p, err := sql.Exec(ctx, tx, getPlan, planKey{x.ID, x.Digest})
	if err != nil {
		return held{}, fmt.Errorf("change-hub: the plan of the change %s: %w", x.ID, err)
	}
	if err := json.Unmarshal([]byte(p.Doc), &c.Plan); err != nil {
		return held{}, fmt.Errorf("change-hub: the plan of the change %s: %w", x.ID, err)
	}
	if p.PreState != "" {
		c.Plan.PreState = json.RawMessage(p.PreState)
	}
	if d := c.Plan.Digest(); string(d[:]) != string(x.Digest) { // what was approved is not what is stored
		return held{}, fmt.Errorf("change-hub: the plan of the change %s has another digest than the change", x.ID)
	}
	got, err := sql.ExecList(ctx, tx, getReceipt, ofChange{x.ID})
	if err == nil && len(got) > 0 {
		c.Applied, c.Receipt = got[0].At.UTC(), &changes.Receipt{}
		err = json.Unmarshal([]byte(got[0].Doc), c.Receipt)
	}
	return c, err
}

func load(ctx context.Context, tx sql.Tx, id string) (held, error) {
	x, err := sql.Exec(ctx, tx, getChange, ofID{id})
	return read(ctx, tx, id, x, err)
}

func (r *row) get(ctx context.Context, id string) (c held, err error) {
	err = r.db.InTx(ctx, func(tx sql.Tx) (err error) { c, err = load(ctx, tx, id); return err })
	return c, err
}

// write is c as its row has it, whose plan it stores.
func (c *held) write(ctx context.Context, tx sql.Tx) (record, error) {
	p, digest := c.Plan, c.Plan.Digest()
	p.PreState = nil
	doc, err := json.Marshal(p)
	if err == nil {
		_, err = sql.Exec(ctx, tx, putPlan, planRow{c.ID, digest[:], string(doc), string(c.Plan.PreState), p.Executor, p.Action, p.Target.String()})
	}
	return record{ID: c.ID, State: string(c.State), Reason: c.Reason, Verdict: string(c.Verdict), ApprovalID: c.ticket, RollbackOf: c.Plan.RollbackOf, Requester: c.Requester,
		Tier: int32(c.Tier), Digest: digest[:], TokenID: c.token, TokenEnds: c.ends, SeenAt: c.seen, HeldAt: c.Updated, CreatedAt: c.Created, UpdatedAt: c.Updated}, err
}
