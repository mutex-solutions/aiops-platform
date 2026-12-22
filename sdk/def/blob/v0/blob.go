// SPDX-License-Identifier: Apache-2.0

// Package blob is the definition of objects under the caller's tenant and scope prefix,
// aiops/<tenant>/<plugin>/ (00-decisions.md:215; ADR-064 decision 16). Every call commits on
// its own: an object joins no sql transaction.
package blob

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the blob key, class -: open provider and consumer (ADR-064 decision 16).
var Key = kernel.NewKey[Blob]("blob", 0)

// Errors of the blob definition.
var (
	ErrKey            = errors.New("blob: invalid key")
	ErrTenantRequired = errors.New("blob: a tenant handle is required")
	// ErrTooLarge refuses an object past the bound of the provider's config.
	ErrTooLarge = errors.New("blob: the object is too large")
)

// The lengths of the longest key and of the longest of its segments between slashes, in
// bytes. A store that keeps a key as a path has the bound of a file name on each segment.
const (
	MaxKey     = 512
	MaxSegment = 255
)

// CheckKey checks what every provider refuses with ErrKey. A key is 1 to MaxKey bytes of
// UTF-8 without a control character, U+FFFE or U+FFFF, which no XML answer can hold, and none
// of its segments between slashes is longer than MaxSegment, or empty, "." or "..", which a
// store or a proxy may resolve to another key, or Reserved.
func CheckKey(key string) error {
	switch {
	case key == "" || len(key) > MaxKey:
		return fmt.Errorf("%w: %d bytes, want 1 to %d", ErrKey, len(key), MaxKey)
	case !utf8.ValidString(key):
		return fmt.Errorf("%w: not UTF-8", ErrKey)
	case strings.ContainsFunc(key, func(r rune) bool { return unicode.IsControl(r) || r == '\ufffe' || r == '\uffff' }):
		return fmt.Errorf("%w: %q holds a control character or a noncharacter", ErrKey, key)
	}
	for s := range strings.SplitSeq(key, "/") {
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("%w: %q has the segment %q", ErrKey, key, s)
		}
		if Reserved(s) {
			return fmt.Errorf("%w: %q has the segment %q, which a store keeps for itself", ErrKey, key, s)
		}
		if len(s) > MaxSegment {
			return fmt.Errorf("%w: a segment of %d bytes, want %d at most", ErrKey, len(s), MaxSegment)
		}
	}
	return nil
}

// Reserved reports whether a segment is the name of a folder that a store keeps for itself:
// .uploads, or a name that ends in .versions. A store that does so takes and gives an object
// in one and lists none, so a purge would leave it and Drained would not see it.
func Reserved(segment string) bool {
	return segment == ".uploads" || strings.HasSuffix(segment, ".versions")
}

// Blob is the blob view of one row. Its objects belong to the scope of that row, the
// installed artifact it mounts under or else its plugin, and to the tenant of the handle in
// ctx (ADR-064 decision 26). Without one a call is ErrTenantRequired. Every method but
// Drained returns kernel.ErrInactive once the provider is released.
//
// An object is held in memory whole, so its size has a bound, which the provider sets. A
// store that keeps a key as a path may refuse a/b beside a, so no caller uses both.
type Blob interface {
	// Put writes the object, or replaces it whole. A nil value is stored as an empty one.
	// After an error the object is the old one or the new one, never a part.
	Put(ctx context.Context, key string, value []byte) error
	// Get returns the object, and false when there is none.
	Get(ctx context.Context, key string) (value []byte, found bool, err error)
	// Delete removes the object. An absent one is no error.
	Delete(ctx context.Context, key string) error
	// Drained is true only when the provider holds no object of any scope or tenant
	// (ADR-064 decision 29). It takes no lease on the provider, so it answers from a
	// disposer after the provider quiesced.
	Drained(ctx context.Context) (bool, error)
}
