// SPDX-License-Identifier: Apache-2.0

// Package stormmode is the row storm-mode of aiops-base (00-decisions.md section 2.1 row 5;
// 05-c3-pillars.md section 5.2, rule 0). On incident/correlate, whose first stage it is, it counts
// the alerts of a tenant by the minute, those that a sender left out of a payload among them. Above
// the rate of a storm each new alert joins the one storm incident of the tenant, until the rate falls
// back. On incident/investigate it denies the run of a storm incident. It listens on a gate, so no
// tenant can turn it off, and while it is composed and not ACTIVE the gate denies every run.
package stormmode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/storm-mode"

// Config is the row config, for a tenant whose limits (tenants.Limits.Ingest) do not say.
type Config struct {
	// AlertsPerMinute is the rate above which a storm is (00-decisions.md section 5.5).
	AlertsPerMinute int64 `json:"alertsPerMinute" default:"500"`
}

// schema is version 1. The row of a minute has the alerts that came in it, and its bound is the rate
// that they may reach. counted has each of them, so that a job that runs again counts none twice.
// The one row of storm says when the last storm began and which minute was the last above the rate.
const schema = `CREATE TABLE minute_count (
	tenant_id text NOT NULL,
	minute timestamptz NOT NULL,
	items bigint NOT NULL DEFAULT 0,
	bound bigint NOT NULL,
	PRIMARY KEY (tenant_id, minute)
);
CREATE TABLE counted (
	tenant_id text NOT NULL,
	minute timestamptz NOT NULL,
	alert text NOT NULL,
	PRIMARY KEY (tenant_id, minute, alert),
	FOREIGN KEY (tenant_id, minute) REFERENCES minute_count (tenant_id, minute) ON DELETE CASCADE
);
CREATE TABLE storm (
	tenant_id text NOT NULL,
	id text NOT NULL,
	seen_at timestamptz NOT NULL,
	started_at timestamptz NOT NULL DEFAULT 'epoch',
	last_at timestamptz NOT NULL DEFAULT 'epoch',
	PRIMARY KEY (tenant_id, id)
);`

type (
	none    struct{}
	ofStorm struct {
		ID string `sql:"id"`
	}
	stormSeen struct {
		ID   string    `sql:"id"`
		Seen time.Time `sql:"seen_at"`
	}
	stormRow struct {
		ID      string    `sql:"id"`
		Started time.Time `sql:"started_at"`
		Last    time.Time `sql:"last_at"`
	}
	ofMinute struct {
		Minute time.Time `sql:"minute"`
	}
	minuteBound struct {
		Minute time.Time `sql:"minute"`
		Bound  int64     `sql:"bound"`
	}
	minuteItems struct {
		Minute time.Time `sql:"minute"`
		Items  int64     `sql:"items"`
	}
	alertRow struct {
		Minute time.Time `sql:"minute"`
		Alert  string    `sql:"alert"`
	}
)

var (
	getStorm   = sql.Get[ofStorm, stormRow]("get_storm", "storm", []string{"id"})
	lockStorm  = sql.Upsert[stormSeen, stormRow]("lock_storm", "storm", []string{"id"})
	putStorm   = sql.Update[stormRow, none]("put_storm", "storm", []string{"id"}, []string{"started_at", "last_at"})
	lockMinute = sql.Upsert[minuteBound, minuteItems]("lock_minute", "minute_count", []string{"minute"})
	addItems   = sql.GuardedUpdate[minuteItems, none]("add_items", "minute_count", []string{"minute"}, sql.Guard{Column: "items", Bound: "bound"})
	oldMinutes = sql.List[ofMinute, ofMinute]("old_minutes", "minute_count", []sql.Filter{{Column: "minute", Op: sql.FilterLess}}, []sql.Order{{Column: "minute"}}, 100)
	dropMinute = sql.Delete[ofMinute, none]("drop_minute", "minute_count", []string{"minute"})
	getCounted = sql.Get[alertRow, alertRow]("get_counted", "counted", []string{"minute", "alert"})
	addCounted = sql.Insert[alertRow, none]("add_counted", "counted")
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(tenants.Key), kernel.Need(kernel.LoggerKey)},
	Hooks:  []kernel.HookUse{correlator.Correlate.Use(correlator.Storm), incidents.Investigate.Use(kernel.DefaultStage)},
	Durable: durable.Spec{Schema: &durable.Schema{
		Version:    1,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{getStorm, lockStorm, putStorm, lockMinute, addItems, oldMinutes, dropMinute, getCounted, addCounted}},
	}},
	Validate: func(cfg *Config) error {
		if cfg.AlertsPerMinute < 1 {
			return errors.New("alertsPerMinute must be positive")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := &row{db: sql.Key.Of(c), dir: tenants.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c), rate: cfg.AlertsPerMinute}
		correlator.Correlate.On(c, correlator.Storm, r.place)
		incidents.Investigate.On(c, kernel.DefaultStage, func(_ context.Context, i incidents.Investigation) (incidents.Verdict, error) {
			if i.Incident.Key.Kind() == entity.Storm {
				return incidents.Deny, nil
			}
			return incidents.Allow, nil
		})
		return nil
	},
})

type row struct {
	db   sql.DB
	dir  tenants.Tenants
	log  *slog.Logger
	rate int64
}

// place counts an alert and, in a storm, answers with the storm incident for one that is new. One
// that an open incident has stays with it, so that its end is seen there, and one that is over opens
// nothing.
func (r *row) place(ctx context.Context, a correlator.Placing, next kernel.Next[correlator.Place]) (correlator.Place, error) {
	began, on, err := r.count(ctx, a.Alert)
	if err != nil {
		return correlator.Place{}, err
	}
	if !on || a.Signal.State == signals.Resolved || a.Holder != (entity.Ref{}) {
		return next()
	}
	key, err := entity.New(entity.Storm, began.UTC().Format(time.RFC3339))
	return correlator.Place{Key: key, Rule: correlator.Storm}, err
}

// holds reports whether the storm is on in the minute m: from its first minute above the rate to the
// one after its last. So a storm outlives the start of a minute, in which few alerts have come yet.
func (s stormRow) holds(m time.Time) bool {
	return !s.Started.IsZero() && !m.Before(s.Started) && !m.After(s.Last.Add(time.Minute))
}

// keep is how long the minutes stay. What is counted again after that starts from nothing, in a
// minute that is over.
const keep = time.Hour

// count adds an alert to the minute in which its payload came, whenever its job runs, and returns
// the storm that is on in it. Once a minute is above the rate nothing more is written for it, so the
// alerts of a storm wait for no row.
//
// ponytail: the minutes are those of the clock, so a burst that two of them share may reach twice the
// rate before it is a storm. Two halves of a minute in place of one when a tenant shows such bursts.
func (r *row) count(ctx context.Context, a correlator.Alert) (began time.Time, on bool, err error) {
	of, err := r.dir.Limits(ctx)
	if err != nil {
		return began, false, err
	}
	rate := r.rate
	if n, said := of.Ingest["alertsPerMinute"]; said {
		rate = n
	}
	m := a.Signal.Seen.UTC().Truncate(time.Minute)
	var s stormRow
	var over, fresh bool
	err = r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		over, fresh = false, false
		if s, err = last(ctx, tx); err != nil || s.holds(m) && !m.After(s.Last) {
			return err
		}
		// The row of the minute is the lock of all that follows.
		of, err := sql.Exec(ctx, tx, lockMinute, minuteBound{m, rate})
		if err == nil && of.Items == 0 {
			err = r.sweep(ctx, tx, m)
		}
		if err == nil {
			s, err = last(ctx, tx) // another worker may have seen the storm meanwhile
		}
		if err != nil || s.holds(m) && !m.After(s.Last) {
			return err
		}
		sum := sha256.Sum256([]byte(a.Signal.Group + "\x00" + strconv.FormatInt(a.Signal.Seen.UnixMicro(), 10) + "\x00" + a.Signal.ID))
		alert := alertRow{m, hex.EncodeToString(sum[:16])}
		if _, err = sql.Exec(ctx, tx, getCounted, alert); !errors.Is(err, sql.ErrNotFound) {
			return err
		}
		if _, err = sql.Exec(ctx, tx, addCounted, alert); err != nil {
			return err
		}
		more := min(int64(a.Omitted), rate) + 1 // the sender names the number, and it may be any
		if _, err = sql.Exec(ctx, tx, addItems, minuteItems{m, more}); !errors.Is(err, sql.ErrGuardNotHeld) {
			return err
		}
		over = true
		s, fresh, err = above(ctx, tx, m)
		return err
	})
	if err != nil {
		return began, false, err
	}
	if fresh {
		h, _ := tenants.FromContext(ctx)
		r.log.WarnContext(ctx, "a storm of alerts begins: the new ones join one incident until the rate falls back", "tenant", h.Tenant(), "minute", s.Started, "rate", rate)
	}
	return s.Started, over || s.holds(m), nil
}

// theStorm is the id of the one row of storm that a tenant has.
const theStorm = "storm"

func last(ctx context.Context, tx sql.Tx) (stormRow, error) {
	s, err := sql.Exec(ctx, tx, getStorm, ofStorm{theStorm})
	if errors.Is(err, sql.ErrNotFound) {
		return stormRow{}, nil
	}
	return s, err
}

// above records that the minute m is above the rate, and returns the storm that it is in and whether
// that begins with it. A storm goes on over minutes that follow each other. A minute from before the
// last storm, whose jobs ran late, is in that one too: a tenant has one storm incident at a time.
func above(ctx context.Context, tx sql.Tx, m time.Time) (s stormRow, fresh bool, err error) {
	if s, err = sql.Exec(ctx, tx, lockStorm, stormSeen{theStorm, m}); err != nil {
		return s, false, err
	}
	switch {
	case m.After(s.Last.Add(time.Minute)):
		s.Started, s.Last, fresh = m, m, true
	case m.After(s.Last):
		s.Last = m
	default:
		return s, false, nil
	}
	_, err = sql.Exec(ctx, tx, putStorm, s)
	return s, fresh, err
}

// sweep drops the minutes that are too old, with what was counted in them, when a new one begins.
func (r *row) sweep(ctx context.Context, tx sql.Tx, m time.Time) error {
	old, err := sql.ExecList(ctx, tx, oldMinutes, ofMinute{m.Add(-keep)})
	for _, o := range old {
		if err == nil {
			if _, err = sql.Exec(ctx, tx, dropMinute, o); errors.Is(err, sql.ErrNotFound) {
				err = nil // another worker was first
			}
		}
	}
	return err
}
