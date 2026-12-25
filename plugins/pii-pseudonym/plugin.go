// SPDX-License-Identifier: Apache-2.0

// Package piipseudonym is the row pii-pseudonym of aiops-base, the bound provider of pii
// (00-decisions.md section 2.2; 03-c3-kernel.md section 8.5; ADR-066 decision 14). It puts a
// pseudonym in the place of each identifier that it finds: the kind and 80 bits of an HMAC under
// a salt of the tenant, which nothing turns back. The salt is a secret of the row. Without it no
// text leaves.
package piipseudonym

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym/internal/scrub"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/pii-pseudonym"

// Config is the row config.
type Config struct {
	// Patterns add identifiers of the site to those that the row knows by itself: e-mail
	// addresses, telephone numbers, IP addresses, bearer tokens and key material. What a pattern
	// matches, in the syntax of RE2, gets a pseudonym of its kind.
	Patterns []scrub.Pattern `json:"patterns"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(secrets.Key)},
	Provides: []kernel.AnyKey{pii.Key},
	Durable:  durable.Spec{Secrets: true},
	Validate: func(cfg *Config) error { _, err := scrub.New(cfg.Patterns); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		s, err := scrub.New(cfg.Patterns)
		if err != nil {
			return err
		}
		return pii.Key.Provide(c, &row{act: c, secrets: secrets.Key.Of(c), scrubber: s})
	},
})

type row struct {
	act      *kernel.Context
	secrets  secrets.Secrets
	scrubber *scrub.Scrubber
}

// Scrub reads the salt first, for a text with no identifier too, and each time: so a salt that
// is rotated or purged counts from the next call on, in every process of the site.
//
// ponytail: that is one read of secrets for each text. Hold the salt for a bounded time, as
// secrets holds a data key, when a run of the model gateway shows it.
func (r *row) Scrub(ctx context.Context, text string) (string, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return "", fmt.Errorf("pii-pseudonym after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return "", pii.ErrTenantRequired
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	salt, err := r.salt(ctx)
	for try := 1; try < 5 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil; try++ { // its draft was later than settle
		salt, err = r.salt(ctx)
	}
	if err != nil {
		return "", fmt.Errorf("pii-pseudonym: the salt of the tenant: %w", err)
	}
	return r.scrubber.Scrub(ctx, salt, text)
}

const (
	// saltName is the name of the salt among the secrets of the row.
	saltName = "salt"
	// draft stands before a salt that another process may still replace.
	draft = "draft "
	// settle is how long a first writer may take, and so how long a draft may change.
	settle = 300 * time.Millisecond
)

// salt returns the salt of the tenant of ctx, which the first text of the tenant makes.
//
// secrets has no write that spares what is there, and the first texts of a tenant may come to
// several processes at once, which have to use one salt. So it is written as a draft, and only within
// settle of the read that found none: settle after a draft is seen, the one that is there is the salt.
//
// ponytail: a database that applies a write after its deadline breaks the bound, and gives the texts
// of that moment pseudonyms of their own. A write of secrets that spares what is there is the cure.
func (r *row) salt(ctx context.Context) ([]byte, error) {
	read := time.Now()
	held, err := r.secrets.Get(ctx, saltName)
	if errors.Is(err, secrets.ErrNotFound) {
		held = append([]byte(draft), make([]byte, scrub.SaltBytes)...)
		rand.Read(held[len(draft):])
		within, cancel := context.WithDeadline(ctx, read.Add(settle))
		err = r.secrets.Put(within, saltName, held)
		cancel()
	}
	if err != nil {
		return nil, err
	}
	if salt, isDraft := settled(held); !isDraft {
		return salt, invalid(salt)
	}
	select {
	case <-time.After(settle):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if held, err = r.secrets.Get(ctx, saltName); err != nil {
		return nil, err
	}
	salt, isDraft := settled(held)
	if err := invalid(salt); err != nil || !isDraft {
		return salt, err
	}
	return salt, r.secrets.Put(ctx, saltName, salt)
}

// settled returns the salt in held, and whether it is a draft.
func settled(held []byte) (salt []byte, isDraft bool) {
	if len(held) == len(draft)+scrub.SaltBytes && string(held[:len(draft)]) == draft {
		return held[len(draft):], true
	}
	return held, false
}

// invalid refuses what is no salt. The row never writes over it: whoever put it there decides.
func invalid(salt []byte) error {
	if len(salt) != scrub.SaltBytes {
		return fmt.Errorf("the secret %s has %d bytes, want %d", saltName, len(salt), scrub.SaltBytes)
	}
	return nil
}
