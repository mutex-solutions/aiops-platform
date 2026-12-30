// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	manager "github.com/mutex-solutions/aiops-platform/plugins/plugin-manager"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	operationsfake "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/fake"
	pluginindexfake "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/fake"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	plugininventoryfake "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The suite runs on the row itself, over the fakes of what it needs. test/dist runs the row on the
// library, the reload queue and PostgreSQL.
func TestConformance(t *testing.T) { conformance.Run(t, MountPluginmanager) }

// MountPluginmanager is the mount that step 5 of plugin check looks up by its name.
func MountPluginmanager(t *testing.T) conformance.Site {
	s := newActSite(t, nil)
	return conformance.Site{Root: s.root, Provider: s.active(), Queue: s.queue, Spec: s.spec, ID: artifact, Digest: s.digest, Records: s.chain.records, Silent: s.lib.silence,
		Dropping: func(fn func()) { s.dropping = fn }, Approve: func(*testing.T, string, identities.Caller) { s.approve() },
		PutSecret: func() { s.vault.Seed("default", ordinaryPlugin, conformance.Scope, conformance.WantedSecret, nil) }}
}

type siteLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *siteLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *siteLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// chain is the audit chain of the platform, and the transactions that write it.
type chain struct {
	audit.Audit
	sql.Platform
	mu     sync.Mutex
	rows   []audit.Record
	broken error
}

func (c *chain) PlatformTx(ctx context.Context, fn func(sql.Tx) error) error {
	if c.Platform != nil {
		return c.Platform.PlatformTx(ctx, fn)
	}
	return fn(nil)
}

func (c *chain) InTx(ctx context.Context, fn func(sql.Tx) error) error {
	if c.Platform == nil {
		return errors.New("the fixture has no act store")
	}
	return c.Platform.InTx(ctx, fn)
}

func (c *chain) AppendTx(tx sql.Tx, r audit.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken != nil {
		return c.broken
	}
	if err := r.Check(); err != nil {
		return err
	}
	if tx == nil {
		c.rows = append(c.rows, r)
	} else {
		tx.AfterCommit(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.rows = append(c.rows, r)
		})
	}
	return nil
}

func (c *chain) records() []audit.Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.rows)
}

func (c *chain) breaks(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.broken = err
}

func provides[T any](id string, k kernel.Key[T], v T) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Provides: []kernel.AnyKey{k}, Apply: func(c *kernel.Context, _ any) error { return k.Provide(c, v) }})
}

// artifact is the pack that the site trusts and has not installed.
const artifact = "acme/hours"

// site is the row with the fakes around it, on a home that composes the profile dev.
type site struct {
	testing.TB
	home   string
	root   *kernel.Root
	ops    *operationsfake.Fake
	lib    *library
	queue  *reloadfake.Reload
	chain  *chain
	dir    tenants.Tenants
	people *tenantsfake.Fake
	rows   *compositionfake.Reader
	stores *durablefake.Fake
	floor  *approvalfake.Fake
	dial   *dialerfake.Fake
	uses   *limiterfake.Fake
	vault  *secretsfake.Fake
	log    *siteLog
	dsn    string
	plugin kernel.Plugin
	row    *kernel.Fiber

	dropping     func() // what the stores call in the middle of a purge, nil for nothing
	spec, digest string
}

// library adds a silent registry and scripts the act contract that the SDK fake does not yet serve.
type library struct {
	operations.Operations
	asked            chan struct{} // closed by the one install that asks silent
	recordTrust      func(string)
	recordRegistries func([]operations.Registry)
	spec, digest     string
	mu               sync.Mutex
	installed        bool
	enabled          map[string]bool
	settings         map[string]map[string]json.RawMessage
	wholeConfigBy    *operations.SiteLayer
}

const silent = "oci://silent.test/x:1"

func (l *library) silence() (string, <-chan struct{}) { return silent, l.asked }

func (l *library) Inspect(ctx context.Context, q operations.SpecRequest) (operations.Inspected, error) {
	if l.recordTrust != nil {
		l.recordTrust(q.Trust)
	}
	if l.recordRegistries != nil {
		l.recordRegistries(q.Registries)
	}
	return l.Operations.Inspect(ctx, q)
}

func (l *library) Install(ctx context.Context, q operations.InstallRequest) (operations.Change, error) {
	if l.recordTrust != nil {
		l.recordTrust(q.Trust)
	}
	if q.Stage != nil {
		return l.installAct(ctx, q)
	}
	if q.Spec != silent {
		ch, err := l.Operations.Install(ctx, q)
		l.holds(err, true)
		return ch, err
	}
	close(l.asked)
	<-ctx.Done()
	return operations.Change{}, ctx.Err()
}

// issuerRow is a row that vouches for the people of the site.
var issuerRow = composition.Row{ID: "operators", Plugin: "aiops/identity-oidc", State: kernel.Active}

// newSite mounts everything but, of what the row runs without, what less names.
func newSite(t testing.TB, less ...string) *site {
	t.Helper()
	return newSiteWith(t, nil, less...)
}

// newSiteWith is newSite in a process with these flags too.
func newSiteWith(t testing.TB, flags map[string]string, less ...string) *site {
	t.Helper()
	return newSiteWithPlatform(t, flags, nil, less...)
}

func newSiteWithPlatform(t testing.TB, flags map[string]string, platform sql.Platform, less ...string) *site {
	t.Helper()
	return newSiteWithSettings(t, flags, nil, nil, platform, less...)
}

func newSiteWithSettings(t testing.TB, flags, env map[string]string, cfg any, platform sql.Platform, less ...string) *site {
	t.Helper()
	log := &siteLog{}
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(log, nil) }))
	s := &site{TB: t, home: filepath.Join(t.TempDir(), "home"), root: root, chain: &chain{Platform: platform}, log: log,
		lib: &library{asked: make(chan struct{}), enabled: map[string]bool{conformance.Row: true}}}
	l, lp := launchfake.New()
	l.Flags = map[string]string{"home": s.home, "profile": "dev"}
	l.Environment = env
	for name, v := range flags {
		l.Flags[name] = v
	}
	added := launch.Layer{Number: 1, Source: "bundle:" + conformance.Scope}
	identity := launch.Layer{Number: 1, Source: "bundle:" + identityPlugin}
	rows := launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{
		{ID: conformance.Row, Plugin: ordinaryPlugin, Origin: conformance.Scope, InsertedBy: added, Enabled: true},
		{ID: conformance.OffRow, Plugin: ordinaryPlugin, Origin: conformance.Scope, InsertedBy: added},
		{ID: conformance.IdentityRow, Plugin: identityPlugin, Origin: identityPlugin, InsertedBy: identity, Registers: []string{"identities"}},
		{ID: conformance.Manager, Plugin: manager.ID, Enabled: true}, {ID: "admin-api", Plugin: "aiops/admin-api", Enabled: true},
		{ID: issuerRow.ID, Plugin: issuerRow.Plugin, Enabled: true}}}}
	ops, op := operationsfake.NewWith(operationsfake.Config{Rendered: map[string]launch.Rendered{"dev": rows}, Site: s.lib.Site,
		Shipped: map[string][]byte{"profiles/dev/profile.yaml": []byte("bundles: [aiops-core]\n")}, Artifact: operations.Inspected{ID: artifact, Version: "0.1.0"}})
	queue, qp := reloadfake.New()
	comp, cp := compositionfake.New()
	_, xp := pluginindexfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{issuerRow}})
	stores, dp := durablefake.New()
	floor, ap := approvalfake.New()
	people, directory := tenantsfake.New()
	s.people = people
	people.Bind("default", "fake#person-1", tenants.Approver) // the vote of floor.Approve
	kerneltest.Mount(s.root, directory, kernel.Define(kernel.Plugin{ID: "aiops-test/admins", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.dir = tenants.Key.Of(c)
			return errors.Join(s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: conformance.Ann.Subject(), Role: tenants.PlatformAdmin}),
				s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: "fake#bob", Role: tenants.PlatformAdmin}))
		}}))
	dial, dialp := dialerfake.New()
	uses, up := limiterfake.New()
	inv, ip := plugininventoryfake.New()
	inv.Set(plugininventory.Row{ID: conformance.Row, State: kernel.Active}, plugininventory.Row{ID: conformance.Manager, State: kernel.Active})
	s.ops, s.queue, s.rows, s.stores, s.floor, s.dial, s.uses = ops, queue, comp, stores, floor, dial, uses
	vault, vp := secretsfake.New()
	s.vault = vault
	around := map[string]kernel.Plugin{"durable": dp, "approval": ap, "dialer": dialp, "limiter": up, "secrets": vp}
	for _, id := range less {
		delete(around, id)
	}
	apart := kerneltest.New(t)
	kerneltest.Mount(apart, op, kernel.Define(kernel.Plugin{ID: "aiops-test/take", Inject: []kernel.Dep{kernel.Need(operations.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.lib.Operations = operations.Key.Of(c); return nil }}))
	op = provides("aiops-test/library", operations.Key, operations.Operations(s.lib))
	if slices.Contains(less, "operations") {
		op = provides("aiops-test/nothing", kernel.NewKey[int]("aiops-test/nothing", 0), 0)
	}
	kerneltest.Mount(s.root, lp, op, qp, cp, xp, ip, provides("aiops-test/chain", audit.Key, audit.Audit(s.chain)), provides("aiops-test/platform", sql.PlatformKey, sql.Platform(s.chain)))
	for _, p := range around {
		kerneltest.Mount(s.root, p)
	}
	if !slices.Contains(less, "operations") {
		s.publish(s.lib)
	}
	if !slices.Contains(less, "durable") {
		s.store(conformance.Scope)
	}
	s.plugin = manager.New()
	s.row = s.root.Plugin(s.plugin, cfg)
	return s
}

// store has scope hold a namespace of the kind kv, and no row.
func (s *site) store(scope string) {
	s.Helper()
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/kv", Inject: []kernel.Dep{kernel.Need(durable.Key)}, Provides: []kernel.AnyKey{kernel.NewKey[int]("kv", 0)},
		Apply: func(c *kernel.Context, _ any) error {
			return durable.Key.Of(c).Declare(c, durable.KindKV, func(ctx context.Context, op durable.Operation, _ string) error {
				if op == durable.OpPurge && s.dropping != nil {
					s.dropping()
				}
				return ctx.Err()
			})
		}}))
	s.must(s.stores.Compose(s.Context(), durablefake.Row{ID: "ledger", Plugin: scope, Kinds: []durable.Kind{durable.KindKV}}))
	s.must(s.stores.Compose(s.Context()))
}

// publish packs, signs and pushes the artifact, whose author the home trusts.
func (s *site) publish(o operations.Operations) {
	s.Helper()
	dir, c := s.TempDir(), operations.Caller{Env: func(string) (string, bool) { return "pw", true }}
	s.must(os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte("- insert: []\n"), 0o600))
	key, out := filepath.Join(dir, "author"), filepath.Join(dir, "layout")
	_, kerr := o.GenerateKey(s.Context(), operations.KeyRequest{Caller: c, Prefix: key})
	_, terr := o.AddTrust(s.Context(), operations.TrustRequest{Caller: c, Home: s.home, KeyFile: key + ".pub", IDs: []string{"acme/*"}})
	_, perr := o.Pack(s.Context(), operations.PackRequest{Caller: c, Dir: dir, Out: out})
	_, serr := o.Sign(s.Context(), operations.SignRequest{Caller: c, Out: out, Key: key + ".key"})
	p, uerr := o.Push(s.Context(), operations.PushRequest{Caller: c, Out: out, Registry: "registry.test/hours"})
	in, ierr := o.Inspect(s.Context(), operations.SpecRequest{Caller: c, Spec: p.Spec})
	s.must(errors.Join(kerr, terr, perr, serr, uerr, ierr))
	s.spec, s.digest = p.Spec, in.Digest
	s.lib.spec, s.lib.digest = s.spec, s.digest
}

func (s *site) must(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

// approve has as many people as it takes approve the ticket that is open.
func (s *site) approve() {
	s.Helper()
	all := s.floor.Tickets("default")
	if len(all) == 0 {
		s.Fatal("no purge asked for an approval")
	}
	s.must(s.floor.Approve("default", all[len(all)-1].ID))
}

func (s *site) active() *kernel.Fiber {
	s.Helper()
	s.must(s.row.Await(s.Context()))
	if st, err := s.row.State(s.Context()); err != nil || st != kernel.Active {
		s.Fatalf("the row is %v, %v", st, err)
	}
	return s.row
}
