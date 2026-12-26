// SPDX-License-Identifier: Apache-2.0

package vault

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// schema is version 1. A row stands for a token whose mechanism was asked, from before the call until
// the token has ended, so there is one lease for a token whatever restarts. It holds the digest of the
// token, what a mechanism needs to know to end the credential, and never the credential.
const schema = `CREATE TABLE lease (
	tenant_id text NOT NULL,
	token text NOT NULL,
	change_id text NOT NULL,
	action text NOT NULL,
	target text NOT NULL,
	rollback boolean NOT NULL,
	ends_at timestamptz NOT NULL,
	ended boolean NOT NULL,
	job text NOT NULL,
	PRIMARY KEY (tenant_id, token)
);`

type (
	none  struct{}
	lease struct {
		Token    string    `sql:"token"` // its SHA-256, in hex
		ChangeID string    `sql:"change_id"`
		Action   string    `sql:"action"`
		Target   string    `sql:"target"`
		Rollback bool      `sql:"rollback"`
		EndsAt   time.Time `sql:"ends_at"` // when the token does
		Ended    bool      `sql:"ended"`
		Job      string    `sql:"job"` // the sweep of the lease
	}
	ofToken struct {
		Token string `sql:"token"`
	}
	ofChange struct {
		ChangeID string `sql:"change_id"`
	}
	end struct {
		Token string `sql:"token"`
		Ended bool   `sql:"ended"`
	}
)

var (
	addLease = sql.Insert[lease, none]("add_lease", "lease")
	getLease = sql.Get[ofToken, lease]("get_lease", "lease", []string{"token"})
	// listLeases finds the few of one change, whose rows go when their tokens end.
	listLeases = sql.List[ofChange, lease]("list_leases", "lease", []sql.Filter{{Column: "change_id", Op: sql.FilterEqual}}, []sql.Order{{Column: "ends_at", Desc: true}}, 100)
	endLease   = sql.Update[end, none]("end_lease", "lease", []string{"token"}, []string{"ended"})
	dropLease  = sql.Delete[ofToken, none]("drop_lease", "lease", []string{"token"})
)

// SweepKind is the one job kind of the row, of the class reconcile. Each lease has a job, which ends
// what an End did not, or never came to.
const SweepKind = "sweep"

const (
	sweepAgain    = 5 * time.Second // after an End that failed
	sweepAttempts = 20              // some days, by the backoff of the queue
)

// The actions of the audit records.
const (
	requested = "credential.requested" // a mechanism is asked for a credential
	ended     = "credential.ended"
)

// Durable is what the row declares to durable.
func Durable() durable.Spec {
	return durable.Spec{
		Secrets:  true, // which every reader of the key says; the row keeps none
		JobKinds: []durable.JobKind{{Name: SweepKind, Class: durable.QueueReconcile}},
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{addLease, getLease, listLeases, endLease, dropLease}},
		},
	}
}

// claims are what a mechanism is told to end: the call, and nothing of its token.
func (x lease) claims() (changes.Claims, error) {
	target, err := entity.Parse(x.Target)
	if err != nil {
		return changes.Claims{}, fmt.Errorf("credential-lease: the target of the lease for %s: %w", x.ChangeID, err)
	}
	return changes.Claims{ChangeID: x.ChangeID, Action: x.Action, Target: target, Rollback: x.Rollback}, nil
}

func (r *row) find(ctx context.Context, token string) (x lease, there bool, err error) {
	err = r.db.InTx(ctx, func(tx sql.Tx) error { x, err = sql.Exec(ctx, tx, getLease, ofToken{token}); return err })
	if errors.Is(err, sql.ErrNotFound) {
		return x, false, nil
	}
	return x, err == nil, err
}

// clears ends what an earlier token of the call of c left, which its End did not.
func (r *row) clears(ctx context.Context, c changes.Claims) error {
	var all []lease
	err := r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		all, err = sql.ExecList(ctx, tx, listLeases, ofChange{c.ChangeID})
		return err
	})
	for _, x := range all {
		if err == nil && x.Rollback == c.Rollback {
			err = r.finish(ctx, x.Token)
		}
	}
	return err
}

// asks writes that a mechanism is about to be asked for the credential of c, with the record of it
// and the job that ends it. Of two processes with one token the key of the table lets one through.
func (r *row) asks(ctx context.Context, token string, c changes.Claims) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		job, err := r.jobs.EnqueueTx(tx, jobs.Job{Kind: SweepKind, Payload: []byte(token), RunAt: c.Expires, MaxAttempts: sweepAttempts})
		if err != nil {
			return err
		}
		x := lease{Token: token, ChangeID: c.ChangeID, Action: c.Action, Target: c.Target.String(), Rollback: c.Rollback, EndsAt: c.Expires, Job: job}
		if _, err := sql.Exec(ctx, tx, addLease, x); err != nil {
			return err
		}
		return r.says(tx, requested, x, map[string]string{"digest": hex.EncodeToString(c.Digest[:]), "ends": c.Expires.UTC().Format(time.RFC3339)})
	})
}

// says appends the record of x to the chain of its tenant: no token, no credential, and no target,
// which the change names.
func (r *row) says(tx sql.Tx, action string, x lease, detail map[string]string) error {
	if detail["call"] = "apply"; x.Rollback {
		detail["call"] = "rollback"
	}
	detail["action"] = x.Action
	return r.audit.AppendTx(tx, audit.Record{Action: action, Object: x.ChangeID, Detail: detail})
}

func (r *row) ended(ctx context.Context, x lease) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, endLease, end{x.Token, true}); err != nil {
			return err
		}
		return r.says(tx, ended, x, map[string]string{})
	})
}

// sweep ends the lease of one token. It comes when the token ends, whatever became of the call, and
// sooner after an End that failed. Once the token has ended the ledger refuses it, so nothing needs
// to remember it any more.
func (r *row) sweep(ctx context.Context, j jobs.Job) error {
	x, there, err := r.find(ctx, string(j.Payload))
	if err != nil || !there {
		return err
	}
	done, _, ok := r.takes(ctx, x.ChangeID, x.Rollback, x.Token)
	if !ok {
		return jobs.SnoozeFor(sweepAgain)
	}
	defer done()
	if err := r.finish(ctx, x.Token); err != nil {
		if errors.Is(err, tenanttrees.ErrNoTree) { // the tree of the tenant is away: the job snoozes, and the attempt does not count
			return jobs.SnoozeFor(sweepAgain)
		}
		return err
	}
	if left := x.EndsAt.Sub(r.now()); left > 0 {
		return jobs.SnoozeFor(left)
	}
	return r.db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, dropLease, ofToken{x.Token}); return err })
}
