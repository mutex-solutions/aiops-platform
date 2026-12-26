// SPDX-License-Identifier: Apache-2.0

package remediation_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/conformance"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The guard half of the suite of executors runs on the row, whose job starts with the event of an
// approval as it does on a site. TestRemediationOnDSN of cmd/aiopsctl/smokeboot runs the full way
// beside the real rows.
func TestConformance(t *testing.T) { conformance.Run(t, MountExecutors) }

// MountExecutors is the mount that step 5 of plugin check looks up by its name.
func MountExecutors(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, nil)
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, Changes: s.changes, Leases: s.leases, Run: func(_ *testing.T, tenant, id string) {
		s.tells(tenant, id)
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

// ledger and chain are what the row writes through: a test may stand before either.
type ledger struct {
	changes.Changes
	s *site
}

func (l ledger) Report(ctx context.Context, t changes.ChangeToken, o changes.Outcome) error {
	if f, _ := l.s.report.Load().(func(func() error) error); f != nil {
		return f(func() error { return l.Changes.Report(ctx, t, o) })
	}
	return l.Changes.Report(ctx, t, o)
}

func (l ledger) Dispatch(ctx context.Context, id string, p changes.Plan) (changes.ChangeToken, error) {
	if l.s.shut.Load() {
		return "", errBroken
	}
	return l.Changes.Dispatch(ctx, id, p)
}

type chain struct {
	audit.Audit
	s *site
}

func (c chain) Append(ctx context.Context, r audit.Record) error {
	if c.s.mute.Load() {
		return errBroken
	}
	if held, _ := c.s.held.Load().(func()); held != nil {
		held()
	}
	return c.Audit.Append(ctx, r)
}

var errBroken = errors.New("the store does not answer")

// site is the row with fakes around it.
type site struct {
	*testing.T
	root    *kernel.Root
	fiber   *kernel.Fiber
	clock   *ticks
	tenants *tenantsfake.Fake
	changes *changesfake.Fake
	leases  *credentialsfake.Fake
	keys    *credentialsfake.Keys
	jobs    *jobsfake.Fake
	outbox  *eventsfake.Fake
	emit    events.Events
	chain   audit.Audit
	ledger  changes.Changes
	reg     executors.Registry
	mute    atomic.Bool  // the chain takes no record
	held    atomic.Value // a func() that each record waits for
	shut    atomic.Bool  // the ledger dispatches nothing
	report  atomic.Value // a func(func() error) error around each report
}

func newSite(t *testing.T, config map[string]any) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), clock: &ticks{}}
	comp, compPlugin := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	var dir, book, vault, queue, outbox kernel.Plugin
	s.tenants, dir = tenantsfake.New()
	s.changes, book = changesfake.New()
	s.leases, vault = credentialsfake.New()
	s.jobs, queue = jobsfake.NewWith(s.clock.Now)
	s.outbox, outbox = eventsfake.New()
	_, floor := approvalfake.New()
	_, record := auditfake.New()
	// The ledger and the chain are on a root of their own, behind those that a test stands before.
	behind := kerneltest.New(t)
	kerneltest.Mount(behind, book, record, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(changes.Key), kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.ledger, s.chain = changes.Key.Of(c), audit.Key.Of(c)
			return nil
		}}))
	kerneltest.Mount(s.root, compPlugin, dir, queue, outbox, floor, kernel.Define(kernel.Plugin{ID: "test/site", Provides: []kernel.AnyKey{changes.Key, audit.Key, clock.Key},
		Inject: []kernel.Dep{kernel.Need(events.Key)}, Apply: func(c *kernel.Context, _ any) error {
			s.emit = events.Key.Of(c)
			return errors.Join(changes.Key.Provide(c, changes.Changes(ledger{s.ledger, s})), audit.Key.Provide(c, audit.Audit(chain{s.chain, s})), clock.Key.Provide(c, clock.Clock(s.clock)))
		}}), vault)
	if config == nil {
		config = map[string]any{"guard": map[string]any{"deadline": "5s", "rest": "50ms"}}
	}
	s.fiber = s.root.Plugin(remediation.Plugin, config)
	if err := errors.Join(s.fiber.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
	return s
}

// tx is the transaction in which the ledger would write the event of an approval.
type tx struct {
	h     tenants.Handle
	after []func()
}

func (x *tx) AfterCommit(fn func())  { x.after = append(x.after, fn) }
func (*tx) OnRollback(func())        {}
func (x *tx) Tenant() tenants.Handle { return x.h }

var _ sql.Tx = (*tx)(nil)

// tells emits that the change is approved and has the outbox deliver it.
func (s *site) tells(tenant, id string) {
	s.Helper()
	h, _ := tenants.FromContext(s.as(tenant))
	payload, err := json.Marshal(changes.Event{ChangeID: id, State: changes.Approved})
	if err != nil {
		s.Fatal(err)
	}
	t := &tx{h: h}
	if err := s.emit.EmitTx(t, events.Event{Topic: changes.TopicApproved, Payload: payload}); err != nil {
		s.Fatal(err)
	}
	for _, fn := range t.after {
		fn()
	}
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		s.Error(err)
	}
}

func (s *site) runDue() {
	s.Helper()
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Error(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }
