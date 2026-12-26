// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Operators is an OpenID Connect issuer on this host for the operators of a site, with one
// realm for each tenant, since a row of aiops/identity-oidc is for one tenant.
type Operators struct {
	tb   testing.TB
	key  *rsa.PrivateKey
	base string // the URL of the issuer
}

// NewOperators starts the issuer, which ends with the test.
func NewOperators(tb testing.TB) *Operators {
	tb.Helper()
	o, handler := OperatorsAt(tb, "")
	srv := httptest.NewServer(handler)
	tb.Cleanup(srv.Close)
	o.base = srv.URL
	return o
}

// OperatorsAt is the issuer at the URL base and what the caller has to serve there, for a site
// that does not run on this host: such an issuer is https.
func OperatorsAt(tb testing.TB, base string) (*Operators, http.Handler) {
	tb.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatal(err)
	}
	o := &Operators{tb: tb, key: key, base: base}
	say := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{tenant}/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		say(w, map[string]any{"issuer": o.issuer(r.PathValue("tenant")), "jwks_uri": o.base + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		say(w, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "operators", "use": "sig", "alg": "RS256",
			"n": segment(key.N.Bytes()), "e": segment(big.NewInt(int64(key.E)).Bytes())}}})
	})
	return o, mux
}

func segment(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (o *Operators) issuer(tenant string) string { return o.base + "/" + tenant }

// Subject is the subject of the site that name is in the realm of tenant.
func (o *Operators) Subject(tenant, name string) string { return o.issuer(tenant) + "#" + name }

// Rows are the lines of a bundle that let the operators of the tenants in: one verifier for each
// tenant, in the roles of a list of YAML, beside the dialer of aiops-base.
func (o *Operators) Rows(roles string, tenants ...string) string {
	rows := ""
	for _, tenant := range tenants {
		rows += fmt.Sprintf("    - {id: operators-%s, plugin: aiops/identity-oidc, roles: %s, config: {issuer: %q, audience: aiops, tenant: %s}}\n",
			tenant, roles, o.issuer(tenant), tenant)
	}
	return rows
}

// PeopleRows is the part of a profile layer that lets ann and bob of the tenant default in, beside the
// rows of aiops-base: ann administers it and the platform, and bob approves. A purge of aiopsctl on
// the host needs the approval of one of them (ADR-042 decision 9; ADR-067 decision 12).
func (o *Operators) PeopleRows() string {
	return "- insert:\n" + o.Rows("[api, worker]", "default") +
		fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %[1]q, role: platform-admin}, {subject: %q, role: approver}]}}\n",
			o.Subject("default", "ann"), o.Subject("default", "bob"))
}

// Approve is the statement by which the approver of a site approves the one ticket that is open. The
// surfaces of S5 are what people vote through; here the vote is written as the floor writes it, and
// the floor reads it again, with the binding of the approver, before the purge.
const Approve = `INSERT INTO approval.approval_decision (tenant_id, request_id, subject, vote, source, void, at)
	SELECT tenant_id, id, (SELECT subject FROM tenant_directory.tenant_binding WHERE role = 'approver'), 'approve', 'test', false, now() FROM approval.approval_request WHERE state = 'open';
	UPDATE approval.approval_request SET state = 'approved' WHERE state = 'open'`

func (o *Operators) token(tenant, name string) string {
	o.tb.Helper()
	now := time.Now()
	var parts []string
	for _, v := range []any{map[string]string{"alg": "RS256", "kid": "operators", "typ": "JWT"},
		map[string]any{"iss": o.issuer(tenant), "sub": name, "aud": "aiops", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}} {
		b, err := json.Marshal(v)
		if err != nil {
			o.tb.Fatal(err)
		}
		parts = append(parts, segment(b))
	}
	signed := strings.Join(parts, ".")
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, o.key, crypto.SHA256, sum[:])
	if err != nil {
		o.tb.Fatal(err)
	}
	return signed + "." + segment(sig)
}

// Operator is one who calls the listeners of a process.
type Operator struct {
	o            *Operators
	p            *Proc
	tenant, name string
}

// At returns the operator name of tenant at p. Name "" is nobody: the calls carry no token.
func (o *Operators) At(p *Proc, tenant, name string) Operator { return Operator{o, p, tenant, name} }

// public finds the address of the public listener, the last one that opened.
var public = regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`)

// Site is the address of the public listener and a token of the operator, for a client of its own.
func (a Operator) Site() (url, token string) {
	a.o.tb.Helper()
	at := public.FindAllStringSubmatch(a.p.Output(), -1)
	if at == nil {
		a.o.tb.Fatalf("the process has not opened its public listener:\n%s", a.p.Output())
	}
	return "http://" + at[len(at)-1][1], a.o.token(a.tenant, a.name)
}

// Ask makes the request "METHOD /path" and returns the status and the body. The routes under
// /v1/admin are on the internal listener, over TLS, and all others on the public one.
func (a Operator) Ask(route, body string) (int, string) {
	tb := a.o.tb
	tb.Helper()
	_, path, _ := strings.Cut(route, " ")
	base, client := "", http.DefaultClient
	if strings.HasPrefix(path, "/v1/admin/") {
		base, client, _ = Internal(tb, a.p.Home)
	} else if at := public.FindAllStringSubmatch(a.p.Output(), -1); at != nil {
		base = "http://" + at[len(at)-1][1]
	} else {
		tb.Fatalf("the process has not opened the listener of %s:\n%s", path, a.p.Output())
	}
	token := ""
	if a.name != "" {
		token = a.o.token(a.tenant, a.name)
	}
	return ask(tb, client, base, route, token, body)
}
