// SPDX-License-Identifier: Apache-2.0

// Package piipseudonym is the row pii-pseudonym of aiops-base, the bound provider of pii
// (00-decisions.md section 2.2; 03-c3-kernel.md section 8.5; ADR-066 decision 14). It puts a
// pseudonym in the place of each identifier that it finds: the kind and 80 bits of an HMAC under
// a salt of the tenant, which nothing turns back. The salt is a secret of the row. Without it no
// text leaves.
package piipseudonym

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"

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
	if err != nil {
		return "", fmt.Errorf("pii-pseudonym: the salt of the tenant: %w", err)
	}
	return r.scrubber.Scrub(ctx, salt, text)
}

const (
	// saltName is the name of the salt among the secrets of the row.
	saltName = "salt"
	// draft stands before a salt that a process of 0.1 wrote and did not live to write again without.
	draft = "draft "
)

// salt returns the salt of the tenant of ctx, which the first text of the tenant makes.
//
// The first texts of a tenant may come to several processes at once. PutIfAbsent lets one of their
// salts win, and every sender uses that one, so no identifier has two pseudonyms.
func (r *row) salt(ctx context.Context) ([]byte, error) {
	held, err := r.secrets.Get(ctx, saltName)
	if errors.Is(err, secrets.ErrNotFound) {
		made := make([]byte, scrub.SaltBytes)
		rand.Read(made)
		held, err = r.secrets.PutIfAbsent(ctx, saltName, made)
	}
	if err != nil {
		return nil, err
	}
	return saltOf(held)
}

// saltOf returns the salt in held and refuses what is none. The row never writes over what is there:
// a draft is read as the salt that a process of 0.1 would make of it, and whoever put another value
// there decides.
func saltOf(held []byte) ([]byte, error) {
	salt := held
	if len(held) == len(draft)+scrub.SaltBytes {
		salt = bytes.TrimPrefix(held, []byte(draft))
	}
	if len(salt) != scrub.SaltBytes {
		return nil, fmt.Errorf("the secret %s has %d bytes, want %d", saltName, len(held), scrub.SaltBytes)
	}
	return salt, nil
}
