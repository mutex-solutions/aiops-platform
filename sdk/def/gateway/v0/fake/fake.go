// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the gateway definition. A test gives it the keys
// of the next snapshot, makes the render that was asked for with Settle and says what each
// ready replica serves. It imports the standard library, sdk/kernel and sdk/def only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"

	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the renders of every activation of its plugin.
type Fake struct {
	mu       sync.Mutex
	asked    bool
	keys     []string
	renders  []string          // the versions, oldest first
	first    map[string]string // kid to version
	replicas []string          // the version of each ready replica
}

// New returns the fake and the plugin that provides gateway.Key. It takes no argument, so the
// generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{first: map[string]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/gateway-fake",
		Provides: []kernel.AnyKey{gateway.Key},
		Apply:    func(c *kernel.Context, _ any) error { return gateway.Key.Provide(c, view{f, c}) },
	})
}

// SetKeys sets the signing keys that the next render carries.
func (f *Fake) SetKeys(kids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = slices.Clone(kids)
}

// Settle makes the render that was asked for, if one was.
func (f *Fake) Settle() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.asked {
		return
	}
	f.asked = false
	version := "render-" + strconv.Itoa(len(f.renders)+1)
	f.renders = append(f.renders, version)
	for _, kid := range f.keys {
		if _, ok := f.first[kid]; !ok {
			f.first[kid] = version
		}
	}
}

// SetReplicas sets the version that each ready replica serves.
func (f *Fake) SetReplicas(versions ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replicas = slices.Clone(versions)
}

// Renders lists the versions of the renders that were made, oldest first.
func (f *Fake) Renders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.renders)
}

// Asked reports whether a render was asked for and is not made.
func (f *Fake) Asked() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

// Inventory returns nothing: the fake registers nothing. A render that was asked for is made
// also when the row that asked has left.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) enter(ctx context.Context) (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("gateway fake after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	v.f.mu.Lock()
	return func() { v.f.mu.Unlock(); leave() }, nil
}

func (v view) Render(ctx context.Context) error {
	leave, err := v.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	v.f.asked = true
	return nil
}

func (v view) Published(ctx context.Context, version string) (bool, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	made := slices.Index(v.f.renders, version)
	if made < 0 || len(v.f.replicas) == 0 {
		return false, nil
	}
	return !slices.ContainsFunc(v.f.replicas, func(r string) bool { return slices.Index(v.f.renders, r) < made }), nil
}

func (v view) Version(ctx context.Context, kid string) (string, bool, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return "", false, err
	}
	defer leave()
	version, ok := v.f.first[kid]
	return version, ok, nil
}
