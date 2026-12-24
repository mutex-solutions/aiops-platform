// SPDX-License-Identifier: Apache-2.0

// Package calllog is the record of the tenants that a fake was called under, which each fake
// with a tenant-facing call embeds, and what a fake that holds entry points of a plugin calls
// them with. The generated two-tenant test reads the one through TenantCalls and starts the
// other through Drive(ctx), a method of the fake (sdk/testkit/twotenants; ADR-065 decision 16).
package calllog

import (
	"context"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Call is one recorded call. The type has no name of its own, so that a package outside
// sdk/def can name it too.
type Call = struct {
	Tenant string // of the handle, "" for none
	Method string
	Driven string // the tenant of the entry point whose context the call has, "" for none
	Holds  string // the tenant whose Text the call carries, when that is another one
}

// Log is the record of one fake, for it to embed. Its zero value is empty.
type Log struct {
	mu    sync.Mutex
	calls []Call
}

// Add records a call of method under the handle of ctx, with the data that it stores or
// sends. A fake calls it before it refuses the call.
func (l *Log) Add(ctx context.Context, method string, data ...[]byte) {
	h, _ := tenants.FromContext(ctx)
	driven, _ := ctx.Value(entryKey{}).(string)
	c := Call{Tenant: h.Tenant(), Method: method, Driven: driven, Holds: foreign(h.Tenant(), data...)}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, c)
}

// AddFor is Add for a call that joins a transaction, whose tenant is h.
func (l *Log) AddFor(h tenants.Handle, method string, data ...[]byte) {
	l.Add(tenants.With(context.Background(), h), method, data...)
}

// AddTenant is Add for a method that its definition admits with no tenant: it records a call
// under a tenant alone.
func (l *Log) AddTenant(ctx context.Context, method string, data ...[]byte) {
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" {
		l.Add(ctx, method, data...)
	}
}

// TenantCalls returns the calls so far, in order.
func (l *Log) TenantCalls() []Call {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Call(nil), l.calls...)
}

type entryKey struct{}

// Entry returns the context that Drive calls one entry point under: that of Drive, which
// carries the handle, for one second at most, since an entry point may wait for its end. A
// call that gets this context, or one derived from it, is recorded with the tenant.
func Entry(ctx context.Context) (context.Context, context.CancelFunc) {
	h, _ := tenants.FromContext(ctx)
	return context.WithTimeout(context.WithValue(ctx, entryKey{}, h.Tenant()), time.Second)
}

const mark, end = "two-tenant case of ", ";"

// Text is what Drive sends an entry point as its message or payload: a JSON object that names
// the tenant, so that it is found again where it does not belong.
func Text(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return `{"driven":"` + mark + h.Tenant() + end + `"}`
}

// Check fails when an answer that the entry point name gave under ctx holds the Text of
// another tenant.
func Check(ctx context.Context, name, answer string) error {
	h, _ := tenants.FromContext(ctx)
	if other := foreign(h.Tenant(), []byte(answer)); other != "" {
		return fmt.Errorf("the answer of %q to %s holds what %s sent", name, h.Tenant(), other)
	}
	return nil
}

// Row fails when row, a row of the tenant own as text, holds the Text of another tenant, as
// text or as the hex form of bytes.
func Row(own, table, row string) error {
	data := [][]byte{[]byte(row)}
	for _, h := range regexp.MustCompile(`\\x[0-9a-f]+`).FindAllString(row, -1) {
		b, _ := hex.DecodeString(h[strings.Index(h, "x")+1:])
		data = append(data, b)
	}
	if other := foreign(own, data...); other != "" {
		return fmt.Errorf("a row of %s in %s holds what %s sent", own, table, other)
	}
	return nil
}

// foreign returns the first tenant but own whose Text data holds, or "".
func foreign(own string, data ...[]byte) string {
	for _, b := range data {
		for _, rest := range strings.Split(string(b), mark)[1:] {
			if tenant, _, _ := strings.Cut(rest, end); tenant != own {
				return tenant
			}
		}
	}
	return ""
}
