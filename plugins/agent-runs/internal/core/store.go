// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// Schema is what the row declares to durable.
func Schema() *durable.Schema {
	return &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: migration}},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{addRun, getRun, holdRun, handRun, waitRun, startRun, tellRun, endRun, addStep, lastStep, listSteps, addArtifact, getArtifact, getWaiting, putWaiting, dropWaiting, listWaiting}}}
}

// migration is version 1 of the schema agent_runs: the transcript of every harness. A step is a row
// before anybody sees it, and its number counts over the attempts of a run. An artifact is the whole
// text of a result that the model saw cut, under the step that has the part, or the conversation in the
// form of a harness that keeps its own, under the answer. run_waiting is the queue for the slots: a run is
// in it from the first time that it found none until it has one, and counts until due_at.
//
// ponytail: the tables keep their rows for good, and an artifact is a row. A sweep under the
// maintenance role when a site has a rule on how long a transcript stays, and blob for the artifacts
// when their table is the largest of a site.
const migration = `CREATE TABLE run (
	tenant_id text NOT NULL,
	id text NOT NULL,
	kind text NOT NULL,
	pillar text NOT NULL,
	subject text NOT NULL,
	question text NOT NULL,
	trigger_ref text NOT NULL,
	actor text NOT NULL,
	follows text NOT NULL,
	handed boolean NOT NULL,
	state text NOT NULL,
	waits_for text NOT NULL,
	attempt bigint NOT NULL,
	harness text NOT NULL,
	harness_version text NOT NULL,
	upstream_version text NOT NULL,
	instead text NOT NULL,
	models text NOT NULL,
	caps text NOT NULL,
	first_message text NOT NULL,
	stopped_by text NOT NULL,
	result text NOT NULL,
	asked_at timestamptz NOT NULL,
	started_at timestamptz NOT NULL,
	ends_at timestamptz NOT NULL,
	closed_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE INDEX run_time ON run (tenant_id, asked_at);
CREATE TABLE run_step (
	tenant_id text NOT NULL,
	run_id text NOT NULL,
	seq bigint NOT NULL,
	attempt bigint NOT NULL,
	written_at timestamptz NOT NULL,
	kind text NOT NULL,
	step text NOT NULL,
	PRIMARY KEY (tenant_id, run_id, seq)
);
CREATE TABLE run_artifact (
	tenant_id text NOT NULL,
	run_id text NOT NULL,
	seq bigint NOT NULL,
	name text NOT NULL,
	content text NOT NULL,
	PRIMARY KEY (tenant_id, run_id, seq)
);
CREATE TABLE run_waiting (
	tenant_id text NOT NULL,
	run_id text NOT NULL,
	rank integer NOT NULL,
	since timestamptz NOT NULL,
	due_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, run_id)
);
CREATE INDEX run_waiting_due ON run_waiting (tenant_id, due_at);`

// The states of a run. A run that waits has none of its own: it is queued, and waits_for says why.
const (
	queued  = "queued"
	running = "running"
	ended   = "ended"
)

type (
	none   struct{}
	runKey struct {
		ID string `sql:"id"`
	}
	// heldRun is a run at an attempt and in a state.
	heldRun struct {
		ID      string    `sql:"id"`
		Attempt int64     `sql:"attempt"`
		State   string    `sql:"state"`
		Started time.Time `sql:"started_at"` // which changes with the attempt alone
	}
	runRow struct {
		ID       string    `sql:"id"`
		Kind     string    `sql:"kind"`
		Pillar   string    `sql:"pillar"`
		Subject  string    `sql:"subject"`
		Question string    `sql:"question"`
		Trigger  string    `sql:"trigger_ref"`
		Actor    string    `sql:"actor"`
		Follows  string    `sql:"follows"`
		Handed   bool      `sql:"handed"` // a job of this row works it, and starts it again
		State    string    `sql:"state"`
		Waits    string    `sql:"waits_for"`
		Attempt  int64     `sql:"attempt"`
		Harness  string    `sql:"harness"`
		Version  string    `sql:"harness_version"`
		Upstream string    `sql:"upstream_version"`
		Instead  string    `sql:"instead"`
		Models   string    `sql:"models"` // the aliases, a JSON list
		Caps     string    `sql:"caps"`
		First    string    `sql:"first_message"`
		Stopped  string    `sql:"stopped_by"`
		Result   string    `sql:"result"`
		Asked    time.Time `sql:"asked_at"`
		Started  time.Time `sql:"started_at"`
		Ends     time.Time `sql:"ends_at"` // when an attempt that goes on is over at the latest
		Closed   time.Time `sql:"closed_at"`
	}
	stepKey struct {
		Run string `sql:"run_id"`
		Seq int64  `sql:"seq"`
	}
	ofRun struct {
		Run string `sql:"run_id"`
	}
	stepRow struct {
		Run     string    `sql:"run_id"`
		Seq     int64     `sql:"seq"`
		Attempt int64     `sql:"attempt"`
		At      time.Time `sql:"written_at"`
		Kind    string    `sql:"kind"`
		Step    string    `sql:"step"`
	}
	waitingRow struct {
		Run   string    `sql:"run_id"`
		Rank  int32     `sql:"rank"` // the highest first
		Since time.Time `sql:"since"`
		Until time.Time `sql:"due_at"`
	}
	dueAfter struct {
		Until time.Time `sql:"due_at"`
	}
	artifactKey struct {
		Run  string `sql:"run_id"`
		Name string `sql:"name"`
	}
	artifactRow struct {
		Run     string `sql:"run_id"`
		Seq     int64  `sql:"seq"`
		Name    string `sql:"name"`
		Content string `sql:"content"`
	}
)

const page = 200

// opaque is the name of the artifact that has the conversation in the form of the harness, which no result
// has: those are r1 and so on.
const opaque = "history"

var (
	addRun = sql.Insert[runRow, none]("add_run", "run")
	getRun = sql.Get[runKey, runRow]("get_run", "run", []string{"id"})
	// holdRun finds a run only while it stands at the attempt and in the state, and holds it from there to
	// the end of the transaction.
	holdRun  = sql.Update[heldRun, none]("hold_run", "run", []string{"id", "attempt", "state"}, []string{"started_at"})
	handRun  = sql.Update[runRow, none]("hand_run", "run", []string{"id"}, []string{"state", "waits_for", "handed"})
	waitRun  = sql.Update[runRow, none]("wait_run", "run", []string{"id"}, []string{"state", "waits_for"}) // whether a job has it is for hand alone
	startRun = sql.Update[runRow, none]("start_run", "run", []string{"id"}, []string{"state", "waits_for", "attempt", "harness", "harness_version", "upstream_version", "instead", "models", "caps",
		"first_message", "stopped_by", "result", "started_at", "ends_at"})
	tellRun = sql.Update[runRow, none]("tell_run", "run", []string{"id"}, []string{"first_message"})
	endRun  = sql.Update[runRow, none]("end_run", "run", []string{"id"}, []string{"state", "waits_for", "models", "stopped_by", "result", "closed_at"})

	addStep   = sql.Insert[stepRow, none]("add_step", "run_step")
	lastStep  = sql.List[ofRun, stepRow]("last_step", "run_step", []sql.Filter{{Column: "run_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "seq", Desc: true}}, 1)
	listSteps = sql.List[stepKey, stepRow]("list_steps", "run_step", []sql.Filter{{Column: "run_id", Op: sql.FilterEqual}, {Column: "seq", Op: sql.FilterGreater}}, []sql.Order{{Column: "seq"}}, page)

	getWaiting  = sql.Get[ofRun, waitingRow]("get_waiting", "run_waiting", []string{"run_id"})
	putWaiting  = sql.Upsert[waitingRow, none]("put_waiting", "run_waiting", []string{"run_id"})
	dropWaiting = sql.Delete[ofRun, none]("drop_waiting", "run_waiting", []string{"run_id"})
	listWaiting = sql.List[dueAfter, waitingRow]("list_waiting", "run_waiting", []sql.Filter{{Column: "due_at", Op: sql.FilterGreater}}, []sql.Order{{Column: "rank", Desc: true}, {Column: "since"}, {Column: "run_id"}}, page)

	addArtifact = sql.Insert[artifactRow, none]("add_artifact", "run_artifact")
	// The last artifact of a name need not belong to the last answer.
	getArtifact = sql.List[artifactKey, artifactRow]("get_artifact", "run_artifact", []sql.Filter{{Column: "run_id", Op: sql.FilterEqual}, {Column: "name", Op: sql.FilterEqual}}, []sql.Order{{Column: "seq", Desc: true}}, 1)
)

// text is v as JSON. Each value of a row has a form.
func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Errorf("agent-runs: a value of a run has no JSON: %w", err))
	}
	return string(b)
}

func rowOf(t harnesses.Task, now time.Time) runRow {
	return runRow{ID: t.Run, Kind: string(t.Kind), Pillar: t.Agent, Subject: t.Subject, Question: t.Question, Trigger: t.Trigger, Actor: t.Actor, Follows: t.Follows,
		State: queued, Models: "[]", Caps: "{}", First: "[]", Result: "{}", Asked: now}
}

func (r *runRow) task() harnesses.Task {
	return harnesses.Task{Kind: harnesses.Kind(r.Kind), Agent: r.Pillar, Subject: r.Subject, Question: r.Question, Trigger: r.Trigger, Actor: r.Actor, Run: r.ID, Follows: r.Follows}
}

// lost reports whether a run that no job starts again is past its time: its process died with it, or it
// waited and nobody asked for it again.
func (r *runRow) lost(now time.Time) bool {
	return r.State != ended && !r.Handed && !r.Ends.IsZero() && now.After(r.Ends)
}

// record reads a row. A run that is lost shows as failed.
func (r *runRow) record(now time.Time) (*harnesses.Record, error) {
	out := &harnesses.Record{Task: r.task(), Attempt: int(r.Attempt), Asked: r.Asked, Started: r.Started, Closed: r.Closed, Waits: r.Waits}
	if err := errors.Join(json.Unmarshal([]byte(r.Result), &out.Result), json.Unmarshal([]byte(r.First), &out.First)); err != nil {
		return nil, fmt.Errorf("agent-runs: the run %s: %w", r.ID, err)
	}
	if r.State != ended { // what an earlier attempt came to is void
		out.Result = harnesses.Result{}
	}
	out.Result.Run, out.Result.Harness, out.Result.Version, out.Result.Upstream, out.Result.Instead = r.ID, r.Harness, r.Version, r.Upstream, r.Instead
	if r.lost(now) {
		out.Result.StoppedBy, out.Result.Failure, out.Closed, out.Waits = harnesses.Failed, cmp.Or(r.Waits, "the process that ran it ended"), r.Ends, ""
	}
	return out, nil
}

// exec runs one operation in a transaction of its own.
func exec[In, Out any](ctx context.Context, d *dispatcher, op sql.Operation[In, Out], in In) (out Out, err error) {
	err = d.db.InTx(ctx, func(tx sql.Tx) error { out, err = sql.Exec(ctx, tx, op, in); return err })
	return out, err
}

// hold is the first operation of each transaction that changes the run of was, which its caller read or
// wrote. The lease of a run ends by itself where its holder hangs, so another process may have taken the
// run over: the error is then harnesses.ErrEnded, and nothing is changed.
func hold(ctx context.Context, tx sql.Tx, was runRow) error {
	_, err := sql.Exec(ctx, tx, holdRun, heldRun{was.ID, was.Attempt, was.State, was.Started})
	if errors.Is(err, sql.ErrNotFound) {
		return fmt.Errorf("%w: the attempt %d of the run %s is over, and the run goes on or has ended without it", harnesses.ErrEnded, was.Attempt, was.ID)
	}
	return err
}

// set writes a run that stands as was says.
func (d *dispatcher) set(ctx context.Context, was runRow, op sql.Operation[runRow, none], to runRow) error {
	return d.db.InTx(ctx, func(tx sql.Tx) error {
		err := hold(ctx, tx, was)
		if err == nil {
			_, err = sql.Exec(ctx, tx, op, to)
		}
		return err
	})
}

// row returns the row of a run, nil for none.
func (d *dispatcher) row(ctx context.Context, id string) (*runRow, error) {
	r, err := exec(ctx, d, getRun, runKey{id})
	if errors.Is(err, sql.ErrNotFound) {
		return nil, nil
	}
	return &r, err
}

func (d *dispatcher) record(ctx context.Context, id string) (*harnesses.Record, error) {
	r, err := d.row(ctx, id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, harnesses.ErrNotFound
	}
	return r.record(d.clk.Now())
}

// earlier is record for a run that another one follows.
func (d *dispatcher) earlier(ctx context.Context, id string) (*harnesses.Record, error) {
	rec, err := d.record(ctx, id)
	if err != nil || rec.Result.StoppedBy == "" {
		return rec, err
	}
	if rec.Result.Answer == nil {
		return rec, d.readSoFar(ctx, rec)
	}
	if err := d.db.InTx(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, getArtifact, artifactKey{id, opaque})
		if err != nil || len(rows) == 0 {
			return err
		}
		// A failed follow-up can leave steps after the answer that stands.
		a := rows[0]
		matches := false
		for after := a.Seq - 1; ; {
			steps, err := sql.ExecList(ctx, tx, listSteps, stepKey{id, after})
			if err != nil {
				return err
			}
			for _, s := range steps {
				if s.Attempt != int64(rec.Attempt) {
					return nil
				}
				if s.Kind == "answer" {
					matches = s.Seq == a.Seq
				}
				after = s.Seq
			}
			if len(steps) < page {
				break
			}
		}
		if matches {
			rec.Opaque = []byte(a.Content)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return rec, nil
}

// readSoFar puts into rec what the last attempt of a run without an answer had read.
func (d *dispatcher) readSoFar(ctx context.Context, rec *harnesses.Record) error {
	var all []*harnesses.Step
	for after := int64(0); ; {
		got, err := d.steps(ctx, rec.Task.Run, after)
		if err != nil {
			return err
		}
		for _, w := range got {
			if after = w.Seq; w.Attempt == rec.Attempt {
				all = append(all, &w.Step)
			}
		}
		if len(got) < page {
			rec.ReadSoFar = harnesses.ReadSoFar(all)
			return nil
		}
	}
}

func kindOf(s *harnesses.Step) string {
	switch {
	case s.ModelCall != nil:
		return "model-call"
	case s.ToolCall != nil:
		return "tool-call"
	case s.ToolResult != nil:
		return "tool-result"
	case s.Message != nil:
		return "message"
	case s.Note != nil:
		return "note"
	}
	return "answer"
}

// write writes a step of the run of was, with the whole text of a result that is cut, as one.
func (d *dispatcher) write(ctx context.Context, was runRow, row stepRow, whole, name string) error {
	return d.db.InTx(ctx, func(tx sql.Tx) error {
		err := hold(ctx, tx, was)
		if err == nil {
			_, err = sql.Exec(ctx, tx, addStep, row)
		}
		if err == nil && whole != "" {
			_, err = sql.Exec(ctx, tx, addArtifact, artifactRow{row.Run, row.Seq, name, whole})
		}
		return err
	})
}

// steps returns the next page of the steps of a run behind after.
func (d *dispatcher) steps(ctx context.Context, run string, after int64) ([]*harnesses.Written, error) {
	var rows []stepRow
	if err := d.db.InTx(ctx, func(tx sql.Tx) (err error) {
		rows, err = sql.ExecList(ctx, tx, listSteps, stepKey{run, after})
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]*harnesses.Written, len(rows))
	for i, r := range rows {
		out[i] = &harnesses.Written{Seq: r.Seq, Attempt: int(r.Attempt), At: r.At}
		if err := json.Unmarshal([]byte(r.Step), &out[i].Step); err != nil {
			return nil, fmt.Errorf("agent-runs: the step %d of the run %s: %w", r.Seq, run, err)
		}
		out[i].Run = run
	}
	return out, nil
}
