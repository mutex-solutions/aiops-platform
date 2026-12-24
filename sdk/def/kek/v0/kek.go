// SPDX-License-Identifier: Apache-2.0

// Package kek is the definition of the key that wraps the data key of each tenant
// (00-decisions.md:218 and §5.4; ADR-064 decision 14).
package kek

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the kek key, class PC: provider-bound and consumer-bound (00-decisions.md:218).
var Key = kernel.NewKey[KEK]("kek", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// Errors of the kek definition. No error holds a key.
var (
	// ErrTenantRequired refuses a call under a context that carries no tenant handle.
	ErrTenantRequired = errors.New("kek: a tenant handle is required")
	// ErrEmptyKey refuses to wrap a data key of no bytes.
	ErrEmptyKey = errors.New("kek: the data key is empty")
	// ErrWrapped refuses a wrapped key that does not open.
	ErrWrapped = errors.New("kek: the wrapped key is damaged or of another tenant or key")
)

// KEK is the kek view. The tenant of each call is that of the handle in its context. Every
// method but Drained returns kernel.ErrInactive once the provider is released.
type KEK interface {
	// Wrap returns the data key dek of the tenant, sealed under the key of the provider.
	Wrap(ctx context.Context, dek []byte) ([]byte, error)
	// Unwrap returns the data key that Wrap was given for the same tenant.
	Unwrap(ctx context.Context, wrapped []byte) ([]byte, error)
	// KeyID names the key that wrapped, a result of Wrap, was sealed under. It reads the id
	// from the bytes, so the two cannot disagree, and says nothing of whether they open.
	KeyID(wrapped []byte) (string, error)
	// Drained is true only when no stored data key is wrapped under a key that this provider
	// alone holds (ADR-064 decision 29). It takes no lease on the provider, so it answers
	// from a disposer after the provider quiesced.
	Drained(ctx context.Context) (bool, error)
}
