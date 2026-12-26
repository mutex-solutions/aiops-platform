// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// serve opens the routes, on the public listener of the api role (03-c3-kernel.md section 8.8). The
// tenant and the person are those of the caller: no path, query or body names one.
//
//	GET  /v1/incidents                    incidents.view  ?open=&state=&after=&limit=   {"incidents": [...]}, the newest first
//	GET  /v1/incidents/{id}               incidents.view  the incident, with its alerts, its investigations and its feedback
//	GET  /v1/incidents/{id}/timeline      incidents.view  ?after=<seq>   {"entries": [...]}
//	POST /v1/incidents/{id}:investigate   incidents.act   202 with the run, which waits: also to investigate again
//	POST /v1/incidents/{id}:resolve       incidents.act   {"fix": "..."}, which may be left out
//	POST /v1/incidents/{id}:merge         incidents.act   {"into": "<id>"}
//	POST /v1/incidents/{id}:feedback      incidents.act   {"rating": "helpful" or "wrong", "fix": "..."}, one of them at least
func (r *row) serve(c *kernel.Context, routes httpdef.Routes) error {
	a := api{r, view{r}}
	const at = "/v1/incidents"
	for _, x := range []struct {
		pattern    string
		permission tenants.Permission
		do         func(*http.Request) (code int, out any, err error)
	}{
		{"GET " + at, tenants.IncidentsView, a.list},
		{"GET " + at + "/{id}", tenants.IncidentsView, func(q *http.Request) (int, any, error) {
			rec, err := a.v.Get(q.Context(), q.PathValue("id"))
			return http.StatusOK, rec, err
		}},
		{"GET " + at + "/{id}/timeline", tenants.IncidentsView, a.timeline},
		{"POST " + at + "/{act}", tenants.IncidentsAct, a.act}, // "{id}:<act>", as a wildcard is a whole segment
	} {
		if err := routes.Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: x.pattern, Permission: x.permission, Handler: a.answer(x.do)}); err != nil && !errors.Is(err, httpdef.ErrListener) {
			return err
		}
	}
	return nil
}

type api struct {
	r *row
	v view
}

// bad refuses what a request says.
type bad string

func (b bad) Error() string { return string(b) }

func (a api) list(q *http.Request) (int, any, error) {
	get := q.URL.Query()
	f := incidents.Filter{State: incidents.State(get.Get("state")), After: get.Get("after")}
	var err error
	if s := get.Get("limit"); s != "" {
		if f.Limit, err = strconv.Atoi(s); err != nil || f.Limit < 1 {
			return 0, nil, bad("limit is a number from 1")
		}
	}
	if s := get.Get("open"); s != "" {
		if f.Open, err = strconv.ParseBool(s); err != nil {
			return 0, nil, bad("open is true or false")
		}
	}
	if f.State != "" && !slices.Contains(incidents.States(), f.State) {
		return 0, nil, bad("there is no such state")
	}
	list, err := a.v.List(q.Context(), f)
	return http.StatusOK, map[string]any{"incidents": append([]incidents.Record{}, list...)}, err
}

func (a api) timeline(q *http.Request) (int, any, error) {
	after := 0
	if s := q.URL.Query().Get("after"); s != "" {
		var err error
		if after, err = strconv.Atoi(s); err != nil || after < 0 {
			return 0, nil, bad("after is the seq of a line")
		}
	}
	list, err := a.v.Timeline(q.Context(), q.PathValue("id"), after)
	return http.StatusOK, map[string]any{"entries": append([]incidents.Entry{}, list...)}, err
}

func (a api) act(q *http.Request) (int, any, error) {
	id, act, _ := strings.Cut(q.PathValue("act"), ":")
	var in struct {
		Fix    string           `json:"fix"`
		Into   string           `json:"into"`
		Rating incidents.Rating `json:"rating"`
	}
	d := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 4*incidents.MaxNote))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil && !errors.Is(err, io.EOF) || err == nil && d.More() {
		return 0, nil, bad("the body is no request for this")
	}
	by, _ := identities.FromContext(q.Context())
	ctx := q.Context()
	switch {
	case act == "investigate" && in.Fix+in.Into+string(in.Rating) == "":
		run, err := a.v.Investigate(ctx, by, id)
		return http.StatusAccepted, run, err
	case act == "resolve" && in.Into+string(in.Rating) == "":
		return http.StatusNoContent, nil, a.v.Close(ctx, by, id, in.Fix)
	case act == "merge" && in.Into != "" && in.Fix+string(in.Rating) == "":
		return http.StatusNoContent, nil, a.v.Merge(ctx, by, id, in.Into)
	case act == "feedback" && in.Into == "":
		return http.StatusNoContent, nil, a.v.Rate(ctx, by, id, incidents.Feedback{Rating: in.Rating, Fix: in.Fix})
	case slices.Contains([]string{"investigate", "resolve", "merge", "feedback"}, act):
		return 0, nil, bad("the body is no request for this")
	}
	return 0, nil, incidents.ErrNotFound
}

func (a api) answer(do func(*http.Request) (int, any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		code, out, err := do(q)
		if err != nil {
			says := err.Error()
			var b bad
			switch {
			case errors.As(err, &b) || errors.Is(err, incidents.ErrRequest):
				code = http.StatusBadRequest
			case errors.Is(err, incidents.ErrNotFound):
				code = http.StatusNotFound
			case errors.Is(err, incidents.ErrState):
				code = http.StatusConflict
			case errors.Is(err, incidents.ErrCaller):
				code = http.StatusForbidden
			default:
				a.r.log.WarnContext(q.Context(), "a request for the incidents failed", "route", q.Pattern, "error", err)
				code, says = http.StatusServiceUnavailable, "the store does not answer now"
				w.Header().Set("Retry-After", "5")
			}
			out = map[string]string{"error": says}
		}
		w.Header().Set("Cache-Control", "no-store")
		if out == nil {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
	})
}
