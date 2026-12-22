// SPDX-License-Identifier: Apache-2.0

// Package http is the definition of the inbound HTTP surface of the process: routes as
// effects on the public, internal and edge listeners, with identity and then a minted
// handle before every handler (00-decisions.md:217; 03-c3-kernel.md §8.8; ADR-064 decision
// 17). A route that the committed generation declares while its owner is not ACTIVE answers
// 503 (00-decisions.md:264).
package http

import (
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"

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
// "GET /v1/incidents/{id}". Handler runs under a minted handle, after identity: a provider
// that cannot verify a request answers it 401 and never calls Handler.
type Route struct {
	Listener Listener
	Pattern  string
	Handler  nethttp.Handler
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

// Admission is the payload of http/request: the route that a request matched.
type Admission struct {
	Listener        Listener
	Method, Pattern string
}

// Request is the gate on whether a request is admitted, before any write
// (03-c3-kernel.md:216). The provider of Key owns it. No request passes identity before S5,
// so nothing dispatches it until then.
var Request = kernel.NewEvent[Admission]("http/request", kernel.OwnedBy(Key))

// Errors of the http definition.
var (
	// ErrRoute refuses a route that is malformed, conflicts with another one or is taken.
	ErrRoute = errors.New("http: the route is invalid, conflicts or is taken")
	// ErrListener refuses a route on a listener that this process does not open.
	ErrListener = errors.New("http: no such listener in this process")
)

// Label is the label of the effect of r, "http:public GET /v1/incidents/{id}".
func Label(r Route) string { return "http:" + string(r.Listener) + " " + r.Pattern }

// AddTo adds r to mux, which holds the other routes of its listener, or returns what every
// provider refuses: ErrListener, or ErrRoute for no handler, a pattern that is malformed or
// names a host, and one that conflicts with a pattern of mux.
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
	defer func() { // ServeMux.Handle has no other way to refuse a pattern
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", ErrRoute, p)
		}
	}()
	mux.Handle(r.Pattern, r.Handler)
	return nil
}
