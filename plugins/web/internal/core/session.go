// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"regexp"
	"strings"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// sessionCookie holds "<tenant>.<random>.<tag>": a credential names its tenant (ADR-068 decision 2), and by the
// tag one that somebody made up is refused before anything is asked of the store.
const sessionCookie = "__Host-aiops-session"

// session is what is kept of a sign-in, under the tenant of the cookie and the hash of its random part:
// what is stored opens nothing.
type session struct {
	Issuer   string   `json:"i"`
	Subject  string   `json:"s"`
	Verified bool     `json:"v"`
	Groups   []string `json:"g,omitempty"` // of the token of the sign-in: with none, authz takes the person for one who left them (ADR-071 decision 6)
}

// tenantID is the form of a tenant id, as identities has it.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var tenantID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,59}[a-z0-9])?$`)

// errNoSession is a request whose cookie stands for no session that holds.
var errNoSession = errors.New("web: the session has ended, or never was")

func kvKey(random string) string {
	sum := sha256.Sum256([]byte(random))
	return "session." + hex.EncodeToString(sum[:])
}

// tag proves that text is what a cookie of this row holds before its tag.
func (s seal) tag(text string) string {
	m := hmac.New(sha256.New, s.mac)
	m.Write([]byte(text))
	return hex.EncodeToString(m.Sum(nil))
}

// entry reads the cookie of q: the context of the tenant that it names and the key of its session. No handle
// is made for a cookie with a wrong tag, nor for a tenant id that is malformed or is platform.
func (r *row) entry(ctx context.Context, q *nethttp.Request) (context.Context, string, string, error) {
	c, err := q.Cookie(sessionCookie)
	if err != nil {
		return nil, "", "", errNoSession
	}
	at := strings.LastIndexByte(c.Value, '.')
	if at < 0 || !hmac.Equal([]byte(c.Value[at+1:]), []byte(r.seal.tag(c.Value[:at]))) {
		return nil, "", "", errNoSession
	}
	tenant, random, _ := strings.Cut(c.Value[:at], ".")
	if !tenantID.MatchString(tenant) || tenant == tenants.Platform {
		return nil, "", "", errNoSession
	}
	h, err := r.mint.Mint(tenant)
	if err != nil {
		return nil, "", "", err
	}
	return tenants.With(ctx, h), tenant, kvKey(random), nil
}

// claim is who the cookie of q stands for, or errNoSession. Another error is that of a store that cannot
// tell now.
func (r *row) claim(ctx context.Context, q *nethttp.Request) (identities.Claim, error) {
	as, tenant, key, err := r.entry(ctx, q)
	if err != nil {
		return identities.Claim{}, err
	}
	as, stop := context.WithTimeout(as, storeTime)
	defer stop()
	raw, found, err := r.kv.Get(as, key)
	if err != nil {
		return identities.Claim{}, err
	}
	var s session
	if !found || json.Unmarshal(raw, &s) != nil || s.Issuer != r.cfg.Issuer {
		return identities.Claim{}, errNoSession
	}
	return identities.Claim{Tenant: tenant, Issuer: s.Issuer, Subject: s.Subject, Verified: s.Verified, Groups: s.Groups}, nil
}

// end deletes the session of the cookie of q, where it has one.
func (r *row) end(q *nethttp.Request) error {
	as, _, key, err := r.entry(q.Context(), q)
	if errors.Is(err, errNoSession) {
		return nil
	}
	if err != nil {
		return err
	}
	as, stop := context.WithTimeout(as, storeTime)
	defer stop()
	return r.kv.Delete(as, key)
}

// verifier answers for the sessions. It looks at paths below /ui/ alone: a __Host- cookie goes to every
// path of the host, and without this it would be a credential for /v1, whose writes have no check of the
// origin.
type verifier struct{ r *row }

// Mine reports whether q has the cookie and is for a page.
func (verifier) Mine(_ context.Context, q *nethttp.Request) bool {
	_, err := q.Cookie(sessionCookie)
	return err == nil && strings.HasPrefix(q.URL.Path, root)
}

// Verify returns who the session is of.
func (v verifier) Verify(ctx context.Context, q *nethttp.Request) (identities.Claim, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	if !v.Mine(ctx, q) {
		return identities.Claim{}, identities.ErrNotMine
	}
	claim, err := v.r.claim(ctx, q)
	if err != nil && !errors.Is(err, errNoSession) {
		err = fmt.Errorf("%w: %w", identities.ErrUnavailable, err)
	}
	return claim, err
}
