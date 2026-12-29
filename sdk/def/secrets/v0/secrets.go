// SPDX-License-Identifier: Apache-2.0

// Package secrets is the definition of the secrets that a row keeps for itself, each under
// one tenant and one name (00-decisions.md:218; ADR-064 decision 13).
package secrets

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the secrets key, class P: provider-bound and with an open consumer side
// (00-decisions.md:218).
var Key = kernel.NewKey[Secrets]("secrets", 0, kernel.ProviderBound())

// Errors of the secrets definition. No error holds a value or a key.
var (
	// ErrNotFound reports that the scope of the row holds no secret of that name for the
	// tenant. A secret of another scope reads the same.
	ErrNotFound = errors.New("secrets: no secret of that name")
	// ErrNameRequired refuses a name that CheckName refuses.
	ErrNameRequired = errors.New("secrets: a name is required, 1 to 512 bytes of UTF-8 with no control character")
	// ErrTenantRequired refuses a call under a context that carries no tenant handle.
	ErrTenantRequired = errors.New("secrets: a tenant handle is required")
	// ErrDamaged refuses a stored secret that does not open: it was changed, it was written
	// for another tenant, scope or name, or the key that it is under does not open.
	ErrDamaged = errors.New("secrets: the stored secret does not open")
)

// Secrets is the secrets view of one row. Its secrets belong to the scope of that row, the
// installed artifact it mounts under or else its plugin, and to one tenant, that of the
// handle in ctx (ADR-064 decisions 7 and 26). The scope is that of the row the view was
// resolved for, whatever ctx derives from, and no call takes one. Every method returns
// kernel.ErrInactive once the provider is released. A method commits on its own, and may be
// called in a transaction of sql.
//
// A provider that keeps an audit chain appends a record of each change to that of the tenant,
// in the commit of the write. So a caller whose own transaction has appended to that chain
// ends it first: each would wait for the other (audit.Audit.AppendTx).
type Secrets interface {
	// Get returns a copy of the secret, or ErrNotFound.
	Get(ctx context.Context, name string) ([]byte, error)
	// Put stores a copy of value under name in place of what is there. An empty value is a secret too.
	Put(ctx context.Context, name string, value []byte) error
	// PutIfAbsent is Put where there is no secret of that name, and changes none that is there. It
	// returns a copy of the one that is there after it, so callers at one time all get one value.
	PutIfAbsent(ctx context.Context, name string, value []byte) ([]byte, error)
	// Delete removes the secret. One that is not there is no error.
	Delete(ctx context.Context, name string) error
}

// Hide returns text with "[credential]" in the place of each of values: a server repeats the
// credential that it does not take, and no error of a client holds one. Each character counts as it
// is and as a quoted text or JSON escapes it. An empty value is none.
func Hide(text string, values ...string) string {
	values = slices.Clone(values)
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) }) // or one within another would leave the rest
	for _, v := range values {
		if v == "" {
			break
		}
		var p strings.Builder
		for _, c := range v {
			fmt.Fprintf(&p, `(?:\\*%s|`, regexp.QuoteMeta(string(c)))
			for _, u := range utf16.Encode([]rune{c}) {
				fmt.Fprintf(&p, `\\+u(?i:%04x)`, u)
			}
			p.WriteString(")")
		}
		text = regexp.MustCompile(p.String()).ReplaceAllLiteralString(text, "[credential]")
	}
	return text
}

const maxName = 512 // bytes

// CheckName is the rule of a name, which every provider applies: ErrNameRequired or nil.
func CheckName(name string) error {
	if name == "" || len(name) > maxName || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return ErrNameRequired
	}
	return nil
}
