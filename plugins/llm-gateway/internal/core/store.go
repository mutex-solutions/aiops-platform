// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"time"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// Schema is what the row declares to durable.
func Schema() *sd.Schema {
	return &sd.Schema{Version: 1, Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: migration}},
		Catalog: sql.Catalog{Operations: []sql.OperationDecl{addUsage, endUsage, getUsage, listUsage, putBudget, getRefusal, firstRefusal,
			putKey, getKey, findKey, lockKey, renewKey, dropKey}}}
}

// migration is version 1 of the schema llm_gateway. A row of llm_usage holds no text of a request
// or an answer. The columns of llm_virtual_key from opening on are of the run that is open for the
// instance, with the counts by which its caps hold on every replica.
//
// ponytail: llm_usage and llm_budget keep their rows for good. A sweep under the maintenance role
// when a site has a rule on how long the record of its model calls stays.
const migration = `CREATE TABLE llm_usage (
	tenant_id text NOT NULL,
	run_id text NOT NULL,
	opening text NOT NULL,
	request bigint NOT NULL,
	alias text NOT NULL,
	model text NOT NULL,
	tier text NOT NULL,
	input_tokens bigint NOT NULL,
	cached_tokens bigint NOT NULL,
	output_tokens bigint NOT NULL,
	counted_by text NOT NULL,
	cost_micro_usd bigint NOT NULL,
	input_rate bigint NOT NULL,
	cached_rate bigint NOT NULL,
	output_rate bigint NOT NULL,
	started_at timestamptz NOT NULL,
	duration_ms bigint NOT NULL,
	ended text NOT NULL,
	PRIMARY KEY (tenant_id, run_id, opening, request)
);
CREATE INDEX llm_usage_time ON llm_usage (tenant_id, started_at);
CREATE TABLE llm_budget (
	tenant_id text NOT NULL,
	day text NOT NULL,
	unit text NOT NULL,
	amount bigint NOT NULL,
	refused_at timestamptz NOT NULL DEFAULT '0001-01-01 00:00:00+00',
	PRIMARY KEY (tenant_id, day)
);
CREATE TABLE llm_virtual_key (
	tenant_id text NOT NULL,
	instance text NOT NULL,
	hash text NOT NULL,
	created_at timestamptz NOT NULL,
	opening text NOT NULL,
	opened_on text NOT NULL,
	run_id text NOT NULL,
	pillar text NOT NULL,
	kind text NOT NULL,
	lowest text NOT NULL,
	highest text NOT NULL,
	ends_at timestamptz NOT NULL,
	open_until timestamptz NOT NULL,
	requests bigint NOT NULL,
	steps bigint NOT NULL,
	steps_cap bigint NOT NULL,
	input_tokens bigint NOT NULL,
	input_cap bigint NOT NULL,
	cached_tokens bigint NOT NULL,
	output_tokens bigint NOT NULL,
	output_cap bigint NOT NULL,
	cost_micro_usd bigint NOT NULL,
	reserve bigint NOT NULL,
	first_request text NOT NULL,
	PRIMARY KEY (tenant_id, instance),
	UNIQUE (tenant_id, hash)
);`

type (
	none struct{}

	// usageRow is one request. CountedBy says whose figures the tokens are, and Ended is
	// "in flight" until the request has ended.
	usageRow struct {
		Run        string    `sql:"run_id"`
		Opening    string    `sql:"opening"`
		Request    int64     `sql:"request"`
		Alias      string    `sql:"alias"`
		Model      string    `sql:"model"`
		Tier       string    `sql:"tier"`
		Input      int64     `sql:"input_tokens"`
		Cached     int64     `sql:"cached_tokens"`
		Output     int64     `sql:"output_tokens"`
		CountedBy  string    `sql:"counted_by"`
		Cost       int64     `sql:"cost_micro_usd"`
		InputRate  int64     `sql:"input_rate"`
		CachedRate int64     `sql:"cached_rate"`
		OutputRate int64     `sql:"output_rate"`
		Started    time.Time `sql:"started_at"`
		Took       int64     `sql:"duration_ms"`
		Ended      string    `sql:"ended"`
	}
	usageKey struct {
		Run     string `sql:"run_id"`
		Opening string `sql:"opening"`
		Request int64  `sql:"request"`
	}
	budgetRow struct {
		Day    string `sql:"day"`
		Unit   string `sql:"unit"`
		Amount int64  `sql:"amount"`
	}
	dayKey struct {
		Day string `sql:"day"`
	}
	refusal struct {
		Day     string    `sql:"day"`
		Refused time.Time `sql:"refused_at"`
	}

	// state is a run as its counts stand: of the row of an instance, or in memory for a run in
	// process, whose Instance is empty. The counts hold the most that the requests in flight may
	// use. Reserve is what is held for the last request, 0 once that was taken.
	state struct {
		Instance  string    `sql:"instance"`
		Hash      string    `sql:"hash"`
		Created   time.Time `sql:"created_at"`
		Opening   string    `sql:"opening"`   // "" while no run is open
		Day       string    `sql:"opened_on"` // whose budget the last request is of
		Run       string    `sql:"run_id"`
		Pillar    string    `sql:"pillar"`
		Kind      string    `sql:"kind"`
		Lowest    string    `sql:"lowest"`
		Highest   string    `sql:"highest"`
		Ends      time.Time `sql:"ends_at"`
		Until     time.Time `sql:"open_until"` // renewed while the run is open
		Requests  int64     `sql:"requests"`   // that reached a model
		Steps     int64     `sql:"steps"`
		StepsCap  int64     `sql:"steps_cap"`
		Input     int64     `sql:"input_tokens"`
		InputCap  int64     `sql:"input_cap"`
		Cached    int64     `sql:"cached_tokens"`
		Output    int64     `sql:"output_tokens"`
		OutputCap int64     `sql:"output_cap"`
		Cost      int64     `sql:"cost_micro_usd"`
		Reserve   int64     `sql:"reserve"`
		First     string    `sql:"first_request"` // the digest of the first request
	}
	instanceKey struct {
		Instance string `sql:"instance"`
	}
	hashKey struct {
		Hash string `sql:"hash"`
	}
	instanceLock struct {
		Instance string `sql:"instance"`
		Steps    int64  `sql:"steps"`
	}
	renewal struct {
		Instance string    `sql:"instance"`
		Opening  string    `sql:"opening"`
		Until    time.Time `sql:"open_until"`
	}
)

var (
	addUsage = sql.Insert[usageRow, none]("add_usage", "llm_usage")
	endUsage = sql.Update[usageRow, none]("end_usage", "llm_usage", []string{"run_id", "opening", "request"},
		[]string{"model", "input_tokens", "cached_tokens", "output_tokens", "counted_by", "cost_micro_usd", "duration_ms", "ended"})
	getUsage = sql.Get[usageKey, usageRow]("get_usage", "llm_usage", []string{"run_id", "opening", "request"})

	// listUsage reads the requests of one opening behind the request of the key.
	listUsage = sql.List[usageKey, usageRow]("list_usage", "llm_usage", []sql.Filter{{Column: "run_id", Op: sql.FilterEqual}, {Column: "opening", Op: sql.FilterEqual},
		{Column: "request", Op: sql.FilterGreater}}, []sql.Order{{Column: "request"}}, usagePage)

	putBudget    = sql.Upsert[budgetRow, none]("put_budget", "llm_budget", []string{"day"})
	getRefusal   = sql.Get[dayKey, refusal]("get_refusal", "llm_budget", []string{"day"})
	firstRefusal = sql.Update[refusal, none]("first_refusal", "llm_budget", []string{"day"}, []string{"refused_at"})

	putKey  = sql.Upsert[state, none]("put_key", "llm_virtual_key", []string{"instance"})
	getKey  = sql.Get[instanceKey, state]("get_key", "llm_virtual_key", []string{"instance"})
	findKey = sql.Get[hashKey, state]("find_key", "llm_virtual_key", []string{"hash"})
	// lockKey adds nothing to the steps, which are never above their cap, and returns the row, which
	// no other transaction changes until this one ends.
	lockKey  = sql.GuardedUpdate[instanceLock, state]("lock_key", "llm_virtual_key", []string{"instance"}, sql.Guard{Column: "steps", Bound: "steps_cap"})
	renewKey = sql.Update[renewal, none]("renew_key", "llm_virtual_key", []string{"instance", "opening"}, []string{"open_until"})
	dropKey  = sql.Delete[instanceKey, none]("drop_key", "llm_virtual_key", []string{"instance"})
)

const usagePage = 1000

// used sums the rows of an opening, for a run whose own counts are gone.
func (g *gateway) used(ctx context.Context, of state) (state, error) {
	for at := (usageKey{Run: of.Run, Opening: of.Opening}); ; {
		var page []usageRow
		if err := g.db.InTx(ctx, func(tx sql.Tx) (err error) { page, err = sql.ExecList(ctx, tx, listUsage, at); return err }); err != nil {
			return of, err
		}
		for _, u := range page {
			of.Requests, of.Input, of.Cached, of.Output, of.Cost = of.Requests+1, of.Input+u.Input, of.Cached+u.Cached, of.Output+u.Output, of.Cost+u.Cost
			at.Request = u.Request
		}
		if len(page) < usagePage {
			return of, nil
		}
	}
}

// exec runs one operation in a transaction of its own.
func exec[In, Out any](ctx context.Context, g *gateway, op sql.Operation[In, Out], in In) (out Out, err error) {
	err = g.db.InTx(ctx, func(tx sql.Tx) error { out, err = sql.Exec(ctx, tx, op, in); return err })
	return out, err
}

// open reports whether a run is open in s at now.
func (s *state) open(now time.Time) bool { return s.Opening != "" && s.Until.After(now) }

// cleared is s with no run.
func (s state) cleared() state {
	return state{Instance: s.Instance, Hash: s.Hash, Created: s.Created}
}

func (s *state) totals() llm.Totals {
	return llm.Totals{Requests: int(s.Requests), InputTokens: s.Input, CachedTokens: s.Cached, OutputTokens: s.Output, MicroUSD: s.Cost, FirstRequest: s.First}
}

// changeKey changes the row of instance with nothing between the read and the write of it. An
// instance with no key is llm.ErrInstance.
func (g *gateway) changeKey(ctx context.Context, instance string, change func(*state) error) error {
	return g.db.InTx(ctx, func(tx sql.Tx) error {
		s, err := sql.Exec(ctx, tx, lockKey, instanceLock{Instance: instance})
		if errors.Is(err, sql.ErrGuardNotHeld) {
			return llm.ErrInstance
		}
		if err == nil {
			err = change(&s)
		}
		if err == nil {
			_, err = sql.Exec(ctx, tx, putKey, s)
		}
		return err
	})
}

// note writes the unit and the amount of a day, and with refused the moment of its first refusal.
func (g *gateway) note(ctx context.Context, b budgetRow, refused time.Time) error {
	return g.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, putBudget, b); err != nil || refused.IsZero() {
			return err
		}
		r, err := sql.Exec(ctx, tx, getRefusal, dayKey{b.Day}) // the write above holds the row
		if err == nil && r.Refused.IsZero() {
			_, err = sql.Exec(ctx, tx, firstRefusal, refusal{b.Day, refused})
		}
		return err
	})
}
