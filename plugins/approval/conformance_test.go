// SPDX-License-Identifier: Apache-2.0

package approval_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/approval"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL, with the fakes of the other
// definitions around it. With no PostgreSQL it fails, naming the variable. TestApprovalSuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of sql, audit, events and jobs.
func TestConformance(t *testing.T) { conformance.Run(t, MountApproval) }

// MountApproval is the mount that step 5 of plugin check looks up by its name.
func MountApproval(t *testing.T) conformance.Site {
	return newSite(t, conformance.Config(conformance.Table())).Site
}

// site is the row over its schema, with fakes around it.
type site struct {
	conformance.Site
	t       *testing.T
	driver  driver.Driver // of the role of the row
	jobs    *jobsfake.Fake
	outbox  *eventsfake.Fake
	metrics *metricsfake.Fake
	chain   audit.Audit
	broken  atomic.Value // the name of the key that refuses to write
	heard   map[string][]events.Event
}

var errBroken = errors.New("the store does not answer")

// watchedAudit and watchedEvents are what the row writes through, until the test breaks one.
type watchedAudit struct {
	audit.Audit
	s *site
}

func (w watchedAudit) AppendTx(tx sql.Tx, r audit.Record) error {
	if w.s.broken.Load() == audit.Key.Name() {
		return errBroken
	}
	return w.Audit.AppendTx(tx, r)
}

type watchedEvents struct {
	events.Events
	s *site
}

func (w watchedEvents) EmitTx(tx sql.Tx, e events.Event) error {
	if w.s.broken.Load() == events.Key.Name() {
		return errBroken
	}
	return w.Events.EmitTx(tx, e)
}

// ticks is a clock that goes on: the order of the tickets is that of their times.
type ticks struct{ clock.Clock }

func (ticks) Now() time.Time { return time.Now() }

// newSite mounts the row with config. authz is a provider of that key in place of the fake.
func newSite(t *testing.T, config map[string]any, authz ...kernel.Plugin) *site {
	t.Helper()
	db := sqlfake.For(t, approval.Plugin)
	s := &site{t: t, heard: map[string][]events.Event{}}
	s.broken.Store("")
	take := func(root *kernel.Root, needs []kernel.Dep, apply func(*kernel.Context) error) {
		kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: needs, Apply: func(c *kernel.Context, _ any) error { return apply(c) }}))
	}
	beside := kerneltest.New(t)
	kerneltest.Mount(beside, db.Plugin)
	take(beside, []kernel.Dep{kernel.Need(driver.DriverKey)}, func(c *kernel.Context) error { s.driver = driver.DriverKey.Of(c); return nil })

	// The real writers are on a root of their own, behind those that the test breaks.
	behind := kerneltest.New(t)
	_, auditPlugin := auditfake.New()
	outbox, eventsPlugin := eventsfake.New()
	kerneltest.Mount(behind, auditPlugin, eventsPlugin)
	var emit events.Events
	take(behind, []kernel.Dep{kernel.Need(audit.Key), kernel.Need(events.Key)}, func(c *kernel.Context) error {
		s.chain, emit = audit.Key.Of(c), events.Key.Of(c)
		hear := func(ctx context.Context, e events.Event) error {
			s.heard[tenantOf(ctx)] = append(s.heard[tenantOf(ctx)], e)
			return nil
		}
		return errors.Join(emit.Subscribe(c, def.TopicRequested, hear), emit.Subscribe(c, def.TopicDecided, hear))
	})
	s.outbox = outbox

	root := kerneltest.New(t)
	dir, tenantsPlugin := tenantsfake.New()
	if len(authz) > 0 {
		dir, tenantsPlugin = tenantsfake.NewFor(authz[0])
	}
	comp, compPlugin := compositionfake.New()
	queue, jobsPlugin := jobsfake.New()
	series, metricsPlugin := metricsfake.New()
	_, identitiesPlugin := identitiesfake.New()
	s.jobs, s.metrics = queue, series
	kerneltest.Mount(root, append(authz, db.Plugin, tenantsPlugin, compPlugin, jobsPlugin, metricsPlugin, identitiesPlugin, kernel.Define(kernel.Plugin{ID: "conformance/site",
		Provides: []kernel.AnyKey{audit.Key, events.Key, clock.Key}, Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(audit.Key.Provide(c, watchedAudit{s.chain, s}), events.Key.Provide(c, watchedEvents{emit, s}), clock.Key.Provide(c, ticks{}))
		}}))...)
	s.Site = conformance.Site{Root: root, Provider: root.Plugin(approval.Plugin, config), Config: config, Tenants: dir, Composition: comp,
		Store: func(t *testing.T, tenant string, table def.Table) { dir.Config("", tenant, conformance.Overlay(table)) },
		Lapse: func(t *testing.T, tenant, id string) {
			s.exec(tenant, "UPDATE approval_request SET expires_at = now() - interval '1 second' WHERE id = $1", id)
		},
		Sweep: func(t *testing.T, tenant string) {
			queue.Advance(2 * time.Hour)
			if n, err := queue.RunDue(t.Context()); n == 0 || err != nil {
				t.Fatalf("no sweep ran: %d, %v", n, err)
			}
		},
		Break: func(_ *testing.T, key string) { s.broken.Store(key) },
		Records: func(t *testing.T, tenant string) (out []audit.Record) {
			page, err := s.chain.Export(tenantsfake.As(t.Context(), tenant), 0, audit.MaxPage)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range page.Events {
				out = append(out, e.Record)
			}
			return out
		},
		Events: func(t *testing.T, tenant string) []events.Event {
			if _, err := outbox.RunDue(t.Context()); err != nil {
				t.Fatal(err)
			}
			slices.SortFunc(s.heard[tenant], func(a, b events.Event) int { return int(a.Seq - b.Seq) })
			return s.heard[tenant]
		}}
	if err := errors.Join(s.Provider.Await(t.Context()), root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	return s
}

// exec runs statement under the role of the row and the tenant.
func (s *site) exec(tenant, statement string, args ...any) {
	s.t.Helper()
	ctx := tenantsfake.As(s.t.Context(), tenant)
	if err := s.driver.InTx(ctx, func(tx sql.Tx) error {
		_, err := s.driver.Pgx(tx).Exec(ctx, statement, args...)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
}
