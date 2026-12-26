// SPDX-License-Identifier: Apache-2.0

// Package oncallreplay is the far end of the optional on-call provider in a test (ADR-055, the external
// provider as built). Engine is one GoAlert in memory: it runs the GraphQL document that its key was made for on the
// services, alerts and monitors that a test gives it, and takes the steps of an escalation policy when the
// test lets time pass. Its objects have the fields and the rules of the upstream at v0.35.0 as they were
// read there, and nothing of it reaches an engine. Replay, in replay.go, answers from a cassette.
package oncallreplay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Key is the key of every engine of these tests, in the form that the upstream has for one, which it knows
// by its first letters.
const Key = "eyJ-synthetic-key"

// Service is a service with the steps of its escalation policy.
type Service struct {
	Steps  []Step
	Repeat int // how often the steps begin again, -1 for ever
}

// Step asks the users for a number of minutes, and then the next one is asked.
type Step struct {
	Minutes int
	Users   []User
}

// User is somebody whom the engine can reach.
type User struct{ ID, Name string }

// Monitor is a heartbeat monitor.
type Monitor struct {
	Href, Muted string
	Minutes     int
	Beats       int // since the start
}

// Alert is what a test sees of an alert.
type Alert struct {
	ID                        int
	Service, Summary, Details string
	Mark                      string // its value of the key aiops of the metadata
	Status                    string // as the API has it
	Rang                      []string
	dedup                     string
	step, loops               int
	last                      time.Time // of the last step, zero until the engine took the first
	log                       []string  // the oldest first
}

// Engine is the upstream.
type Engine struct {
	t      testing.TB
	server *httptest.Server
	doc    document

	mu       sync.Mutex
	key      string
	now      time.Time
	services map[string]Service
	monitors map[string]*Monitor
	alerts   []*Alert
	asked    map[string]int      // by operation
	fails    map[string][]string // by operation: "drop" or the text of an error, for each of the next calls
	idle     bool                // no step is taken
	record   func(Exchange)
}

// New starts an engine whose key was made for a document, until the test ends. It fails the test for a
// document that the upstream would not make a key for.
func New(t testing.TB, text string) *Engine {
	t.Helper()
	doc, err := parse(text)
	if err != nil {
		t.Fatalf("oncallreplay: the document: %v", err)
	}
	e := &Engine{t: t, doc: doc, key: Key, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), services: map[string]Service{}, monitors: map[string]*Monitor{},
		asked: map[string]int{}, fails: map[string][]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/graphql", e.graphql)
	mux.HandleFunc("POST /api/v2/heartbeat/{id}", e.heartbeat)
	e.server = httptest.NewServer(mux)
	t.Cleanup(e.server.Close)
	return e
}

// URL is the address of the engine.
func (e *Engine) URL() string { return e.server.URL }

func (e *Engine) lock() func() { e.mu.Lock(); return e.mu.Unlock }

// Has adds a service.
func (e *Engine) Has(id string, s Service) { defer e.lock()(); e.services[id] = s }

// Watches adds a monitor, which the caller reads by Beats.
func (e *Engine) Watches(id string, m Monitor) { defer e.lock()(); e.monitors[id] = &m }

// Beats returns how often a monitor was beaten.
func (e *Engine) Beats(id string) int { defer e.lock()(); return e.monitors[id].Beats }

// Rekey has the engine take another key alone.
func (e *Engine) Rekey(key string) { defer e.lock()(); e.key = key }

// Fails has the next calls of an operation end so: "drop" makes the change and loses the answer, and any
// other text is the error of an answer that made none.
func (e *Engine) Fails(operation string, how ...string) {
	defer e.lock()()
	e.fails[operation] = append(e.fails[operation], how...)
}

// Asked returns how often an operation was asked for.
func (e *Engine) Asked(operation string) int { defer e.lock()(); return e.asked[operation] }

// Idle stops the steps of alerts that are made from now on, as for the seconds before the next cycle of the
// engine, until Idle(false), which takes the ones that are due.
func (e *Engine) Idle(on bool) {
	defer e.lock()()
	e.idle = on
	e.steps()
}

// Alerts returns every alert, the oldest first.
func (e *Engine) Alerts() (out []Alert) {
	defer e.lock()()
	for _, a := range e.alerts {
		c := *a
		c.Rang = slices.Clone(a.Rang)
		out = append(out, c)
	}
	return out
}

// Of returns the newest alert with the mark.
func (e *Engine) Of(mark string) (Alert, bool) {
	for _, a := range slices.Backward(e.Alerts()) {
		if a.Mark == mark {
			return a, true
		}
	}
	return Alert{}, false
}

// Later lets time pass, and the engine takes every step that is due.
func (e *Engine) Later(d time.Duration) {
	defer e.lock()()
	for ; d > 0; d -= time.Minute {
		e.now = e.now.Add(min(d, time.Minute))
		e.steps()
	}
}

// Lapse has the time of the step pass for the newest alert with the mark alone.
func (e *Engine) Lapse(mark string) {
	defer e.lock()()
	if a := e.of(mark); a != nil && a.Status == open {
		a.last = a.last.Add(-e.length(a))
		e.steps()
	}
}

// Answer changes the newest alert with the mark as a person does with the engine itself. way is what the
// engine calls the way of it, such as Web.
func (e *Engine) Answer(mark, status, name, way string) {
	defer e.lock()()
	if a := e.of(mark); a != nil {
		e.set(a, status, " by "+name+" ("+way+")")
	}
}

func (e *Engine) of(mark string) *Alert {
	for _, a := range slices.Backward(e.alerts) {
		if a.Mark == mark {
			return a
		}
	}
	return nil
}

// The statuses of the API, in their order.
const open, Acknowledged, Closed = "StatusUnacknowledged", "StatusAcknowledged", "StatusClosed"

var statuses = []string{open, Acknowledged, Closed}

// set brings an alert to a later status, and to no earlier one.
func (e *Engine) set(a *Alert, status, by string) bool {
	if slices.Index(statuses, status) <= slices.Index(statuses, a.Status) {
		return false
	}
	a.Status = status
	a.log = append(a.log, map[string]string{Acknowledged: "Acknowledged", Closed: "Closed"}[status]+by)
	if status == Closed {
		a.dedup = "" // so the same key makes a new alert
	}
	return true
}

func (e *Engine) length(a *Alert) time.Duration {
	return time.Duration(e.services[a.Service].Steps[a.step].Minutes) * time.Minute
}

// steps takes the steps that are due: the first one at once, then the next one, and after the last one the
// first again as long as the policy repeats.
func (e *Engine) steps() {
	for _, a := range e.alerts {
		s := e.services[a.Service]
		if e.idle || a.Status != open || len(s.Steps) == 0 {
			continue
		}
		said := "Escalated to step #1"
		switch {
		case a.last.IsZero():
		case e.now.Before(a.last.Add(e.length(a))):
			continue
		case a.step+1 < len(s.Steps):
			a.step++
			said = fmt.Sprintf("Escalated to step #%d automatically after %d minutes", a.step+1, s.Steps[a.step-1].Minutes)
		case s.Repeat < 0 || a.loops < s.Repeat:
			said = "Escalated to step #1 (policy repeat)"
			a.step, a.loops = 0, a.loops+1
		default:
			continue
		}
		a.last = e.now
		a.log = append(a.log, said)
		for _, u := range s.Steps[a.step].Users {
			a.Rang = append(a.Rang, u.ID)
			a.log = append(a.log, "Notification sent to "+u.Name+" (Text Message (SMS))")
		}
	}
}

func (e *Engine) heartbeat(w http.ResponseWriter, r *http.Request) {
	defer e.lock()()
	if r.Header.Get("Authorization") != "" {
		e.t.Error("oncallreplay: a beat carries the key")
	}
	if m := e.monitors[r.PathValue("id")]; m != nil {
		m.Beats++
	} // and one that is not there is answered as any other
	if e.record != nil {
		e.record(Exchange{Request: Request{r.Method, r.URL.Path, nil}, Response: Response{Status: http.StatusOK}})
	}
}

func (e *Engine) graphql(w http.ResponseWriter, r *http.Request) {
	defer e.lock()()
	answer := func(status int, body any) {
		w.Header().Set("Date", e.now.Format(http.TimeFormat))
		if text, is := body.(string); is {
			http.Error(w, text, status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	if r.Header.Get("Authorization") != "Bearer "+e.key {
		answer(http.StatusUnauthorized, "unauthorized")
		return
	}
	var asks struct {
		OperationName string         `json:"operationName"`
		Query         *string        `json:"query"`
		Variables     map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asks); err != nil || asks.Query != nil {
		e.t.Errorf("oncallreplay: the request is no JSON, or sends a document beside that of the key: %v", err)
	}
	failed := func(text string) map[string]any {
		return map[string]any{"errors": []any{map[string]any{"message": text}}, "data": nil}
	}
	op, ok := e.doc[asks.OperationName]
	if !ok {
		answer(http.StatusUnprocessableEntity, failed("operation "+asks.OperationName+" not found"))
		return
	}
	e.asked[asks.OperationName]++
	how := ""
	if next := e.fails[asks.OperationName]; len(next) > 0 {
		how, e.fails[asks.OperationName] = next[0], next[1:]
	}
	if how != "" && how != "drop" {
		answer(http.StatusOK, failed(how))
		return
	}
	data, err := op.run(e.root(op.mutation), asks.Variables)
	if how == "drop" {
		panic(http.ErrAbortHandler)
	}
	body := map[string]any{"data": data}
	if err != nil {
		body = failed(err.Error())
	}
	answer(http.StatusOK, body)
	if e.record != nil {
		e.record(Exchange{Request: Request{r.Method, r.URL.Path, map[string]any{"operationName": asks.OperationName, "variables": asks.Variables}},
			Response: Response{http.StatusOK, map[string]string{"Date": w.Header().Get("Date")}, body}})
	}
}

// root has the fields of the two types that a document begins with, those that a plugin may ask for.
func (e *Engine) root(mutation bool) object {
	if !mutation {
		return object{
			"service": func(a args) (any, error) { return e.service(a.text("id")), nil },
			"alert": func(a args) (any, error) {
				id, _ := a["id"].(float64)
				return e.alert(e.byID(int(id))), nil
			},
			"alerts": func(a args) (any, error) {
				in, _ := a["input"].(map[string]any)
				ids, _ := in["filterByServiceID"].([]any)
				first, _ := in["first"].(float64)
				if in["sort"] != "dateID" || first < 1 || first > 1000 || len(ids) == 0 {
					return nil, fmt.Errorf("the search %v is none that this engine knows", in)
				}
				nodes := []any{}
				for _, a := range slices.Backward(e.alerts) {
					if slices.Contains(ids, any(a.Service)) && len(nodes) < int(first) {
						nodes = append(nodes, e.alert(a))
					}
				}
				return object{"nodes": nodes}, nil
			},
			"heartbeatMonitor": func(a args) (any, error) {
				m := e.monitors[a.text("id")]
				if m == nil {
					return nil, nil
				}
				return object{"id": a.text("id"), "href": m.Href, "timeoutMinutes": m.Minutes, "muted": m.Muted}, nil
			},
		}
	}
	return object{
		"createAlert": func(a args) (any, error) {
			in, _ := a["input"].(map[string]any)
			text := func(name string) string { s, _ := in[name].(string); return s }
			if _, ok := e.services[text("serviceID")]; !ok {
				return nil, fmt.Errorf("service does not exist")
			}
			if slices.ContainsFunc(e.alerts, func(a *Alert) bool {
				return a.dedup != "" && a.dedup == text("dedup") && a.Service == text("serviceID")
			}) {
				return nil, fmt.Errorf("duplicate alert already exists")
			}
			made := &Alert{ID: len(e.alerts) + 1, Service: text("serviceID"), Summary: text("summary"), Details: text("details"), Status: open, dedup: text("dedup"), log: []string{"Created"}}
			list, _ := in["meta"].([]any)
			for _, m := range list {
				if kv, _ := m.(map[string]any); kv["key"] == "aiops" {
					made.Mark, _ = kv["value"].(string)
				}
			}
			e.alerts = append(e.alerts, made)
			e.steps()
			return e.alert(made), nil
		},
		"updateAlerts": func(a args) (any, error) {
			in, _ := a["input"].(map[string]any)
			ids, _ := in["alertIDs"].([]any)
			status, _ := in["newStatus"].(string)
			if status != Acknowledged && status != Closed {
				return nil, fmt.Errorf("newStatus %q is none that an alert can be brought to", status)
			}
			out := []any{}
			for _, id := range ids {
				if n, _ := id.(float64); e.byID(int(n)) != nil && e.set(e.byID(int(n)), status, "") {
					out = append(out, e.alert(e.byID(int(n))))
				}
			}
			return out, nil
		},
	}
}

func (e *Engine) byID(id int) *Alert {
	if id < 1 || id > len(e.alerts) {
		return nil
	}
	return e.alerts[id-1]
}

func (e *Engine) service(id string) any {
	s, ok := e.services[id]
	if !ok {
		return nil
	}
	users, steps := []any{}, []any{}
	for i, step := range s.Steps {
		steps = append(steps, object{"id": strconv.Itoa(i), "stepNumber": i, "delayMinutes": step.Minutes})
		for _, u := range step.Users {
			users = append(users, object{"userID": u.ID, "userName": u.Name, "stepNumber": i})
		}
	}
	return object{"id": id, "name": "service " + id, "onCallUsers": users, "escalationPolicy": object{"id": "policy-" + id, "repeat": s.Repeat, "steps": steps}}
}

func (e *Engine) alert(a *Alert) any {
	if a == nil {
		return nil
	}
	var state any
	if len(e.services[a.Service].Steps) > 0 {
		var last any // null until the first step, though the type says never
		if !a.last.IsZero() {
			last = a.last.Format(time.RFC3339Nano)
		}
		state = object{"lastEscalation": last, "stepNumber": a.step, "repeatCount": a.loops}
	}
	return object{"id": strconv.Itoa(a.ID), "alertID": a.ID, "status": a.Status, "summary": a.Summary, "details": a.Details, "serviceID": a.Service, "state": state,
		"service": func(args) (any, error) { return e.service(a.Service), nil },
		"metaValue": func(x args) (any, error) {
			if x.text("key") == "aiops" {
				return a.Mark, nil
			}
			return "", nil
		},
		"recentEvents": func(x args) (any, error) {
			in, _ := x["input"].(map[string]any)
			limit, _ := in["limit"].(float64)
			nodes := []any{}
			for _, l := range slices.Backward(a.log) {
				if len(nodes) < int(limit) {
					nodes = append(nodes, object{"message": l})
				}
			}
			return object{"nodes": nodes}, nil
		}}
}

// Pager returns the engine as the suite of the providers needs one: a service of the id policy in which one
// person after the other is asked.
func (e *Engine) Pager(policy string, steps []string) {
	s := Service{}
	for _, id := range steps {
		s.Steps = append(s.Steps, Step{Minutes: 5, Users: []User{{ID: id, Name: strings.ToUpper(id[:1]) + id[1:]}}})
	}
	e.Has(policy, s)
}
