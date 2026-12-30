// SPDX-License-Identifier: Apache-2.0

// Package conformance holds the manager to its permissions, audit, events and the life of an
// operation (ADR-067 decisions 2 to 8, 10 and 12; ADR-073 decisions 3 and 23). The suite of operations
// checks the files. Each case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The rows of the site of each case, the first two ACTIVE and the third switched off, and the scope for
// which its stores hold Stored.
const (
	Row         = "connector-x:logs"     // of a plugin that the site composes
	Manager     = "plugin-manager"       // the row of aiops/plugin-manager
	OffRow      = "connector-x:off"      // added to the site but not mounted
	IdentityRow = "connector-x:identity" // an added row that says who a person is
	Scope       = "acme/ledger"
)

// Stored is what a purge of Scope drops.
var Stored = wire.Namespace{Kind: "kv", Name: Scope}

// Site is a mounted provider with a directory on its root.
type Site struct {
	Root     *kernel.Root
	Provider *kernel.Fiber // ACTIVE
	// Queue is the reload queue of the process, on which a case scripts the end of an operation.
	Queue *reloadfake.Reload
	// Spec names the artifact ID at Digest, which the site trusts and has not installed.
	Spec, ID, Digest string
	// Silent names an artifact whose registry answers nothing. asked is closed once an install asks it.
	Silent func() (spec string, asked <-chan struct{})
	// Dropping has the stores call fn in the middle of the next purge, and end that purge with an error
	// where the context that they have of it is over then.
	Dropping func(fn func())
	// Records are the rows that the operations left on the audit chain, oldest first.
	Records func() []audit.Record
	// Approve has somebody approve the purge of the scope that who asked for.
	Approve func(t *testing.T, scope string, who identities.Caller)
	// PutSecret has the store hold a secret of the plugin of Row.
	PutSecret func()
}

// Mount mounts a provider on a root of its own.
type Mount func(t *testing.T) Site

// Ann is a platform administrator of each Site.
var Ann = identitiesfake.Caller("default", "ann", true)

// user is a consumer, and what it heard of plugin-manager/changed.
type user struct {
	*testing.T
	Site
	pluginmanager.Manager

	mu    sync.Mutex
	heard []pluginmanager.Change
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{T: t, Site: mount(t)}
	_, _, u.Manager = deftest.Consume(t, u.Root, pluginmanager.Key)
	f := u.Root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/changed", Hooks: []kernel.HookUse{pluginmanager.Changed.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		pluginmanager.Changed.On(c, kernel.DefaultStage, func(_ context.Context, ch pluginmanager.Change) (any, error) {
			u.mu.Lock()
			defer u.mu.Unlock()
			u.heard = append(u.heard, ch)
			return nil, nil
		})
		return nil
	}}), nil)
	deftest.Active(t, f)
	return u
}

// asks is the context of a request of Ann.
func (u *user) asks() context.Context {
	return identities.With(tenantsfake.As(u.Context(), "default"), Ann)
}

// recorded waits for n rows on the chain.
func (u *user) recorded(n int) {
	for end := time.Now().Add(10 * time.Second); len(u.Records()) < n && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
}

// left holds the last operation to its row on the chain and, where it completed, its event.
func (u *user) left(records int, operation, target, outcome string, completed bool) {
	u.Helper()
	all := u.Records()
	if len(all) != records {
		u.Fatalf("the chain has the rows %+v, want %d", all, records)
	}
	r := all[records-1]
	if r.Actor != Ann.Subject() || r.Action != operation || r.Object != target || r.Detail["outcome"] != outcome {
		u.Errorf("the row %+v; want %s of %s by %s that ended as %s", r, operation, target, Ann.Subject(), outcome)
	}
	u.told(operation, target, outcome, completed)
}

// told holds an operation to its event, one where it completed and else none.
func (u *user) told(operation, target, outcome string, completed bool) {
	u.Helper()
	changes := 0
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		u.mu.Lock()
		heard := slices.Clone(u.heard)
		u.mu.Unlock()
		if changes = len(slices.DeleteFunc(heard, func(c pluginmanager.Change) bool {
			return c.Operation != operation || c.Target != target || c.Outcome != outcome
		})); !completed || changes > 0 || time.Now().After(end) {
			break
		}
	}
	if completed != (changes == 1) {
		u.Errorf("%s of %s, which ended as %s, was announced %d times", operation, target, outcome, changes)
	}
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "pluginmanager", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "pluginmanager.O1 each operation has one row with who asked, and one event", func(t *testing.T) {
			u := use(t, mount)
			loss := []string{"kv"}
			ch, err := u.Install(u.asks(), pluginmanager.InstallRequest{Spec: u.Spec, AcceptLoss: loss}, nil)
			if err != nil || ch.Artifact.ID != u.ID || ch.Artifact.Digest != u.Digest || ch.Result == nil {
				t.Fatalf("Install = %+v, %v; want %s at %s", ch, err, u.ID, u.Digest)
			}
			u.left(1, pluginmanager.Install, u.ID, "passed", true)
			if r := u.Records()[0]; r.Detail["digest"] != u.Digest {
				t.Errorf("the row of the install holds %v, want the digest %s", r.Detail, u.Digest)
			}
			if ch, err := u.Disable(u.asks(), Row, nil, loss...); err != nil || ch.Result == nil {
				t.Errorf("Disable = %+v, %v", ch, err)
			}
			u.left(2, pluginmanager.Disable, Row, "passed", true)
			if ch, err := u.Remove(u.asks(), u.ID, nil, loss...); err != nil || ch.Artifact.Digest != u.Digest {
				t.Errorf("Remove = %+v, %v", ch, err)
			}
			u.left(3, pluginmanager.Remove, u.ID, "passed", true)
			for _, op := range u.Queue.Submissions() {
				if op.Actor != Ann.Subject() || !slices.Equal(op.AcceptLoss, loss) {
					t.Errorf("the submission %+v; want it of %s, who accepts the loss of %q", op, Ann.Subject(), loss)
				}
			}
		})
		rec.Run(t, "pluginmanager.O2 an operation of nobody is refused and does nothing", func(t *testing.T) {
			u := use(t, mount)
			for name, err := range u.all(tenantsfake.As(t.Context(), "default")) {
				if !errors.Is(err, pluginmanager.ErrCaller) {
					t.Errorf("%s: %v, want ErrCaller", name, err)
				}
			}
			if n := len(u.Queue.Submissions()); n != 0 || len(u.Records()) != 0 {
				t.Errorf("%d submissions and the rows %+v", n, u.Records())
			}
		})
		rec.Run(t, "pluginmanager.O3 what the rules refuse has a row and no event, and is not submitted", func(t *testing.T) {
			u := use(t, mount)
			if ch, err := u.Disable(u.asks(), Manager, nil); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "the plugin manager itself") || len(ch.Written) != 0 {
				t.Errorf("a disable of the manager = %+v, %v; want ErrRefused", ch, err)
			}
			u.left(1, pluginmanager.Disable, Manager, operations.SubmitRefused, false)
			if _, err := u.Remove(u.asks(), "acme/none", nil); !errors.Is(err, operations.ErrRefused) {
				t.Errorf("a removal of nothing: %v; want ErrRefused", err)
			}
			u.left(2, pluginmanager.Remove, "acme/none", operations.SubmitRefused, false)
			if n := len(u.Queue.Submissions()); n != 0 {
				t.Errorf("%d submissions", n)
			}
		})
		rec.Run(t, "pluginmanager.O4 an operation that fails says how, and is no change", func(t *testing.T) {
			u := use(t, mount)
			u.Queue.Next = &reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict}
			ch, err := u.Disable(u.asks(), Row, nil)
			if !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || ch.Result.Status != reload.RolledBack || len(ch.Written) != 0 {
				t.Errorf("Disable = %+v, %v; want rolled back", ch, err)
			}
			u.left(1, pluginmanager.Disable, Row, string(reload.RolledBack), false)
			u.Queue.Next, u.Queue.SubmitErr = nil, reload.ErrQueueFull
			if ch, err := u.Disable(u.asks(), Row, nil); !errors.Is(err, operations.ErrSubmission) || ch.Error == nil || !ch.Error.Has(wire.CauseQueueFull) {
				t.Errorf("Disable on a full queue = %+v, %v", ch, err)
			}
			u.left(2, pluginmanager.Disable, Row, operations.SubmitRefused, false)
		})
		rec.Run(t, "pluginmanager.O5 an operation ends with its caller until it has an id, is told then, and goes on", func(t *testing.T) {
			u := use(t, mount)
			spec, asked := u.Silent()
			early, gone := context.WithCancel(u.asks())
			go func() { <-asked; gone() }()
			_, err := u.Install(early, pluginmanager.InstallRequest{Spec: spec}, nil)
			if u.recorded(1); !errors.Is(err, context.Canceled) || len(u.Queue.Submissions()) != 0 || len(u.Records()) != 1 || u.Records()[0].Detail["outcome"] == "passed" {
				t.Fatalf("an install whose caller left before it had an id: %v, with the rows %+v; want it ended", err, u.Records())
			}
			u.Queue.Next = &reload.Result{Status: reload.Running, Stage: reload.StageApply}
			ctx, leave := context.WithCancel(u.asks())
			var told []pluginmanager.Result
			if _, err := u.Disable(ctx, Row, func(r pluginmanager.Result) { told = append(told, r); leave() }); !errors.Is(err, context.Canceled) {
				t.Errorf("the caller that left got %v", err)
			}
			if len(told) != 1 || told[0].Status != reload.Running {
				t.Fatalf("told %+v, want the running operation", told)
			}
			if n := len(u.Records()); n != 1 {
				t.Errorf("%d rows before the end", n-1)
			}
			time.AfterFunc(50*time.Millisecond, func() { u.Queue.Finish(told[0].ID, reload.Result{Status: reload.Passed, Generation: 9}) })
			if r, err := u.Operation(u.asks(), told[0].ID); err != nil || r.Status != reload.Passed || r.Generation != 9 {
				t.Errorf("Operation = %+v, %v; want its final result", r, err)
			}
			u.recorded(2)
			u.left(2, pluginmanager.Disable, Row, "passed", true)
			if _, err := u.Operation(u.asks(), 99); !errors.Is(err, reload.ErrUnknown) {
				t.Errorf("an operation that nobody asked for: %v; want ErrUnknown", err)
			}
		})
		rec.Run(t, "pluginmanager.O6 a purge waits for its approval, and has it once", func(t *testing.T) {
			u := use(t, mount)
			purge := func() (operations.Purged, error) {
				return u.Purge(u.asks(), pluginmanager.PurgeRequest{Scope: Scope})
			}
			if p, err := purge(); !errors.Is(err, pluginmanager.ErrApproval) || len(p.Namespaces) != 0 {
				t.Errorf("a purge that nobody approved = %+v, %v; want ErrApproval", p, err)
			}
			u.left(1, pluginmanager.Purge, Scope, "not-approved", false)
			u.Approve(t, Scope, Ann)
			const asked = 8 // at once, of which one has it
			var all sync.WaitGroup
			var done atomic.Int32
			for range asked {
				all.Go(func() {
					p, err := purge()
					switch {
					case err == nil && slices.Equal(p.Namespaces, []wire.Namespace{Stored}):
						done.Add(1)
					case !errors.Is(err, pluginmanager.ErrApproval):
						t.Errorf("one of %d approved purges at once = %+v, %v; want %+v, or ErrApproval", asked, p, err, Stored)
					}
				})
			}
			all.Wait()
			if n := done.Load(); n != 1 {
				t.Errorf("%d purges of %d had the one approval", n, asked)
			}
			outcomes := map[string]int{}
			for _, r := range u.Records()[1:] {
				outcomes[r.Detail["outcome"]]++
			}
			if outcomes["purged"] != 1 || outcomes["not-approved"] != asked-1 || len(outcomes) != 2 {
				t.Errorf("the chain says %v of %d purges", outcomes, asked)
			}
			u.told(pluginmanager.Purge, Scope, "purged", true)
			if p, err := purge(); !errors.Is(err, pluginmanager.ErrApproval) {
				t.Errorf("a second purge on one approval = %+v, %v; want ErrApproval", p, err)
			}
			if _, err := u.Purge(u.asks(), pluginmanager.PurgeRequest{}); !errors.Is(err, operations.ErrUsage) {
				t.Errorf("a purge of no scope: %v; want ErrUsage", err)
			}
		})
		rec.Run(t, "pluginmanager.O7 no request names a path", func(t *testing.T) {
			u := use(t, mount)
			for _, spec := range []string{"/etc", "../x", "", "file:///etc", "relative"} {
				if in, err := u.Inspect(u.asks(), spec, ""); !errors.Is(err, operations.ErrUsage) || in.Digest != "" {
					t.Errorf("Inspect(%q) = %+v, %v; want ErrUsage", spec, in, err)
				}
				if ch, err := u.Install(u.asks(), pluginmanager.InstallRequest{Spec: spec}, nil); !errors.Is(err, operations.ErrUsage) || len(ch.Written) != 0 {
					t.Errorf("Install(%q) = %+v, %v; want ErrUsage", spec, ch, err)
				}
			}
			if in, err := u.Inspect(u.asks(), u.Spec, ""); err != nil || in.ID != u.ID || in.Digest != u.Digest {
				t.Errorf("Inspect(%q) = %+v, %v", u.Spec, in, err)
			}
			if ch, err := u.Install(u.asks(), pluginmanager.InstallRequest{Incoming: u.Digest}, nil); err != nil || ch.Artifact.ID != u.ID {
				t.Errorf("an install by the digest = %+v, %v", ch, err)
			}
		})
		rec.Run(t, "pluginmanager.O8 it lists the rows and says what is drained", func(t *testing.T) {
			u := use(t, mount)
			rows, err := u.List(u.asks())
			var ids []string
			for _, r := range rows {
				ids = append(ids, r.ID)
			}
			if err != nil || !slices.Contains(ids, Row) || !slices.Contains(ids, Manager) {
				t.Errorf("List = %q, %v", ids, err)
			}
			if d, err := u.Drained(u.asks()); err != nil || d == nil || len(d) != 0 {
				t.Errorf("Drained = %+v, %v; want none, as a list", d, err)
			}
			if fs, err := u.Search(u.asks(), ""); !errors.Is(err, operations.ErrNoIndex) || len(fs) != 0 {
				t.Errorf("Search = %+v, %v; want ErrNoIndex", fs, err)
			}
		})
		rec.Run(t, "pluginmanager.O9 a purge has no id, and goes on when its caller leaves", func(t *testing.T) {
			u := use(t, mount)
			ask := pluginmanager.PurgeRequest{Scope: Scope}
			if _, err := u.Purge(u.asks(), ask); !errors.Is(err, pluginmanager.ErrApproval) {
				t.Fatalf("a purge that nobody approved: %v; want ErrApproval", err)
			}
			u.Approve(t, Scope, Ann)
			ctx, leave := context.WithCancel(u.asks())
			gone := make(chan struct{})
			u.Dropping(func() {
				leave()
				select { // the caller is gone before the stores go on
				case <-gone:
				case <-time.After(10 * time.Second):
				}
			})
			_, err := u.Purge(ctx, ask)
			if close(gone); !errors.Is(err, context.Canceled) {
				t.Errorf("the caller that left got %v", err)
			}
			u.recorded(2)
			u.left(2, pluginmanager.Purge, Scope, "purged", true)
		})
		rec.Run(t, "pluginmanager.O10 calls other than Wants check platform.plugins before any work", func(t *testing.T) {
			u := use(t, mount)
			_, _, dir := deftest.Consume(t, u.Root, tenants.Key)
			ctx, who := tenantsfake.As(t.Context(), "default"), identitiesfake.Caller("default", "eve", true)
			if err := dir.PutBinding(ctx, tenants.Binding{Subject: who.Subject(), Role: tenants.TenantAdmin}); err != nil {
				t.Fatal(err)
			}
			for name, err := range u.all(identities.With(ctx, who)) {
				if name == "Wants" { // this tenant administrator holds secrets.write
					continue
				}
				if !errors.Is(err, tenants.ErrDenied) {
					t.Errorf("%s by a tenant administrator: %v, want ErrDenied", name, err)
				}
			}
			if len(u.Queue.Submissions()) != 0 || len(u.Records()) != 0 {
				t.Error("a refused call submitted or wrote a record")
			}
			if _, err := u.Disable(identities.With(ctx, identitiesfake.SiteOperator()), Row, nil); err != nil {
				t.Errorf("Disable by the site operator: %v", err)
			}
		})
		rec.Run(t, "pluginmanager.O11 Site reports additions and only their mounted rows", func(t *testing.T) {
			u := use(t, mount)
			s, err := u.Manager.Site(u.asks())
			i := slices.IndexFunc(s.Added, func(a operations.Added) bool { return a.ID == Scope })
			if err != nil || i < 0 || len(s.Added[i].Rows) != 2 ||
				!slices.ContainsFunc(s.Added[i].Rows, func(r operations.AddedRow) bool { return r.ID == OffRow && !r.Enabled }) ||
				len(s.Mounted) != 1 || s.Mounted[0].ID != Row || s.Mounted[0].State != kernel.Active {
				t.Errorf("Site = %+v, %v; want addition %s with only %s mounted", s, err, Scope, Row)
			}
		})
		rec.Run(t, "pluginmanager.O12 review and one act outlive the caller", func(t *testing.T) { use(t, mount).progress() })
		rec.Run(t, "pluginmanager.O13 refused acts have records and no changes", func(t *testing.T) { use(t, mount).refusals() })
		rec.Run(t, "pluginmanager.O14 an act can be undone once", func(t *testing.T) { use(t, mount).undo() })
		rec.Run(t, "pluginmanager.O15 acts page in newest-first order", func(t *testing.T) { use(t, mount).pages() })
		rec.Run(t, "pluginmanager.O16 settings and wants check their own permissions", func(t *testing.T) { use(t, mount).settingsPermissions() })
		rec.Run(t, "pluginmanager.O17 configure keeps names in its record and can be undone", func(t *testing.T) { use(t, mount).configure() })
		rec.Run(t, "pluginmanager.O18 configuring a plugin with a secret takes secrets.write", func(t *testing.T) { use(t, mount).secretConfigure() })
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "pluginmanager.G1 after release every method fails with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.Root, u.Provider)
			all := u.all(u.asks())
			if len(all) != reflect.TypeFor[pluginmanager.Manager]().NumMethod() {
				t.Errorf("the case calls %d methods of the definition", len(all))
			}
			for name, err := range all {
				if !errors.Is(err, kernel.ErrInactive) {
					t.Errorf("%s after release: %v, want ErrInactive", name, err)
				}
			}
		})
		rec.Run(t, "pluginmanager.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[pluginmanager.Manager](use(t, mount).Manager); len(doors) > 0 {
				t.Errorf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

func (u *user) all(ctx context.Context) map[string]error {
	all := map[string]error{}
	_, all["List"] = u.List(ctx)
	_, all["Site"] = u.Manager.Site(ctx)
	_, all["Search"] = u.Search(ctx, "")
	_, all["Inspect"] = u.Inspect(ctx, u.Spec, "")
	_, all["Operation"] = u.Operation(ctx, 1)
	_, all["Drained"] = u.Drained(ctx)
	_, all["Install"] = u.Install(ctx, pluginmanager.InstallRequest{Spec: u.Spec}, nil)
	_, all["Enable"] = u.Enable(ctx, Row, nil)
	_, all["Disable"] = u.Disable(ctx, Row, nil)
	_, all["Remove"] = u.Remove(ctx, u.ID, nil)
	_, all["Purge"] = u.Purge(ctx, pluginmanager.PurgeRequest{Scope: Scope})
	_, all["Review"] = u.Review(ctx, u.Spec, "")
	_, all["Start"] = u.Start(ctx, pluginmanager.Ask{ID: actID(1), Do: pluginmanager.Install, Spec: u.Spec, Digest: u.Digest})
	_, all["Settings"] = u.Settings(ctx, Row)
	_, all["Wants"] = u.Wants(ctx, Scope)
	_, all["Act"] = u.Act(ctx, actID(1))
	_, all["Acts"] = u.Acts(ctx, "")
	return all
}
