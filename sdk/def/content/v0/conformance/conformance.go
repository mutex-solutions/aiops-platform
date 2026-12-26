// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the content definition (07-c4-plugin-sdk.md section 8.2): a
// file is read as its owner wrote it, by its whole name, by its path alone where one bundle has it and
// by the page of a source; a runbook is found by the labels of an alert; the sources of a tenant are
// no other tenant's; and what cannot be read is said and never left out in silence. The package imports
// the standard library, sdk/kernel, definitions and their fakes only.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// File is one that an owner has. One with a Title is a runbook, whose Path is under runbooks/, and
// whose text the mount writes in the form of its provider out of the three other fields.
type File struct {
	Path, Text string
	Title      string
	Match      map[string][]string
}

// Env is the provider under test on its root.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Carry has owner carry the files, all of them at once: a bundle or a pack, or where tenant is not
	// empty a source of that tenant.
	Carry func(tenant, owner string, files ...File)
	// Down has the files of the source owner not be read, before any of them was.
	Down func(owner string)
}

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount func(t *testing.T) *Env) {
	t.Helper()
	start := func(t *testing.T) (*Env, content.Content) {
		e := mount(t)
		if err := e.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		deftest.Active(t, e.Provider)
		_, _, v := deftest.Consume(t, e.Root, content.Key)
		return e, v
	}
	names := func(l []content.Runbook) (out []string) {
		for _, b := range l {
			out = append(out, b.Name)
		}
		return out
	}
	rec := deftest.Ran(t, "content", "obligations")
	rec.Run(t, "read", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		e.Carry("", "base", File{Path: "rules/a.yaml", Text: "groups: []\n"}, File{Path: "personas/one.md", Text: "You are one."})
		e.Carry("", "other", File{Path: "rules/a.yaml", Text: "groups: [other]\n"})
		e.Carry("", "acme/connector-x", File{Path: "runbooks/host.md", Title: "The host of x", Text: "Ask x."}, File{Path: "labels.yaml", Text: "service: app\n"})
		for name, want := range map[string]struct{ name, text string }{
			"base/rules/a.yaml":                 {"base/rules/a.yaml", "groups: []\n"},
			"other/rules/a.yaml":                {"other/rules/a.yaml", "groups: [other]\n"},
			"personas/one.md":                   {"base/personas/one.md", "You are one."},
			"acme/connector-x/labels.yaml":      {"acme/connector-x/labels.yaml", "service: app\n"},
			"acme/connector-x/runbooks/host.md": {"acme/connector-x/runbooks/host.md", "Ask x."},
		} {
			got, err := v.Read(acme, name)
			if err != nil || got.Name != want.name || !strings.Contains(string(got.Data), want.text) || got.Revision == "" || got.Link != "" {
				t.Errorf("content/read: %s is %+v, %v; want %s with %q", name, got, err, want.name, want.text)
				continue
			}
			got.Data[0] = '!' // the bytes are the caller's
			if again, err := v.Read(acme, name); err != nil || again.Data[0] == '!' {
				t.Errorf("content/read: a caller changed %s for the next one: %v", name, err)
			}
		}
		// The path alone of a file that two bundles have is no name, and neither is that of a pack, whose
		// texts a third party wrote.
		for _, name := range []string{"rules/a.yaml", "labels.yaml", "runbooks/host.md", "base", "base/", "base/rules", "base/../base/rules/a.yaml", "/base/rules/a.yaml", "", "nobody/a.md", "source:none/a.md"} {
			if got, err := v.Read(acme, name); !errors.Is(err, content.ErrNotFound) || got != nil {
				t.Errorf("content/read: %q is %+v, %v; want ErrNotFound", name, got, err)
			}
		}
	})
	rec.Run(t, "runbooks", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		e.Carry("", "base", File{Path: "rules/a.yaml", Text: "groups: []\n"}, File{Path: "runbooks/any.md", Title: "By name alone", Text: "x"},
			File{Path: "runbooks/cart.md", Title: "The cart", Match: map[string][]string{"service": {"cart", "basket"}}, Text: "x"},
			File{Path: "runbooks/prod.md", Title: "The cart in prod", Match: map[string][]string{"service": {"cart"}, "cluster": {"prod"}}, Text: "x"})
		e.Carry("acme", "docs", File{Path: "runbooks/disk.md", Title: "A disk", Match: map[string][]string{"signal_type": {"saturation"}}, Text: "Look at the disk."})
		const any, cart, prod, disk = "base/runbooks/any.md", "base/runbooks/cart.md", "base/runbooks/prod.md", "source:docs/runbooks/disk.md"
		for what, c := range map[string]struct {
			alerts []map[string]string
			want   []string
		}{
			"with no alert":                {nil, []string{any, cart, prod, disk}},
			"the nearer first":             {[]map[string]string{{"service": "cart", "cluster": "prod"}}, []string{prod, cart}},
			"another value of one label":   {[]map[string]string{{"service": "basket", "cluster": "prod"}}, []string{cart}},
			"two alerts":                   {[]map[string]string{{"service": "pay"}, {"signal_type": "saturation"}, {"service": "basket"}}, []string{cart, disk}},
			"an alert that nothing is for": {[]map[string]string{{"service": "pay", "cluster": "prod"}}, nil},
		} {
			got, err := v.Runbooks(acme, c.alerts)
			if err != nil || !slices.Equal(names(got.List), c.want) || len(got.Missing) > 0 {
				t.Errorf("content/runbooks: %s: %+v, %v; want %v", what, got, err, c.want)
			}
		}
		all, err := v.Runbooks(acme, nil)
		if err != nil || len(all.List) != 4 {
			return
		}
		if b := all.List[1]; b.Title != "The cart" || !reflect.DeepEqual(b.Match, map[string][]string{"service": {"cart", "basket"}}) {
			t.Errorf("content/runbooks: %s is %+v", cart, b)
		}
		for _, b := range all.List { // each is read by its name
			if f, err := v.Read(acme, b.Name); err != nil || f.Name != b.Name || f.Link != b.Link {
				t.Errorf("content/runbooks: %s is read as %+v, %v", b.Name, f, err)
			}
		}
	})
	rec.Run(t, "sources", func(t *testing.T) {
		e, v := start(t)
		acme, globex := tenantsfake.As(t.Context(), "acme"), tenantsfake.As(t.Context(), "globex")
		e.Carry("acme", "docs", File{Path: "runbooks/disk.md", Title: "A disk", Match: map[string][]string{"service": {"cart"}}, Text: "of acme"})
		const name = "source:docs/runbooks/disk.md"
		if got, err := v.Runbooks(globex, nil); err != nil || len(got.List) != 0 {
			t.Errorf("content/sources: a tenant with no source has %+v, %v", got, err)
		}
		if got, err := v.Read(globex, name); !errors.Is(err, content.ErrNotFound) {
			t.Errorf("content/sources: a tenant with no source reads %+v, %v", got, err)
		}
		e.Carry("globex", "docs", File{Path: "runbooks/disk.md", Title: "A disk", Match: map[string][]string{"service": {"cart"}}, Text: "of globex"})
		for who, ctx := range map[string]context.Context{"acme": acme, "globex": globex} {
			got, err := v.Read(ctx, name)
			if err != nil || !strings.Contains(string(got.Data), "of "+who) || got.Link == "" {
				t.Errorf("content/sources: the runbook of %s is %+v, %v", who, got, err)
				continue
			}
			page, err := v.Read(ctx, got.Link)
			if err != nil || page.Name != name || string(page.Data) != string(got.Data) {
				t.Errorf("content/sources: the page %s is %+v, %v; want the runbook", got.Link, page, err)
			}
		}
		if got, err := v.Read(acme, "https://elsewhere.example.com/runbook.md"); !errors.Is(err, content.ErrOutside) || got != nil {
			t.Errorf("content/sources: an address of no source is %+v, %v; want ErrOutside", got, err)
		}
	})
	rec.Run(t, "what cannot be read", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		match := map[string][]string{"service": {"cart"}}
		e.Carry("", "base", File{Path: "runbooks/cart.md", Title: "The cart", Match: match, Text: "x"})
		e.Carry("acme", "docs", File{Path: "runbooks/disk.md", Title: "A disk", Match: match, Text: "x"})
		e.Down("docs")
		got, err := v.Runbooks(acme, []map[string]string{{"service": "cart"}})
		if err != nil || !slices.Equal(names(got.List), []string{"base/runbooks/cart.md"}) || len(got.Missing) != 1 || !strings.Contains(got.Missing[0], "docs") || strings.Contains(got.Missing[0], "\n") {
			t.Errorf("content/what cannot be read: with a source down there is %+v, %v; want the others and one line on it", got, err)
		}
		if f, err := v.Read(acme, "source:docs/runbooks/disk.md"); !errors.Is(err, content.ErrUnavailable) || f != nil {
			t.Errorf("content/what cannot be read: a file of it is %+v, %v; want ErrUnavailable", f, err)
		}
	})
	rec.Run(t, "refusals", func(t *testing.T) {
		e, v := start(t)
		each := func(what string, ctx context.Context, want error) {
			t.Helper()
			_, err := v.Read(ctx, "a/b.md")
			_, err2 := v.Runbooks(ctx, nil)
			if !errors.Is(err, want) || !errors.Is(err2, want) {
				t.Errorf("content/refusals: %s: %v and %v, want %v", what, err, err2, want)
			}
		}
		each("a call with no handle", t.Context(), tenants.ErrNoTenant)
		ended, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
		cancel()
		each("a call under an ended context", ended, context.Canceled)
		deftest.Dispose(t, e.Root, e.Provider)
		each("a call after the provider was disposed", tenantsfake.As(t.Context(), "acme"), kernel.ErrInactive)
	})
}
