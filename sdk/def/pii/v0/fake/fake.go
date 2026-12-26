// SPDX-License-Identifier: Apache-2.0

// Package fake is the fixed map of the pii definition (07-c4-plugin-sdk.md section 8.1): it
// replaces the identifiers that the suite seeds, and those that a test adds with Put, and
// recognises no other. So no server may run on it, and the gate refuses it there. It imports
// the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// dashes are apart from the words of the key below: aiopsctl embeds this fake with the suites, and a
// constant would be the header of a private key in the release to whoever scans it.
var dashes = strings.Repeat("-", 5)

// seeds is the fixed map: one kind for each identifier.
var seeds = map[string]string{
	"alice.ng+oncall@mail.example.com": "email",
	"bob@example.org":                  "email",
	"+1 (202) 555-0142":                "phone",
	"+442079460958":                    "phone",
	"203.0.113.77":                     "ip",
	"2001:db8:4::a1":                   "ip",
	"mF_9.B5f-4.1JqM7xPqLw2":           "token",
	dashes + "BEGIN PRIVATE KEY" + dashes + "\nMC4CAQAwBQYDK2VwBCIEIFJPTkxZLUEtVEVTVC1TRUVE\n" + dashes + "END PRIVATE KEY" + dashes: "key",
}

// Seeds returns the fixed map, of which the suite puts each identifier into its texts.
func Seeds() map[string]string { return maps.Clone(seeds) }

// Fake holds the map and records its calls, over every activation of its plugin.
type Fake struct {
	calllog.Log

	mu    sync.Mutex
	kinds map[string]string
	fail  error
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and the plugin that provides pii.Key.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{kinds: Seeds()}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/pii-fake", Provides: []kernel.AnyKey{pii.Key},
		Apply: func(c *kernel.Context, _ any) error { return pii.Key.Provide(c, view{f, c}) }})
}

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// Put adds an identifier of kind to the map.
func (f *Fake) Put(identifier, kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds[identifier] = kind
}

// Fail makes every later call return err, until Fail(nil).
func (f *Fake) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = err
}

// Scrub is what the plugin does to a text of tenant: a fake of another definition that has to
// scrub calls it.
func (f *Fake) Scrub(tenant, text string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var pairs []string
	// The longer first, so that an identifier in another one does not break it.
	for _, id := range slices.SortedFunc(maps.Keys(f.kinds), func(a, b string) int { return cmp.Or(len(b)-len(a), cmp.Compare(a, b)) }) {
		sum := sha256.Sum256([]byte(tenant + "\x00" + f.kinds[id] + "\x00" + id))
		pairs = append(pairs, id, f.kinds[id]+"-"+strings.ToLower(base32.StdEncoding.EncodeToString(sum[:10])))
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) Scrub(ctx context.Context, text string) (string, error) {
	v.f.Add(ctx, "Scrub", []byte(text))
	leave, ok := v.act.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	v.f.mu.Lock()
	fail := v.f.fail
	v.f.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	switch {
	case h.Tenant() == "":
		return "", pii.ErrTenantRequired
	case ctx.Err() != nil:
		return "", ctx.Err()
	case fail != nil:
		return "", fail
	}
	return v.f.Scrub(h.Tenant(), text), nil
}
