// SPDX-License-Identifier: Apache-2.0

package floor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// schema is version 1. Each table is one of the tenant of the handle. The index on the digest is
// what keeps two requests at once from making two open tickets for one plan.
const schema = `CREATE TABLE approval_request (
	tenant_id text NOT NULL,
	id text NOT NULL,
	digest bytea NOT NULL,
	action_class text NOT NULL,
	targets text NOT NULL,
	asked int NOT NULL,
	tier int NOT NULL,
	quorum int NOT NULL,
	requester text NOT NULL,
	state text NOT NULL,
	reason text NOT NULL,
	warning text NOT NULL,
	expires_at timestamptz NOT NULL,
	created_at timestamptz NOT NULL,
	updated_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX approval_request_open ON approval_request (tenant_id, digest) WHERE state = 'open';
CREATE INDEX approval_request_newest ON approval_request (tenant_id, created_at);
CREATE TABLE approval_decision (
	tenant_id text NOT NULL,
	request_id text NOT NULL,
	subject text NOT NULL,
	vote text NOT NULL,
	source text NOT NULL,
	void boolean NOT NULL,
	at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, request_id, subject)
);`

// matter is version 2: what a ticket stands for, as JSON, and "" for a ticket from before it and for one
// that a process of the version before writes meanwhile.
const matter = `ALTER TABLE approval_request ADD COLUMN stands_for text NOT NULL DEFAULT '';`

type (
	none   struct{}
	record struct {
		ID          string    `sql:"id"`
		Digest      []byte    `sql:"digest"`
		ActionClass string    `sql:"action_class"`
		Targets     string    `sql:"targets"` // a JSON list
		Asked       int32     `sql:"asked"`
		Tier        int32     `sql:"tier"`
		Quorum      int32     `sql:"quorum"`
		Requester   string    `sql:"requester"`
		State       string    `sql:"state"`
		Reason      string    `sql:"reason"`
		Warning     string    `sql:"warning"`
		StandsFor   string    `sql:"stands_for"` // a JSON object, or ""
		ExpiresAt   time.Time `sql:"expires_at"`
		CreatedAt   time.Time `sql:"created_at"`
		UpdatedAt   time.Time `sql:"updated_at"`
	}
	ofID struct {
		ID string `sql:"id"`
	}
	ofState struct {
		State string `sql:"state"`
	}
	ofDigest struct {
		State  string `sql:"state"`
		Digest []byte `sql:"digest"`
	}
	before struct {
		State     string    `sql:"state"`
		ExpiresAt time.Time `sql:"expires_at"`
	}
	inState struct {
		ID        string    `sql:"id"`
		State     string    `sql:"state"`
		UpdatedAt time.Time `sql:"updated_at"`
	}
	changed struct {
		ID        string    `sql:"id"`
		Asked     int32     `sql:"asked"`
		Tier      int32     `sql:"tier"`
		Quorum    int32     `sql:"quorum"`
		State     string    `sql:"state"`
		Reason    string    `sql:"reason"`
		ExpiresAt time.Time `sql:"expires_at"`
		UpdatedAt time.Time `sql:"updated_at"`
	}
	ofRequest struct {
		RequestID string `sql:"request_id"`
	}
	decision struct {
		RequestID string    `sql:"request_id"`
		Subject   string    `sql:"subject"`
		Vote      string    `sql:"vote"`
		Source    string    `sql:"source"`
		Void      bool      `sql:"void"`
		At        time.Time `sql:"at"`
	}
)

// listMax is how many tickets List returns, votesMax how many people may vote on one ticket, void
// votes included, and sweepPage how many overdue tickets one query of the sweep reads.
const listMax, votesMax, sweepPage = 1000, 1000, 100

var (
	addTicket  = sql.Insert[record, none]("add_request", "approval_request")
	getTicket  = sql.Get[ofID, record]("get_request", "approval_request", []string{"id"})
	openTicket = sql.List[ofDigest, ofID]("open_request", "approval_request", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "digest", Op: sql.FilterEqual}}, []sql.Order{{Column: "id"}}, 1)
	// holdTicket is the guarded update that settles two votes: it finds the ticket only while it is
	// in the state, and holds it from there to the end of the transaction.
	holdTicket  = sql.Update[inState, record]("hold_request", "approval_request", []string{"id", "state"}, []string{"updated_at"})
	setTicket   = sql.Update[changed, none]("set_request", "approval_request", []string{"id"}, []string{"asked", "tier", "quorum", "state", "reason", "expires_at", "updated_at"})
	allTickets  = sql.List[none, record]("all_requests", "approval_request", nil, []sql.Order{{Column: "created_at", Desc: true}, {Column: "id", Desc: true}}, listMax)
	someTickets = sql.List[ofState, record]("requests_in", "approval_request", []sql.Filter{{Column: "state", Op: sql.FilterEqual}}, []sql.Order{{Column: "created_at", Desc: true}, {Column: "id", Desc: true}}, listMax)
	overdue     = sql.List[before, ofID]("overdue_requests", "approval_request", []sql.Filter{{Column: "state", Op: sql.FilterEqual}, {Column: "expires_at", Op: sql.FilterLessOrEqual}}, []sql.Order{{Column: "expires_at"}}, sweepPage)

	putDecision  = sql.Upsert[decision, none]("put_decision", "approval_decision", []string{"request_id", "subject"})
	getDecisions = sql.List[ofRequest, decision]("get_decisions", "approval_decision", []sql.Filter{{Column: "request_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "at"}, {Column: "subject"}}, votesMax+1)
)

// Durable is what the row declares to durable.
func Durable() durable.Spec {
	return durable.Spec{
		JobKinds: []durable.JobKind{{Name: SweepKind, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{
			Version:    2,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}, {Version: 2, Kind: durable.MigrationExpand, SQL: matter}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{addTicket, getTicket, openTicket, holdTicket, setTicket, allTickets, someTickets, overdue, putDecision, getDecisions}},
		},
	}
}

// read is the ticket that x holds, without its decisions.
func (x record) read() (approval.Ticket, error) {
	t := approval.Ticket{ID: x.ID, ActionClass: x.ActionClass, Requester: x.Requester, Asked: int(x.Asked), Tier: int(x.Tier), Quorum: int(x.Quorum),
		State: approval.State(x.State), Reason: x.Reason, Warning: x.Warning, Created: x.CreatedAt.UTC(), Expires: x.ExpiresAt.UTC()}
	if copy(t.Digest[:], x.Digest) != len(t.Digest) {
		return approval.Ticket{}, fmt.Errorf("approval: the ticket %s has no digest", x.ID)
	}
	if err := json.Unmarshal([]byte(x.Targets), &t.Targets); err != nil {
		return approval.Ticket{}, fmt.Errorf("approval: the targets of the ticket %s: %w", x.ID, err)
	}
	if x.StandsFor != "" {
		if err := json.Unmarshal([]byte(x.StandsFor), &t.For); err != nil {
			return approval.Ticket{}, fmt.Errorf("approval: what the ticket %s stands for: %w", x.ID, err)
		}
	}
	return t, nil
}

// load is the ticket id as a transaction sees it.
func load(ctx context.Context, tx sql.Tx, id string) (approval.Ticket, error) {
	x, err := sql.Exec(ctx, tx, getTicket, ofID{id})
	return full(ctx, tx, id, x, err)
}

// hold is load for a ticket in the state, which nobody else changes before the end of tx. It is
// approval.ErrClosed for one that is in another state by now.
func hold(ctx context.Context, tx sql.Tx, id string, state approval.State, now time.Time) (approval.Ticket, error) {
	x, err := sql.Exec(ctx, tx, holdTicket, inState{id, string(state), now})
	if errors.Is(err, sql.ErrNotFound) {
		return approval.Ticket{}, fmt.Errorf("%w: it is not %s any more", approval.ErrClosed, state)
	}
	return full(ctx, tx, id, x, err)
}

func full(ctx context.Context, tx sql.Tx, id string, x record, err error) (approval.Ticket, error) {
	if errors.Is(err, sql.ErrNotFound) {
		return approval.Ticket{}, fmt.Errorf("%w: %q", approval.ErrUnknown, id)
	}
	if err != nil {
		return approval.Ticket{}, err
	}
	t, err := x.read()
	if err != nil {
		return t, err
	}
	votes, err := sql.ExecList(ctx, tx, getDecisions, ofRequest{id})
	if err != nil {
		return approval.Ticket{}, err
	}
	if len(votes) > votesMax { // the quorum cannot be counted, so nothing is approved
		return approval.Ticket{}, fmt.Errorf("approval: more than %d votes on the ticket %s", votesMax, id)
	}
	for _, d := range votes {
		t.Decisions = append(t.Decisions, approval.Decision{Subject: d.Subject, Vote: approval.Vote(d.Vote), Source: d.Source, Void: d.Void, At: d.At.UTC()})
	}
	return t, nil
}

func add(ctx context.Context, tx sql.Tx, t approval.Ticket) error {
	targets, err := json.Marshal(t.Targets)
	stands, serr := json.Marshal(t.For)
	if err := errors.Join(err, serr); err != nil {
		return err
	}
	_, err = sql.Exec(ctx, tx, addTicket, record{ID: t.ID, Digest: t.Digest[:], ActionClass: t.ActionClass, Targets: string(targets), Asked: int32(t.Asked), Tier: int32(t.Tier), Quorum: int32(t.Quorum),
		Requester: t.Requester, State: string(t.State), Reason: t.Reason, Warning: t.Warning, StandsFor: string(stands), ExpiresAt: t.Expires, CreatedAt: t.Created, UpdatedAt: t.Created})
	return err
}

// set writes what changes of a ticket that tx holds.
func set(ctx context.Context, tx sql.Tx, t approval.Ticket, now time.Time) error {
	_, err := sql.Exec(ctx, tx, setTicket, changed{t.ID, int32(t.Asked), int32(t.Tier), int32(t.Quorum), string(t.State), t.Reason, t.Expires, now})
	return err
}

func put(ctx context.Context, tx sql.Tx, id string, d approval.Decision) error {
	_, err := sql.Exec(ctx, tx, putDecision, decision{id, d.Subject, string(d.Vote), d.Source, d.Void, d.At})
	return err
}
