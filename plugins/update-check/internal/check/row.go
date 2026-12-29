// SPDX-License-Identifier: Apache-2.0

package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	day = 24 * time.Hour
	gap = time.Hour // the longest time between two looks that a day of looking may have
	// spread is how long a request that is due waits at most. All sites look at the same minutes.
	spread = 4 * time.Minute

	page = "https://github.com/mutex-solutions/aiops-platform/blob/main/docs/update-check.md"
)

const schema = `CREATE TABLE installation (
	one boolean PRIMARY KEY CHECK (one),
	id text NOT NULL,
	looked_at timestamptz NOT NULL,
	next_at timestamptz NOT NULL,
	asked_at timestamptz,
	result text NOT NULL,
	latest text NOT NULL,
	run bigint NOT NULL
);`

type key struct {
	One bool `sql:"one"`
}

// line is the one line of the table.
type line struct {
	One      bool       `sql:"one"`
	ID       string     `sql:"id"`
	LookedAt time.Time  `sql:"looked_at"`
	NextAt   time.Time  `sql:"next_at"`
	AskedAt  *time.Time `sql:"asked_at"` // nil before the first request
	Result   string     `sql:"result"`   // of that request, "" while it is on its way
	Latest   string     `sql:"latest"`
	// Run is one more at each write, which takes the line away that it was read from: of two looks at
	// once one goes on (swap).
	Run int64 `sql:"run"`
}

type lineRun struct {
	One bool  `sql:"one"`
	Run int64 `sql:"run"`
}

var (
	getLine  = sql.Get[key, line]("get_line", "installation", []string{"one"})
	dropLine = sql.Delete[lineRun, struct{}]("drop_line", "installation", []string{"one", "run"})
	addLine  = sql.Insert[line, struct{}]("add_line", "installation")

	// errLost is a look that found its line written by another one.
	errLost = errors.New("another look went on")
)

// Schema is the table of the platform that holds the state of the site.
func Schema() *durable.Schema {
	return &durable.Schema{
		Version:        1,
		Migrations:     []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog:        sql.Catalog{Operations: []sql.OperationDecl{getLine, dropLine, addLine}},
		PlatformTables: []string{"installation"},
	}
}

// Row is one activation of the row.
type Row struct {
	Build
	Act    *kernel.Context
	Log    *slog.Logger
	DB     sql.Platform
	Dialer dialer.Dialer
	Clock  clock.Clock
	File   string // of the state, "" with no home

	mu   sync.Mutex // one look at a time in this process
	said string     // the newer version that the log of this process has
}

// Look is one run of the schedule, and at most one request.
func (r *Row) Look(ctx context.Context, _ jobs.Job) error {
	if !r.mu.TryLock() {
		return nil // one of this process waits or asks
	}
	defer r.mu.Unlock()
	err := r.askWhenDue(ctx)
	if errors.Is(err, errLost) {
		return nil
	}
	return err
}

func (r *Row) askWhenDue(ctx context.Context) error {
	if _, due, _, err := r.look(ctx, false); err != nil || !due {
		return err
	}
	t, err := r.Clock.After(r.Act, mathrand.N(spread))
	if err != nil {
		return err
	}
	defer t.Stop()
	select {
	case <-t.C():
	case <-ctx.Done():
		return ctx.Err()
	}
	// The machine may have slept meanwhile, or another replica have asked, so this looks again.
	st, due, before, err := r.look(ctx, true)
	if err != nil || !due {
		return err
	}
	result, latest := r.ask(ctx, r.Dialer, st.ID, r.Clock.Now())
	if ctx.Err() != nil {
		return ctx.Err() // the row unloads. The claim stands, so the next try is a day later
	}
	if err := r.DB.InTx(ctx, func(tx sql.Tx) (err error) {
		if st, err = sql.Exec(ctx, tx, getLine, key{true}); err != nil { // another look may have written it meanwhile
			return err
		}
		if st.Result = result; result == resultOK {
			st.Latest = latest // also a lower one, or none, when the project went back
		}
		return swap(ctx, tx, &st)
	}); err != nil {
		return err
	}
	if result != before {
		r.Log.Info("the update check asked for the newest version, and asks again in a day", "result", result)
	}
	r.show(st)
	return nil
}

// look reads the line and says whether a request is due. The day begins again when there is no line and
// when the last look is more than an hour ago or lies in the future: after a stop, a time with the row
// off, a restored database and a clock that was set. With claim a request that is due is written down
// before it leaves, and before is the result of the one before it.
func (r *Row) look(ctx context.Context, claim bool) (st line, due bool, before string, err error) {
	now, begins := r.Clock.Now().UTC(), false
	if err := r.DB.InTx(ctx, func(tx sql.Tx) error {
		var err error
		if st, err = sql.Exec(ctx, tx, getLine, key{true}); errors.Is(err, sql.ErrNotFound) {
			st = line{One: true, ID: newID()}
		} else if err != nil {
			return err
		}
		before = st.Result
		begins = st.LookedAt.After(now) || now.Sub(st.LookedAt) > gap
		due = !begins && !now.Before(st.NextAt)
		if begins || due && claim {
			st.NextAt = now.Add(day)
		}
		if due && claim {
			st.AskedAt, st.Result = &now, ""
		}
		st.LookedAt = now
		return swap(ctx, tx, &st)
	}); err != nil {
		return line{}, false, "", err
	}
	if begins {
		r.Log.Info("in a day this site begins to ask the aiops-platform project for the newest version, once a day, and the project counts sites by it; "+
			"turn it off with: aiopsctl plugin disable update-check, or AIOPS_UPDATE_CHECK=off", "first request", st.NextAt.Format(time.RFC3339), "what is sent", page)
	}
	r.show(st)
	return st, due, before, nil
}

// swap writes st over the line that it was read from, and is errLost where that is not there any more.
func swap(ctx context.Context, tx sql.Tx, st *line) error {
	if st.Run > 0 {
		if _, err := sql.Exec(ctx, tx, dropLine, lineRun{true, st.Run}); errors.Is(err, sql.ErrNotFound) {
			return errLost
		} else if err != nil {
			return err
		}
	}
	st.Run++
	_, err := sql.Exec(ctx, tx, addLine, *st)
	return err
}

// Preview writes the request to the log and sends nothing. A site that never asked has no id, and gets
// none here.
func (r *Row) Preview(ctx context.Context) error {
	var st line
	err := r.DB.InTx(ctx, func(tx sql.Tx) (err error) {
		st, err = sql.Exec(ctx, tx, getLine, key{true})
		return err
	})
	if ctx.Err() != nil {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNotFound) {
		r.Log.Warn("the update check did not read its id", "error", err)
	}
	r.Log.Warn("the update check is in log mode: this is the request, and it is not sent", "request", strings.Join(r.Request(st.ID, r.Clock.Now()), "; "))
	return nil
}

// State is what the file of a home holds, for aiopsctl and for aiops update-check.
type State struct {
	Version    string `json:"version"`
	Latest     string `json:"latest"`
	ID         string `json:"id"`
	NextAt     string `json:"nextAt"`
	LastAt     string `json:"lastAt"`
	LastResult string `json:"lastResult"`
}

// File is the path of the state in a home.
func File(home string) string { return filepath.Join(home, reload.RunDir, "update-check.json") }

// show says a newer version in the log, once in each process, and writes the file. Nothing waits for
// either, so a file that cannot be written is a line in the log.
func (r *Row) show(st line) {
	if st.Latest != r.said && newer(st.Latest, r.Version) {
		r.said = st.Latest
		r.Log.Info(fmt.Sprintf("aiops %s is out, and this site runs %s: %s%[1]s", st.Latest, r.Version, releaseURL))
	}
	if r.File == "" {
		return
	}
	s := State{Version: r.Version, Latest: st.Latest, ID: st.ID, NextAt: st.NextAt.UTC().Format(time.RFC3339), LastResult: st.Result}
	if st.AskedAt != nil {
		s.LastAt = st.AskedAt.UTC().Format(time.RFC3339)
	}
	if err := s.write(r.File); err != nil {
		r.Log.Warn("the state of the update check is not in the home", "error", err)
	}
}

// write replaces the file in one step.
func (s State) write(file string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*") // of mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Forget removes the file, which says what a process knows that runs.
func (r *Row) Forget() error {
	if r.File == "" {
		return nil
	}
	if err := os.Remove(r.File); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
