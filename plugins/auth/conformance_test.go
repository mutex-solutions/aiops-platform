// SPDX-License-Identifier: Apache-2.0

package auth_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite runs on the row itself, over its schema on PostgreSQL, with the fakes of the other
// definitions around it. TestAuthOnDSN of cmd/aiopsctl/smokeboot runs the same suite beside the
// real rows of sql, kek, audit, events and tenants.
func TestConformance(t *testing.T) { conformance.Run(t, MountTokens) }

// MountTokens is the mount that step 5 of plugin check looks up by its name.
func MountTokens(t *testing.T, role string) *conformance.Site {
	s := newSite(t, role)
	return &conformance.Site{Root: s.root, Provider: s.row, Advance: s.advance, Raised: s.raised,
		Suspend: func(tenant string) { s.tenants.Put(tenants.Record{ID: tenant, Status: "suspended"}, tenants.Limits{}) }}
}

// site is the row over its schema, with fakes around it.
type site struct {
	*testing.T
	root    *kernel.Root
	row     *kernel.Fiber
	worker  bool
	clock   *clockfake.Clock
	tenants *tenantsfake.Fake
	events  *eventsfake.Fake
	heard   map[string][]string // by topic

	v      tokens.Tokens
	chain  audit.Audit
	driver driver.Driver // of the role of the row
	broken atomic.Bool   // the database refuses
	silent atomic.Bool   // the database does not answer at all
}

var errBroken = errors.New("the database does not answer")

func (s *site) away(ctx context.Context) error {
	if s.silent.Load() {
		<-ctx.Done()
		return ctx.Err()
	}
	if s.broken.Load() {
		return errBroken
	}
	return nil
}

type watched struct {
	sql.DB
	s *site
}

func (w watched) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if err := w.s.away(ctx); err != nil {
		return err
	}
	return w.DB.InTx(ctx, fn)
}

type watchedCell struct {
	sql.Platform
	s *site
}

func (w watchedCell) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if err := w.s.away(ctx); err != nil {
		return err
	}
	return w.Platform.InTx(ctx, fn)
}

func newSite(t *testing.T, role string) *site {
	t.Helper()
	_, keks := kekfake.New()
	return newSiteOn(t, role, sqlfake.For(t, auth.Plugin), keks)
}

// newSiteOn is newSite on a database and a kek that another site may have too, as a process beside it.
func newSiteOn(t *testing.T, role string, db *sqlfake.Bundle, keks kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), heard: map[string][]string{}, worker: role == "worker"}
	launcher, launchPlugin := launchfake.New()
	launcher.Flags = map[string]string{"role": role}
	var clockPlugin, tenantsPlugin, eventsPlugin kernel.Plugin
	s.clock, clockPlugin = clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	s.tenants, tenantsPlugin = tenantsfake.New()
	s.events, eventsPlugin = eventsfake.New()
	_, auditPlugin := auditfake.New()
	var rows sql.DB
	var cell sql.Platform
	kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "conformance/take", Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(sql.PlatformKey), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			rows, cell, s.driver = sql.Key.Of(c), sql.PlatformKey.Of(c), driver.DriverKey.Of(c)
			return nil
		}}))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "conformance/site", Provides: []kernel.AnyKey{sql.Key, sql.PlatformKey},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(sql.Key.Provide(c, watched{rows, s}), sql.PlatformKey.Provide(c, watchedCell{cell, s}))
		}}), launchPlugin, clockPlugin, tenantsPlugin, eventsPlugin, auditPlugin, keks,
		kernel.Define(kernel.Plugin{ID: "aiops-test/hears", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(audit.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.chain = audit.Key.Of(c)
				for _, topic := range []string{tokens.DenylistTopic, tokens.ExpiringTopic, tokens.OverBudgetTopic} {
					if err := events.Key.Of(c).Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
						h, _ := tenants.FromContext(ctx)
						s.heard[topic] = append(s.heard[topic], h.Tenant()+" "+string(e.Payload))
						return nil
					}); err != nil {
						return err
					}
				}
				return nil
			}}))
	s.row = s.root.Plugin(auth.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.v = tokens.Key.Of(c); return nil }}))
	s.rest()
	return s
}

// rest waits until the row has seen to what ends and waits for the next hour, which it does on
// the worker role.
func (s *site) rest() {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); s.worker && s.clock.Pending() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.Fatal("the row does not come to rest in 20 s")
		}
	}
}

func (s *site) advance(d time.Duration) {
	s.Helper()
	s.clock.Advance(d)
	s.rest()
}

func (s *site) raised(topic string) []string {
	s.Helper()
	if _, err := s.events.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
	return s.heard[topic]
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }
