// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the kek definition (07-c4-plugin-sdk.md:1473;
// ADR-064 decision 14). A wrapped key is a random name under which the fake remembers the
// tenant and the data key, so nothing opens but what the fake wrapped. It imports the
// standard library, sdk/kernel and sdk/def only.
package fake

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// KeyID is the id of the key of every fake.
const KeyID = "fake"

type entry struct {
	tenant string
	dek    []byte
}

// Fake remembers what it wrapped, over every activation of its plugin.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	wrapped map[string]entry
}

// New returns the fake and the plugin that provides kek.Key. It takes no argument, so the
// generated cycle test mounts it.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{wrapped: map[string]entry{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/kek-fake",
		Provides: []kernel.AnyKey{kek.Key},
		Apply:    func(c *kernel.Context, _ any) error { return kek.Key.Provide(c, view{f, c}) },
	})
}

// Inventory returns nothing: a fake leaves no registration behind.
func (*Fake) Inventory() []string { return nil }

// Drained is what a provider registers with the launcher: true until the first Wrap.
func (f *Fake) Drained(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.wrapped) == 0, ctx.Err()
}

type view struct {
	f   *Fake
	act *kernel.Context
}

// tenant checks a call and returns the tenant of its handle and the end of its lease.
func (v view) tenant(ctx context.Context, method string) (string, func(), error) {
	v.f.Add(ctx, method)
	leave, ok := v.act.Enter()
	if !ok {
		return "", nil, fmt.Errorf("kek fake after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	err := ctx.Err()
	if err == nil && h.Tenant() == "" {
		err = kek.ErrTenantRequired
	}
	if err != nil {
		leave()
		return "", nil, err
	}
	return h.Tenant(), leave, nil
}

func (v view) Wrap(ctx context.Context, dek []byte) ([]byte, error) {
	tenant, leave, err := v.tenant(ctx, "Wrap")
	if err != nil {
		return nil, err
	}
	defer leave()
	if len(dek) == 0 {
		return nil, kek.ErrEmptyKey
	}
	name := rand.Text()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	v.f.wrapped[name] = entry{tenant, bytes.Clone(dek)}
	return []byte(name), nil
}

func (v view) Unwrap(ctx context.Context, wrapped []byte) ([]byte, error) {
	tenant, leave, err := v.tenant(ctx, "Unwrap")
	if err != nil {
		return nil, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	e, ok := v.f.wrapped[string(wrapped)]
	if !ok || e.tenant != tenant {
		return nil, kek.ErrWrapped
	}
	return bytes.Clone(e.dek), nil
}

func (v view) KeyID(wrapped []byte) (string, error) {
	leave, ok := v.act.Enter()
	if !ok {
		return "", fmt.Errorf("kek fake after release: %w", kernel.ErrInactive)
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if _, ok := v.f.wrapped[string(wrapped)]; !ok {
		return "", kek.ErrWrapped
	}
	return KeyID, nil
}

func (v view) Drained(ctx context.Context) (bool, error) { return v.f.Drained(ctx) }
