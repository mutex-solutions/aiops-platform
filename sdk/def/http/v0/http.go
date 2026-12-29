// SPDX-License-Identifier: Apache-2.0

// Package http is the definition of the inbound HTTP surface of the process: routes as
// effects on the public, internal and edge listeners (00-decisions.md:217; 03-c3-kernel.md
// §8.8; ADR-064 decision 17). Before a handler runs, a provider asks identities who the
// request is from, mints the handle of that tenant, checks the gate Request and asks authz for
// the permission of the route, in this order (ADR-066, the addition on P04). A route that the
// committed generation declares while its owner is not ACTIVE answers 503
// (00-decisions.md:264). The route of a mint point is the one that passes no step but the last
// (Route.Mint), and so are the two that are for everybody: that of the public keys and the one that
// says how a person signs in (Route.Open).
package http

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/url"
	"strconv"
	"strings"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Listener names one listener of the process.
type Listener string

// The listeners. The public load balancer routes to Public alone, Internal is a service of
// the cluster, and Edge is the one of the edge role (03-c3-kernel.md §8.8 and §9).
const (
	Public   Listener = "public"
	Internal Listener = "internal"
	Edge     Listener = "edge"
)

// Route is one route. Pattern is a pattern of net/http.ServeMux with no host, such as
// "GET /v1/incidents/{id}". Permission is what the subject of a request must hold in its
// tenant, or over the platform, or what its credential permits (identities.Caller.Permission);
// every route names one (added at 0.2).
//
// Handler runs under a context that carries the handle of the tenant (tenants.FromContext) and
// the caller (identities.FromContext). The context ends when the client leaves, and soon after
// the row that registered the route, or the provider, begins to unload. A provider bounds the
// time in which a handler reads its request and writes its answer; a handler that lasts
// longer, such as a live view, clears both deadlines with an http.ResponseController. A
// request that nothing identifies is answered 401, one whose subject lacks the permission
// 403, and Handler runs for neither.
//
// A route that a row in the tree of a tenant registers serves the callers of that tenant and
// no others, who do not find it.
//
// Mint is set for the route of a mint point beside the provider (00-decisions.md section 5.1),
// which reads a credential of its own, such as the token of an agent, and mints the handle
// itself. It is what tenantMint serves that row, and stands in place of Permission: the consumer
// binding of the key lists the rows that can have it, so no other row registers a route that
// asks for no identity. Handler then runs for every request, whoever sent it, under a context
// with no tenant and no caller, and the gate Request is not asked, since both that and authz
// wait for the directory (added at 0.2; ADR-068 decision 34).
type Route struct {
	Listener   Listener
	Pattern    string
	Permission tenants.Permission
	Mint       tenants.Mint
	Handler    nethttp.Handler
	// Landing is the path on the same listener to which a request goes that is refused 401 or 403, for a
	// route that a person opens in a browser: 303, with the code, and the path of a GET. "" answers the code
	// (added at 0.3).
	Landing string
}

// Refused answers a request for this route that is refused with code by a redirect to Landing, and reports
// whether it did. Every provider calls it in place of its own answer.
func (r Route) Refused(w nethttp.ResponseWriter, q *nethttp.Request, code int) bool {
	if r.Landing == "" || code != nethttp.StatusUnauthorized && code != nethttp.StatusForbidden {
		return false
	}
	with := url.Values{"code": {strconv.Itoa(code)}}
	if q.Method == nethttp.MethodGet {
		with.Set("to", q.URL.RequestURI())
	}
	w.Header().Set("Cache-Control", "no-store")
	nethttp.Redirect(w, q, r.Landing+"?"+with.Encode(), nethttp.StatusSeeOther)
	return true
}

// KeySet is the pattern, on Edge, of the route of the public keys of the tokens
// (04-c3-agent-fleet-gateway.md section 3.1 jwks), which hold nothing of a tenant. It asks nobody who
// they are and brings no mint, and its handler runs as that of a mint point does (added at 0.2;
// ADR-068, as built, "auth-endpoints").
const KeySet = "GET /.well-known/jwks.json"

// SignIn is the pattern, on Public, of the route that says how a person signs in to the site, for
// aiopsctl, which has no credential yet (added at 0.3; ADR-071 decision 13).
const SignIn = "GET /v1/sign-in"

// SignInAnswer is its answer, as JSON. It holds what the login page of any site shows.
type SignInAnswer struct {
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"clientID"`
	Audience     string   `json:"audience"`
	Scopes       []string `json:"scopes"`
	SubjectClaim string   `json:"subjectClaim"`
	GroupsClaim  string   `json:"groupsClaim"`
}

// Open reports whether r is the route of KeySet or of SignIn, each on its listener alone. The answer
// is of this definition, so no row opens a route of its own to everybody.
func (r Route) Open() bool {
	return r.Listener == Edge && r.Pattern == KeySet || r.Listener == Public && r.Pattern == SignIn
}

// AdminFile is the file under run/ of the home in which a process says where its internal listener
// is, an Admin as JSON with mode 0600: aiopsctl on the same host dials it there and takes the one
// certificate that the file has (ADR-067 decision 10).
const AdminFile = "admin.json"

// Admin is what AdminFile holds: the port that the internal listener opened and its certificate, as
// PEM.
type Admin struct {
	Port        int    `json:"port"`
	Certificate string `json:"certificate"`
}

type certificateKey struct{}

// WithCertificate returns ctx with the certificate, in DER, of the listener that a request came in
// on. The provider of Key calls it before it asks identities.
func WithCertificate(ctx context.Context, der []byte) context.Context {
	return context.WithValue(ctx, certificateKey{}, der)
}

// Certificate returns the certificate of the listener that a request came in on, for a credential
// that is good for that listener alone, nil for one that speaks no TLS.
func Certificate(ctx context.Context) []byte {
	der, _ := ctx.Value(certificateKey{}).([]byte)
	return der
}

// Routes is the http view.
type Routes interface {
	// Handle adds r as an effect of c's fiber, labelled Label(r), so the route leaves with
	// it. A row that also runs in a role with no such listener reads ErrListener as "not
	// here". Once the provider is released it returns kernel.ErrInactive.
	Handle(c *kernel.Context, r Route) error
}

// Key is the http key, class P: the distribution binds its provider (00-decisions.md:217).
var Key = kernel.NewKey[Routes]("http", 0, kernel.ProviderBound())

// Admission is the payload of http/request: the route that a request matched. The tenant is the
// one of the handle in the context of the check.
type Admission struct {
	Listener        Listener
	Method, Pattern string
}

// Verdict is what a listener of Request says.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow"
	Deny  Verdict = "deny"
)

// Request is the gate on whether a request is admitted, before any write
// (03-c3-kernel.md:216). It is on the ack path, so rows of process scope alone listen on it
// (07-c4-plugin-sdk.md §3.4). The provider of Key owns it and checks it once per request,
// under the handle of the caller. A request that a listener denies is answered 403, and one for
// which an expected listener did not answer 503.
var Request = gate.New[Admission]("http/request", Key, []Verdict{Allow, Deny}).ProcessOnly()

// Errors of the http definition.
var (
	// ErrRoute refuses a route that is malformed, names no permission and brings no mint (but for Open),
	// conflicts with another one or is taken.
	ErrRoute = errors.New("http: the route is invalid, conflicts or is taken")
	// ErrListener refuses a route on a listener that this process does not open.
	ErrListener = errors.New("http: no such listener in this process")
)

// Label is the label of the effect of r, "http:public GET /v1/incidents/{id}".
func Label(r Route) string { return "http:" + string(r.Listener) + " " + r.Pattern }

// AddTo adds r to mux, which holds the other routes of its listener, or returns what every
// provider refuses: ErrListener, or ErrRoute for no handler, not one of Permission and Mint (none
// for one of Open), a pattern that is malformed or names a host, and one that conflicts with a pattern of mux.
func (r Route) AddTo(mux *nethttp.ServeMux) (err error) {
	switch r.Listener {
	case Public, Internal, Edge:
	default:
		return fmt.Errorf("%w: %q", ErrListener, r.Listener)
	}
	path := r.Pattern
	if i := strings.IndexAny(path, " \t"); i >= 0 {
		path = strings.TrimLeft(path[i:], " \t")
	}
	if r.Handler == nil || !strings.HasPrefix(path, "/") {
		return fmt.Errorf("%w: %q needs a handler and a pattern [METHOD ]/path with no host", ErrRoute, r.Pattern)
	}
	if named, mints := r.Permission != "", r.Mint != nil; named && mints || (named || mints) == r.Open() {
		return fmt.Errorf("%w: %q names no permission, has the mint of a mint point beside it, or is for everybody and has one of the two", ErrRoute, r.Pattern)
	}
	if l := r.Landing; l != "" && (r.Permission == "" || !strings.HasPrefix(l, "/") || strings.HasPrefix(l, "//") || strings.ContainsAny(l, `\?#`)) {
		return fmt.Errorf("%w: %q has a Landing, which takes a permission and a path of this host", ErrRoute, r.Pattern)
	}
	defer func() { // ServeMux.Handle has no other way to refuse a pattern
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", ErrRoute, p)
		}
	}()
	mux.Handle(r.Pattern, r.Handler)
	return nil
}

// proof is the tenant of Proven. No tenant can have the id.
const proof = "http.route"

// Proven is what a provider asks of a route once, as Handle gets it, beside AddTo: that its Mint,
// where it has one, is that of tenantMint. Only that one makes a handle, which has no exported
// constructor, so a value of a plugin's own is ErrRoute.
func (r Route) Proven() error {
	if r.Mint == nil {
		return nil
	}
	h, err := r.Mint.Mint(proof)
	if err == nil && h.Tenant() != proof {
		err = fmt.Errorf("%w: the mint of %q makes no handle", ErrRoute, r.Pattern)
	}
	return err
}
