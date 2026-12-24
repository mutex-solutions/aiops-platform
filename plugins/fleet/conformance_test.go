// SPDX-License-Identifier: Apache-2.0

package fleet_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleetrow "github.com/mutex-solutions/aiops-platform/plugins/fleet"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/conformance"
	fleettemplatesfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL, with the fakes of the other
// definitions around it. With no PostgreSQL it fails, naming the variable: a pass on anything else
// would attest a provider that never ran. TestFleetOnDSN of cmd/aiopsctl/smokeboot runs the same
// suite beside the real rows of sql, audit, events and durable, and over fleet-composer.
func TestConformance(t *testing.T) { conformance.Run(t, MountFleet) }

// MountFleet is the mount that step 5 of plugin check looks up by its name.
func MountFleet(t *testing.T) conformance.Site {
	s := newSite(t)
	return conformance.Site{Root: s.root, Provider: s.row, Advance: s.clock.Advance, Outage: s.broken.Store, Templates: s.templates, Events: s.said}
}

// site is the row over its schema, with fakes around it.
type site struct {
	*testing.T
	root      *kernel.Root
	row       *kernel.Fiber
	clock     *clockfake.Clock
	outbox    *eventsfake.Fake
	metrics   *metricsfake.Fake
	driver    driver.Driver // of the role of the row
	templates func(names ...string)
	broken    atomic.Bool

	fleet fleet.Fleet
	chain audit.Audit

	api    *httpfake.Fake // what the management API is served by and calls
	tokens *tokensfake.Fake

	mu     sync.Mutex
	events map[string][]numbered // delivered, by tenant
	ran    []string              // the operations of the row, in order
	slow   string                // the operation that takes a while from its answer on
}

type numbered struct {
	seq int64
	conformance.Event
}

var errBroken = errors.New("kernel-db: the database does not answer")

// watched is the sql of the row. It stops when the test says so and tells what runs.
type watched struct {
	sql.DB
	s *site
}

func (w watched) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if w.s.broken.Load() {
		return errBroken
	}
	return w.DB.InTx(ctx, func(tx sql.Tx) error { return fn(watchedTx{tx, w.s}) })
}

type watchedTx struct {
	sql.Tx
	s *site
}

func (w watchedTx) ExecOperation(ctx context.Context, d sql.Descriptor, in any) (any, error) {
	w.s.mu.Lock()
	w.s.ran = append(w.s.ran, d.Name)
	slow := w.s.slow == d.Name
	w.s.mu.Unlock()
	out, err := w.Tx.(sql.Executor).ExecOperation(ctx, d, in)
	if slow {
		time.Sleep(50 * time.Millisecond)
	}
	return out, err
}

// newSite mounts the row with the templates of the suite, or beside the rows of more.
func newSite(t *testing.T, more ...kernel.Plugin) *site {
	t.Helper()
	db := sqlfake.For(t, fleetrow.Plugin)
	s := &site{T: t, root: kerneltest.New(t), events: map[string][]numbered{}}
	var rows sql.DB
	kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			rows, s.driver = sql.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	clock, clockPlugin := clockfake.New()
	outbox, eventsPlugin := eventsfake.New()
	meters, metricsPlugin := metricsfake.New()
	_, auditPlugin := auditfake.New()
	_, composerPlugin := fleettemplatesfake.New()
	s.clock, s.outbox, s.metrics = clock, outbox, meters
	var apiPlugin, tokensPlugin kernel.Plugin
	s.api, apiPlugin = httpfake.New()
	s.tokens, tokensPlugin = tokensfake.New()
	kerneltest.Mount(s.root, apiPlugin, tokensPlugin, clockPlugin, eventsPlugin, metricsPlugin, auditPlugin, composerPlugin, kernel.Define(kernel.Plugin{ID: "conformance/site",
		Provides: []kernel.AnyKey{sql.Key}, Apply: func(c *kernel.Context, _ any) error { return sql.Key.Provide(c, watched{rows, s}) }}))
	if len(more) > 0 {
		kerneltest.Mount(s.root, more...)
	} else {
		s.templates = conformance.Templates(t, s.root)
	}
	topics := []string{fleet.Enrolled, fleet.ReEnrolled, fleet.Revoked, fleet.Removed, fleet.Applied, fleet.Failed, fleet.Withheld, fleet.Reduced, fleet.Lapsed, fleet.Recovered, fleet.Deaf, fleet.RevisionMade}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/subscriber", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.chain = audit.Key.Of(c)
			var errs []error
			for _, topic := range topics {
				errs = append(errs, events.Key.Of(c).Subscribe(c, topic, s.take))
			}
			return errors.Join(errs...)
		}}))
	s.row = s.root.Plugin(fleetrow.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.fleet = fleet.Key.Of(c); return nil }}), nil)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// take keeps an event. The fake delivers them topic by topic.
func (s *site) take(ctx context.Context, e events.Event) error {
	h, _ := tenants.FromContext(ctx)
	got := conformance.Event{Topic: e.Topic}
	if err := json.Unmarshal(e.Payload, &got.Notice); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events[h.Tenant()] = append(s.events[h.Tenant()], numbered{e.Seq, got})
	return nil
}

// said returns the events of the tenant so far, in the order of their commits.
func (s *site) said(tenant string) (out []conformance.Event) {
	s.Helper()
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slices.SortFunc(s.events[tenant], func(a, b numbered) int { return cmp.Compare(a.seq, b.seq) })
	for _, e := range s.events[tenant] {
		out = append(out, e.Event)
	}
	return out
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// exec runs a statement under the role of the row and the tenant.
func (s *site) exec(tenant, statement string, args ...any) {
	s.Helper()
	if err := s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
		_, err := s.driver.Pgx(tx).Exec(s.Context(), statement, args...)
		return err
	}); err != nil {
		s.Fatal(err)
	}
}

// held is the one column of query, as text, under the role of the row and the tenant.
func (s *site) held(tenant, query string) (out []string) {
	s.Helper()
	if err := s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
		rows, err := s.driver.Pgx(tx).Query(s.Context(), query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	}); err != nil {
		s.Fatal(err)
	}
	return out
}
