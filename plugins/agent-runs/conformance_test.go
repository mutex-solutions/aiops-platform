// SPDX-License-Identifier: Apache-2.0

package agentruns_test

import (
	"context"
	"errors"
	"maps"
	"sync/atomic"
	"testing"
	"time"

	agentruns "github.com/mutex-solutions/aiops-platform/plugins/agent-runs"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

const defaultHarness = "harness-native"

// site is one process with the row over the fakes of what it needs, and a database.
type site struct {
	*testing.T
	*conformance.World
	fiber  *kernel.Fiber
	db     *sqlfake.Bundle
	clk    *clockfake.Clock
	jobs   *jobsfake.Fake
	leases *limiterfake.Fake
	meters *metricsfake.Fake
	role   string
	paused atomic.Bool
	reg    harnesses.Registry
	driver driver.Driver
}

// launcher stands for the launcher: the role of the process and its kill switches.
type launcher struct {
	launch.Cmdline
	s *site
}

func (l launcher) Flag(name string) (string, bool) { return l.s.role, name == "role" }
func (l launcher) On(name string) bool             { return name == launch.AgentsPaused && l.s.paused.Load() }

// newSite mounts the row with cfg in a process of the role, beside a peer on the same database, or
// none.
func newSite(t *testing.T, role string, cfg map[string]any, peer *site, opts ...kerneltest.Option) *site {
	t.Helper()
	root := kerneltest.New(t, opts...)
	s := &site{T: t, World: conformance.Around(t, root), role: role}
	var clk, queue, leases, meters kernel.Plugin
	s.clk, clk = clockfake.New()
	s.meters, meters = metricsfake.New()
	if peer == nil {
		s.db = sqlfake.For(t, agentruns.Plugin)
		s.jobs, queue = jobsfake.NewWith(s.clk.Now)
		s.leases, leases = limiterfake.New()
	} else {
		s.db, s.jobs, queue = peer.db, peer.jobs, peer.jobs.Provider("aiops/jobs-fake")
		s.leases, leases = peer.leases.Peer()
	}
	kerneltest.Mount(root, clk, queue, leases, meters, s.db.Plugin, kernel.Define(kernel.Plugin{ID: "test/launcher", Provides: []kernel.AnyKey{launch.KillSwitchesKey, launch.CmdlineKey},
		Apply: func(c *kernel.Context, _ any) error {
			if err := launch.CmdlineKey.Provide(c, launch.Cmdline(launcher{s: s})); err != nil {
				return err
			}
			return launch.KillSwitchesKey.Provide(c, launch.KillSwitches(launcher{s: s}))
		}}))
	merged := map[string]any{"cold": "200ms", "guard": map[string]any{"rest": "50ms"}}
	maps.Copy(merged, cfg)
	s.fiber = root.Context().Intercept(composition.Key, composition.RowInfo{ID: "agent-runs"}).Plugin(agentruns.Plugin, merged)
	if err := errors.Join(s.fiber.Await(t.Context()), root.Settle(t.Context())); err != nil { // the child that binds its metrics too, or a count of a busy moment is lost
		t.Fatal(err)
	}
	if st, _ := s.fiber.State(t.Context()); st != kernel.Active {
		t.Fatalf("the row is %s", st)
	}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.reg, s.driver = harnesses.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	return s
}

// runs keeps the clock of the site with the real one.
func (s *site) runs() *site {
	ctx, done := s.Context(), make(chan struct{})
	go func() {
		defer close(done)
		for last := time.Now(); ctx.Err() == nil; time.Sleep(time.Millisecond) {
			now := time.Now()
			s.clk.Advance(now.Sub(last))
			last = now
		}
	}()
	s.Cleanup(func() { <-done })
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// held is the one column of query, as text, for the tenant.
func (s *site) held(tenant, query string, args ...any) (out []string) {
	s.Helper()
	if err := s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
		rows, err := s.driver.Pgx(tx).Query(s.Context(), query, args...)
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

func (s *site) dropped() (n int) {
	for _, x := range s.meters.Series() {
		if x.Name == "aiops_agent_run_step_dropped_total" {
			n += int(x.Value)
		}
	}
	return n
}

// The guard half of the suite runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountHarnesses) }

// MountHarnesses is the mount that step 5 of plugin check looks up by its name.
func MountHarnesses(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, "all", map[string]any{"tenantSelectable": []any{"of-tenant"}}, nil).runs()
	return conformance.Dispatcher(s.fiber, conformance.Site{World: s.World, Pause: s.paused.Store, Default: defaultHarness, Slots: 2, Dropped: s.dropped,
		Choose: func(tenant, agent, name string) {
			s.Tenants.Config("agent-runs", tenant, `{"harnessFor": {"`+agent+`": "`+name+`"}}`)
		}}), s.Root
}
