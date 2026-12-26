// SPDX-License-Identifier: Apache-2.0

package credentiallease_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The guard half of the suite runs on the row, over its schema on PostgreSQL, with the fakes of the
// other definitions around it.
func TestConformance(t *testing.T) { conformance.Run(t, MountCredentials) }

// MountCredentials is the mount that step 5 of plugin check looks up by its name.
func MountCredentials(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t)
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, Changes: s.changes, Said: s.said, Sweep: func(t *testing.T, _ string) {
		t.Helper()
		s.clock.skip(10 * time.Minute)
		s.runDue()
	}}), s.root
}

// ticks is the clock of the site, which a test moves ahead of the real one.
type ticks struct {
	clock.Clock
	skew atomic.Int64
}

func (c *ticks) Now() time.Time { return time.Now().Add(time.Duration(c.skew.Load())) }

func (c *ticks) skip(d time.Duration) { c.skew.Add(int64(d)) }

// log keeps what the root logs.
type log struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *log) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *log) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// site is the row over its schema, with fakes around it.
type site struct {
	*testing.T
	root    *kernel.Root
	fiber   *kernel.Fiber
	reader  *kernel.Fiber
	driver  driver.Driver // of the role of the row
	clock   *ticks
	tenants *tenantsfake.Fake
	changes *changesfake.Fake
	jobs    *jobsfake.Fake
	log     log
	chain   audit.Audit
	ledger  changes.Changes
	leases  credentials.Leases
}

// oneModule is a module table in which every caller is the row, whatever process it stands for.
type oneModule struct {
	launch.ModuleTable
	info launch.ModuleInfo
}

func (m oneModule) Lookup(kernel.Entry, string) (launch.ModuleInfo, bool) { return m.info, true }

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, clock: &ticks{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(&s.log, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	db := sqlfake.For(t, credentiallease.Plugin)
	comp, compPlugin := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	var dir, ledger, queue kernel.Plugin
	s.tenants, dir = tenantsfake.New()
	s.changes, ledger = changesfake.New()
	s.jobs, queue = jobsfake.NewWith(s.clock.Now)
	durable, err := plugin.DurableModule(credentiallease.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	s.jobs.Modules(oneModule{info: launch.ModuleInfo{ID: credentiallease.ID, Scope: credentiallease.ID, Durable: durable}})
	_, chain := auditfake.New()
	_, store := secretsfake.New()
	kerneltest.Mount(s.root, db.Plugin, compPlugin, dir, ledger, queue, chain, store, kernel.Define(kernel.Plugin{ID: "test/site", Provides: []kernel.AnyKey{clock.Key},
		Inject: []kernel.Dep{kernel.Need(driver.DriverKey), kernel.Need(audit.Key)}, Apply: func(c *kernel.Context, _ any) error {
			s.driver, s.chain = driver.DriverKey.Of(c), audit.Key.Of(c)
			return clock.Key.Provide(c, clock.Clock(s.clock))
		}}))
	s.boot()
	return s
}

// boot mounts the row as a process does that has just begun, with nothing in its memory.
func (s *site) boot() {
	s.Helper()
	if s.reader != nil {
		// Dispose does not wait until the keys are free.
		if err := errors.Join(s.reader.Dispose(s.Context()), s.fiber.Dispose(s.Context()), s.fiber.Await(s.Context())); err != nil {
			s.Fatal(err)
		}
	}
	s.fiber = s.root.Plugin(credentiallease.Plugin, map[string]any{"guard": map[string]any{"deadline": "5s", "rest": "50ms"}})
	s.reader = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(credentials.Key), kernel.Need(changes.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.leases, s.ledger = credentials.Key.Of(c), changes.Key.Of(c)
			return nil
		}}), nil)
	if err := errors.Join(s.fiber.Await(s.Context()), s.reader.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) runDue() {
	s.Helper()
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) records(tenant string) (out []audit.Record) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		out = append(out, e.Record)
	}
	return out
}

// rows is all that the table of the row holds for the tenant, as one text.
func (s *site) rows(tenant string) (out string) {
	s.Helper()
	ctx := s.as(tenant)
	if err := s.driver.InTx(ctx, func(tx sql.Tx) error {
		return s.driver.Pgx(tx).QueryRow(ctx, "SELECT coalesce(string_agg(l::text, ' ' ORDER BY token), '') FROM lease l").Scan(&out)
	}); err != nil {
		s.Fatal(err)
	}
	return out
}

// said is all that the row wrote to anything that outlives the call: the log, the chain, its table
// and its jobs.
func (s *site) said() string {
	s.Helper()
	parts := []string{s.log.String()}
	for _, tenant := range []string{"acme", "globex", "default"} {
		raw, err := json.Marshal(s.records(tenant))
		if err != nil {
			s.Fatal(err)
		}
		parts = append(parts, string(raw), s.rows(tenant))
	}
	for _, j := range s.jobs.Held() {
		parts = append(parts, fmt.Sprintf("%s %s", j.Job.Payload, j.Job.Unique))
	}
	return strings.Join(parts, "\n")
}
