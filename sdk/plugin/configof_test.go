// SPDX-License-Identifier: Apache-2.0

package plugin_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type tenantCfg struct {
	URL    plugin.Volatile[string] `aiops:"tenant"`
	Level  plugin.Volatile[int]
	Mode   string
	Quiet  plugin.Volatile[window] `aiops:"tenant"`
	Nested struct {
		Hosts plugin.Volatile[[]string] `aiops:"tenant"`
	}
	Routes map[string]route
	Steps  []route
	Outer  plugin.Volatile[route]
}

type window struct {
	From string `default:"22:00"`
	To   string `default:"06:00"`
}

type route struct {
	Target plugin.Volatile[string] `aiops:"tenant"`
	Weight int
}

// perTenant mounts a row of C with id on a root with the fake of tenants, and returns its
// fiber, the *C of its Apply and what ConfigFor returned.
func perTenant[C any](t *testing.T, id string, tree map[string]any, validate func(*C) error) (f *kernel.Fiber, fake *tenantsfake.Fake, own *C, conf func(context.Context) (*C, error)) {
	t.Helper()
	r := kerneltest.New(t)
	fake, tp := tenantsfake.New()
	kerneltest.Mount(r, tp)
	from := r.Context()
	if id != "" {
		from = from.Intercept(composition.Key, composition.RowInfo{ID: id})
	}
	f = from.Plugin(plugin.Define(plugin.Spec[C]{ID: "test/tenants", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Validate: validate,
		Apply: func(c *kernel.Context, cfg *C) error {
			own, conf = cfg, tenants.ConfigFor[C](c)
			return nil
		}}), tree)
	if s, err := await(t, f); s != kernel.Active {
		t.Fatalf("state %s, err %v", s, err)
	}
	return f, fake, own, conf
}

// ConfigFor reads a Volatile field for the tenant of the handle: the tenant's own value of a
// field that it sets, and the value committed last of every other one, with no restart.
func TestConfigForReadsAVolatileField(t *testing.T) {
	f, fake, own, conf := perTenant[tenantCfg](t, "pack:hook", map[string]any{"url": "https://a", "level": int64(1), "mode": "m"}, nil)
	acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
	read := func(ctx context.Context, url string, level int) {
		t.Helper()
		c, err := conf(ctx)
		if err != nil || c.URL.Get() != url || c.Level.Get() != level || c.Mode != "m" {
			t.Fatalf("ConfigFor = %+v, %v; want url %q, level %d", c, err, url, level)
		}
	}
	read(acme, "https://a", 1)
	fake.Config("pack:hook", "acme", `{"url": "https://acme"}`)
	read(acme, "https://acme", 1)
	read(globex, "https://a", 1)
	held, err := conf(acme)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Commit(t.Context(), map[string]any{"url": "https://b", "level": int64(2), "mode": "m"}); err != nil {
		t.Fatal(err)
	}
	read(acme, "https://acme", 2)
	read(globex, "https://b", 2)
	if held.URL.Get() != "https://acme" || held.Level.Get() != 2 || own.URL.Get() != "https://b" {
		t.Errorf("after the commit: held %q, %d; the row's own %q", held.URL.Get(), held.Level.Get(), own.URL.Get())
	}
	if _, err := conf(t.Context()); !errors.Is(err, tenants.ErrNoTenant) {
		t.Errorf("ConfigFor with no handle = %v, want ErrNoTenant", err)
	}
}

// The copy of a row in a tree reads the fields that the tenant has on the row, and a row that
// no loader mounted is the row "".
func TestConfigForNamesTheRow(t *testing.T) {
	for _, id := range []string{"", "@acme/hook"} {
		_, fake, _, conf := perTenant[tenantCfg](t, id, nil, nil)
		fake.Config(tenants.RowID(id), "acme", `{"url": "https://acme"}`)
		if c, err := conf(tenantsfake.As(t.Context(), "acme")); err != nil || c.URL.Get() != "https://acme" {
			t.Errorf("the entry %q reads %+v, %v", id, c, err)
		}
	}
}

// The fields of a tenant are found under a struct, a map, a list and a Volatile, take the
// defaults of their type, and change nothing that another tenant reads.
func TestATenantsFieldsAtEveryDepth(t *testing.T) {
	_, fake, own, conf := perTenant[tenantCfg](t, "row", map[string]any{
		"routes": map[string]any{"a": map[string]any{"target": "ra", "weight": int64(1)}, "b": map[string]any{"target": "rb"}},
		"steps":  []any{map[string]any{"target": "s0"}, map[string]any{"target": "s1", "weight": int64(2)}},
		"outer":  map[string]any{"target": "o", "weight": int64(3)},
	}, nil)
	fake.Config("row", "acme", `{"quiet": {"to": "07:00"}, "nested": {"hosts": ["h"]}, "routes": {"a": {"target": "acme-a"}},
		"steps": [{}, {"target": "acme-1"}], "outer": {"target": "acme-o"}}`)
	c, err := conf(tenantsfake.As(t.Context(), "acme"))
	if err != nil {
		t.Fatal(err)
	}
	got := []any{c.Quiet.Get(), c.Nested.Hosts.Get(), c.Routes["a"].Target.Get(), c.Routes["a"].Weight, c.Routes["b"].Target.Get(),
		c.Steps[0].Target.Get(), c.Steps[1].Target.Get(), c.Steps[1].Weight, c.Outer.Get().Target.Get(), c.Outer.Get().Weight}
	want := []any{window{"22:00", "07:00"}, []string{"h"}, "acme-a", 1, "rb", "s0", "acme-1", 2, "acme-o", 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("as acme %v, want %v", got, want)
	}
	other, err := conf(tenantsfake.As(t.Context(), "globex"))
	if err != nil || other != own {
		t.Fatalf("as globex %p, %v; want the row's own %p", other, err, own)
	}
	if own.Quiet.Get() != (window{"22:00", "06:00"}) || own.Nested.Hosts.Get() != nil || own.Routes["a"].Target.Get() != "ra" ||
		own.Steps[1].Target.Get() != "s1" || own.Outer.Get().Target.Get() != "o" {
		t.Errorf("the row's own config changed: %+v", own)
	}
}

// A tenant's fields that are no tenant-writable fields of the config, or that Validate
// refuses, are an error of the call, which echoes no value.
func TestATenantsFieldsAreRefused(t *testing.T) {
	_, fake, _, conf := perTenant[tenantCfg](t, "row", map[string]any{"steps": []any{map[string]any{}}}, func(c *tenantCfg) error {
		if c.URL.Get() == "http://seeded-secret" {
			return errors.New("the url is not https")
		}
		return nil
	})
	for fields, want := range map[string]string{
		`{"mode": "seeded-secret"}`:            `config.mode: a tenant does not set`,
		`{"level": 7}`:                         `config.level: a tenant does not set`,
		`{"nope": 1}`:                          `config.nope: unknown field`,
		`{"url": 7}`:                           `config.url: want a string`,
		`{"url": null}`:                        `config.url: want a string`,
		`{"quiet": {"from": "a", "at": "b"}}`:  `config.quiet.at: unknown field`,
		`{"nested": 1}`:                        `config.nested: want a map`,
		`{"routes": {"new": {"target": "x"}}}`: `config.routes.new: a tenant keeps`,
		`{"routes": []}`:                       `config.routes: want a map`,
		`{"steps": []}`:                        `config.steps: a tenant keeps`,
		`{"steps": [{"weight": 2}]}`:           `config.steps.0.weight: a tenant does not set`,
		`{"outer": {"weight": 2}}`:             `config.outer.weight: a tenant does not set`,
		`{"url": "http://seeded-secret"}`:      `the url is not https`,
	} {
		fake.Config("row", "acme", fields)
		_, err := conf(tenantsfake.As(t.Context(), "acme"))
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "seeded-secret") {
			t.Errorf("%s: %v, want %q", fields, err, want)
		}
	}
	if _, err := conf(tenantsfake.As(t.Context(), "globex")); err != nil {
		t.Errorf("another tenant: %v", err)
	}
}

// ConfigFor fails the fiber where the context has no config, or that of another type.
func TestConfigForOfAnotherConfigFails(t *testing.T) {
	r := kerneltest.New(t)
	_, tp := tenantsfake.New()
	kerneltest.Mount(r, tp)
	need := []kernel.Dep{kernel.Need(tenants.Key)}
	for _, tc := range []struct {
		p    kernel.Plugin
		want string
	}{
		{plugin.Define(plugin.Spec[config]{ID: "test/other", Inject: need, Apply: func(c *kernel.Context, _ *config) error {
			tenants.ConfigFor[tenantCfg](c)
			return nil
		}}), "the config of the row is a *plugin_test.config"},
		{kernel.Define(kernel.Plugin{ID: "test/bare", Inject: need, Apply: func(c *kernel.Context, _ any) error {
			tenants.ConfigFor[tenantCfg](c)
			return nil
		}}), "not that of a plugin.Define plugin"},
	} {
		if s, err := await(t, r.Plugin(tc.p, nil)); s != kernel.Failed || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: state %s, err %v; want %q", tc.p.ID, s, err, tc.want)
		}
	}
}
