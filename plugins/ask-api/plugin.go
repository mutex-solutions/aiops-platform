// SPDX-License-Identifier: Apache-2.0

// Package askapi is the row ask-api of aiops-base, on the api role: the route by which a person asks
// the agent of a pillar a question (ADR-051; 05-c3-pillars.md section 2.5). It is behind aiopsctl ask,
// and the first consumer of harnesses: a question is a run of the kind ask, of the caller, with no
// incident.
//
//	POST /v1/ask         chat.ask   {"question", "pillar", "subject", "follows"}; question alone is needed
//	GET  /v1/ask/{run}   chat.ask   the run again, from its first step or behind ?after=<seq>
//
// Both answer with server-sent events, each of one line of JSON: "run" {"run"} first, "step" for each
// step of the run as it is written (harnesses.Written), and "end" with its result (harnesses.Result). A
// question that cannot start now is refused before the first event, with 429 or 503, why, and when to
// try again.
//
// Where the process of the route works the run, a client that leaves cancels it, and where another
// process does, the run goes on and GET has it. A run is shown to the caller who asked and to nobody
// else, since what it read is what that caller may.
package askapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"strconv"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/ask-api"

const (
	maxBody = harnesses.MaxQuestion + 4<<10 // of a request, in bytes
	beat    = 15 * time.Second              // between two signs of life of a stream, for the proxies on its way
	patient = 2 * beat                      // how long one event may take to leave, to a client that reads slowly
)

// Config is the row config.
type Config struct {
	// Pillar is the one whose agent gets a question that names none.
	Pillar string `json:"pillar" default:"incident"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(httpdef.Key), kernel.Need(kernel.LoggerKey)},
	Validate: func(cfg *Config) error {
		if cfg.Pillar == "" {
			return errors.New("pillar is empty")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		a := &api{c: c, runs: harnesses.Key.Of(c), pillar: cfg.Pillar, log: kernel.LoggerKey.Of(c).For(c)}
		for pattern, do := range map[string]nethttp.HandlerFunc{"POST /v1/ask": a.ask, "GET /v1/ask/{run}": a.again} {
			if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: pattern, Permission: tenants.ChatAsk, Handler: do}); err != nil {
				return err
			}
		}
		return nil
	},
})

type api struct {
	c      *kernel.Context
	runs   harnesses.Registry
	pillar string
	log    *slog.Logger
}

// question is the body of a POST.
type question struct {
	Question string `json:"question"`
	Pillar   string `json:"pillar"`
	Subject  string `json:"subject"`
	Follows  string `json:"follows"`
}

func (a *api) ask(w nethttp.ResponseWriter, r *nethttp.Request) {
	var q question
	d := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	err := d.Decode(&q)
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("text follows the object")
		}
	}
	if err != nil {
		var long *nethttp.MaxBytesError
		if errors.As(err, &long) {
			nethttp.Error(w, fmt.Sprintf("the body is over %d bytes", long.Limit), nethttp.StatusRequestEntityTooLarge)
			return
		}
		nethttp.Error(w, "the body is no question: "+err.Error(), nethttp.StatusBadRequest)
		return
	}
	who, _ := identities.FromContext(r.Context())
	t := &harnesses.Task{Kind: harnesses.Ask, Agent: q.Pillar, Subject: q.Subject, Question: q.Question, Follows: q.Follows, Actor: who.Subject(), Run: harnesses.NewRunID()}
	if t.Agent == "" {
		t.Agent = a.pillar
	}
	leave, ok := a.c.Enter()
	if !ok {
		a.refuse(w, r, kernel.ErrInactive)
		return
	}
	defer leave()
	// The run is followed from its rows, whichever process works it.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	refused := make(chan error, 1)
	if !a.start("a question", func(context.Context) error { // ctx ends with the row
		if _, err := a.runs.Dispatch(ctx, t); err != nil {
			refused <- err
		}
		return nil
	}) {
		a.refuse(w, r, kernel.ErrInactive)
		return
	}
	a.stream(ctx, w, r, t.Run, 0, refused)
}

// start runs do on a goroutine of the row. It is false where the row began to unload after the request
// had entered it: Go has no other way to refuse that than a panic.
func (a *api) start(label string, do func(context.Context) error) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			if err, is := p.(error); !is || !errors.Is(err, kernel.ErrInactive) {
				panic(p)
			}
			ok = false
		}
	}()
	a.c.Go(label, do)
	return true
}

func (a *api) again(w nethttp.ResponseWriter, r *nethttp.Request) {
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil && r.URL.Query().Has("after") || after < 0 {
		nethttp.Error(w, "after is the seq of a step", nethttp.StatusBadRequest)
		return
	}
	rec, err := a.runs.Get(r.Context(), r.PathValue("run"))
	who, _ := identities.FromContext(r.Context())
	if err == nil && (rec.Task.Kind != harnesses.Ask || rec.Task.Actor != who.Subject()) {
		err = harnesses.ErrNotFound
	}
	if err != nil {
		a.refuse(w, r, err)
		return
	}
	leave, ok := a.c.Enter()
	if !ok {
		a.refuse(w, r, kernel.ErrInactive)
		return
	}
	defer leave()
	a.stream(r.Context(), w, r, rec.Task.Run, after, nil)
}

// stream follows a run to its end. An error of refused before the first event is the answer. It ends with
// the first event that does not leave, since it holds the row meanwhile, and with the row.
func (a *api) stream(ctx context.Context, w nethttp.ResponseWriter, r *nethttp.Request, run string, after int64, refused <-chan error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	steps, ended := make(chan *harnesses.Written), make(chan error, 1)
	var rec *harnesses.Record
	if !a.start("the steps of a run", func(context.Context) error {
		var err error
		rec, err = a.runs.Follow(ctx, run, after, func(s *harnesses.Written) error {
			select {
			case steps <- s:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		ended <- err
		return nil
	}) {
		a.refuse(w, r, kernel.ErrInactive)
		return
	}
	control, begun := nethttp.NewResponseController(w), false
	hurry := func() { _ = control.SetWriteDeadline(time.Now().Add(time.Second)) }
	// A run can outlast an ordinary request, but no single write may hold the row that long.
	renew := func() {
		_ = control.SetWriteDeadline(time.Now().Add(patient))
		if a.c.Std().Err() != nil {
			hurry()
		}
	}
	// Selection alone may take the minute allowed for the request.
	_ = control.SetReadDeadline(time.Time{})
	renew()
	done := make(chan struct{})
	left := make(chan struct{})
	if !a.start("the end of a stream", func(std context.Context) error { // a write that waits for the client ends with the row and with its request
		defer close(left)
		select {
		case <-done:
			return nil
		case <-std.Done():
		case <-ctx.Done():
		}
		hurry()
		return nil
	}) {
		cancel()
		a.refuse(w, r, kernel.ErrInactive)
		return
	}
	defer func() { close(done); <-left }()
	send := func(event string, v any) bool {
		renew()
		if !begun {
			begun = true
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Accel-Buffering", "no") // of a proxy that would hold the events back
			fmt.Fprintf(w, "event: run\ndata: {\"run\":%q}\n\n", run)
		}
		if event == "" {
			_, _ = io.WriteString(w, ": the run goes on\n\n")
		} else if b, err := json.Marshal(v); err != nil {
			a.log.ErrorContext(ctx, "a step of a run has no JSON", "run", run, "error", err)
		} else {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		err := control.Flush()
		return err == nil || errors.Is(err, nethttp.ErrNotSupported)
	}
	alive := time.NewTicker(beat)
	defer alive.Stop()
	for {
		select {
		case s := <-steps:
			if !send("step", s) {
				return
			}
		case <-alive.C:
			if !begun && refused != nil {
				// A heartbeat commits 200 too. Until the run is recorded, Dispatch can still refuse it.
				renew()
				look, stop := context.WithTimeout(ctx, time.Second)
				_, err := a.runs.Get(look, run)
				stop()
				if err != nil {
					continue // Dispatch and Follow report the errors of the run
				}
			}
			if !send("", nil) {
				return
			}
		case <-a.c.Std().Done():
			if begun {
				send("error", map[string]string{"error": a.says(ctx, r, kernel.ErrInactive)})
			} else {
				a.refuse(w, r, kernel.ErrInactive)
			}
			return
		case err := <-refused:
			if begun {
				// The run is there and stopped with no result, as when its row restarts. The client may ask
				// for the run again.
				send("error", map[string]string{"error": a.says(ctx, r, err)})
				return
			}
			a.refuse(w, r, err)
			return
		case err := <-ended:
			switch {
			case err == nil:
				send("end", rec.Result)
			case ctx.Err() == nil && begun:
				send("error", map[string]string{"error": a.says(ctx, r, err)})
			case ctx.Err() == nil:
				a.refuse(w, r, err)
			}
			return
		}
	}
}

// says is an error for the caller, who gets what the caller can cure, and the log the rest.
func (a *api) says(ctx context.Context, r *nethttp.Request, err error) string {
	var w *harnesses.Wait
	switch {
	case errors.As(err, &w):
		return w.Error()
	case errors.Is(err, harnesses.ErrTask):
		return err.Error()
	case errors.Is(err, harnesses.ErrNotFound):
		return "you have no such run"
	case errors.Is(err, kernel.ErrInactive):
		return "a provider restarts: try again"
	case errors.Is(err, tenanttrees.ErrNoTree):
		return "the rows of the tenant start: try again"
	}
	a.log.WarnContext(ctx, "a question failed", "route", r.Pattern, "error", err)
	return "the request failed"
}

func (a *api) refuse(w nethttp.ResponseWriter, r *nethttp.Request, err error) {
	if r.Context().Err() != nil { // the client has left
		return
	}
	code, after := nethttp.StatusInternalServerError, time.Duration(0)
	var wait *harnesses.Wait
	switch {
	case errors.As(err, &wait):
		code, after = nethttp.StatusServiceUnavailable, wait.After
		if wait.Why == harnesses.NoSlot || wait.Why == harnesses.NoBudget {
			code = nethttp.StatusTooManyRequests
		}
	case errors.Is(err, harnesses.ErrTask):
		code = nethttp.StatusBadRequest
	case errors.Is(err, harnesses.ErrNotFound):
		code = nethttp.StatusNotFound
	case errors.Is(err, kernel.ErrInactive), errors.Is(err, tenanttrees.ErrNoTree):
		code, after = nethttp.StatusServiceUnavailable, time.Second
	}
	if after > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((after+time.Second-1)/time.Second), 10))
	}
	nethttp.Error(w, a.says(r.Context(), r, err), code)
}
