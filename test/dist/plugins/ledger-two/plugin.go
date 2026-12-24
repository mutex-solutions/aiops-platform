// SPDX-License-Identifier: Apache-2.0

// Package ledgertwo is the test-only stateful plugin of the residue and purge cases (ADR-064
// decision 33): it owns a namespace of every kind that S3 reconciles, and writes into each
// when a test asks. aiops-test/ledger and aiops-test/ledger-two are one plugin under two ids,
// in one file but for the names (TestTheLedgersAreOnePlugin): a plugin that is packed
// imports no other one, and nothing of internal/ either.
//
// A test asks through <home>/run/<name>.json, where <name> is the part of the plugin id
// after the slash, and reads the answer in <home>/run/<name>.result.json. A request is
//
//	{"seq": 1, "op": "fill", "ttl": "1s", "settled": true}
//
// and the row acts on one whose seq is not that of the answer that is there, so neither a
// restart of the row nor one of the process repeats a request. "status" only counts what the
// row reads of its own, and "sweep" sweeps the expired entries of kv first.
package ledgertwo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/ledger-two"

// What a fill leaves. The events are of the topic that is the plugin id.
const (
	Rows    = 20 // of the table entries
	Entries = 20 // of kv
	Secrets = 5
	Acked   = 5 // events that the subscription acknowledges
	Unacked = 2 // events behind them that it refuses, but in a settled fill
	// Held is how many jobs wait in their handler or for a worker, but in a settled fill. It
	// is one more than the workers that jobs-queue gives a queue class by default, so one
	// stays available for as long as the others run.
	Held = 11
)

// The kinds of its jobs: one that ends at its first attempt, and one that is the only one of
// its queue class and stays in its handler.
const (
	kindWork = "work"
	kindHold = "hold"
)

const failure = "fail" // the payload of a job and of an event that the row refuses

// Objects are the keys that a fill writes in blob. Those with a dot are near the names that
// blob reserves, so a purge meets them.
func Objects() []string {
	return []string{"plain", "a/b/c", ".uploads.d/k", ".versions.d/k", "report.version/k"}
}

// Reserved are the keys that a fill tries to write and that blob refuses, since a store may
// keep an object there and list none (ADR-064 decision 16).
func Reserved() []string {
	return []string{".uploads/k", "a/.uploads", "report.versions/k", ".versions"}
}

// Request is what a test asks for.
type Request struct {
	Seq int    `json:"seq"`
	Op  string `json:"op"` // fill, status or sweep
	// TTL is that of the kv entries of a fill, none by default.
	TTL string `json:"ttl,omitempty"`
	// Settled leaves out of a fill what goes on changing in the stores: the events that are
	// refused and the jobs that wait, run or are tried again.
	Settled bool `json:"settled,omitempty"`
}

// Counts is what the row reads of its own.
type Counts struct {
	Rows    int `json:"rows"`
	Entries int `json:"entries"`
	Objects int `json:"objects"`
	Secrets int `json:"secrets"`
}

// Result answers the request Seq.
type Result struct {
	Seq     int      `json:"seq"`
	Error   string   `json:"error"`
	Holds   Counts   `json:"holds"`
	Refused []string `json:"refused"` // the keys that blob refused in a fill
}

// Files returns the names of the request and of the result of the plugin id in the runtime
// directory.
func Files(id string) (request, result string) {
	name := id[strings.LastIndex(id, "/")+1:]
	return name + ".json", name + ".result.json"
}

// Config is the row config, which has none.
type Config struct{}

type entry struct {
	ID   string `sql:"id"`
	Note string `sql:"note"`
}

type none struct{}

const schema = `CREATE TABLE entries (
	tenant_id text NOT NULL,
	id text NOT NULL,
	note text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);`

var (
	putEntry    = sql.Upsert[entry, entry]("put_entry", "entries", []string{"id"})
	listEntries = sql.List[none, entry]("list_entries", "entries", nil, []sql.Order{{Column: "id"}}, 1000)
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(jobs.Key), kernel.Need(events.Key),
		kernel.Need(secrets.Key), kernel.Need(tenants.MintKey), kernel.Need(launch.CmdlineKey)},
	Durable: durable.Spec{
		KV: true, Blob: true, Secrets: true,
		JobKinds: []durable.JobKind{{Name: kindWork, Class: durable.QueueIngest}, {Name: kindHold, Class: durable.QueueReport}},
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putEntry, listEntries}},
		},
	},
	Apply: apply,
})

type row struct {
	db      sql.DB
	kv      kv.KV
	blob    blob.Blob
	jobs    jobs.Jobs
	events  events.Events
	secrets secrets.Secrets
}

func apply(c *kernel.Context, _ *Config) error {
	home, ok := launch.CmdlineKey.Of(c).Flag("home")
	if !ok {
		return errors.New("ledger: no --home")
	}
	h, err := tenants.MintKey.Of(c).Mint("default")
	if err != nil {
		return err
	}
	r := &row{sql.Key.Of(c), kv.Key.Of(c), blob.Key.Of(c), jobs.Key.Of(c), events.Key.Of(c), secrets.Key.Of(c)}
	if err := errors.Join(
		r.jobs.Handle(c, kindWork, func(_ context.Context, j jobs.Job) error { return refused(j.Payload) }),
		r.jobs.Handle(c, kindHold, func(ctx context.Context, _ jobs.Job) error { <-ctx.Done(); return ctx.Err() }),
		r.events.Subscribe(c, ID, func(_ context.Context, e events.Event) error { return refused(e.Payload) }),
	); err != nil {
		return err
	}
	dir := filepath.Join(home, "run")
	request, result := Files(ID)
	c.Go("ledger", func(std context.Context) error {
		var last Result // that of the process before, when it left one
		read(dir, result, &last)
		for tick := time.NewTicker(25 * time.Millisecond); ; {
			var q Request
			if read(dir, request, &q) && q.Seq != last.Seq {
				last = r.serve(tenants.With(std, h), q)
				if std.Err() != nil {
					tick.Stop()
					return nil // cut short, so the next activation does it again
				}
				b, _ := json.Marshal(last) // strings and numbers always marshal
				if err := write(dir, result, b); err != nil {
					return err
				}
			}
			select {
			case <-std.Done():
				tick.Stop()
				return nil
			case <-tick.C:
			}
		}
	})
	return nil
}

func refused(payload []byte) error {
	if string(payload) == failure {
		return errors.New("ledger: refused")
	}
	return nil
}

func read(dir, name string, v any) bool {
	b, err := os.ReadFile(filepath.Join(dir, name))
	return err == nil && json.Unmarshal(b, v) == nil
}

// write replaces the file name in dir, so a reader sees the old one or the whole new one.
func write(dir, name string, data []byte) error {
	tmp := filepath.Join(dir, "."+name)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func (r *row) serve(ctx context.Context, q Request) Result {
	res := Result{Seq: q.Seq, Refused: []string{}}
	var err error
	switch q.Op {
	case "fill":
		res.Refused, err = r.fill(ctx, q)
	case "sweep":
		_, err = r.kv.Sweep(ctx)
	case "status":
	default:
		err = fmt.Errorf("ledger: unknown op %q", q.Op)
	}
	if err == nil {
		res.Holds, err = r.count(ctx)
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

// name is that of the nth thing of a kind.
func name(n int) string { return fmt.Sprintf("%02d", n) }

func (r *row) fill(ctx context.Context, q Request) (reserved []string, err error) {
	ttl := time.Duration(0)
	if q.TTL != "" {
		if ttl, err = time.ParseDuration(q.TTL); err != nil {
			return nil, err
		}
	}
	for n := range Entries {
		if err := r.kv.Set(ctx, name(n), []byte(ID), ttl); err != nil {
			return nil, err
		}
	}
	for _, key := range Objects() {
		if err := r.blob.Put(ctx, key, []byte(ID+" "+key)); err != nil {
			return nil, err
		}
	}
	for _, key := range Reserved() {
		if err := r.blob.Put(ctx, key, []byte(ID)); errors.Is(err, blob.ErrKey) {
			reserved = append(reserved, key)
		} else if err != nil {
			return nil, err
		}
	}
	for n := range Secrets {
		if err := r.secrets.Put(ctx, name(n), []byte(ID)); err != nil {
			return nil, err
		}
	}
	return reserved, errors.Join(r.write(ctx, q), r.enqueue(ctx, q))
}

// write writes the rows and emits the events in one transaction.
func (r *row) write(ctx context.Context, q Request) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		for n := range Rows {
			if _, err := sql.Exec(ctx, tx, putEntry, entry{name(n), ID}); err != nil {
				return err
			}
		}
		n := Acked + Unacked
		if q.Settled {
			n = Acked
		}
		for i := range n {
			payload := name(i)
			if i >= Acked {
				payload = failure
			}
			if err := r.events.EmitTx(tx, events.Event{Topic: ID, Payload: []byte(payload)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// enqueue leaves a job in each state: completed, discarded, scheduled and cancelled, and,
// but in a settled fill, retryable, running and available.
func (r *row) enqueue(ctx context.Context, q Request) error {
	tomorrow := time.Now().Add(24 * time.Hour)
	put := []jobs.Job{
		{Kind: kindWork},
		{Kind: kindWork, Payload: []byte(failure), MaxAttempts: 1},
		{Kind: kindWork, RunAt: tomorrow},
	}
	if !q.Settled {
		put = append(put, jobs.Job{Kind: kindWork, Payload: []byte(failure), MaxAttempts: 100})
		for range Held {
			put = append(put, jobs.Job{Kind: kindHold})
		}
	}
	for _, j := range put {
		if _, err := r.jobs.Enqueue(ctx, j); err != nil {
			return err
		}
	}
	id, err := r.jobs.Enqueue(ctx, jobs.Job{Kind: kindWork, RunAt: tomorrow})
	if err != nil {
		return err
	}
	return r.jobs.Cancel(ctx, id)
}

func (r *row) count(ctx context.Context) (n Counts, err error) {
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, listEntries, none{})
		n.Rows = len(rows)
		return err
	}); err != nil {
		return n, err
	}
	for i := range Entries {
		if _, ok, err := r.kv.Get(ctx, name(i)); err != nil {
			return n, err
		} else if ok {
			n.Entries++
		}
	}
	for _, key := range Objects() {
		if _, ok, err := r.blob.Get(ctx, key); err != nil {
			return n, err
		} else if ok {
			n.Objects++
		}
	}
	for i := range Secrets {
		if _, err := r.secrets.Get(ctx, name(i)); err == nil {
			n.Secrets++
		} else if !errors.Is(err, secrets.ErrNotFound) {
			return n, err
		}
	}
	return n, nil
}
