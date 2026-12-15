// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"errors"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The loader passes the loader definition's suite, as its fake does (T2,
// 07-c4-plugin-sdk.md).
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, s conformance.Setup) (*kernel.Root, *kernel.Fiber) {
		var mods []launch.CatalogEntry
		for id := range s.Plugins {
			mods = append(mods, launch.CatalogEntry{ID: id, Volatile: s.Volatile[id]})
		}
		o := fxOpt{role: s.Role, plugins: s.Plugins, modules: mods}
		if s.Remote != "" {
			o.remote = func(id string, report func(string)) (kernel.Plugin, error) {
				if s.Pending {
					report(s.Reason)
					return kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(kernel.NewKey[int]("conformance/waiting", 0))},
						Apply: func(*kernel.Context, any) error { return nil }}), nil
				}
				return kernel.Define(kernel.Plugin{ID: id, Apply: func(*kernel.Context, any) error {
					report(s.Reason)
					return errors.New("the underlying error is not the reason")
				}}), nil
			}
		}
		x := newFx(t, o)
		return x.root, x.fiber
	})
}
