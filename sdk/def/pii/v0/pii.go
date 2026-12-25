// SPDX-License-Identifier: Apache-2.0

// Package pii is the definition of the scrub that stands before every way out of the
// platform: to a model, a channel or a remote listener (00-decisions.md section 2.2;
// 03-c3-kernel.md section 8.5; ADR-066 decision 14). A dispatcher needs Key, so where nothing
// scrubs nothing leaves. A contribution returns raw output and never scrubs.
package pii

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the pii key, class P: provider-bound and with an open consumer side
// (00-decisions.md:228).
var Key = kernel.NewKey[PII]("pii", 0, kernel.ProviderBound())

// ErrTenantRequired refuses a call under a context that carries no tenant handle.
var ErrTenantRequired = errors.New("pii: a tenant handle is required")

// PII is what Key serves.
type PII interface {
	// Scrub returns text with a pseudonym in the place of each identifier that the provider
	// recognises, and the rest of it unchanged. The pseudonym of an identifier is the same
	// each time within the tenant of the handle in ctx, and another one in another tenant, so
	// what is scrubbed still correlates and joins no two tenants. Its form is "<kind>-" with 16 of the characters a to z and 2 to 7. It is not
	// scrubbed again: Scrub of what Scrub returned is that text.
	//
	// With an error the text is empty, and nothing of what was given may leave. No error holds
	// any of it. The errors are ErrTenantRequired, that of ctx, kernel.ErrInactive once the
	// provider is released, and any other where the provider cannot scrub now.
	Scrub(ctx context.Context, text string) (string, error)
}

// ScrubAll puts what p.Scrub returns in the place of each text, and stops at its first error, after
// which nothing of them may leave. An entity reference spells its parts escaped, so an identifier in
// one does not look like it: each part goes through the scrub as it is, and then the whole text.
func ScrubAll(ctx context.Context, p PII, texts ...*string) (err error) {
	for _, t := range texts {
		if ref, no := entity.Parse(*t); no == nil {
			parts := ref.Parts()
			for i := range parts {
				if parts[i], err = p.Scrub(ctx, parts[i]); err != nil {
					return err
				}
			}
			if ref, err = entity.New(ref.Kind(), parts...); err != nil {
				return err
			}
			*t = ref.String()
		}
		if *t, err = p.Scrub(ctx, *t); err != nil {
			return err
		}
	}
	return nil
}
