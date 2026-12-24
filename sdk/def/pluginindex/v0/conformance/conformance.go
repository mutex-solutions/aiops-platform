// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the pluginindex definition: the version that an index
// lists, one index for one request, and nothing where the site names none (ADR-067 decision 14;
// 07-c4-plugin-sdk.md section 8.2). That a document is verified before it is parsed is what the
// suite of operations proves. Each case mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Listed is an index that trust.yaml names with the patterns IDs, and what it lists: each version
// of an entry, the newest first, and for a renamed entry one Found with no Version.
type Listed struct {
	Name string
	IDs  []string
	Has  []operations.Found
}

// Mount mounts on a root of its own a provider for a site that trusts the indexes xs, and returns
// the root and the fiber of the provider, ACTIVE.
type Mount func(t *testing.T, xs []Listed) (*kernel.Root, *kernel.Fiber)

// found is a version as the index lists it, which is all that it says of it.
func found(index, id, version, title string) operations.Found {
	f := operations.Found{Index: index, ID: id, Title: title, Description: "What " + title + " does.", Version: version}
	if version != "" {
		sum := fmt.Sprintf("sha256:%064x", version)
		f.Spec, f.ManifestDigest = "oci://registry.example/"+id+"@"+sum, sum
		f.License, f.Runtimes, f.Systems, f.Release, f.Status = "Apache-2.0", []string{"remote"}, []string{"x"}, "0.1.0", "gate-passed"
	}
	return f
}

// Indexes are the two indexes of the cases: both may list beta/hours, and site does not.
func Indexes() []Listed {
	old := found("project", "acme/old", "", "Acme old logs")
	old.RenamedTo = "acme/logs"
	return []Listed{
		{Name: "project", IDs: []string{"acme/*", "beta/hours"}, Has: []operations.Found{
			found("project", "acme/logs", "0.2.0", "Acme connector for X"), found("project", "acme/logs", "0.1.0", "Acme connector for X"), old,
			found("project", "beta/hours", "0.3.0", "Beta hours for X"), found("project", "gamma/beyond", "0.1.0", "Gamma for X")}},
		{Name: "site", IDs: []string{"beta/*"}, Has: []operations.Found{found("site", "beta/days", "0.4.0", "Beta days for X")}},
	}
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "pluginindex", "obligations", "guard")
	use := func(t *testing.T, xs []Listed) *user {
		u := &user{}
		u.root, u.provider = mount(t, xs)
		_, u.c, u.idx = deftest.Consume(t, u.root, pluginindex.Key)
		return u
	}
	has := func(i, j int) operations.Found { return Indexes()[i].Has[j] }
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "pluginindex.O1 a site that names no index has none to read", func(t *testing.T) {
			u := use(t, nil)
			if f, err := u.idx.Resolve(t.Context(), "acme/logs", "0.1.0", ""); !errors.Is(err, pluginindex.ErrNoIndex) || !reflect.DeepEqual(f, operations.Found{}) {
				t.Errorf("Resolve = %+v, %v; want ErrNoIndex", f, err)
			}
			if fs, err := u.idx.Search(t.Context(), ""); !errors.Is(err, pluginindex.ErrNoIndex) || len(fs) != 0 {
				t.Errorf("Search = %+v, %v; want ErrNoIndex", fs, err)
			}
		})
		rec.Run(t, "pluginindex.O2 a version is what the index lists, and with none the newest", func(t *testing.T) {
			u := use(t, Indexes())
			for _, c := range []struct {
				version, index string
				want           operations.Found
			}{{"0.1.0", "", has(0, 1)}, {"0.2.0", "project", has(0, 0)}, {"", "", has(0, 0)}} {
				if f, err := u.idx.Resolve(t.Context(), "acme/logs", c.version, c.index); err != nil || !reflect.DeepEqual(f, c.want) {
					t.Errorf("Resolve(%q, %q) = %+v, %v; want %+v", c.version, c.index, f, err, c.want)
				}
			}
			for _, r := range [][3]string{{"acme/logs", "0.9.0", ""}, {"acme/none", "", ""}, {"gamma/beyond", "0.1.0", ""}, {"gamma/beyond", "0.1.0", "project"}} {
				if f, err := u.idx.Resolve(t.Context(), r[0], r[1], r[2]); !errors.Is(err, operations.ErrRefused) || f.Spec != "" {
					t.Errorf("Resolve(%q) = %+v, %v; want ErrRefused", r, f, err)
				}
			}
		})
		rec.Run(t, "pluginindex.O3 an id that two indexes may list needs the name of one, and none falls through", func(t *testing.T) {
			u := use(t, Indexes())
			if f, err := u.idx.Resolve(t.Context(), "beta/hours", "0.3.0", ""); !errors.Is(err, operations.ErrUsage) || errors.Is(err, pluginindex.ErrNoIndex) || !strings.Contains(err.Error(), "project and site") {
				t.Errorf("no name = %+v, %v; want ErrUsage naming both", f, err)
			}
			if f, err := u.idx.Resolve(t.Context(), "beta/hours", "0.3.0", "project"); err != nil || !reflect.DeepEqual(f, has(0, 3)) {
				t.Errorf("project = %+v, %v; want %+v", f, err, has(0, 3))
			}
			if f, err := u.idx.Resolve(t.Context(), "beta/hours", "0.3.0", "site"); !errors.Is(err, operations.ErrRefused) || f.Spec != "" {
				t.Errorf("site, which does not list it = %+v, %v; want ErrRefused", f, err)
			}
			if f, err := u.idx.Resolve(t.Context(), "beta/hours", "0.3.0", "public"); !errors.Is(err, operations.ErrUsage) || f.Spec != "" {
				t.Errorf("a name that trust.yaml has not = %+v, %v; want ErrUsage", f, err)
			}
		})
		rec.Run(t, "pluginindex.O4 a rename is followed and said", func(t *testing.T) {
			want := has(0, 0)
			want.RenamedFrom = "acme/old"
			if f, err := use(t, Indexes()).idx.Resolve(t.Context(), "acme/old", "", ""); err != nil || !reflect.DeepEqual(f, want) {
				t.Errorf("Resolve = %+v, %v; want %+v", f, err, want)
			}
		})
		rec.Run(t, "pluginindex.O5 a search finds the newest version by id, title and system", func(t *testing.T) {
			u := use(t, Indexes())
			for query, want := range map[string][]operations.Found{"": {has(0, 0), has(0, 2), has(0, 3), has(1, 0)}, "LOGS": {has(0, 0), has(0, 2)},
				"connector for": {has(0, 0)}, "x": {has(0, 0), has(0, 3), has(1, 0)}, "gamma": nil} {
				fs, err := u.idx.Search(t.Context(), query)
				if err != nil || len(fs) != len(want) || len(want) > 0 && !reflect.DeepEqual(fs, want) {
					t.Errorf("Search(%q) = %+v, %v; want %+v", query, fs, err, want)
				}
			}
			fs, _ := u.idx.Search(t.Context(), "")
			for _, f := range fs { // what it returns is the caller's
				for _, list := range [][]string{f.Runtimes, f.Systems} {
					for i := range list {
						list[i] = "changed"
					}
				}
			}
			if fs, err := u.idx.Search(t.Context(), "connector for"); err != nil || !reflect.DeepEqual(fs, []operations.Found{has(0, 0)}) {
				t.Errorf("after the caller changed what it got = %+v, %v", fs, err)
			}
		})
		rec.Run(t, "pluginindex.O6 what names no version of a plugin is a usage error", func(t *testing.T) {
			u := use(t, Indexes())
			for _, r := range [][2]string{{"acme", ""}, {"", ""}, {"acme/logs", "latest"}, {"acme/logs@0.1.0", ""}, {"acme/logs@0.1.0", "0.1.0"}, {"oci://registry.example/acme/logs", ""}} {
				if f, err := u.idx.Resolve(t.Context(), r[0], r[1], ""); !errors.Is(err, operations.ErrUsage) || f.Spec != "" {
					t.Errorf("Resolve(%q) = %+v, %v; want ErrUsage", r, f, err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := u.idx.Search(ctx, ""); err == nil {
				t.Error("Search under an ended context gave no error")
			}
			if f, err := u.idx.Resolve(ctx, "acme/logs", "", ""); err == nil || f.Spec != "" {
				t.Errorf("Resolve under an ended context = %+v, %v; want its error", f, err)
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "pluginindex.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			u := use(t, Indexes())
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { pluginindex.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("the key = %v, want ErrInactive", err)
			}
			if fs, err := u.idx.Search(t.Context(), ""); !errors.Is(err, kernel.ErrInactive) || len(fs) != 0 {
				t.Errorf("Search = %v, %v; want ErrInactive", fs, err)
			}
			if _, err := u.idx.Resolve(t.Context(), "acme/logs", "", ""); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Resolve = %v; want ErrInactive", err)
			}
		})
		rec.Run(t, "pluginindex.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[pluginindex.Index](use(t, nil).idx); len(doors) > 0 {
				t.Errorf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

type user struct {
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	idx      pluginindex.Index
}
