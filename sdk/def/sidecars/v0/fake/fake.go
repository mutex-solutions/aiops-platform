// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the sidecars definition. This file is a
// stand-in: its provider admits no consumer that names an instance and answers every
// call with errNotBuilt, so that the suite and the tests of the fake, committed before
// it, build and fail. It imports the standard library, sdk/kernel and its definition
// only.
package fake

import (
	"errors"

	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var errNotBuilt = errors.New("sidecars fake: not built")

// Sidecars is the fake.
type Sidecars struct {
	// Recheck asks the kernel to run the availability check of sidecars again.
	Recheck func()
}

// Report is a report that the fake was given.
type Report struct{ Name, Attempt string }

// New returns the fake and the plugin that provides sidecars.Key.
func New() (*Sidecars, kernel.Plugin) {
	f := &Sidecars{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/sidecars-fake",
		Provides: []kernel.AnyKey{sidecars.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return sidecars.Key.Provide(c, standIn{}, kernel.Available(func(caller *kernel.Context) bool {
				return len(kernel.Intercepts[sidecars.Instances](caller, sidecars.Key)) == 0
			}))
		},
	})
}

// Set does nothing in the stand-in.
func (*Sidecars) Set(name, address, attempt string) {}

// Remove does nothing in the stand-in.
func (*Sidecars) Remove(name string) {}

// Reports returns nothing in the stand-in.
func (*Sidecars) Reports() []Report { return nil }

// Inventory returns nothing.
func (*Sidecars) Inventory() []string { return nil }

type standIn struct{}

func (standIn) Endpoint(string) (sidecars.Endpoint, error) { return sidecars.Endpoint{}, errNotBuilt }
func (standIn) Report(string, string)                      {}
