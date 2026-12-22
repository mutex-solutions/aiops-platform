// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"context"
	"errors"
	"testing"

	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// Disposed holds what Drained() answers in the disposer of its registration, where the
// launcher asks it, so a provider that opens its store after it registered is found out
// (ADR-064 decision 30).
func TestDisposedAsksInThePlaceOfTheRegistration(t *testing.T) {
	lf, lp := launchfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, lp)
	open := false
	env := &conformance.Env{Root: root}
	env.Mounts(t, lf, kernel.Define(kernel.Plugin{ID: "conformance/provider", Provides: []kernel.AnyKey{jobs.Key}, Inject: []kernel.Dep{kernel.Need(launch.DrainedKey)},
		Apply: func(c *kernel.Context, _ any) error {
			if err := launch.DrainedKey.Of(c).Register(c, jobs.Key, func(context.Context) (bool, error) {
				if !open {
					return false, errors.New("the store is closed")
				}
				return true, nil
			}); err != nil {
				return err
			}
			open = true
			c.Defer("the store", func(context.Context) error { open = false; return nil })
			return nil
		}}))
	if err := errors.Join(env.Provider.Dispose(t.Context()), env.Provider.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	if ok, err := env.Disposed(); ok || err == nil {
		t.Errorf("Drained() in the disposer = %t, %v; want the error of a closed store", ok, err)
	}
}
