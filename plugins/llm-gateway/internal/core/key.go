// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	// term is how long the run of an instance outlives a replica that was killed. Its opener
	// renews it every third of that.
	term = 30 * time.Second
	// poll is how often a replica asks whether the runs whose calls it serves are still open.
	poll = time.Second

	keyPrefix = "aiops-vk."
	// issuer names the subjects of the keys, whose name at it is the instance.
	issuer = llm.KeyIssuer
)

func hashOf(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// bindingOf lets the subject of the key of instance through the check of http-server to the two
// routes of the surface, and to nothing else.
func bindingOf(instance string) tenants.Binding {
	return tenants.Binding{Subject: issuer + "#" + instance, Role: tenants.Harness}
}

func (v view) MakeKey(ctx context.Context, instance string) (string, error) {
	h, leave, err := v.g.enter(ctx)
	if err != nil {
		return "", err
	}
	defer leave()
	if err := llm.CheckInstance(instance); err != nil {
		return "", err
	}
	secret := make([]byte, 32)
	rand.Read(secret)
	key := keyPrefix + h.Tenant() + "." + base64.RawURLEncoding.EncodeToString(secret)
	// The binding first: what a failure leaves is one with no key, which lets nobody in.
	if err := v.g.tenants.PutBinding(ctx, bindingOf(instance)); err != nil {
		return "", err
	}
	if err := keyed(ctx, v.g, "llm_key.made", instance, putKey, state{Instance: instance, Hash: hashOf(key), Created: v.g.clk.Now()}); err != nil {
		return "", err
	}
	v.g.poke()
	return key, nil
}

// keyed writes or deletes the key of an instance with its record in the chain of the tenant. A key that is
// made anew voids the one before it while the binding of the instance stays as it is, so the record of
// that says nothing of it (ADR-012 decision 10).
func keyed[In, Out any](ctx context.Context, g *gateway, action, instance string, op sql.Operation[In, Out], in In) error {
	by, _ := identities.FromContext(ctx)
	return g.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, op, in); err != nil {
			return err
		}
		return g.audit.AppendTx(tx, audit.Record{Actor: by.Subject(), Action: action, Object: instance})
	})
}

func (v view) DropKey(ctx context.Context, instance string) error {
	_, leave, err := v.g.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	// The binding first: the directory refuses a caller who may not, before the key is touched.
	if err := v.g.tenants.DeleteBinding(ctx, bindingOf(instance)); err != nil {
		return err
	}
	if err := keyed(ctx, v.g, "llm_key.deleted", instance, dropKey, instanceKey{instance}); err != nil && !errors.Is(err, sql.ErrNotFound) {
		return err
	}
	v.g.poke()
	return nil
}

// makeKey answers an administrator with a new key for an instance of his tenant, in the place of the one
// that it had, and with what its process has to know of the models. The key is shown here alone.
func (g *gateway) makeKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	key, err := view{g}.MakeKey(r.Context(), r.PathValue("instance"))
	if err != nil {
		g.refuse(w, r, err)
		return
	}
	h, _ := tenants.FromContext(r.Context())
	models := map[llm.Tier]any{}
	for t, e := range g.Serves {
		models[t] = map[string]int64{"contextTokens": e.ContextTokens, "outputTokens": e.OutputTokens}
	}
	answer(w, http.StatusOK, map[string]any{"tenant": h.Tenant(), "instance": r.PathValue("instance"), "key": key, "models": models})
}

func (g *gateway) dropKey(w http.ResponseWriter, r *http.Request) {
	if err := (view{g}).DropKey(r.Context(), r.PathValue("instance")); err != nil {
		g.refuse(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *gateway) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, llm.ErrRun) {
		(&fault{http.StatusBadRequest, "instance", err.Error(), 0}).write(w)
		return
	}
	if errors.Is(err, tenants.ErrDenied) { // the directory asks again (ADR-073 decision 3)
		(&fault{http.StatusForbidden, "forbidden", "forbidden", 0}).write(w)
		return
	}
	g.log.WarnContext(r.Context(), "a key of an instance was neither made nor deleted", "error", err)
	(&fault{http.StatusInternalServerError, "failed", "the request failed", 0}).write(w)
}

// free takes the run off the row of its instance and off the list of those that are renewed, and
// brings the counts of the row to r. Where the key went away first, the meter has them.
func (g *gateway) free(ctx context.Context, r *run) error {
	var last state
	err := r.change(ctx, func(s *state) error { last, *s = *s, s.cleared(); return nil })
	r.mu.Lock()
	freed := r.freed
	r.mu.Unlock()
	if errors.Is(err, llm.ErrNoRun) {
		if err = nil; !freed {
			last, err = g.used(ctx, r.id)
		}
	}
	if err == nil && !freed {
		r.mu.Lock()
		r.s, r.freed = last, true
		r.mu.Unlock()
	}
	if err == nil {
		g.forget(r)
	}
	return err
}

// poke wakes watch.
func (g *gateway) poke() {
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

// watch looks after the runs until the row unloads, which ends them all: while any is open, it looks
// once in each poll.
func (g *gateway) watch(ctx context.Context) error {
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		for r := range g.open {
			r.end(fmt.Errorf("llm-gateway unloads: %w", kernel.ErrInactive))
		}
	}()
	for {
		if !g.look(ctx) {
			select {
			case <-g.wake:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		t, err := g.clk.After(g.act, poll)
		if err != nil { // the clock unloads, and this row with it
			<-ctx.Done()
			return nil
		}
		select {
		case <-t.C():
		case <-ctx.Done():
			t.Stop()
			return nil
		}
	}
}

// look renews the runs of instances that were opened here and frees those that ended with no Close,
// and ends the calls whose run is over on its own replica (ADR-003 decision 6). It forgets a run of no
// instance that has ended with no Close: the kernel calls no disposer for a run that it had not set up
// when the fiber of its opener began to leave. It reports whether there was any run.
//
// ponytail: one read a second for each run of an instance, one by one. An event of the run when a
// site has hundreds of external harnesses.
func (g *gateway) look(ctx context.Context) bool {
	var of []*run
	g.mu.Lock()
	open := maps.Clone(g.open)
	g.mu.Unlock()
	for r, instance := range open {
		if instance {
			of = append(of, r)
		} else if cause, rests := r.ended(); cause != nil && rests {
			g.forget(r)
		}
	}
	all, cancel := context.WithTimeout(ctx, term/3)
	defer cancel()
	for _, r := range of {
		now, ctx := g.clk.Now(), tenants.With(all, r.tenant)
		opener := r.scope != nil
		if cause, rests := r.ended(); cause != nil {
			if opener && rests { // its last request is settled first
				if err := g.free(ctx, r); err != nil && ctx.Err() == nil {
					g.log.WarnContext(ctx, "the run of an instance has ended and its row still holds it, until its time is up", "error", err)
				}
			}
			continue
		}
		s, err := exec(ctx, g, getKey, instanceKey{r.id.Instance})
		if err == nil && opener && s.Opening == r.id.Opening && s.Until.Sub(now) < 2*term/3 {
			_, err = exec(ctx, g, renewKey, renewal{r.id.Instance, r.id.Opening, now.Add(term)})
		}
		switch {
		case errors.Is(err, sql.ErrNotFound), err == nil && s.Opening != r.id.Opening:
			r.end(llm.ErrNoRun)
		case err == nil:
			r.seen = now
		case now.Sub(r.seen) > term: // nobody says that the run is open
			r.end(llm.ErrNoRun)
		}
	}
	return len(open) > 0
}

// verifier says which instance of which tenant a key is of (ADR-012 decision 14). The key names its
// tenant, and the row of that tenant that holds its hash proves it.
type verifier struct {
	g    *gateway
	c    *kernel.Context
	mint tenants.Mint
}

// keysOf returns the keys that r carries, in any of its Authorization headers.
func keysOf(r *http.Request) (keys []string) {
	for _, h := range r.Header.Values("Authorization") {
		scheme, key, _ := strings.Cut(h, " ")
		if key = strings.TrimSpace(key); strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(key, keyPrefix) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (verifier) Mine(_ context.Context, r *http.Request) bool { return len(keysOf(r)) > 0 }

func (v verifier) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	keys := keysOf(r)
	if len(keys) == 0 {
		return identities.Claim{}, identities.ErrNotMine
	}
	unknown := errors.New("the key is of no instance") // and no more is said of why
	// The tenant, and 32 random bytes.
	m := regexp.MustCompile(`^aiops-vk\.([a-z0-9][a-z0-9-]{0,60})\.[A-Za-z0-9_-]{43}$`).FindStringSubmatch(keys[0])
	if m == nil || len(keys) > 1 {
		return identities.Claim{}, unknown
	}
	h, err := v.mint.Mint(m[1])
	if err != nil {
		return identities.Claim{}, err
	}
	s, err := exec(tenants.With(ctx, h), v.g, findKey, hashKey{hashOf(keys[0])})
	switch {
	case errors.Is(err, sql.ErrNotFound):
		return identities.Claim{}, unknown
	case err != nil:
		return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnavailable, err)
	}
	return identities.Claim{Tenant: m[1], Issuer: issuer, Subject: s.Instance}, nil // which is no person, so not verified
}
