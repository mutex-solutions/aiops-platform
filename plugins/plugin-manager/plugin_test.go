// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/conformance"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// manager returns the pluginManager that a consumer on the root of s reads now.
func (s *site) manager() def.Manager {
	s.Helper()
	s.active()
	var m def.Manager
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/consumer", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error { m = def.Key.Of(c); return nil }}), nil)
	s.must(f.Await(s.Context()))
	if m == nil {
		s.Fatal("no pluginManager")
	}
	return m
}

func as(ctx context.Context, who string) context.Context {
	return identities.With(tenantsfake.As(ctx, "default"), identitiesfake.Caller("default", who, true))
}

// outcomes are the operations of the chain, each "<action> <object> <outcome>".
func (s *site) outcomes() (out []string) {
	for _, r := range s.chain.records() {
		out = append(out, r.Action+" "+r.Object+" "+r.Detail["outcome"])
	}
	return out
}

func (s *site) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("timed out waiting for %s; the chain holds %q", what, s.outcomes())
		}
	}
}

func TestInspectAndInstallUseTheProcessTrustFile(t *testing.T) {
	const trust = "/etc/aiops/operator-trust.yaml"
	s := newSiteWith(t, map[string]string{"trust": trust})
	seen := make(chan string, 2)
	s.lib.recordTrust = func(p string) { seen <- p }
	m, ctx := s.manager(), as(t.Context(), "ann")
	_, read := m.Inspect(ctx, s.spec, "")
	_, write := m.Install(ctx, def.InstallRequest{Spec: s.spec}, nil)
	if err := errors.Join(read, write); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("the library heard %d requests, want two", len(seen))
	}
	if inspected, installed := <-seen, <-seen; inspected != trust || installed != trust {
		t.Errorf("Inspect and Install were given %q and %q; want %q for both", inspected, installed, trust)
	}
}

func TestTheRegistryEnvironmentFillsOnlyAnAbsentKey(t *testing.T) {
	const variable = "AIOPS_REF_REGISTRIES"
	const inherited = `[{"host":"registry.example:5443","credentials":"/run/pulls/config.json"}]`
	for _, tc := range []struct {
		name, value string
		config      any
		want        []operations.Registry
	}{
		{"unset", "", nil, nil},
		{"empty list in the environment", "[]", nil, nil},
		{"no config", inherited, nil, []operations.Registry{{Host: "registry.example:5443", Credentials: "/run/pulls/config.json"}}},
		{"no registries key", inherited, map[string]any{}, []operations.Registry{{Host: "registry.example:5443", Credentials: "/run/pulls/config.json"}}},
		{"explicit registries", inherited, map[string]any{"registries": []any{map[string]any{"host": "site.example"}}}, []operations.Registry{{Host: "site.example"}}},
		{"explicit empty list", inherited, map[string]any{"registries": []any{}}, nil},
		{"malformed environment with explicit list", `{`, map[string]any{"registries": []any{}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{}
			if tc.value != "" {
				env[variable] = tc.value
			}
			s := newSiteWithSettings(t, nil, env, tc.config, nil)
			seen := make(chan []operations.Registry, 1)
			s.lib.recordRegistries = func(list []operations.Registry) { seen <- list }
			if _, err := s.manager().Inspect(as(t.Context(), "ann"), s.spec, ""); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-seen:
				if got == nil || !slices.Equal(got, tc.want) {
					t.Error("the library received the wrong registry list")
				}
			default:
				t.Error("the library received no request")
			}
		})
	}
}

func TestBadRegistryEnvironmentFailsTheRowWithoutShowingItsValue(t *testing.T) {
	const variable = "AIOPS_REF_REGISTRIES"
	const marker = "do-not-show-this"
	for name, value := range map[string]string{
		"invalid JSON":    `[{"host":"` + marker + `"`,
		"null list":       `null`,
		"not a list":      `{"host":"` + marker + `"}`,
		"unknown field":   `[{"host":"registry.example","` + marker + `":""}]`,
		"null credential": `[{"host":"` + marker + `","credentials":null}]`,
		"scheme and path": `[{"host":"https://` + marker + `/repo"}]`,
		"bad DNS label":   `[{"host":"` + marker + `..example"}]`,
		"bad port":        `[{"host":"` + marker + `:65536"}]`,
		"bad IPv6":        `[{"host":"[::1::2]","credentials":"/` + marker + `"}]`,
		"same authority":  `[{"host":"` + marker + `:443"},{"host":"` + marker + `"}]`,
		"same IPv6":       `[{"host":"[::ffff:192.0.2.1]"},{"host":"[0:0:0:0:0:ffff:c000:0201]:443"}]`,
		"relative path":   `[{"host":"registry.example","credentials":"` + marker + `/config.json"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSiteWithSettings(t, nil, map[string]string{variable: value}, nil, nil)
			err := s.row.Await(t.Context())
			if err == nil || !strings.Contains(err.Error(), variable) || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), value) {
				t.Error("the startup error must name the registry variable without showing its value")
			}
			if state, err := s.row.State(t.Context()); err != nil || state != kernel.Failed {
				t.Errorf("the row is %v, want FAILED", state)
			}
		})
	}
}

func TestARevokedPermissionStopsWorkBeforeTheLibraryOrApproval(t *testing.T) {
	s := newSite(t)
	m, ctx := s.manager(), as(t.Context(), "ann")
	if _, err := m.List(ctx); err != nil {
		t.Fatal(err)
	}
	s.must(s.dir.DeletePlatformUser(t.Context(), tenants.PlatformUser{Subject: conformance.Ann.Subject(), Role: tenants.PlatformAdmin}))
	before := s.ops.Calls()
	_, read := m.Inspect(ctx, s.spec, "")
	_, write := m.Install(ctx, def.InstallRequest{Spec: s.spec}, func(def.Result) { t.Error("a refused install got an id") })
	_, purge := m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope})
	_, review := m.Review(ctx, s.spec, "")
	form := def.Ask{ID: formID(1), Do: def.Install, Spec: s.spec, Digest: s.digest}
	_, start := m.Start(ctx, form)
	_, act := m.Act(ctx, form.ID)
	_, acts := m.Acts(ctx, "")
	for name, err := range map[string]error{"Inspect": read, "Install": write, "Purge": purge, "Review": review, "Start": start, "Act": act, "Acts": acts} {
		if !errors.Is(err, tenants.ErrDenied) {
			t.Errorf("%s after revocation: %v, want ErrDenied", name, err)
		}
	}
	s.people.Break()
	if _, err := m.Disable(as(t.Context(), "bob"), conformance.Row, nil); err == nil || errors.Is(err, tenants.ErrDenied) {
		t.Errorf("with the directory down: %v, want the error of the directory", err)
	}
	if !slices.Equal(before, s.ops.Calls()) || len(s.floor.Tickets("default")) != 0 || len(s.outcomes()) != 0 || len(s.queue.Submissions()) != 0 {
		t.Error("a refused request reached the library, approval, audit or queue")
	}
}

// The manager disables neither itself nor what a request needs to reach it (ADR-067 decision 6):
// after either no request could enable the row again. Nothing is written or submitted, and the chain
// says who tried.
func TestManagerCannotDisableItself(t *testing.T) {
	s := newSite(t)
	m := s.manager()
	for row, why := range map[string]string{conformance.Manager: "it is the plugin manager itself", "admin-api": "the requests of the site need it", "operators": "the requests of the site need it"} {
		ch, err := m.Disable(as(t.Context(), "ann"), row, nil)
		if !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), why) || len(ch.Written) != 0 {
			t.Errorf("Disable %s = %+v, %v; want ErrRefused, since %s", row, ch, err, why)
		}
	}
	if n := len(s.queue.Submissions()); n != 0 {
		t.Errorf("%d submissions", n)
	}
	got := s.outcomes()
	slices.Sort(got)
	if !slices.Equal(got, []string{"plugin.disable admin-api refused", "plugin.disable operators refused", "plugin.disable plugin-manager refused"}) {
		t.Errorf("the chain holds %q", got)
	}
}

// Every operation leaves one row, whatever became of it: who asked, what, the target, the digest and
// the outcome. An operation whose row does not land is answered all the same, and its row is
// written once the chain takes it, in order (ADR-067 decision 8).
func TestEveryOperationIsAudited(t *testing.T) {
	s := newSite(t)
	m, ctx := s.manager(), as(t.Context(), "ann")
	type step struct {
		what string
		do   func() error
		want string
	}
	install := func() error { _, err := m.Install(ctx, def.InstallRequest{Spec: s.spec}, nil); return err }
	disable := func() error { _, err := m.Disable(ctx, conformance.Row, nil); return err }
	purge := func(scope string) func() error {
		return func() error { _, err := m.Purge(ctx, def.PurgeRequest{Scope: scope}); return err }
	}
	var want []string
	for _, x := range []step{
		{"an install", install, "plugin.install " + artifact + " passed"},
		{"the same again", install, "plugin.install " + artifact + " refused"},
		{"a disable that is rolled back", func() error {
			s.queue.Next = &reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict}
			defer func() { s.queue.Next = nil }()
			return disable()
		}, "plugin.disable " + conformance.Row + " rolled back"},
		{"a disable", disable, "plugin.disable " + conformance.Row + " passed"},
		{"an enable whose result does not show it", func() error { _, err := m.Enable(ctx, conformance.Row, nil); return err }, "plugin.enable " + conformance.Row + " not-shown"},
		{"a removal", func() error { _, err := m.Remove(ctx, artifact, nil); return err }, "plugin.remove " + artifact + " passed"},
		{"a purge with no approval", purge(conformance.Scope), "plugin.purge " + conformance.Scope + " not-approved"},
		{"the approved purge", func() error { s.approve(); return purge(conformance.Scope)() }, "plugin.purge " + conformance.Scope + " purged"},
	} {
		err := x.do()
		want = append(want, x.want)
		if got := s.outcomes(); !slices.Equal(got, want) {
			t.Fatalf("after %s (%v) the chain holds %q, want %q", x.what, err, got, want)
		}
	}
	for _, r := range s.chain.records() {
		if r.Actor != "fake#ann" {
			t.Errorf("the row %+v names %q", r, r.Actor)
		}
	}
	rows := s.chain.records()
	if d := rows[0].Detail; d["digest"] != s.digest || d["operation"] != "1" || !strings.HasPrefix(d["composition"], "sha256:") {
		t.Errorf("the row of the install holds %v", d)
	}
	if d := rows[len(rows)-1].Detail; d["namespaces"] != "kv "+conformance.Scope || d["approval"] == "" || d["tenant"] != "default" {
		t.Errorf("the row of the purge holds %v", d)
	}

	s.chain.breaks(errors.New("the database is away"))
	if err := disable(); err != nil {
		t.Errorf("a disable while the chain is away: %v", err)
	}
	if got := s.outcomes(); !slices.Equal(got, want) {
		t.Errorf("the chain holds %q", got)
	}
	s.chain.breaks(nil)
	want = append(want, "plugin.disable "+conformance.Row+" passed")
	s.until("the late row", func() bool { return slices.Equal(s.outcomes(), want) })
}

// The generation of an operation may restart the row that asked for it. The operation is answered
// with its id and no verdict, and the next activation hears the verdict, has the library settle the
// files, and writes the row, once.
func TestTheNextActivationEndsAnOperation(t *testing.T) {
	s := newSite(t)
	m := s.manager()
	s.queue.Next = &reload.Result{Status: reload.Running}
	restart, gone := make(chan struct{}), make(chan error, 1)
	go func() {
		<-restart
		gone <- s.row.Dispose(context.Background())
	}()
	ch, err := m.Disable(as(t.Context(), "ann"), conformance.Row, func(def.Result) { close(restart) })
	if !errors.Is(err, operations.ErrSubmission) || !strings.Contains(err.Error(), operations.VerdictUnknown) || !slices.Equal(ch.IDs, []reload.ID{1}) {
		t.Fatalf("Disable = %+v, %v; want verdict-unknown of operation 1", ch, err)
	}
	s.must(errors.Join(<-gone, s.row.Await(t.Context()))) // Dispose does not wait
	s.row = s.root.Plugin(s.plugin, nil)
	s.active()
	if got := s.outcomes(); len(got) != 0 {
		t.Errorf("the chain holds %q before the verdict", got)
	}
	s.queue.Finish(1, reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict})
	s.until("the row of the operation", func() bool { return len(s.outcomes()) > 0 })
	if got := s.outcomes(); !slices.Equal(got, []string{"plugin.disable " + conformance.Row + " rolled back"}) || s.chain.records()[0].Actor != "fake#ann" {
		t.Errorf("the chain holds %+v", s.chain.records())
	}
	if !slices.Contains(s.ops.Calls(), "Settle") {
		t.Errorf("the library was called for %q, and not to settle the files", s.ops.Calls())
	}
	if r, err := s.manager().Operation(as(t.Context(), "ann"), 1); err != nil || r.Status != reload.RolledBack {
		t.Errorf("Operation = %+v, %v", r, err)
	}
}

// Nobody approves on a site with no identity issuer, so a purge is refused there and says so, and no
// ticket is opened that nobody could close (ADR-067 decision 12).
func TestAPurgeNeedsAnIssuer(t *testing.T) {
	s := newSite(t)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	if _, err := s.manager().Purge(as(t.Context(), "ann"), def.PurgeRequest{Scope: conformance.Scope}); !errors.Is(err, def.ErrApproval) || !strings.Contains(err.Error(), "no approver exists") {
		t.Errorf("Purge = %v; want that no approver exists", err)
	}
	if ts := s.floor.Tickets("default"); len(ts) != 0 {
		t.Errorf("the tickets %+v", ts)
	}
	s = newSite(t, "approval")
	if _, err := s.manager().Purge(as(t.Context(), "ann"), def.PurgeRequest{Scope: conformance.Scope}); !errors.Is(err, def.ErrApproval) || !strings.Contains(err.Error(), "serves approval") {
		t.Errorf("Purge with no approval = %v", err)
	}
}

// A purge while the rows of the tenant start is not approved: nothing was dropped, the stores
// keep their rows, and the chain says that nobody approved it.
func TestAPurgeWhileTheRowsOfTheTenantStart(t *testing.T) {
	s := newSite(t)
	s.floor.Break(tenanttrees.ErrNoTree)
	m, ctx := s.manager(), as(t.Context(), "ann")
	if _, err := m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope}); !errors.Is(err, def.ErrApproval) || !errors.Is(err, tenanttrees.ErrNoTree) {
		t.Errorf("Purge while the rows start = %v; want ErrApproval and ErrNoTree", err)
	}
	if got := s.outcomes(); !slices.Equal(got, []string{"plugin.purge " + conformance.Scope + " not-approved"}) {
		t.Errorf("the chain holds %q", got)
	}
	s.floor.Break(nil)
	if _, err := m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope}); !errors.Is(err, def.ErrApproval) {
		t.Fatalf("Purge after the rows start = %v; want ErrApproval", err)
	}
	s.approve()
	p, err := m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope})
	if err != nil || !slices.ContainsFunc(p.Namespaces, func(n wire.Namespace) bool { return n.Kind == "kv" && n.Name == conformance.Scope }) {
		t.Errorf("Purge once approved = %+v, %v; want the rows that the stores kept", p, err)
	}
}

// A ticket is good for the purge that it was asked for, by the one who asked, in its time and while
// who approved it still may. The tier is L2.
func TestATicketIsForOnePurge(t *testing.T) {
	s := newSite(t)
	m := s.manager()
	purge := func(who string, r def.PurgeRequest) error {
		_, err := m.Purge(as(t.Context(), who), r)
		return err
	}
	it := def.PurgeRequest{Scope: conformance.Scope}
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, def.ErrApproval) {
			t.Errorf("%s: %v; want ErrApproval", what, err)
		}
	}
	refused("the first call", purge("ann", it))
	ts := s.floor.Tickets("default")
	if len(ts) != 1 {
		t.Fatalf("the tickets %+v", ts)
	}
	first := ts[0]
	if first.Tier != 2 || first.Requester != "fake#ann" || first.ActionClass != "plugin-purge" || len(first.Targets) != 1 || !strings.Contains(first.Targets[0].String(), "acme%2Fledger") {
		t.Errorf("the ticket is %+v", first)
	}
	if first.For.Kind != "purge" || first.For.ID != conformance.Scope || len(first.For.Says) != 2 || !strings.Contains(first.For.Says[0][1], "cannot be recovered") {
		t.Errorf("who approves reads %+v; want the plugin and that its data goes", first.For)
	}
	refused("a second call, for which there is one ticket", purge("ann", it))
	if n := len(s.floor.Tickets("default")); n != 1 {
		t.Errorf("%d tickets", n)
	}
	s.approve()
	refused("another scope", purge("ann", def.PurgeRequest{Scope: "acme/other"}))
	refused("what else was cleared by hand", purge("ann", def.PurgeRequest{Scope: conformance.Scope, ExternalCleared: []string{"mail"}}))
	s.must(s.floor.Revoke("default", first.ID))
	refused("an approver who lost the role", purge("ann", it))
	s.must(s.floor.Approve("default", first.ID))
	// Last, since it opens a ticket of its own for the plan, before which one that has lost its quorum ends.
	refused("another person", purge("bob", it))
	s.must(s.floor.Lapse("default", first.ID))
	refused("a ticket whose time is over", purge("ann", it))
	if slices.ContainsFunc(s.outcomes(), func(o string) bool { return strings.HasSuffix(o, " purged") }) {
		t.Errorf("the chain holds %q", s.outcomes())
	}
}

// The caller is the one who cleared an outside system by hand, by name (ADR-042 decision 11).
func TestAPurgeRecordsWhoCleared(t *testing.T) {
	s := newSite(t)
	row := durablefake.Row{ID: "mailer", Plugin: "acme/mailer", Kinds: []durable.Kind{durable.KindKV}, External: []string{"mail"}}
	s.must(s.stores.Compose(t.Context(), row))
	s.must(s.stores.Compose(t.Context()))
	m, ctx := s.manager(), as(t.Context(), "ann")
	r := def.PurgeRequest{Scope: "acme/mailer", ExternalCleared: []string{"mail"}}
	_, _ = m.Purge(ctx, r)
	s.approve()
	p, err := m.Purge(ctx, r)
	if err != nil || len(p.Namespaces) != 2 || p.Namespaces[0] != (wire.Namespace{Kind: "external", Name: "mail"}) {
		t.Errorf("Purge = %+v, %v", p, err)
	}
	if got := s.stores.External("acme/mailer", "default"); got["mail"] != "cleared by fake#ann" {
		t.Errorf("the registry holds %v", got)
	}
	// A purge that the registry refuses says why, and uses the approval up for nothing.
	s.must(s.stores.Compose(t.Context(), row))
	_, _ = m.Purge(ctx, def.PurgeRequest{Scope: "acme/mailer"})
	s.approve()
	if _, err := m.Purge(ctx, def.PurgeRequest{Scope: "acme/mailer"}); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "running composition") {
		t.Errorf("a purge of a scope in use: %v", err)
	}
	s.must(s.stores.Compose(t.Context()))
	if _, err := m.Purge(ctx, def.PurgeRequest{Scope: "acme/mailer"}); errors.Is(err, def.ErrApproval) {
		t.Errorf("the same purge once the row is gone: %v", err)
	}
}

// Without a durable row the process reaches no store.
func TestAPurgeWithNoDurableRow(t *testing.T) {
	s := newSite(t, "durable")
	m, ctx := s.manager(), as(t.Context(), "ann")
	_, _ = m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope})
	s.approve()
	if _, err := m.Purge(ctx, def.PurgeRequest{Scope: conformance.Scope}); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "no durable row") {
		t.Errorf("Purge = %v", err)
	}
}

// recorder is an operations that records what it was asked for.
type recorder struct {
	operations.Operations
	asked operations.InstallRequest
}

func (r *recorder) Home(context.Context, operations.HomeRequest) (operations.Home, error) {
	return operations.Home{}, nil
}

func (r *recorder) Install(_ context.Context, q operations.InstallRequest) (operations.Change, error) {
	r.asked = q
	return operations.Change{}, operations.ErrRefused
}

// The library gets the site's file paths, never a credential or the process environment.
func TestTheLibraryGetsRegistryPathsAndDialsThroughTheDialer(t *testing.T) {
	for _, less := range [][]string{nil, {"dialer"}} {
		s, rec := newSite(t, append([]string{"operations", "durable"}, less...)...), &recorder{}
		s.must(errors.Join(s.row.Dispose(t.Context()), s.row.Await(t.Context())))
		s.row = s.root.Plugin(s.plugin, map[string]any{"registries": []any{
			map[string]any{"host": "registry.example", "credentials": "/site/registry/config.json"},
		}})
		kerneltest.Mount(s.root, provides("aiops-test/recorder", operations.Key, operations.Operations(rec)))
		_, err := s.manager().Install(as(t.Context(), "ann"), def.InstallRequest{Spec: "oci://registry.example/x:1", Index: "i", Incoming: "sha256:ab"}, nil)
		if !errors.Is(err, operations.ErrRefused) {
			t.Errorf("Install = %v", err)
		}
		q := rec.asked
		if q.Env != nil || q.Patches != nil || q.Reload == nil || q.Home != s.home || q.Profile != "dev" || q.Index != "i" || q.Incoming != "sha256:ab" ||
			!slices.Equal(q.Registries, []operations.Registry{{Host: "registry.example", Credentials: "/site/registry/config.json"}}) {
			t.Fatalf("the library was asked for %+v", q)
		}
		s.dial.Refuse("192.0.2.1:443")
		_, err = q.Dial(t.Context(), "tcp", "192.0.2.1:443")
		if through := len(s.dial.Calls()) == 1; !errors.Is(err, operations.ErrUnreachable) || through != (less == nil) {
			t.Errorf("without %q a dial gives %v, through the dialer %v", less, err, through)
		}
	}
}

type patchLibrary struct {
	operations.Operations
	seen chan []string
	site chan operations.SiteRequest
}

func (l patchLibrary) Site(_ context.Context, q operations.SiteRequest) (operations.Site, error) {
	l.site <- q
	return operations.Site{}, nil
}

func (l patchLibrary) Inspect(_ context.Context, q operations.SpecRequest) (operations.Inspected, error) {
	l.seen <- q.Patches
	return operations.Inspected{}, nil
}

func (l patchLibrary) Install(ctx context.Context, q operations.InstallRequest) (operations.Change, error) {
	l.seen <- q.Patches
	id, err := q.Reload.Submit(ctx, reload.Op{Source: "test"})
	if err != nil {
		return operations.Change{}, err
	}
	return operations.Change{IDs: []reload.ID{id}}, operations.ErrSubmission
}

func (l patchLibrary) Settle(_ context.Context, q operations.SettleRequest) (operations.Change, error) {
	l.seen <- q.Patches
	return operations.Change{}, nil
}

func (l patchLibrary) Purge(_ context.Context, q operations.PurgeRequest) (operations.Purged, error) {
	l.seen <- q.Patches
	return operations.Purged{Scope: q.Scope}, nil
}

func TestTheLibraryGetsThePatchesOfTheProcess(t *testing.T) {
	want := []string{"/site/first,part.yaml", "/site/second part.yaml"}
	const trust = "/site/trust.yaml"
	s := newSiteWith(t, map[string]string{"patch": strings.Join(want, "\n"), "trust": trust}, "operations")
	lib := patchLibrary{seen: make(chan []string, 4), site: make(chan operations.SiteRequest, 1)}
	kerneltest.Mount(s.root, provides("aiops-test/patch-library", operations.Key, operations.Operations(lib)))
	m, ctx := s.manager(), as(t.Context(), "ann")
	_, err := m.Site(ctx)
	s.must(err)
	select {
	case q := <-lib.site:
		if q.Home != s.home || q.Profile != "dev" || q.Trust != trust || !slices.Equal(q.Patches, want) || q.Dial == nil || q.Env != nil || q.Reload != nil {
			t.Errorf("Site request = %+v; want the running profile with its dialer, trust and ordered patches", q)
		}
	default:
		t.Fatal("Site did not ask the operations library")
	}
	const spec = "oci://registry.example/x:1"
	_, err = m.Inspect(ctx, spec, "")
	s.must(err)
	ch, err := m.Install(ctx, def.InstallRequest{Spec: spec}, nil)
	if !errors.Is(err, operations.ErrSubmission) || len(ch.IDs) != 1 {
		t.Fatalf("Install = %+v, %v; want a submitted operation to settle", ch, err)
	}
	_, err = m.Operation(ctx, ch.IDs[0])
	s.must(err)
	r := def.PurgeRequest{Scope: conformance.Scope}
	if _, err := m.Purge(ctx, r); !errors.Is(err, def.ErrApproval) {
		t.Fatalf("Purge without approval = %v, want ErrApproval", err)
	}
	s.approve()
	_, err = m.Purge(ctx, r)
	s.must(err)
	if n := len(lib.seen); n != 4 {
		t.Fatalf("the library recorded %d calls, want four", n)
	}
	for _, op := range []string{"Inspect", "Install", "Settle", "Purge"} {
		if got := <-lib.seen; !slices.Equal(got, want) {
			t.Errorf("%s got patches %q, want %q", op, got, want)
		}
	}
}

// slow is an operations whose Install pulls until its context ends, and submits first where it is told.
type slow struct {
	operations.Operations
	submits bool
	pulls   chan struct{}
	ended   chan error
}

func (s *slow) Install(ctx context.Context, q operations.InstallRequest) (operations.Change, error) {
	if s.submits {
		if _, err := q.Reload.Submit(ctx, reload.Op{Source: "test"}); err != nil {
			return operations.Change{}, err
		}
	}
	close(s.pulls)
	select {
	case <-ctx.Done():
		s.ended <- ctx.Err()
	case <-time.After(3 * time.Second):
		s.ended <- nil
	}
	return operations.Change{}, operations.ErrRefused
}

// An operation that has no id yet ends with the caller who left, who could ask nobody how it ended. One
// that was submitted goes on.
func TestAnOperationWithNoIDEndsWithItsCaller(t *testing.T) {
	for _, submits := range []bool{false, true} {
		s, lib := newSite(t, "operations", "durable"), &slow{submits: submits, pulls: make(chan struct{}), ended: make(chan error, 1)}
		s.queue.Next = &reload.Result{Status: reload.Running}
		kerneltest.Mount(s.root, provides("aiops-test/slow", operations.Key, operations.Operations(lib)))
		m := s.manager()
		ctx, leave := context.WithCancel(as(t.Context(), "ann"))
		done := make(chan error, 1)
		go func() {
			_, err := m.Install(ctx, def.InstallRequest{Spec: "oci://registry.example/x:1"}, nil)
			done <- err
		}()
		<-lib.pulls
		leave()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Install of a caller who left = %v", err)
		}
		if err := <-lib.ended; (err == nil) != submits {
			t.Errorf("submitted %t: the operation of a caller who left ends with %v", submits, err)
		}
	}
}

// hasty is an operations whose caller leaves in the moment between a submission and the word of its id.
// It submits so many times, each of which it tells, or answers at once with the last where ends is set.
type hasty struct {
	operations.Operations
	leave  func()
	times  int
	ends   bool
	unheld chan struct{} // closed once Install has returned to its caller
}

func (h *hasty) Install(ctx context.Context, q operations.InstallRequest) (ch operations.Change, err error) {
	for n := range h.times {
		id, err := q.Reload.Submit(ctx, reload.Op{Source: "test"})
		if err != nil {
			return ch, err
		}
		if n == h.times-1 {
			h.leave()
			time.Sleep(50 * time.Millisecond)
		}
		if ch.IDs = append(ch.IDs, id); !h.ends {
			q.Told(wire.Result{ID: id, Status: reload.Running})
		}
	}
	if !h.ends {
		<-h.unheld
	}
	return ch, nil
}

// An operation that was submitted has an id, and the caller hears it also where its context ended
// meanwhile: the connection of a request is open still, and a client with no id asks for the operation
// a second time (ADR-062 decision 10).
func TestACallerThatLeavesAtTheSubmissionHearsTheID(t *testing.T) {
	for name, lib := range map[string]*hasty{"the first": {times: 1}, "one that was submitted again": {times: 2}, "one that ends at once": {times: 1, ends: true}} {
		s := newSite(t, "operations", "durable")
		s.queue.Next = &reload.Result{Status: reload.Running}
		kerneltest.Mount(s.root, provides("aiops-test/hasty", operations.Key, operations.Operations(lib)))
		ctx, leave := context.WithCancel(as(t.Context(), "ann"))
		lib.leave, lib.unheld = leave, make(chan struct{})
		var heard []reload.ID
		begun := time.Now()
		ch, err := s.manager().Install(ctx, def.InstallRequest{Spec: "oci://registry.example/x:1"}, func(r def.Result) { heard = append(heard, r.ID) })
		close(lib.unheld)
		if took := time.Since(begun); took > 5*time.Second {
			t.Errorf("%s: Install of a caller who left took %s", name, took)
		}
		if lib.ends && (err != nil || len(ch.IDs) != 1) {
			t.Errorf("%s: Install = %+v, %v; want its answer", name, ch, err)
		}
		if !lib.ends && (!errors.Is(err, context.Canceled) || len(heard) != lib.times) {
			t.Errorf("%s: Install = %v, and the ids heard are %v, want %d", name, err, heard, lib.times)
		}
	}
}
