// SPDX-License-Identifier: Apache-2.0

package tenantdirectory_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL, with the fakes of the other
// definitions around it. With no PostgreSQL it fails, naming the variable: a pass on anything
// else would attest a provider that never ran. TestTenantDirectorySuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of sql, audit, events and jobs.
func TestConformance(t *testing.T) { conformance.Run(t, MountTenants) }

// MountTenants is the mount that step 5 of plugin check looks up by its name.
func MountTenants(t *testing.T) conformance.Site {
	s := newSite(t, nil)
	s.made("acme", "globex", "initech")
	s.exec("initech", "UPDATE tenant SET status = 'suspended'")
	s.exec(tenants.Platform, "UPDATE tenant_index SET status = 'suspended' WHERE id = 'initech'")
	return conformance.Site{Root: s.root, Provider: s.row, Composition: s.comp, Break: func() { s.broken.Store(true) },
		Disable: func(row, tenant string) { // as the overlay of a tenant is written from S4b
			s.exec(tenant, "INSERT INTO profile_overlay (tenant_id, row_id, enabled) VALUES ($1, $2, false)", tenant, row)
		}}
}

// site is the row over its schema, with fakes around it.
type site struct {
	*testing.T
	root   *kernel.Root
	row    *kernel.Fiber
	comp   *compositionfake.Reader
	life   *lifecyclefake.Fake
	jobs   *jobsfake.Fake
	driver driver.Driver // of the role of the row
	broken atomic.Bool
	mute   atomic.Bool // the chain takes no record
	log    *logs

	dir    tenants.Tenants
	authz  tenants.Authz
	chain  audit.Audit
	limits jobs.Jobs
}

// logs is what the site logs, from the level of an operator on.
type logs struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *logs) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(b)
}

// lines are those that say what.
func (l *logs) lines(what string) (out []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.Lines(l.text.String()) {
		if strings.Contains(line, what) {
			out = append(out, line)
		}
	}
	return out
}

var errBroken = errors.New("the database does not answer")

// watched is the sql of the row, which stops when the test says so.
type watched struct {
	sql.DB
	s *site
}

func (w watched) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if w.s.broken.Load() {
		return errBroken
	}
	return w.DB.InTx(ctx, fn)
}

// watchedAudit is the chain of the row, which takes nothing when the test says so.
type watchedAudit struct {
	audit.Audit
	s *site
}

func (w watchedAudit) AppendTx(tx sql.Tx, r audit.Record) error {
	if w.s.mute.Load() {
		return errBroken
	}
	return w.Audit.AppendTx(tx, r)
}

func newSite(t *testing.T, config map[string]any) *site {
	t.Helper()
	db := sqlfake.For(t, tenantdirectory.Plugin)
	s := &site{T: t, log: &logs{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	var rows sql.DB
	kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			rows, s.driver = sql.Key.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	comp, compPlugin := compositionfake.New()
	life, lifePlugin := lifecyclefake.New()
	queue, jobsPlugin := jobsfake.New()
	_, auditPlugin := auditfake.New()
	_, eventsPlugin := eventsfake.New()
	_, mintPlugin := tenantsfake.NewFor(tenantdirectory.Plugin)
	s.comp, s.life, s.jobs = comp, life, queue
	var chain audit.Audit
	kerneltest.Mount(kerneltest.New(t), auditPlugin, kernel.Define(kernel.Plugin{ID: "conformance/chain", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { chain = audit.Key.Of(c); return nil }}))
	kerneltest.Mount(s.root, compPlugin, lifePlugin, jobsPlugin, eventsPlugin, mintPlugin, kernel.Define(kernel.Plugin{ID: "conformance/site",
		Provides: []kernel.AnyKey{sql.Key, audit.Key}, Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(sql.Key.Provide(c, watched{rows, s}), audit.Key.Provide(c, watchedAudit{chain, s}))
		}}))
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/reader",
		Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(audit.Key), kernel.Need(jobs.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.dir, s.authz, s.chain, s.limits = tenants.Key.Of(c), tenants.AuthzKey.Of(c), audit.Key.Of(c), jobs.Key.Of(c)
			return nil
		}}), nil)
	s.mount(config)
	return s
}

// mount mounts the row with config. The consumer of what it provides follows each such row.
func (s *site) mount(config map[string]any) {
	s.Helper()
	if s.row != nil { // the one before is disposed of, which does not wait until its keys are free
		if err := s.row.Await(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
	s.row = s.root.Plugin(tenantdirectory.Plugin, config)
	if err := errors.Join(s.row.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
	if s.dir == nil {
		s.Fatal("the consumer of the row is not ACTIVE")
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) made(ids ...string) {
	s.Helper()
	for _, id := range ids {
		if err := s.life.Make(s.as(id)); err != nil {
			s.Fatalf("make %s: %v", id, err)
		}
	}
}

// exec runs statement under the role of the row and the tenant.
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
