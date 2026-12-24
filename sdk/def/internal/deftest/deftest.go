// SPDX-License-Identifier: Apache-2.0

// Package deftest holds helpers shared by the tests of the definitions. It
// imports the standard library, sdk/kernel, sdk/gate and the fakes that a check of a gate
// reads only. The bound kernel it builds
// is kernel.New with binding maps, which kerneltest never builds
// (07-c4-plugin-sdk.md:564), so a test can assert key classes. Parse reads a
// definition.yaml in its fixed layout, and Agree holds the file of a definition
// package to the package's Go declarations (ADR-060 decision 7).
package deftest

import (
	"context"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is a kernel.Config with test deadlines and the given binding maps.
func Config(providers, consumers kernel.Bindings) kernel.Config {
	const n = 64
	return kernel.Config{
		LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: n, EventWindow: n, ObserverQueue: n, OwnerInbox: n, TerminalLimit: n,
		Providers: providers, Consumers: consumers,
	}
}

// Bound builds a kernel with kernel.New, closed when the test ends.
func Bound(tb testing.TB, cfg kernel.Config) *kernel.Root {
	tb.Helper()
	r, err := kernel.New(cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

// Failure awaits f and returns its error; the fiber must be FAILED.
func Failure(tb testing.TB, f *kernel.Fiber) error {
	tb.Helper()
	err := f.Await(tb.Context())
	st, _ := f.State(tb.Context())
	if st != kernel.Failed || err == nil {
		tb.Fatalf("state = %s, err = %v, want FAILED with an error", st, err)
	}
	return err
}

// Active waits until f is ACTIVE, and fails the test when it fails or is not within a minute.
// Await alone returns for a PENDING fiber too: the provider of a need may withhold its key for
// now, as sql-postgres does whose database is slow to answer, and give it a moment later. That
// may also be between Await and State, which says LOADING then.
func Active(tb testing.TB, f *kernel.Fiber) {
	tb.Helper()
	for end := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		err := f.Await(tb.Context())
		st, _ := f.State(tb.Context())
		if st == kernel.Active && err == nil {
			return
		}
		if st == kernel.Failed || st == kernel.Disposed || err != nil || time.Now().After(end) {
			tb.Fatalf("state = %s, err = %v, want ACTIVE", st, err)
		}
	}
}

// Plugin builds a defined plugin whose Apply is apply.
func Plugin(id string, inject []kernel.Dep, provides []kernel.AnyKey, hooks []kernel.HookUse, apply func(*kernel.Context) error) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Inject: inject, Provides: provides, Hooks: hooks,
		Apply: func(c *kernel.Context, _ any) error { return apply(c) }})
}
