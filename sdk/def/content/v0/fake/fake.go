// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the content definition (07-c4-plugin-sdk.md section 8.1).
// A test says which files there are. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake answers as a test says, over every activation.
type Fake struct {
	calllog.Log

	mu    sync.Mutex
	files map[string]map[string]entry // by tenant, "" for the bundles and packs, and name
	down  map[string]bool             // the owners that cannot be read
}

type entry struct {
	content.File
	owner string
	book  *content.Runbook
}

// New returns the fake, which has no file, and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{files: map[string]map[string]entry{}, down: map[string]bool{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/content-fake", Provides: []kernel.AnyKey{content.Key},
		Apply: func(c *kernel.Context, _ any) error { return content.Key.Provide(c, view{f, c}) }})
}

// Carry adds the file path of owner, which is a bundle, a pack, or a source of the tenant where tenant
// is not empty. A runbook has book, whose Name and Link are filled in.
func (f *Fake) Carry(tenant, owner, path, data string, book *content.Runbook) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sum := sha256.Sum256([]byte(data))
	e := entry{File: content.File{Name: owner + "/" + path, Data: []byte(data), Revision: "sha256:" + hex.EncodeToString(sum[:])}, owner: owner}
	if tenant != "" {
		e.Name, e.Link = content.SourcePrefix+e.Name, "https://git.example.com/"+owner+"/"+path
	}
	if book != nil {
		b := *book
		b.Name, b.Link = e.Name, e.Link
		e.book = &b
	}
	if f.files[tenant] == nil {
		f.files[tenant] = map[string]entry{}
	}
	f.files[tenant][e.Name] = e
}

// Down has the files of owner not be read, or be read again.
func (f *Fake) Down(owner string, down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down[owner] = down
}

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f *Fake
	c *kernel.Context
}

func (v view) ask(ctx context.Context, method, data string, fn func(tenant string) error) error {
	v.f.AddTenant(ctx, method, []byte(data))
	leave, ok := v.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return fn(h.Tenant())
}

func (v view) Read(ctx context.Context, name string) (out *content.File, err error) {
	err = v.ask(ctx, "Read", name, func(tenant string) error {
		var found []entry
		page := strings.Contains(name, "://")
		for _, of := range []string{"", tenant} {
			for _, e := range v.f.files[of] {
				short := of == "" && !strings.Contains(e.owner, "/") && e.Name == e.owner+"/"+name
				if e.Name == name || short || page && e.Link == name {
					found = append(found, e)
				}
			}
		}
		switch {
		case len(found) == 0 && page:
			return content.ErrOutside
		case len(found) != 1:
			return fmt.Errorf("%w: %d have the name", content.ErrNotFound, len(found))
		case v.f.down[found[0].owner]:
			return content.ErrUnavailable
		}
		file := found[0].File
		file.Data = slices.Clone(file.Data)
		out = &file
		return nil
	})
	return out, err
}

func (v view) Runbooks(ctx context.Context, alerts []map[string]string) (out *content.Runbooks, err error) {
	err = v.ask(ctx, "Runbooks", fmt.Sprint(alerts), func(tenant string) error {
		var all []content.Runbook
		missing := map[string]bool{}
		for _, of := range []string{"", tenant} {
			for _, e := range v.f.files[of] {
				if v.f.down[e.owner] {
					missing["the content of "+e.owner+" cannot be read"] = true
				} else if e.book != nil {
					all = append(all, *e.book)
				}
			}
		}
		out = &content.Runbooks{List: content.Choose(all, alerts)}
		for m := range missing {
			out.Missing = append(out.Missing, m)
		}
		slices.Sort(out.Missing)
		return nil
	})
	return out, err
}
