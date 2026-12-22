// SPDX-License-Identifier: Apache-2.0

package conformance_test

import (
	"context"
	"errors"
	"testing"

	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The launcher asks Drained() in the disposer of its registration, so a provider that
// registers it before it opens its store answers from a store that is closed. Disposed
// tells the two orders apart (ADR-064 decision 30).
func TestDisposedAsksInThePlaceOfTheRegistration(t *testing.T) {
	for _, first := range []bool{true, false} {
		lf, lp := launchfake.New()
		root := kerneltest.New(t)
		site := conformance.NewSite(t, root)
		lf.TableFn = site.Table("conformance/provider")
		kerneltest.Mount(root, lp)
		open := false
		p := site.Provider(t, lf, kernel.Define(kernel.Plugin{ID: "conformance/provider", Provides: []kernel.AnyKey{kv.Key}, Inject: []kernel.Dep{kernel.Need(launch.DrainedKey)},
			Apply: func(c *kernel.Context, _ any) error {
				register := func() error {
					return launch.DrainedKey.Of(c).Register(c, kv.Key, func(context.Context) (bool, error) {
						if !open {
							return false, errors.New("the store is closed")
						}
						return true, nil
					})
				}
				if first {
					if err := register(); err != nil {
						return err
					}
				}
				open = true
				c.Defer("the store", func(context.Context) error { open = false; return nil })
				if !first {
					return register()
				}
				return nil
			}}), nil)
		if ok, err := p.Disposed(t); ok == first || (err != nil) != first {
			t.Errorf("registered before the store opened %t: Drained() in the disposer = %t, %v", first, ok, err)
		}
	}
}
