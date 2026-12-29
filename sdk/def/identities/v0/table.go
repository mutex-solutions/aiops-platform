// SPDX-License-Identifier: Apache-2.0

package identities

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Guard runs one call of the verifier r under the guard that its owner keeps for the row of
// r: a cap, a breaker, a deadline and, with enter, the lease on the verifier's fiber, whose context
// is fiber: a call that outlasts it keeps the fiber from unloading (guard.While;
// 07-c4-plugin-sdk.md section 4.1). It returns nil when call returned nil, and an error when
// call failed or was not made. call does not panic. A refused credential is no failure of the row, or
// whoever sends bad ones would open its breaker: call returns nil for it. A guard that
// returns nil has waited for call.
type Guard func(ctx context.Context, r Registration, fiber context.Context, enter func() (leave func(), ok bool), call func(context.Context) error) error

// Table files the verifiers of one activation of a provider and asks them. It is the one
// registry that is not on tenants.Table, whose lookup is for the tenant of a handle: here the
// tenant is the answer, and no handle exists before it.
type Table struct {
	owner *kernel.Context
	guard Guard

	mu   sync.Mutex
	regs map[slot]*filed
}

type slot struct{ tenant, name string } // tenant is "" for the process

type filed struct {
	Registration
	c *kernel.Context
	v Verifier
}

// NewTable returns an empty table of the activation owner. Once that is released, a method
// returns kernel.ErrInactive or nothing.
func NewTable(owner *kernel.Context, g Guard) *Table {
	return &Table{owner: owner, guard: g, regs: map[slot]*filed{}}
}

// Register is Registry.Register. The tenant is the one of the tree that c is in, which the
// provider of tenants alone writes.
func (t *Table) Register(c *kernel.Context, name string, v Verifier) error {
	leave, ok := t.owner.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" || v == nil {
		return ErrName
	}
	h, _ := tenants.Scope.From(c)
	entry, _ := composition.RowOf(c)
	f := &filed{Registration: Registration{Tenant: h.Tenant(), Row: tenants.RowID(entry), Name: name}, c: c, v: v}
	at := slot{f.Tenant, name}
	return c.Effect(Label(name), func() (kernel.Disposer, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if held := t.regs[at]; held != nil {
			return nil, fmt.Errorf("%w: %q is of row %q", ErrName, name, held.Row)
		}
		t.regs[at] = f
		return func(context.Context) error {
			t.mu.Lock()
			defer t.mu.Unlock()
			delete(t.regs, at)
			return nil
		}, nil
	})
}

// Inventory is Registry.Inventory.
func (t *Table) Inventory() []Registration {
	leave, ok := t.owner.Enter()
	if !ok {
		return nil
	}
	defer leave()
	var out []Registration
	for _, f := range t.sorted() {
		out = append(out, f.Registration)
	}
	return out
}

func (t *Table) sorted() []*filed {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*filed, 0, len(t.regs))
	for _, f := range t.regs {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b *filed) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Tenant, b.Tenant)) })
	return out
}

// Ask asks every verifier that knows a credential of r for its claim (Registry.Verify). What
// it answers does not depend on their order: a refusal and a disagreement go before a
// verifier that cannot tell, and that before a claim, since the one that is away might have
// named another tenant.
//
// ponytail: it asks one after the other, so a request waits for the sum of the slow ones. Ask
// at once when a site has several verifiers that call out.
func (t *Table) Ask(ctx context.Context, r *http.Request) (Claim, error) {
	leave, ok := t.owner.Enter()
	if !ok {
		return Claim{}, kernel.ErrInactive
	}
	defer leave()
	var claim Claim
	var refused, away, odd []error
	by := ""
	for _, f := range t.sorted() {
		got, err := t.ask(ctx, f, r)
		switch {
		case ctx.Err() != nil:
			return Claim{}, ctx.Err()
		case err == ErrNotMine:
		case errors.Is(err, ErrNotMine):
			odd = append(odd, fmt.Errorf("%s: %w", f.Name, err))
		case errors.Is(err, ErrUnavailable):
			away = append(away, fmt.Errorf("%s: %w", f.Name, err))
		case err != nil:
			refused = append(refused, fmt.Errorf("%s: %w", f.Name, err))
		case f.Tenant != "" && got.Tenant != f.Tenant:
			refused = append(refused, fmt.Errorf("%s of the tenant %q vouches for %q", f.Name, f.Tenant, got.Tenant))
		case by == "":
			claim, by = got, f.Name
			if claim.Verifier = f.Row; f.Tenant != "" {
				claim.Verifier = "" // a row of a tenant's tree is no row of the site
			}
		case got.Tenant != claim.Tenant || got.PlatformSubject() != claim.PlatformSubject():
			refused = append(refused, fmt.Errorf("%s and %s disagree on the tenant or the subject", by, f.Name))
		default:
			claim.Verified, claim.Verifier = claim.Verified && got.Verified, ""
			if got.Permission != claim.Permission {
				claim.Permission = ""
			}
			if !slices.Equal(got.Groups, claim.Groups) {
				claim.Groups = nil
			}
		}
	}
	switch {
	case len(refused) > 0:
		return Claim{}, fmt.Errorf("%w: %w", ErrRejected, errors.Join(refused...))
	case len(away) > 0:
		return Claim{}, errors.Join(away...)
	case by == "":
		return Claim{}, errors.Join(append([]error{fmt.Errorf("%w: no verifier knows a credential of it", ErrRejected)}, odd...)...)
	}
	return claim, nil
}

// ask makes the call of one verifier that knows a credential of r, under the guard. An error
// of the guard, a failed call and one that panicked are ErrUnavailable. So is ErrUnsure, which
// the guard does not count.
func (t *Table) ask(ctx context.Context, f *filed, r *http.Request) (Claim, error) {
	var got Claim
	var said error
	if mine, err := f.mine(ctx, r); !mine {
		return Claim{}, err
	}
	err := t.guard(ctx, f.Registration, f.c.Std(), f.c.Enter, func(ctx context.Context) (err error) {
		defer panicked(&err)
		got, said = f.v.Verify(ctx, bare(ctx, r))
		if said != nil && (ctx.Err() != nil || errors.Is(said, ErrUnavailable) || errors.Is(said, kernel.ErrInactive)) {
			return said
		}
		return nil
	})
	if err == nil && errors.Is(said, ErrUnsure) {
		err = said
	}
	if err != nil {
		return Claim{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return got, said
}

// mine asks the verifier whether r carries a credential of its kind, and returns ErrNotMine
// where it does not, where its fiber is leaving and where it panicked: one that does not tell
// its own requests from the others may not end them all.
func (f *filed) mine(ctx context.Context, r *http.Request) (mine bool, err error) {
	leave, ok := f.c.Enter()
	if !ok {
		return false, ErrNotMine
	}
	defer leave()
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrNotMine, err)
		} else if !mine {
			err = ErrNotMine
		}
	}()
	defer panicked(&err)
	return f.v.Mine(ctx, bare(ctx, r)), nil
}

// panicked, deferred, turns a panic into *err. It names the type of the value and the place in
// the code, and not the value, which may be text that a verifier built from the credential.
func panicked(err *error) {
	p := recover()
	if p == nil {
		return
	}
	pcs := make([]uintptr, 16)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	at, more := frames.Next()
	for more && strings.HasPrefix(at.Function, "runtime.") {
		at, more = frames.Next()
	}
	*err = fmt.Errorf("the verifier panicked with a %T at %s:%d", p, path.Base(at.File), at.Line)
}

// bare returns a copy of r under ctx with no payload: a verifier reads no tenant from it,
// takes no byte of it from the handler, and changes no header that the handler reads.
func bare(ctx context.Context, r *http.Request) *http.Request {
	r = r.Clone(ctx)
	r.Body, r.GetBody, r.ContentLength, r.TransferEncoding, r.Trailer = http.NoBody, nil, 0, nil, nil
	r.Form, r.PostForm, r.MultipartForm = nil, nil, nil
	return r
}
