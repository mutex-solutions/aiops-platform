// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func adminOf(t *testing.T, env *Env) (*kernel.Context, secrets.Admin) {
	t.Helper()
	_, c, a := deftest.Consume(t, env.Root, secrets.AdminKey)
	return c, a
}

func operatorWrites(t *testing.T, env *Env) {
	_, a := adminOf(t, env)
	_, one := env.Rows.Mount(One, "")
	_, two := env.Rows.Mount(Two, "")
	_, pack := env.Rows.Mount(Pack, "")
	_, packed := env.Rows.Mount(Pack, artifactA)
	value := []byte("v\x00\xff\n")
	must(t, a.Put(as(t, tenantA), One, "k", value))
	clear(value) // the caller's own copy
	reads(t, one, tenantA, "k", "v\x00\xff\n")
	refused(t, one, tenantB, "k", secrets.ErrNotFound)
	refused(t, two, tenantA, "k", secrets.ErrNotFound)
	must(t, a.Put(as(t, tenantA), artifactA, "k", []byte("of the artifact"))) // and not of the plugin of its row
	reads(t, packed, tenantA, "k", "of the artifact")
	refused(t, pack, tenantA, "k", secrets.ErrNotFound)

	must(t, a.Put(as(t, tenantB), One, "k", []byte("of b")))
	must(t, one.Put(as(t, tenantA), "k", []byte("of the row"))) // both write one secret
	reads(t, one, tenantA, "k", "of the row")
	must(t, a.Delete(as(t, tenantA), Two, "k"))
	reads(t, one, tenantA, "k", "of the row")
	must(t, a.Delete(as(t, tenantA), One, "k"))
	refused(t, one, tenantA, "k", secrets.ErrNotFound)
	must(t, a.Delete(as(t, tenantA), One, "k"))
	reads(t, one, tenantB, "k", "of b")
	reads(t, packed, tenantA, "k", "of the artifact")

	// The artifact of a scope may come later.
	must(t, a.Put(as(t, tenantA), artifactB, "k", []byte("early")))
	_, late := env.Rows.Mount(Pack, artifactB)
	reads(t, late, tenantA, "k", "early")
}

func operatorLists(t *testing.T, env *Env) {
	_, a := adminOf(t, env)
	_, one := env.Rows.Mount(One, "")
	holds := func(tenant, scope string, want ...string) {
		t.Helper()
		if got, err := a.Names(as(t, tenant), scope); err != nil || !slices.Equal(got, want) {
			t.Errorf("the names of %s for %s = %d %.200q, %v; want %d %.200q", scope, tenant, len(got), got, err, len(want), want)
		}
	}
	holds(tenantA, One)
	must(t, one.Put(as(t, tenantA), "b", []byte("v")))
	must(t, a.Put(as(t, tenantA), One, "a", []byte("v")))
	must(t, a.Put(as(t, tenantA), One, "B", []byte("v"))) // sorted by its bytes
	must(t, a.Put(as(t, tenantA), Two, "of two", []byte("v")))
	must(t, a.Put(as(t, tenantB), One, "of b", []byte("v")))
	holds(tenantA, One, "B", "a", "b")
	holds(tenantA, Two, "of two")
	holds(tenantB, One, "of b")
	must(t, a.Delete(as(t, tenantA), One, "a"))
	holds(tenantA, One, "B", "b")
	var many []string
	for i := range 120 {
		many = append(many, fmt.Sprintf("n-%03d", i))
		must(t, a.Put(as(t, tenantB), Two, many[i], []byte("v")))
	}
	holds(tenantB, Two, many...)
}

func operatorRefused(t *testing.T, env *Env) {
	_, a := adminOf(t, env)
	check := func(what string, ctx context.Context, scope, name string, want error, names bool) {
		t.Helper()
		calls := map[string]error{"Put": a.Put(ctx, scope, name, []byte("w")), "Delete": a.Delete(ctx, scope, name)}
		if names {
			got, err := a.Names(ctx, scope)
			if calls["Names"] = err; got != nil {
				t.Errorf("Names with %s returns %d names", what, len(got))
			}
		}
		for method, err := range calls {
			if !errors.Is(err, want) {
				t.Errorf("%s with %s = %v; want %v", method, what, err, want)
			}
		}
	}
	for what, scope := range map[string]string{"no scope": "", "a scope with no publisher": "one", "a path": "conformance/one/two", "a scope in capitals": "conformance/One",
		"a scope with a space": "conformance/one ", "a long scope": "conformance/" + strings.Repeat("o", 512)} {
		check(what, as(t, tenantA), scope, "k", secrets.ErrScopeRequired, true)
	}
	for what, name := range map[string]string{"no name": "", "a name with a line break": "k\n", "a long name": strings.Repeat("k", 513)} {
		check(what, as(t, tenantA), One, name, secrets.ErrNameRequired, false)
	}
	check("no handle", t.Context(), One, "k", secrets.ErrTenantRequired, true)
	check("the handle of no tenant", as(t, ""), One, "k", secrets.ErrTenantRequired, true)
	ended, cancel := context.WithCancel(as(t, tenantA))
	cancel()
	check("a context that has ended", ended, One, "k", context.Canceled, true)
	if got, err := a.Names(as(t, tenantA), One); err != nil || len(got) != 0 {
		t.Errorf("the refused calls left %q, %v", got, err)
	}
}

func operatorPermission(t *testing.T, env *Env) {
	_, a := adminOf(t, env)
	_, own := env.Rows.Mount(One, "")
	_, _, dir := deftest.Consume(t, env.Root, tenants.Key)
	ctx := as(t, tenantA)
	ann := identitiesfake.Caller(tenantA, "ann", true)
	root := identitiesfake.Caller(tenantA, "root", true)
	b := tenants.Binding{Subject: ann.Subject(), Role: tenants.TenantAdmin}
	must(t, dir.PutBinding(as(t, tenantB), b))
	must(t, dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: root.Subject(), Role: tenants.PlatformAdmin}))
	by := identities.With(ctx, ann)
	must(t, own.Put(by, "k", []byte("held"))) // a row still writes in its own scope
	denied := func(c context.Context) {
		t.Helper()
		if err := a.Put(c, One, "k", []byte("new")); !errors.Is(err, tenants.ErrDenied) {
			t.Error("Put without secrets.write did not return ErrDenied")
		}
		reads(t, own, tenantA, "k", "held")
		if err := a.Delete(c, One, "k"); !errors.Is(err, tenants.ErrDenied) {
			t.Error("Delete without secrets.write did not return ErrDenied")
		}
		reads(t, own, tenantA, "k", "held")
	}
	denied(by)
	denied(identities.With(ctx, root))
	denied(identities.With(ctx, identitiesfake.SiteOperator()))
	must(t, dir.PutBinding(ctx, b))
	must(t, a.Delete(by, One, "k"))
	refused(t, own, tenantA, "k", secrets.ErrNotFound)
	must(t, a.Put(by, One, "k", []byte("held")))
	must(t, dir.DeleteBinding(ctx, b))
	denied(by)
}

func operatorReleased(t *testing.T, env *Env) {
	c, a := adminOf(t, env)
	must(t, a.Put(as(t, tenantA), One, "k", []byte("v")))
	deftest.Dispose(t, env.Root, env.Provider)
	names, err := a.Names(as(t, tenantA), One)
	if names != nil {
		t.Error("Names returned names after the release")
	}
	for what, err := range map[string]error{"the key": deftest.ReadError(func() { secrets.AdminKey.Of(c) }), "Names": err,
		"Put": a.Put(as(t, tenantA), One, "k", nil), "Delete": a.Delete(as(t, tenantA), One, "k")} {
		if !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("%s = %v, want ErrInactive", what, err)
		}
	}
}
