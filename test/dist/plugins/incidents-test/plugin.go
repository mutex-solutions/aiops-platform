// SPDX-License-Identifier: Apache-2.0

// Package incidentstest is the test-distribution provider of incidents, until casefile provides it.
// Its config says which incidents each tenant has, and a plugin that finds a condition opens and
// resolves more. It starts no run, so it
// asks the gate of the definition about none. It is written apart from the fake of the definition,
// since the gate refuses every row of a binary that links a fake (ADR-060 decision 58).
package incidentstest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/incidents-test"

// Config is the row config.
type Config struct {
	Open []Held `json:"open"`
}

// Held is one open incident.
type Held struct {
	Tenant       string   `json:"tenant"`
	Key          string   `json:"key"`
	Fingerprints []string `json:"fingerprints"`
}

// Plugin is the test provider.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Provides: []kernel.AnyKey{incidents.Key},
	Apply: func(c *kernel.Context, cfg *Config) error {
		v := &view{c: c, n: len(cfg.Open), open: map[string][]held{}}
		for i, h := range cfg.Open {
			key, err := entity.Parse(h.Key)
			if err != nil {
				return fmt.Errorf("open[%d]: %w", i, err)
			}
			v.open[h.Tenant] = append(v.open[h.Tenant], held{incidents.Incident{ID: fmt.Sprint(i + 1), Key: key}, h.Fingerprints})
		}
		return incidents.Key.Provide(c, v)
	},
})

type held struct {
	incidents.Incident
	fingerprints []string
}

type view struct {
	c *kernel.Context

	mu   sync.Mutex
	n    int // of the incidents made
	open map[string][]held
}

// all returns the open incidents of the tenant of ctx.
func (v *view) all(ctx context.Context) ([]held, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return nil, tenants.ErrNoTenant
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.open[h.Tenant()]), ctx.Err()
}

// change runs fn on the open incidents of the tenant of ctx and keeps what it returns.
func (v *view) change(ctx context.Context, fn func([]held) []held) error {
	if _, err := v.all(ctx); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.open[h.Tenant()] = fn(v.open[h.Tenant()])
	return nil
}

func (v *view) Open(ctx context.Context, o incidents.Opening) (id string, err error) {
	if _, err := v.all(ctx); err != nil {
		return "", err
	}
	if err := o.Check(); err != nil {
		return "", err
	}
	err = v.change(ctx, func(all []held) []held {
		i := slices.IndexFunc(all, func(h held) bool { return h.Key == o.Key })
		if i < 0 {
			v.n++
			i, all = len(all), append(all, held{Incident: incidents.Incident{ID: fmt.Sprint(v.n), Key: o.Key}})
		}
		id = all[i].ID
		return all
	})
	return id, err
}

func (v *view) Resolve(ctx context.Context, key entity.Ref, _ string) error {
	return v.change(ctx, func(all []held) []held {
		return slices.DeleteFunc(all, func(h held) bool { return h.Key == key })
	})
}

func (v *view) find(ctx context.Context, is func(held) bool) (incidents.Incident, error) {
	all, err := v.all(ctx)
	if err != nil {
		return incidents.Incident{}, err
	}
	if i := slices.IndexFunc(all, is); i >= 0 {
		return all[i].Incident, nil
	}
	return incidents.Incident{}, incidents.ErrNotFound
}

func (v *view) Holding(ctx context.Context, fingerprint string) (incidents.Incident, error) {
	return v.find(ctx, func(h held) bool { return slices.Contains(h.fingerprints, fingerprint) })
}

func (v *view) On(ctx context.Context, key entity.Ref) (incidents.Incident, error) {
	return v.find(ctx, func(h held) bool { return h.Key == key })
}

func (v *view) CountOpen(ctx context.Context, kind entity.Kind) (n int, err error) {
	all, err := v.all(ctx)
	for _, h := range all {
		if h.Key.Kind() == kind {
			n++
		}
	}
	return n, err
}
