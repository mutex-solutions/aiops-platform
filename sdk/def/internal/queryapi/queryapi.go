// SPDX-License-Identifier: Apache-2.0

// Package queryapi is what the two query definitions, metricsquery and logsquery, have in
// common: the errors, the bounds of a request, the envelope of an answer and the client that
// a provider asks a store with (07-c4-plugin-sdk.md §4.3). Each definition gives these names
// of its own, so nothing outside sdk/def imports the package.
package queryapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Errors of the two definitions. None holds a credential.
var (
	ErrTenantRequired = errors.New("query: a tenant handle is required")
	ErrRequest        = errors.New("query: malformed request")
	ErrQuery          = errors.New("query: the store refused the query")
	ErrDenied         = errors.New("query: the store takes no such credential")
	ErrBusy           = errors.New("query: the store takes no more queries now")
	ErrUnavailable    = errors.New("query: the store does not answer")
	ErrTooLarge       = errors.New("query: the answer is larger than the row reads")
	ErrAnswer         = errors.New("query: the answer is none of the dialect")
)

// MaxQuery is the length of the longest query text and matcher, in bytes. A request is a
// GET, and servers bound its first line.
const MaxQuery = 8 << 10

// maxReason is how much of the text of a store an error repeats, in bytes.
const maxReason = 300

// Call is one read of the HTTP API of a dialect: its path below the base of the API, which
// needs no escape, and its parameters.
type Call struct {
	Path   string     `json:"path"`
	Params url.Values `json:"params"`
}

// Ask sends a call to a store and returns the status and the body of the answer. An error
// is one of this package, of the context or of the kernel.
type Ask func(ctx context.Context, c Call) (status int, body []byte, err error)

// List is a list of names or values.
type List struct {
	Values []string
	// AtLimit says that the list holds as many values as the request allows, so the store
	// may hold more.
	AtLimit bool
	// Warnings are what the store says about the answer, in its words.
	Warnings []string
}

// Cut returns the first limit values of s, and whether they are that many.
func Cut[T any](s []T, limit int) ([]T, bool) { return s[:min(len(s), limit)], len(s) >= limit }

// CheckText refuses a query text or a matcher that no store can read.
func CheckText(q string) error {
	if strings.TrimSpace(q) == "" || len(q) > MaxQuery || !utf8.ValidString(q) {
		return fmt.Errorf("%w: a query is 1 to %d bytes of UTF-8 and not blank", ErrRequest, MaxQuery)
	}
	return nil
}

// CheckLabel refuses a name that is no label, and so nothing else reaches a path.
func CheckLabel(name string) error {
	for i, r := range name {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (i == 0 || r < '0' || r > '9') {
			name = ""
			break
		}
	}
	if name == "" || len(name) > MaxQuery {
		return fmt.Errorf("%w: a label is letters, digits and underscores, with no digit first", ErrRequest)
	}
	return nil
}

// Do sends c for the tenant of ctx and returns the data of the answer, nil for none, with
// the warnings of the store.
func Do(ctx context.Context, ask Ask, c Call) (data json.RawMessage, warnings []string, err error) {
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return nil, nil, ErrTenantRequired
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	status, body, err := ask(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	var env struct {
		Status   string          `json:"status"`
		Data     json.RawMessage `json:"data"`
		Error    string          `json:"error"`
		Warnings []string        `json:"warnings"`
		Infos    []string        `json:"infos"`
	}
	bad := json.Unmarshal(body, &env)
	if status != http.StatusOK {
		return nil, nil, refusal(status, cmp.Or(env.Error, string(body)))
	}
	if bad != nil || env.Status != "success" {
		return nil, nil, fmt.Errorf("%w: a body with no status success", ErrAnswer)
	}
	return env.Data, append(env.Warnings, env.Infos...), nil
}

// Decode reads the data of an answer into v.
func Decode(data json.RawMessage, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%w: %w", ErrAnswer, err)
	}
	return nil
}

// refusal is the error of an answer that is no 200. The text of a 401 or a 403 is left out: it
// is about the credential, which Server.Ask takes out of every other one.
func refusal(status int, reason string) error {
	kind := ErrUnavailable
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w (status %d)", ErrDenied, status)
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusRequestURITooLong, http.StatusUnprocessableEntity:
		kind = ErrQuery
	case http.StatusTooManyRequests:
		kind = ErrBusy
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxReason {
		reason = strings.ToValidUTF8(reason[:maxReason], "") + "..."
	}
	return fmt.Errorf("%w (status %d): %q", kind, status, reason)
}
