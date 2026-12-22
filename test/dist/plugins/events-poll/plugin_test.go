// SPDX-License-Identifier: Apache-2.0

package eventspoll_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	eventspoll "github.com/mutex-solutions/aiops-platform/test/dist/plugins/events-poll"
)

func TestConfig(t *testing.T) {
	for _, c := range []struct {
		raw map[string]any
		ok  bool
	}{{nil, true}, {map[string]any{"every": "0s"}, false}, {map[string]any{"retain": "29s"}, false}, {map[string]any{"every": "1s", "retain": "30s"}, true}} {
		if _, err := eventspoll.Plugin.Decode(c.raw); (err == nil) != c.ok {
			t.Errorf("config %v = %v, want it accepted: %t", c.raw, err, c.ok)
		}
	}
}

// emitter mounts a plugin that subscribes to topic, when it has one, and returns its emit.
func emitter(t *testing.T, env conformance.Env, name, topic string, h events.Handler) (scope string, emit func(tenant, topic, payload string)) {
	t.Helper()
	var view events.Events
	var db sql.DB
	_, scope = env.Caller(t, kernel.Define(kernel.Plugin{ID: "conformance/" + name, Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(sql.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			view, db = events.Key.Of(c), sql.Key.Of(c)
			if topic == "" {
				return nil
			}
			return view.Subscribe(c, topic, h)
		}}))
	return scope, func(tenant, topic, payload string) {
		t.Helper()
		if err := db.InTx(tenantsfake.As(t.Context(), tenant), func(tx sql.Tx) error {
			return view.EmitTx(tx, events.Event{Topic: topic, Payload: []byte(payload)})
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// receive waits for want on got and passes over the repeats of earlier events.
func receive(t *testing.T, got <-chan string, want string) {
	t.Helper()
	for end := time.After(30 * time.Second); ; {
		select {
		case s := <-got:
			if s == want {
				return
			}
		case <-end:
			t.Fatalf("no delivery of %q", want)
		}
	}
}

// What the suite cannot see of the relay: a handler that does not return holds up no other
// subscription, and a purge that another process ran, which knows no subscriber of this one,
// ends no live subscription (ADR-064 decision 12).
func TestRelayOnDSN(t *testing.T) {
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	env, drv, _ := mount(t)
	got, stuck := make(chan string, 64), make(chan string, 64)
	_, emit := emitter(t, env, "stuck", "work", func(ctx context.Context, e events.Event) error {
		stuck <- string(e.Payload)
		<-ctx.Done()
		return ctx.Err()
	})
	scope, _ := emitter(t, env, "live", "work", func(ctx context.Context, e events.Event) error {
		h, _ := tenants.FromContext(ctx)
		got <- h.Tenant() + " " + string(e.Payload)
		return nil
	})
	emit("tenant-a", "work", "1")
	receive(t, stuck, "1")
	for _, tenant := range []string{"tenant-a", "tenant-b", "tenant-c"} {
		emit(tenant, "work", "2")
		receive(t, got, tenant+" 2")
		if err := drv.InTx(tenantsfake.As(t.Context(), tenant), func(tx sql.Tx) error {
			_, err := drv.Pgx(tx).Exec(t.Context(), "SELECT events_outbox.purge($1, '{}')", scope)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if again := len(stuck); again > 2 { // one for each tenant beside the first
		t.Errorf("the handler that does not return was called %d times more", again)
	}
}

// A database that does not answer holds no subscriber past its unload, neither while the
// relay registers it nor while a worker acknowledges what it took (ADR-064 decision 8).
func TestSubscriberLeavesInAnOutageOnDSN(t *testing.T) {
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	env, _, dsn := mount(t)
	admin, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	_, emit := emitter(t, env, "emitter", "", nil)
	for _, table := range []string{"subscriber", "ack"} {
		got := make(chan string, 64)
		f, _ := env.Caller(t, kernel.Define(kernel.Plugin{ID: "conformance/" + table, Inject: []kernel.Dep{kernel.Need(events.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return events.Key.Of(c).Subscribe(c, "work", func(_ context.Context, e events.Event) error { got <- string(e.Payload); return nil })
			}}))
		emit("tenant-a", "work", "first")
		receive(t, got, "first")
		if _, err := admin.Exec(t.Context(), "BEGIN; LOCK TABLE events_outbox."+table+" IN SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		if table == "ack" {
			go emit("tenant-a", "work", "second") // which writes no acknowledgement
		}
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			var waits bool
			if err := admin.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND relation = 'events_outbox."+table+"'::regclass)").Scan(&waits); err != nil {
				t.Fatal(err)
			}
			if waits {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("nothing waits for the lock on %s", table)
			}
		}
		begun := time.Now()
		if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
			t.Errorf("the unload beside a lock on %s: %v", table, err)
		}
		if took := time.Since(begun); took > 5*time.Second {
			t.Errorf("the subscriber left after %s beside a lock on %s", took, table)
		}
		if _, err := admin.Exec(t.Context(), "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
	}
}
