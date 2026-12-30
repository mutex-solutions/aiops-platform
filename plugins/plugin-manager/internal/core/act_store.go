// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

const actSchema = `CREATE TABLE act (
	id text PRIMARY KEY,
	form text NOT NULL,
	verb text NOT NULL,
	target text NOT NULL,
	title text NOT NULL,
	version text NOT NULL,
	digest text NOT NULL,
	spec text NOT NULL,
	index_id text NOT NULL,
	rows text NOT NULL,
	fields text NOT NULL,
	configuration text NOT NULL,
	actor text NOT NULL,
	undoes text NOT NULL,
	undone text NOT NULL,
	asked_at timestamptz NOT NULL,
	stages text NOT NULL,
	outcome text NOT NULL,
	ended_at timestamptz,
	cause text NOT NULL,
	says text NOT NULL,
	restarted text NOT NULL,
	command text NOT NULL,
	CHECK ((outcome = '') = (ended_at IS NULL))
);
CREATE INDEX act_newest ON act (asked_at DESC, id DESC);
CREATE INDEX act_target ON act (target, asked_at DESC, id DESC);
CREATE INDEX act_open ON act (id) WHERE outcome = '';
CREATE INDEX act_retention ON act (asked_at, id) WHERE outcome > '';`

const (
	actPageSize   = 50
	actStoreBatch = 100
)

type (
	actID struct {
		ID string `sql:"id"`
	}
	actTime struct {
		At time.Time `sql:"asked_at"`
	}
	actCursor struct {
		At time.Time `sql:"asked_at"`
		ID string    `sql:"id"`
	}
	actTarget struct {
		Target string `sql:"target"`
	}
	actAfter struct {
		ID  string `sql:"id"`
		End string `sql:"outcome"`
	}
	actExpired struct {
		At  time.Time `sql:"asked_at"`
		End string    `sql:"outcome"`
	}
	actOutcome struct {
		End string `sql:"outcome"`
	}
	actExpiringLine struct {
		At time.Time `sql:"asked_at"`
		ID string    `sql:"id"`
		Do string    `sql:"verb"`
	}
	actConfiguration struct {
		On   bool                   `json:"on"`
		Left map[string]configState `json:"left,omitempty"`
	}
	actEnd struct {
		ID    string    `sql:"id"`
		End   string    `sql:"outcome"`
		Ended time.Time `sql:"ended_at"`
	}
	actUndone struct {
		ID     string `sql:"id"`
		End    string `sql:"outcome"`
		Undone string `sql:"undone"`
	}
	actLine struct {
		ID        string     `sql:"id"`
		Form      string     `sql:"form"`
		Do        string     `sql:"verb"`
		Target    string     `sql:"target"`
		Title     string     `sql:"title"`
		Version   string     `sql:"version"`
		Digest    string     `sql:"digest"`
		Spec      string     `sql:"spec"`
		Index     string     `sql:"index_id"`
		Rows      string     `sql:"rows"`
		Fields    string     `sql:"fields"`
		Config    string     `sql:"configuration"`
		By        string     `sql:"actor"`
		Undoes    string     `sql:"undoes"`
		Undone    string     `sql:"undone"`
		At        time.Time  `sql:"asked_at"`
		Stages    string     `sql:"stages"`
		End       string     `sql:"outcome"`
		Ended     *time.Time `sql:"ended_at"`
		Cause     string     `sql:"cause"`
		Says      string     `sql:"says"`
		Restarted string     `sql:"restarted"`
		Command   string     `sql:"command"`
	}
)

var (
	actAdd  = sql.Insert[actLine, struct{}]("act_add", "act")
	actGet  = sql.Get[actID, actLine]("act_get", "act", []string{"id"})
	actSave = sql.Update[actLine, struct{}]("act_save", "act", []string{"id", "outcome"},
		[]string{"verb", "target", "title", "version", "digest", "spec", "index_id", "rows", "fields", "configuration", "stages", "cause", "says", "restarted", "command"})
	actClose = sql.Update[actEnd, struct{}]("act_close", "act", []string{"id"}, []string{"outcome", "ended_at"})
	actMark  = sql.Update[actUndone, struct{}]("act_mark_undone", "act", []string{"id", "outcome"}, []string{"undone"})

	actNewest = sql.List[struct{}, actLine]("act_newest", "act", nil, actOrder(true), actPageSize+1)
	actOlder  = sql.List[actTime, actLine]("act_older", "act", []sql.Filter{{Column: "asked_at", Op: sql.FilterLess}}, actOrder(true), actPageSize+1)
	actTied   = sql.List[actCursor, actLine]("act_tied", "act", []sql.Filter{{Column: "asked_at", Op: sql.FilterEqual}, {Column: "id", Op: sql.FilterLess}}, actOrder(true), actPageSize+1)
	actLatest = sql.List[actTarget, actLine]("act_latest", "act", []sql.Filter{{Column: "target", Op: sql.FilterEqual}}, actOrder(true), 1)
	actOpen   = sql.List[actAfter, actLine]("act_unfinished", "act", []sql.Filter{{Column: "outcome", Op: sql.FilterEqual}, {Column: "id", Op: sql.FilterGreater}}, []sql.Order{{Column: "id"}}, actStoreBatch)

	actExpiring = sql.List[actExpired, actExpiringLine]("act_expiring", "act", []sql.Filter{{Column: "outcome", Op: sql.FilterGreater}, {Column: "asked_at", Op: sql.FilterLessOrEqual}}, actOrder(false), actStoreBatch)
	actExpiry   = sql.List[actOutcome, actCursor]("act_expiry", "act", []sql.Filter{{Column: "outcome", Op: sql.FilterGreater}}, actOrder(false), 1)
	actDelete   = sql.Delete[actID, struct{}]("act_delete", "act", []string{"id"})
)

func actOrder(desc bool) []sql.Order {
	return []sql.Order{{Column: "asked_at", Desc: desc}, {Column: "id", Desc: desc}}
}

// ActSchema holds the manager's records of the platform, without a tenant.
func ActSchema() *durable.Schema {
	return &durable.Schema{
		Version:        1,
		Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: actSchema}},
		Catalog:        sql.Catalog{Operations: []sql.OperationDecl{actAdd, actGet, actSave, actClose, actMark, actNewest, actOlder, actTied, actLatest, actOpen, actExpiring, actExpiry, actDelete}},
		PlatformTables: []string{"act"},
	}
}

// actStore uses the caller's own schema and role, not the cross-tenant platform role.
type actStore struct{ db sql.Platform }

func (s actStore) line(ctx context.Context, id string) (l actLine, err error) {
	err = s.db.InTx(ctx, func(tx sql.Tx) (err error) {
		l, err = sql.Exec(ctx, tx, actGet, actID{id})
		return err
	})
	if errors.Is(err, sql.ErrNotFound) {
		err = def.ErrNoAct
	}
	return l, err
}

func (s actStore) get(ctx context.Context, id string) (def.Act, error) {
	l, err := s.line(ctx, id)
	if err != nil {
		return def.Act{}, err
	}
	return l.act()
}

// insert keeps the first record and its form identity, including across activations of the row.
func (s actStore) insert(ctx context.Context, a def.Act, form string) (def.Act, string, bool, error) {
	l, err := lineOf(a, nil)
	if err != nil {
		return def.Act{}, "", false, err
	}
	l.Form = form
	err = s.db.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, actAdd, l)
		return err
	})
	if err == nil {
		a.At = l.At
		return a, form, true, nil
	}
	var state interface{ SQLState() string }
	if !errors.As(err, &state) || state.SQLState() != "23505" { // unique_violation of the id
		return def.Act{}, "", false, err
	}
	l, err = s.line(ctx, a.ID) // the failed insert's transaction has rolled back
	if err != nil {
		return def.Act{}, "", false, err
	}
	a, err = l.act()
	return a, l.Form, false, err
}

func (s actStore) save(ctx context.Context, a def.Act) error {
	return s.db.InTx(ctx, func(tx sql.Tx) error { return saveAct(ctx, tx, a, nil) })
}

// saveAct only changes a record that is still open. In finish it also locks the record until commit.
func saveAct(ctx context.Context, tx sql.Tx, a def.Act, left map[string]configState) error {
	l, err := lineOf(a, left)
	if err != nil {
		return err
	}
	l.End = ""
	_, err = sql.Exec(ctx, tx, actSave, l)
	return err
}

func (s actStore) finish(ctx context.Context, a def.Act, left map[string]configState) error {
	if a.End == "" || a.Ended.IsZero() {
		return errors.New("pluginmanager: an act cannot finish without an outcome and a time")
	}
	return s.db.InTx(ctx, func(tx sql.Tx) error {
		if err := saveAct(ctx, tx, a, left); err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, actClose, actEnd{a.ID, a.End, a.Ended}); err != nil {
			return err
		}
		if a.End != def.EndPassed || a.Undoes == "" {
			return nil
		}
		old, err := sql.Exec(ctx, tx, actGet, actID{a.Undoes})
		if errors.Is(err, sql.ErrNotFound) { // retention may have removed the old act
			return nil
		}
		if err != nil {
			return err
		}
		if old.End != def.EndPassed || old.Undone != "" && old.Undone != a.ID {
			return errors.New("pluginmanager: cannot mark this act undone")
		}
		_, err = sql.Exec(ctx, tx, actMark, actUndone{a.Undoes, def.EndPassed, a.ID})
		if errors.Is(err, sql.ErrNotFound) { // the old act can be pruned between the read and the write
			return nil
		}
		return err
	})
}

// list uses an act id as the cursor. Equal times are ordered by id before going to earlier times.
func (s actStore) list(ctx context.Context, before string) ([]def.Act, error) {
	return actList(ctx, s.db, func(tx sql.Tx) ([]actLine, error) {
		if before == "" {
			return sql.ExecList(ctx, tx, actNewest, struct{}{})
		}
		l, err := sql.Exec(ctx, tx, actGet, actID{before})
		if errors.Is(err, sql.ErrNotFound) {
			return nil, def.ErrNoAct
		}
		if err != nil {
			return nil, err
		}
		tied, err := sql.ExecList(ctx, tx, actTied, actCursor{l.At, before})
		if err != nil || len(tied) == actPageSize+1 {
			return tied, err
		}
		older, err := sql.ExecList(ctx, tx, actOlder, actTime{l.At})
		return append(tied, older[:min(len(older), actPageSize+1-len(tied))]...), err
	})
}

func (s actStore) latest(ctx context.Context, target string) (def.Act, error) {
	a, err := actList(ctx, s.db, func(tx sql.Tx) ([]actLine, error) {
		return sql.ExecList(ctx, tx, actLatest, actTarget{target})
	})
	if err != nil {
		return def.Act{}, err
	}
	if len(a) == 0 {
		return def.Act{}, def.ErrNoAct
	}
	return a[0], nil
}

func (s actStore) unfinished(ctx context.Context, after string) ([]def.Act, error) {
	return actList(ctx, s.db, func(tx sql.Tx) ([]actLine, error) {
		return sql.ExecList(ctx, tx, actOpen, actAfter{ID: after})
	})
}

func (s actStore) prune(ctx context.Context, cutoff time.Time) (ids []string, err error) {
	err = s.db.InTx(ctx, func(tx sql.Tx) error {
		lines, err := sql.ExecList(ctx, tx, actExpiring, actExpired{At: cutoff})
		if err != nil {
			return err
		}
		for _, l := range lines {
			if _, err := sql.Exec(ctx, tx, actDelete, actID{l.ID}); errors.Is(err, sql.ErrNotFound) {
				continue
			} else if err != nil {
				return err
			}
			if l.Do == def.Configure {
				ids = append(ids, l.ID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// expiry returns when the oldest finished act was asked for, or zero where none is finished.
func (s actStore) expiry(ctx context.Context) (at time.Time, err error) {
	err = s.db.InTx(ctx, func(tx sql.Tx) error {
		lines, err := sql.ExecList(ctx, tx, actExpiry, actOutcome{})
		if len(lines) > 0 {
			at = lines[0].At
		}
		return err
	})
	return at, err
}

func actList(ctx context.Context, db sql.Platform, fn func(sql.Tx) ([]actLine, error)) ([]def.Act, error) {
	var lines []actLine
	if err := db.InTx(ctx, func(tx sql.Tx) (err error) { lines, err = fn(tx); return err }); err != nil {
		return nil, err
	}
	acts := make([]def.Act, 0, len(lines))
	for _, l := range lines {
		a, err := l.act()
		if err != nil {
			return nil, err
		}
		acts = append(acts, a)
	}
	return acts, nil
}

func lineOf(a def.Act, left map[string]configState) (actLine, error) {
	l := actLine{
		ID: a.ID, Do: a.Do, Target: a.Target, Title: a.Title, Version: a.Version, Digest: a.Digest, Spec: a.Spec,
		Index: a.Index, By: a.By, Undoes: a.Undoes, Undone: a.Undone, At: a.At.UTC().Truncate(time.Microsecond),
		End: a.End, Cause: a.Cause, Says: a.Says, Command: a.Command,
	}
	if !a.Ended.IsZero() {
		l.Ended = &a.Ended
	}
	for _, j := range []struct {
		from any
		to   *string
	}{{a.Rows, &l.Rows}, {a.Fields, &l.Fields}, {a.Stages, &l.Stages}, {a.Restarted, &l.Restarted}, {actConfiguration{On: a.On, Left: left}, &l.Config}} {
		b, err := json.Marshal(j.from)
		if err != nil {
			return actLine{}, err
		}
		*j.to = string(b)
	}
	return l, nil
}

func (l actLine) act() (def.Act, error) {
	a := def.Act{
		ID: l.ID, Do: l.Do, Target: l.Target, Title: l.Title, Version: l.Version, Digest: l.Digest, Spec: l.Spec,
		Index: l.Index, By: l.By, Undoes: l.Undoes, Undone: l.Undone, At: l.At.UTC(),
		End: l.End, Cause: l.Cause, Says: l.Says, Command: l.Command,
	}
	if l.Ended != nil {
		a.Ended = l.Ended.UTC()
	}
	var c actConfiguration
	err := errors.Join(json.Unmarshal([]byte(l.Rows), &a.Rows), json.Unmarshal([]byte(l.Fields), &a.Fields), json.Unmarshal([]byte(l.Stages), &a.Stages),
		json.Unmarshal([]byte(l.Restarted), &a.Restarted), json.Unmarshal([]byte(l.Config), &c))
	a.On = c.On
	return a, err
}

func (l actLine) configLeft() (map[string]configState, error) {
	var c actConfiguration
	err := json.Unmarshal([]byte(l.Config), &c)
	return c.Left, err
}
