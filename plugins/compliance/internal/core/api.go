// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// errBody refuses what a request says.
var errBody = errors.New("the request is not what the route takes")

// serve opens the routes, on the public listener of the api role (03-c3-kernel.md section 8.8).
// The tenant is that of the caller: no path, query or body names one.
func (r *row) serve(c *kernel.Context, routes httpdef.Routes) error {
	v := view{r}
	const at = "/v1/findings"
	for _, x := range []struct {
		pattern    string
		permission tenants.Permission
		do         func(*http.Request) (any, error)
	}{
		{"GET " + at, tenants.ReportView, func(q *http.Request) (any, error) {
			get := q.URL.Query()
			f := compliance.Filter{Control: get.Get("control"), Cluster: get.Get("cluster"), After: get.Get("after")}
			var err error
			if s := get.Get("limit"); s != "" {
				if f.Limit, err = strconv.Atoi(s); err != nil || f.Limit < 1 {
					return nil, errBody
				}
			}
			if s := get.Get("open"); s != "" {
				if f.Open, err = strconv.ParseBool(s); err != nil {
					return nil, errBody
				}
			}
			list, err := v.Findings(q.Context(), f)
			return map[string]any{"findings": append([]compliance.Finding{}, list...)}, err
		}},
		{"GET " + at + "/{id}", tenants.ReportView, func(q *http.Request) (any, error) { return v.Finding(q.Context(), q.PathValue("id")) }},
		{"GET " + at + "/score", tenants.ReportView, func(q *http.Request) (any, error) { return v.Score(q.Context()) }},
		{"GET " + at + "/trend", tenants.ReportView, func(q *http.Request) (any, error) {
			days := 30
			if s := q.URL.Query().Get("days"); s != "" {
				n, err := strconv.Atoi(s)
				if err != nil || n < 1 || n > maxDays {
					return nil, errBody
				}
				days = n
			}
			list, err := v.Trend(q.Context(), days)
			return map[string]any{"scores": append([]compliance.Score{}, list...)}, err
		}},
		{"GET " + at + "/controls", tenants.ReportView, func(q *http.Request) (any, error) {
			list, err := v.Controls(q.Context())
			return map[string]any{"controls": list}, err
		}},
		{"GET " + at + "/controls/{id}", tenants.ReportView, func(q *http.Request) (any, error) { return v.Control(q.Context(), q.PathValue("id")) }},
		{"GET " + at + "/decisions", tenants.ReportView, func(q *http.Request) (any, error) {
			list, err := v.Decisions(q.Context(), q.URL.Query().Get("finding"))
			return map[string]any{"decisions": append([]compliance.Decision{}, list...)}, err
		}},
		{"POST " + at + "/decisions", tenants.IncidentsAct, func(q *http.Request) (any, error) {
			var in compliance.RiskRequest
			d := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 16<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&in); err != nil || d.More() {
				return nil, errBody
			}
			by, _ := identities.FromContext(q.Context())
			return v.Request(q.Context(), by, in)
		}},
	} {
		if err := routes.Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: x.pattern, Permission: x.permission, Handler: r.answer(x.do)}); err != nil && !errors.Is(err, httpdef.ErrListener) {
			return err
		}
	}
	return nil
}

func (r *row) answer(do func(*http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		out, err := do(q)
		code := http.StatusOK
		if q.Method == http.MethodPost {
			code = http.StatusCreated
		}
		if err != nil {
			says := err.Error()
			switch {
			case errors.Is(err, errBody) || errors.Is(err, compliance.ErrRequest):
				code = http.StatusBadRequest
			case errors.Is(err, compliance.ErrUnknown):
				code = http.StatusNotFound
			case errors.Is(err, compliance.ErrCaller):
				code = http.StatusForbidden
			case errors.Is(err, approval.ErrTaken):
				code = http.StatusConflict
			case errors.Is(err, compliance.ErrNoSignOff) || errors.Is(err, approval.ErrGate) || errors.Is(err, approval.ErrPolicy):
				code = http.StatusServiceUnavailable
				w.Header().Set("Retry-After", strconv.Itoa(int((time.Minute).Seconds())))
			default:
				r.log.WarnContext(q.Context(), "a request for the findings failed", "route", q.Pattern, "error", err)
				code, says = http.StatusServiceUnavailable, "the store does not answer now"
				w.Header().Set("Retry-After", "5")
			}
			out = map[string]string{"error": says}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
	})
}
