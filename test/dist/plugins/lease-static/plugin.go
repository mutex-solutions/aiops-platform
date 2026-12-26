// SPDX-License-Identifier: Apache-2.0

// Package leasestatic is the test-distribution mechanism of credentials (ADR-066 decision 9). It makes
// up a credential for each call and is its own far end: Holds says whether a credential still opens
// anything. There is no target behind it, so a composition of S5 has a lease before any row of a
// release makes one.
package leasestatic

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/lease-static"

// Prefix begins every credential, so that a test finds one wherever it is written.
const Prefix = "lease-static-"

const life = 10 * time.Minute // which the provider cuts at the end of the token

// Config is the row config.
type Config struct {
	// Kinds are the kinds of target that the row serves, workload for none.
	Kinds []string `json:"kinds"`
}

// Plugin is the test mechanism.
var _, Plugin = New()

// Issuer is the far end: what it has made and not ended.
type Issuer struct {
	mu   sync.Mutex
	made map[call][]string
}

// call is what a credential is for. Who ends it knows no more.
type call struct {
	tenant, change string
	rollback       bool
}

// Holds reports whether value is the credential of a call that has not ended.
func (i *Issuer) Holds(tenant string, c changes.Claims, value []byte) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, v := range i.made[call{tenant, c.ChangeID, c.Rollback}] {
		if v == string(value) {
			return true
		}
	}
	return false
}

// New returns the plugin with an issuer of its own.
func New() (*Issuer, kernel.Plugin) {
	i := &Issuer{made: map[call][]string{}}
	return i, plugin.Define(plugin.Spec[Config]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(credentials.MechanismKey)},
		Registers: []kernel.AnyKey{credentials.MechanismKey},
		Validate: func(cfg *Config) error {
			for _, k := range cfg.Kinds {
				if !changes.TargetKind(k).Valid() {
					return errors.New("kinds holds a kind of target that is none")
				}
			}
			return nil
		},
		Apply: func(c *kernel.Context, cfg *Config) error {
			kinds := cfg.Kinds
			if len(kinds) == 0 {
				kinds = []string{"workload"}
			}
			for _, k := range kinds {
				if err := credentials.MechanismKey.Of(c).Register(c, changes.TargetKind(k), mechanism{c, i}); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

type mechanism struct {
	act *kernel.Context
	i   *Issuer
}

func (m mechanism) on(ctx context.Context, c changes.Claims, do func(call)) error {
	leave, ok := m.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _ := tenants.FromContext(ctx)
	m.i.mu.Lock()
	defer m.i.mu.Unlock()
	do(call{h.Tenant(), c.ChangeID, c.Rollback})
	return nil
}

func (m mechanism) Write(ctx context.Context, c changes.Claims) (l credentials.Lease, err error) {
	if !c.Expires.IsZero() && !time.Now().Before(c.Expires) {
		return l, changes.ErrToken
	}
	err = m.on(ctx, c, func(of call) {
		value := Prefix + rand.Text()
		m.i.made[of] = append(m.i.made[of], value)
		ends := time.Now().Add(life)
		if !c.Expires.IsZero() && c.Expires.Before(ends) {
			ends = c.Expires
		}
		l = credentials.Bare([]byte(value), ends)
	})
	return l, err
}

func (m mechanism) End(ctx context.Context, c changes.Claims) error {
	return m.on(ctx, c, func(of call) { delete(m.i.made, of) })
}
