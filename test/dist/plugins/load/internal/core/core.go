// SPDX-License-Identifier: Apache-2.0

// Package core is the work of the load row: the operation, what it leaves in the store, and
// the work that a restart has to meet in flight.
package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	nethttp "net/http"
	"slices"
	"strings"
	"time"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// Topic is the topic of the events of the load, Kind the kind of its jobs and HoldKind that
// of the job whose handler Hold keeps open.
const (
	Topic    = "load"
	Kind     = "work"
	HoldKind = "hold"
)

// Consume is what pause names to have the event handler refuse, so that a backlog grows.
const Consume = "consume"

// counter is the metric of the operations.
const counter = "aiops_test_load_operations_total"

// Targets are the keys that an operation writes to in its transaction, in this order.
func Targets() []string { return []string{events.Key.Name(), jobs.Key.Name(), kv.Key.Name()} }

type operation struct {
	ID    string `sql:"id"`
	Wrote string `sql:"wrote"` // the keys that it wrote to, with a comma between them
}

type byID struct {
	ID string `sql:"id"`
}

const schema = `CREATE TABLE operations (
	tenant_id text NOT NULL,
	id text NOT NULL, -- in the order of the commits
	wrote text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
CREATE TABLE results ( -- one for each event and job, however often it was delivered
	tenant_id text NOT NULL,
	id text NOT NULL, -- of the operation
	via text NOT NULL, -- job or event
	source text NOT NULL, -- the id of the job or of the event
	seq bigint NOT NULL DEFAULT 0, -- of the event
	deliveries bigint NOT NULL DEFAULT 1,
	xid xid8 NOT NULL DEFAULT pg_current_xact_id(), -- that wrote the first
	PRIMARY KEY (tenant_id, id, via, source)
);
CREATE INDEX results_xid ON results (tenant_id, xid);`

var (
	putOperation = sql.Insert[operation, operation]("put_operation", "operations")
	getOperation = sql.Get[byID, operation]("get_operation", "operations", []string{"id"})
)

// Durable is the durable state of the row.
func Durable() durable.Spec {
	return durable.Spec{
		KV: true, Blob: true, Secrets: true,
		JobKinds: []durable.JobKind{{Name: Kind, Class: durable.QueueIngest}, {Name: HoldKind, Class: durable.QueueIngest}},
		Schema: &durable.Schema{
			Version:    1,
			Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putOperation, getOperation}},
		},
	}
}

// Inject lists the keys of the row. durable and the telemetry are not among them: the row
// runs without the leader (ADR-064 decision 9), and metrics is never a need (decision 18).
func Inject() []kernel.Dep {
	return []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey), kernel.Need(events.Key), kernel.Need(jobs.Key),
		kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(limiter.Key), kernel.Need(secrets.Key), kernel.Need(kek.Key), kernel.Need(httpdef.Key),
		kernel.Need(tenants.MintKey), kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)}
}

// Work is one activation of the row.
type Work struct {
	c      *kernel.Context
	tenant tenants.Handle
	ttl    time.Duration
	paused func() []string

	db      sql.DB
	drv     driver.Driver
	out     events.Events
	queue   jobs.Jobs
	store   kv.KV
	objects blob.Blob
	limits  limiter.Limiter
	secrets secrets.Secrets
	kek     kek.KEK
	mint    tenants.Mint
	count   metrics.Instrument
	series  func(c *kernel.Context, ctx context.Context) ([]metrics.Series, error) // Gather of the metrics that c has

	activity load.Activity
	holds    holds
}

// Mount registers what the row takes from the providers and returns its work. ttl is that of
// the kv entries, and paused names what is switched off.
func Mount(c *kernel.Context, ttl time.Duration, paused func() []string) (*Work, error) {
	h, err := tenants.MintKey.Of(c).Mint("default")
	if err != nil {
		return nil, err
	}
	w := &Work{c: c, tenant: h, ttl: ttl, paused: paused, db: sql.Key.Of(c), drv: driver.DriverKey.Of(c), out: events.Key.Of(c),
		queue: jobs.Key.Of(c), store: kv.Key.Of(c), objects: blob.Key.Of(c), limits: limiter.Key.Of(c), secrets: secrets.Key.Of(c), kek: kek.Key.Of(c), mint: tenants.MintKey.Of(c),
		count: metrics.For(c).Counter(counter, "The operations of the load that were done."),
		series: func(c *kernel.Context, ctx context.Context) ([]metrics.Series, error) {
			return metrics.Key.Of(c).Gather(ctx)
		}}
	if err := errors.Join(
		w.queue.Handle(c, Kind, func(ctx context.Context, j jobs.Job) error {
			return w.result(ctx, string(j.Payload), load.Job, j.ID, 0)
		}),
		w.queue.Handle(c, HoldKind, w.held),
		w.out.Subscribe(c, Topic, func(ctx context.Context, e events.Event) error {
			if slices.Contains(w.paused(), Consume) {
				return errors.New("load: the consumer is paused")
			}
			return w.result(ctx, string(e.Payload), load.Event, e.ID, e.Seq)
		})); err != nil {
		return nil, err
	}
	// The public listener is that of the roles api and all (03-c3-kernel.md section 9).
	route := httpdef.Route{Listener: httpdef.Public, Pattern: "POST " + load.Path, Permission: tenants.IncidentsAct,
		Handler: nethttp.HandlerFunc(func(rw nethttp.ResponseWriter, _ *nethttp.Request) { rw.WriteHeader(nethttp.StatusNoContent) })}
	if err := httpdef.Key.Of(c).Handle(c, route); err != nil && !errors.Is(err, httpdef.ErrListener) {
		return nil, err
	}
	w.holds.mount(c)
	return w, nil
}

// enter takes a lease on the row, as a dispatcher does around a call, and gives ctx the
// handle of the tenant of the load.
func (w *Work) enter(ctx context.Context) (context.Context, func(), error) {
	leave, ok := w.c.Enter()
	if !ok {
		return nil, nil, fmt.Errorf("load after release: %w", kernel.ErrInactive)
	}
	return tenants.With(ctx, w.tenant), leave, nil
}

// Activity is load.Work.Activity.
func (w *Work) Activity() *load.Activity { return &w.activity }

func (w *Work) inTx(ctx context.Context, fn func(sql.Tx) error) error {
	w.activity.Transactions.Add(1)
	defer w.activity.Transactions.Add(-1)
	return w.db.InTx(ctx, fn)
}

// raw runs fn in a transaction with no catalog: an upsert that counts, and what the store
// and the server say of themselves, are no operation of the vocabulary of sql.
func (w *Work) raw(ctx context.Context, fn func(sql.Tx) error) error {
	w.activity.Transactions.Add(1)
	defer w.activity.Transactions.Add(-1)
	return w.drv.InTx(ctx, fn)
}

// Prepare is load.Work.Prepare.
func (w *Work) Prepare(ctx context.Context) error {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.secrets.Put(ctx, "load", secretValue)
}

// Do is load.Work.Do.
func (w *Work) Do(ctx context.Context, id string) error {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	for _, part := range []struct {
		name string
		do   func(context.Context, string) error
	}{{"transaction", w.write}, {"blob", w.object}, {"limiter", w.lease}, {"secrets", w.secret}, {"kek", w.wrap}, {"tenants", w.minted}, {"metrics", w.observe}} {
		if err := part.do(ctx, id); err != nil {
			return fmt.Errorf("load: %s: %w", part.name, err)
		}
	}
	return nil
}

// looks says whether the operation id also reads back what most of them only ask for: one of
// ten does, whose requests of the limiter and copies of every series the load can bear. It also
// asks the providers that the others do not reach.
func looks(id string) bool { return strings.HasSuffix(id, "0") }

// observe counts the operation, and may look whether the metrics have it.
// ponytail: another operation that counts meanwhile hides an observation that is lost now and
// then; metrics that drop all of them show at once.
func (w *Work) observe(ctx context.Context, id string) error {
	if !looks(id) {
		w.count.Record(ctx, 1)
		return nil
	}
	before, of, errBefore := w.counted(ctx)
	w.count.Record(ctx, 1)
	after, now, errAfter := w.counted(ctx)
	if of == nil || of != now {
		return nil
	}
	if err := errors.Join(errBefore, errAfter); err != nil {
		return err
	}
	if after <= before {
		return fmt.Errorf("the counter of the operations stays at %v", after)
	}
	return nil
}

// counted is the value of the counter of the operations and the activation that it is read
// in, nil while the metrics have no provider: no operation waits for one.
func (w *Work) counted(ctx context.Context) (n float64, of *activation, err error) {
	w.holds.mu.Lock()
	for _, k := range w.holds.children {
		if k.key == metrics.Key.Name() {
			of = k.at
		}
	}
	w.holds.mu.Unlock()
	if of == nil {
		return 0, nil, nil
	}
	leave, ok := of.c.Enter()
	if !ok {
		return 0, nil, nil
	}
	defer leave()
	all, err := w.series(of.c, ctx)
	if err != nil {
		return 0, of, fmt.Errorf("the counter of the operations: %w", err)
	}
	for _, s := range all {
		if s.Name == counter {
			n += s.Value
		}
	}
	return n, of, nil
}

// write is the transaction of an operation. It finds its own row when an earlier attempt
// committed and its answer was lost, and writes nothing then.
func (w *Work) write(ctx context.Context, id string) error {
	paused := w.paused()
	keys := slices.DeleteFunc(Targets(), func(k string) bool { return slices.Contains(paused, k) })
	write := map[string]func(sql.Tx) error{
		events.Key.Name(): func(tx sql.Tx) error { return w.out.EmitTx(tx, events.Event{Topic: Topic, Payload: []byte(id)}) },
		jobs.Key.Name(): func(tx sql.Tx) error {
			_, err := w.queue.EnqueueTx(tx, jobs.Job{Kind: Kind, Payload: []byte(id), Unique: id})
			return err
		},
		kv.Key.Name(): func(tx sql.Tx) error { return w.store.SetTx(tx, id, []byte(id), w.ttl) },
	}
	return w.inTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, getOperation, byID{id}); !errors.Is(err, sql.ErrNotFound) {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putOperation, operation{id, strings.Join(keys, ",")}); err != nil {
			return err
		}
		for _, k := range keys {
			if err := write[k](tx); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	})
}

// cutGrace is how long an operation that is cut short may take to delete its object. It is
// less than the drain deadline of dist/limits.yaml.
const cutGrace = 2 * time.Second

// object puts an object and reads it back. It leaves none, and looks whether it does, so that
// a store holds what the operations in flight have there and a swap of blob finds it drained.
// One that is cut short may have no later attempt under its id, so it deletes the object all
// the same.
func (w *Work) object(ctx context.Context, id string) error {
	err := w.stored(ctx, id)
	if err != nil && ctx.Err() == nil {
		return err
	}
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), cutGrace)
		defer cancel()
	}
	if err := errors.Join(err, w.objects.Delete(ctx, id)); err != nil {
		return err
	}
	_, found, err := w.objects.Get(ctx, id)
	if err == nil && found {
		err = fmt.Errorf("the object %s is there after its Delete", id)
	}
	return err
}

func (w *Work) stored(ctx context.Context, id string) error {
	if err := w.objects.Put(ctx, id, []byte(id)); err != nil {
		return err
	}
	got, found, err := w.objects.Get(ctx, id)
	if err == nil && (!found || string(got) != id) {
		err = fmt.Errorf("the object %s reads %q, found %t", id, got, found)
	}
	return err
}

// lease takes one unit of a limit that the load does not reach. An operation that looks also
// takes the one unit of a limit of its own, for which a second request is refused, and takes
// it again once it is given back. The name is of the attempt, since a lease that a restart cut
// off lasts for the term of the limiter.
func (w *Work) lease(ctx context.Context, id string) error {
	l, err := w.limits.Acquire(w.c, ctx, limiter.Request{Name: "load", Amount: 1, Limit: 1 << 20})
	if err == nil {
		err = l.Release(ctx, 0)
	}
	if err != nil || !looks(id) {
		return err
	}
	one := limiter.Request{Name: "load " + rand.Text(), Amount: 1, Limit: 1}
	for range 2 {
		if l, err = w.limits.Acquire(w.c, ctx, one); err != nil {
			return fmt.Errorf("the one unit of a limit: %w", err)
		}
		_, over := w.limits.Acquire(w.c, ctx, one)
		if err = l.Release(ctx, 0); err != nil {
			return err
		}
		if !errors.Is(over, limiter.ErrLimit) {
			return fmt.Errorf("a second lease of a limit of one: %v, want %w", over, limiter.ErrLimit)
		}
	}
	return nil
}

var secretValue = []byte("the secret of the load")

// secret reads the secret of the load.
func (w *Work) secret(ctx context.Context, _ string) error {
	got, err := w.secrets.Get(ctx, "load")
	if err == nil && !bytes.Equal(got, secretValue) {
		err = errors.New("the secret is another one")
	}
	return err
}

// wrap has kek wrap a data key and open it again. secrets keeps the key of its tenant open for a
// minute, so a kek that answers it once and then fails would show in no operation.
func (w *Work) wrap(ctx context.Context, id string) error {
	if !looks(id) {
		return nil
	}
	dek := []byte(rand.Text())
	wrapped, err := w.kek.Wrap(ctx, dek)
	if err != nil {
		return err
	}
	got, err := w.kek.Unwrap(ctx, wrapped)
	if err == nil && !bytes.Equal(got, dek) {
		err = errors.New("the data key is another one")
	}
	return err
}

// minted has tenantMint mint the handle of the load again, which it has from its mount.
func (w *Work) minted(_ context.Context, id string) error {
	if !looks(id) {
		return nil
	}
	h, err := w.mint.Mint(w.tenant.Tenant())
	if err == nil && h != w.tenant {
		err = fmt.Errorf("the handle is of the tenant %q", h.Tenant())
	}
	return err
}

// result writes that a job ran or that an event came. A delivery after the first one of the
// same source counts and gives no second result.
func (w *Work) result(ctx context.Context, id, via, source string, seq int64) error {
	w.activity.Handlers.Add(1)
	defer w.activity.Handlers.Add(-1)
	return w.raw(ctx, func(tx sql.Tx) error {
		_, err := w.drv.Pgx(tx).Exec(ctx, `INSERT INTO results (tenant_id, id, via, source, seq) VALUES (current_setting('`+driver.TenantSetting+`'), $1, $2, $3, $4)
			ON CONFLICT (tenant_id, id, via, source) DO UPDATE SET deliveries = results.deliveries + 1`, id, via, source, seq)
		return err
	})
}

// Done is load.Work.Done. The cursor is an id of a transaction. Every one below the oldest
// that runs has ended, so no result can still come before the cursor; one that is written
// in a transaction that is open now has a higher id.
func (w *Work) Done(ctx context.Context, after int64) (results []load.Result, next int64, err error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return nil, after, err
	}
	defer leave()
	err = w.raw(ctx, func(tx sql.Tx) error {
		results = nil
		rows, err := w.drv.Pgx(tx).Query(ctx, `WITH h AS MATERIALIZED (SELECT pg_snapshot_xmin(pg_current_snapshot()) AS xid)
			SELECT h.xid::text::bigint, r.id, r.via FROM h LEFT JOIN results r ON r.xid >= $1::text::xid8 AND r.xid < h.xid`, fmt.Sprint(after))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, via *string // null in the one row of no result
			if err := rows.Scan(&next, &id, &via); err != nil {
				return err
			}
			if id != nil {
				results = append(results, load.Result{ID: *id, Via: *via})
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, after, err
	}
	return results, next, nil
}

// Rows is load.Work.Rows.
func (w *Work) Rows(ctx context.Context, ids []string) (map[string]restartgate.Row, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	out, stored := map[string]restartgate.Row{}, []string(nil)
	err = w.raw(ctx, func(tx sql.Tx) error {
		clear(out)
		stored = nil
		rows, err := w.drv.Pgx(tx).Query(ctx, `SELECT id, wrote, '', 0, 0, 0 FROM operations WHERE id = ANY($1) UNION ALL
			SELECT id, '', via, deliveries, seq, xid::text::bigint FROM results WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, wrote, via string
			var deliveries int
			var seq, first int64
			if err := rows.Scan(&id, &wrote, &via, &deliveries, &seq, &first); err != nil {
				return err
			}
			r, ok := out[id]
			if !ok {
				r.Results = map[string]restartgate.Seen{}
			}
			if via == "" {
				r.Written++
				if slices.Contains(strings.Split(wrote, ","), kv.Key.Name()) {
					stored = append(stored, id)
				}
			} else {
				s := r.Results[via]
				r.Results[via] = restartgate.Seen{Count: s.Count + 1, Deliveries: s.Deliveries + deliveries}
				if via == load.Event {
					r.Seq, r.First = seq, first
				}
			}
			out[id] = r
		}
		return rows.Err()
	})
	for _, id := range stored {
		if err != nil {
			break
		}
		var got []byte
		if got, _, err = w.store.Get(ctx, id); string(got) != id {
			r := out[id]
			r.Gone = true
			out[id] = r
		}
	}
	return out, err
}

// Sessions is load.Work.Sessions. The role of the row may not read the state of another
// one's session in pg_stat_activity, and every role may see the lock on its own id that each
// open transaction holds.
func (w *Work) Sessions(ctx context.Context) (sessions []load.Session, port int, err error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer leave()
	err = w.raw(ctx, func(tx sql.Tx) error {
		sessions = nil
		if cfg := w.drv.Pgx(tx).Conn().Config(); !strings.HasPrefix(cfg.Host, "/") {
			port = int(cfg.Port)
		}
		// The login of this session is the prefix of the site with the name of the runtime
		// login, and every login of the site has the prefix.
		rows, err := w.drv.Pgx(tx).Query(ctx, `SELECT a.pid, a.usename, COALESCE(l.virtualtransaction, '') FROM pg_stat_activity a
			LEFT JOIN pg_locks l ON l.pid = a.pid AND a.pid <> pg_backend_pid() AND l.locktype = 'virtualxid' AND l.mode = 'ExclusiveLock' AND l.granted
			WHERE a.datname = current_database() AND starts_with(a.usename, left(session_user, -length($1::text)))
			ORDER BY a.usename, a.pid`, driver.PrincipalRuntimeLogin)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s load.Session
			if err := rows.Scan(&s.PID, &s.Role, &s.Transaction); err != nil {
				return err
			}
			// The login of the plugins is that of sql-postgres, and sql-platform has the others.
			if s.Provider = "aiops/sql-platform"; strings.HasSuffix(s.Role, driver.PrincipalRuntimeLogin) {
				s.Provider = "aiops/sql-postgres"
			}
			sessions = append(sessions, s)
		}
		return rows.Err()
	})
	return sessions, port, err
}
