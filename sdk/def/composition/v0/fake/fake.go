// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory composition service: a test commits generations
// with Commit and a consumer reads them through composition.Key
// (07-c4-plugin-sdk.md:1410). It imports the standard library, sdk/kernel and its
// definition only.
package fake

import (
	"context"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Reader is an in-memory composition.Reader.
type Reader struct {
	mu      sync.Mutex
	gens    map[composition.Scope]composition.Generation
	mounted map[composition.Scope][]composition.Row

	provider  *kernel.Context // the last activation, whose scope Under writes
	artifacts kernel.Audience
}

// origin is the fake's own origin scope: loader.OriginScope is written by the provider
// of the loader key alone, which this fake is not.
var origin = kernel.NewScope[string](composition.Key)

var _ composition.Reader = (*Reader)(nil)

// New returns an empty composition and the plugin that provides it under
// composition.Key. Each call returns a new plugin value. The plugin provides the
// methods of composition.Reader only: Commit is the test's (no side door,
// 07-c4-plugin-sdk.md §4.3).
func New() (*Reader, kernel.Plugin) {
	f := &Reader{gens: map[composition.Scope]composition.Generation{}, mounted: map[composition.Scope][]composition.Row{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/composition-fake",
		Provides: []kernel.AnyKey{composition.Key},
		Apply: func(c *kernel.Context, _ any) error {
			err := composition.Key.Provide(c, struct{ composition.Reader }{f})
			if err != nil {
				return err
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.provider = c
			f.artifacts, err = origin.Audience(c, func(string) bool { return true })
			return err
		},
	})
}

// Inventory is empty: a caller of composition only reads, so it leaves nothing
// behind (ADR-060 decision 12).
func (*Reader) Inventory() []string { return nil }

// Commit makes a copy of g the committed generation of its scope.
func (f *Reader) Commit(g composition.Generation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g.Rows, g.Unmounted, g.Uncomposed = clone(g.Rows), clone(g.Unmounted), slices.Clone(g.Uncomposed)
	f.gens[g.Scope] = g
	f.mounted[g.Scope] = clone(g.Rows)
}

// Uncommit takes the committed generation of scope back, as before the first commit.
func (f *Reader) Uncommit(scope composition.Scope) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.gens, scope)
}

// Mount sets the rows that the loader holds mounted now in scope, a candidate's
// included, beside the committed generation.
func (f *Reader) Mount(scope composition.Scope, rows []composition.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mounted[scope] = clone(rows)
}

// Committed returns a copy of the committed generation of scope.
func (f *Reader) Committed(scope composition.Scope) (composition.Generation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.gens[scope]
	g.Rows, g.Unmounted, g.Uncomposed = clone(g.Rows), clone(g.Unmounted), slices.Clone(g.Uncomposed)
	return g, ok
}

// Declaring returns the rows of the committed generation of scope that declare
// hook.
func (f *Reader) Declaring(scope composition.Scope, hook string) []composition.Row {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []composition.Row
	for _, r := range f.gens[scope].Rows {
		if slices.Contains(r.Hooks, hook) {
			out = append(out, r)
		}
	}
	return clone(out)
}

// Mounted returns a copy of the rows mounted now in scope.
func (f *Reader) Mounted(scope composition.Scope) []composition.Row {
	f.mu.Lock()
	defer f.mu.Unlock()
	return clone(f.mounted[scope])
}

// Under returns a context of the mounted fake that stands for the context of a row under
// the artifact id: a listener mounted from it is one that Artifacts reaches.
func (f *Reader) Under(id string) (*kernel.Context, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return origin.With(f.provider, id)
}

// UnderIn returns a context below tree, the one of the tree of a tenant, that stands for that of the
// copy of a row under the artifact id there: it has both scopes, as the loader leaves them (ADR-065
// decision 7).
func UnderIn(ctx context.Context, tree *kernel.Context, id string) (*kernel.Context, error) {
	f, p := New()
	if err := tree.Isolate(composition.Key).Plugin(p, nil).Await(ctx); err != nil {
		return nil, err
	}
	return f.Under(id)
}

// Artifacts returns the audience of the listeners mounted from a context of Under. It is
// the zero audience, kernel.Unscoped, until the plugin is mounted.
func (f *Reader) Artifacts() kernel.Audience {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.artifacts
}

// clone copies rows and the lists each row holds.
func clone(rows []composition.Row) []composition.Row {
	out := slices.Clone(rows)
	for i := range out {
		out[i].Hooks, out[i].Registrations = slices.Clone(out[i].Hooks), slices.Clone(out[i].Registrations)
		out[i].Registers = slices.Clone(out[i].Registers)
	}
	return out
}
