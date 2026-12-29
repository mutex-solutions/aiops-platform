// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The steps of an agent, for the page of a question and for that of an incident: what it reads in the words of
// the platform, how that came back, and a bounded part of it for whoever may read that (ADR-072, step 5). The
// markup of a step is that of the template "step", on a page and in the stream alike.

const (
	perPerson  = 4   // streams of one person in this process: a browser opens six connections to a host at most
	perProcess = 256 // streams of all of them

	beat    = 15 * time.Second // between two signs of life, at each of which the session and the right are asked again
	patient = 5 * time.Second  // for one write to a client that reads slowly, which holds the row as long
	settle  = 2 * time.Second  // between two looks at whether a run that has ended starts again

	pause    = 300 * time.Millisecond // without a step, after which a page of a run that goes on is written
	readTime = 5 * time.Second        // to read the steps for a page

	backLines = 40      // of what one call gave back
	backBytes = 4 << 10 // of the same
)

// readWords says in plain words what a call of a tool of the platform reads.
//
//kernelcheck:allow-var a table, which nothing writes
var readWords = map[string]string{
	"tool-change-lookup": "Looks up what changed", "tool-kubernetes-read": "Reads from Kubernetes", "tool-logs-query": "Searches the logs",
	"tool-metrics-query": "Asks the metrics", "tool-oncall-who": "Asks who is on call", "tool-runbook-fetch": "Reads the runbooks", "tool-traces-query": "Searches the traces",
}

// step is one line of what an agent does. Says is of the platform, or of the agent where Said is set. Back is
// "" for whoever may not read what came back.
type step struct {
	ID          string
	At          time.Time
	Says        string
	Said, Going bool
	Ref         string // r1, by which an answer names it
	Query       string
	Link, Host  string
	From, To    time.Time
	Came        string // how it came back, in words
	Back, Part  string // of what came back, and what to say where that is not all of it
}

// bounded returns what a page shows of a text, and what to say where that is not all of it.
func bounded(text string) (shown, note string) {
	text = strings.TrimRight(strings.ToValidUTF8(text, "\ufffd"), "\n")
	all := strings.Split(text, "\n")
	shown = strings.Join(all[:min(len(all), backLines)], "\n")
	if short, cut := clip(shown, backBytes); cut {
		return short, fmt.Sprintf("Only the beginning is shown: %d of %d bytes.", len(short), len(text))
	}
	if len(all) > backLines {
		return shown, fmt.Sprintf("Only the first %d of %d lines are shown.", backLines, len(all))
	}
	return shown, ""
}

// reads takes the result of the call of s.
func (s *step) reads(r *harnesses.ToolResult, back bool) {
	s.Going, s.Ref = false, cmp.Or(r.Result, s.Ref)
	if ref := r.Reference; ref != nil { // what GET /v1/incidents/{id} shows of the evidence too
		s.Query, _ = bounded(ref.Query)
		s.From, s.To = ref.From, ref.To
		s.Link, s.Host = away(ref.Link)
	}
	body := strings.TrimSpace(strings.TrimPrefix(r.Body, "["+r.Result+"]\n"))
	all := strings.Split(body, "\n")
	came := " came back."
	if r.Cut {
		came = " of a longer answer came back."
	}
	switch {
	case r.Status == tools.Refused:
		s.Came = "The call was refused."
	case r.Status == tools.Timeout:
		s.Came = "No answer came in time."
	case r.Status.Failure():
		s.Came = "It could not be read."
	case body == "" && r.Seen != "": // of a harness that reads with tools of its own, where nothing is scrubbed
		s.Came = "What came back is not shown here: the agent read it with a tool of its own."
	case body == "":
		s.Came = "There is no record of what came back."
	case slices.Contains(all, tools.Nothing):
		s.Came = "Nothing matched."
	case len(all) == 1:
		s.Came = "1 line" + came
	default:
		s.Came = strconv.Itoa(len(all)) + " lines" + came
	}
	if back && body != tools.Nothing {
		s.Back, s.Part = bounded(body)
	}
}

// transcript makes the lines of a page out of the steps of a run, from the first one on.
type transcript struct {
	back    bool // whoever reads may read what came back
	steps   []*step
	last    int64 // the seq of the last step
	attempt int
	// Of the last attempt alone, since the steps of those before it are void.
	count int              // of requests to a model and calls of tools
	calls map[string]*step // by the id that the harness gave the call
	refs  map[string]*step // by the id of the result
}

// add takes a step and returns the lines that are new or changed by it, in their order: none for what is no
// news for a person, such as a request to a model.
func (t *transcript) add(w *harnesses.Written) (out []*step) {
	t.last = w.Seq
	if w.Attempt != t.attempt || t.calls == nil {
		if len(t.steps) > 0 {
			out = append(t.over(), &step{ID: fmt.Sprintf("a%d", w.Attempt), At: w.At, Says: "The run starts again. What stands above this line does not count any more."})
		}
		t.attempt, t.count, t.calls, t.refs = w.Attempt, 0, map[string]*step{}, map[string]*step{}
	}
	at := &step{ID: fmt.Sprintf("s%d", w.Seq), At: w.At}
	named := func(tool string) string {
		name, _ := bounded(tool) // what a model wrote
		return cmp.Or(readWords[tool], "Uses the tool "+name)
	}
	switch {
	case w.ModelCall != nil:
		t.count++
	case w.ToolCall != nil:
		t.count++
		at.Says, at.Ref, at.Going = named(w.ToolCall.Name), w.ToolCall.Result, true
		t.calls[w.ToolCall.ID] = at
		out = append(out, at)
	case w.ToolResult != nil:
		if of := t.calls[w.ToolResult.CallID]; of != nil {
			at = of
		} else {
			at.Says = named(w.ToolResult.Tool)
		}
		at.reads(w.ToolResult, t.back)
		if at.Ref != "" {
			t.refs[at.Ref] = at
		}
		out = append(out, at)
	case w.Message != nil && strings.TrimSpace(w.Message.Text) != "":
		at.Said = true
		at.Says, at.Part = bounded(w.Message.Text)
		out = append(out, at)
	}
	for _, s := range out {
		if !slices.Contains(t.steps, s) {
			t.steps = append(t.steps, s)
		}
	}
	return out
}

// over ends the calls that nothing came back of, and returns them.
func (t *transcript) over() (out []*step) {
	for _, s := range t.steps {
		if s.Going {
			s.Going, s.Came = false, "The run ended before anything came back."
			out = append(out, s)
		}
	}
	return out
}

// back says why the person may not read what the tools gave back to a run of an incident, "" where they may.
//
// Such a text can hold lines of a log, and no public route shows it for an incident: the evidence there is a
// query and a link. Whoever holds chat.ask gets the same by a question, with the tools that a viewer may use. A run that
// a person asked for was offered the tools that this person may use, which can be more, and no step says which.
func (a *asker) back(t harnesses.Task) string {
	who, _ := identities.FromContext(a.ctx)
	if no := a.refused(tenants.ChatAsk); no != "" {
		return no
	}
	if t.Actor != "" && t.Actor != tools.PlatformActor && t.Actor != who.Subject() {
		return "Another person asked for this investigation, and it read with the rights of that person."
	}
	return ""
}

// investigation returns the record of a run of the incident, or harnesses.ErrNotFound for a run that is of
// something else, whatever the incident says.
func (a *asker) investigation(runs harnesses.Registry, incident, id string) (*harnesses.Record, error) {
	rec, err := runs.Get(a.ctx, id)
	if err == nil && (rec.Task.Kind != harnesses.Investigate || rec.Task.Subject != incidents.Subject(incident)) {
		err = harnesses.ErrNotFound
	}
	return rec, err
}

// work is what an agent does now, with the address of the stream that goes on where the page ends.
type work struct {
	Live         string
	Since        time.Time
	Steps        []*step
	Note, NoBack string
	Waits        string // why it does not go on now: nobody may take it up again
	Before       string // how the investigation before it ended, where that left no answer
}

// agentRead is what the page of an incident has of the transcripts of its runs.
type agentRead struct {
	Work   *work            // of the run that goes on
	Read   map[string]*step // of the run that the answer is of, by the name of the result
	NoBack string           // why what came back is not shown
	Ask    bool             // the person may ask about the incident
}

// agent reads the transcript of the run that goes on, and that of the answer. Without the row of the agents
// the page is as before. last says how the last one of those that have ended did.
func (a *asker) agent(rec incidents.Record, found *answer, last string) (out agentRead) {
	runs, ok := a.r.runs.get()
	if !ok {
		return out
	}
	out.Ask = a.refused(tenants.ChatAsk) == ""
	if at := slices.IndexFunc(rec.Runs, func(x incidents.Run) bool { return x.State == incidents.RunRunning }); at >= 0 {
		id := rec.Runs[at].ID
		switch run, err := a.investigation(runs, rec.ID, id); {
		case errors.Is(err, harnesses.ErrNotFound): // it is about to begin
		case err != nil:
			out.Work = &work{Note: a.failed("the steps", err)}
		default:
			t := &transcript{back: a.back(run.Task) == ""}
			out.Work = &work{Since: run.Started, NoBack: a.back(run.Task)}
			if err := a.r.written(a.ctx, runs, run, t); err != nil {
				out.Work.Note = a.failed("the steps", err)
			}
			out.Work.Steps, out.Work.Live = t.steps, fmt.Sprintf("%s/%s/runs/%s/steps?after=%d", listPath, rec.ID, id, t.last)
		}
	}
	if out.Work != nil && found == nil && slices.ContainsFunc(rec.Runs, incidents.Run.Over) {
		out.Work.Before = last
	}
	if found == nil || len(found.Evidence) == 0 {
		return out
	}
	run, err := a.investigation(runs, rec.ID, found.Run)
	if errors.Is(err, harnesses.ErrNotFound) {
		return out
	}
	if err == nil {
		if out.NoBack = a.back(run.Task); out.NoBack != "" {
			return out
		}
		t := &transcript{back: true}
		err = a.r.written(a.ctx, runs, run, t)
		out.Read = t.refs
	}
	if err != nil {
		out.NoBack = a.failed("the steps", err)
	}
	return out
}

// goes runs do on a goroutine of the row. It is false where the row began to unload after the request had
// entered it: Go has no other way to refuse that than a panic.
func (r *row) goes(label string, do func(context.Context) error) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			if err, is := p.(error); !is || !errors.Is(err, kernel.ErrInactive) {
				panic(p)
			}
			ok = false
		}
	}()
	r.act.Go(label, do)
	return true
}

// follow sends the steps of a run from the first one on, and then how that ended: nil once the run has ended
// and over, where there is one, says that it does not start again. It ends with ctx.
func (r *row) follow(ctx context.Context, runs harnesses.Registry, run string, over func(context.Context) bool) (<-chan *harnesses.Written, <-chan error) {
	steps, ended := make(chan *harnesses.Written), make(chan error, 1)
	if !r.goes("the steps of a run", func(context.Context) error { // ctx is of a request, which ends with the row
		for after := int64(0); ; {
			_, err := runs.Follow(ctx, run, after, func(s *harnesses.Written) error {
				select {
				case steps <- s:
					after = s.Seq
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			if err != nil || over == nil || over(ctx) {
				ended <- err
				return nil
			}
			select {
			case <-time.After(settle):
			case <-ctx.Done():
				ended <- ctx.Err()
				return nil
			}
		}
	}) {
		ended <- kernel.ErrInactive
	}
	return steps, ended
}

// written reads into t the steps that a run has now, all of them where it has ended.
//
// ponytail: harnesses does not say where the steps that are written end, so of a run that goes on the page has
// those that come without a pause, and its stream the rest. A read of the steps so far in harnesses ends that.
func (r *row) written(ctx context.Context, runs harnesses.Registry, rec *harnesses.Record, t *transcript) error {
	ctx, cancel := context.WithTimeout(ctx, readTime)
	defer cancel()
	steps, ended := r.follow(ctx, runs, rec.Task.Run, nil)
	for {
		var quiet <-chan time.Time
		if rec.Result.StoppedBy == "" {
			quiet = time.After(pause)
		}
		select {
		case s := <-steps:
			t.add(s)
		case err := <-ended:
			switch {
			case rec.Result.StoppedBy == "" && errors.Is(err, context.DeadlineExceeded):
				return nil // so many steps that the rest is for the stream
			case rec.Result.StoppedBy != "" && err == nil:
				t.over()
			}
			return err
		case <-quiet:
			return nil
		case <-r.act.Std().Done():
			return kernel.ErrInactive
		}
	}
}

// seats counts the streams that are open in this process.
type seats struct {
	mu  sync.Mutex
	all int
	by  map[string]int
}

// take takes a place for who, and returns what gives it back, or nil where none is free.
func (s *seats) take(who string) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.all >= perProcess || s.by[who] >= perPerson {
		return nil
	}
	if s.by == nil {
		s.by = map[string]int{}
	}
	s.all++
	s.by[who]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.all--
		if s.by[who]--; s.by[who] == 0 {
			delete(s.by, who)
		}
	}
}

// seen is the seq of the last step that the browser has: by the header with which it connects again, or by the
// address that the page gave it.
func seen(q *nethttp.Request) int64 {
	n, err := strconv.ParseInt(cmp.Or(q.Header.Get("Last-Event-ID"), q.URL.Query().Get("after")), 10, 64)
	if err != nil {
		return 0
	}
	return max(n, 0)
}

// event is one server-sent event. Each of the three ends of a line that the format knows begins another line of
// data, so that no text of a tool or a model ends the event or begins one.
func event(name string, id int64, data string) string {
	data = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimSpace(data))
	return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", id, name, strings.ReplaceAll(data, "\n", "\ndata: "))
}

// sends returns what writes to a stream and reports whether that has left. The deadline between two writes is
// behind the next beat: HTTP/2 ends a stream when it passes, also one that nobody writes to.
func sends(w nethttp.ResponseWriter) func(text string) bool {
	out := nethttp.NewResponseController(w)
	_ = out.SetReadDeadline(time.Time{}) // a run outlasts an ordinary request, and no single write may
	return func(text string) bool {
		_ = out.SetWriteDeadline(time.Now().Add(patient))
		_, err := io.WriteString(w, text)
		if err == nil {
			err = out.Flush()
		}
		_ = out.SetWriteDeadline(time.Now().Add(2 * beat))
		return err == nil || errors.Is(err, nethttp.ErrNotSupported)
	}
}

// stream sends the lines of a run as they come: "step" with one line, which takes the place of the one with its
// id, and "end". p is the permission of the page and over that of follow. Whoever has the page is whom the
// session and the roles name, so both are asked again at each beat, and the stream ends where they do not hold.
func (r *row) stream(w nethttp.ResponseWriter, q *nethttp.Request, runs harnesses.Registry, run string, p tenants.Permission, t *transcript, over func(context.Context) bool) {
	who, _ := identities.FromContext(q.Context())
	leave := r.seats.take(who.Subject())
	if leave == nil {
		w.Header().Set("Retry-After", strconv.Itoa(watch))
		nethttp.Error(w, "too many pages follow an agent at once: close one", nethttp.StatusTooManyRequests)
		return
	}
	defer leave()
	ctx, cancel := context.WithCancel(q.Context())
	defer cancel()
	after := seen(q)
	steps, ended := r.follow(ctx, runs, run, over)
	send := sends(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no") // of a proxy that would hold the events back
	if !send("retry: 5000\n\n") {
		return
	}
	alive := time.NewTicker(beat)
	defer alive.Stop()
	for {
		select {
		case s := <-steps:
			for _, x := range t.add(s) { // from the first step, since a result is a line with its call
				if s.Seq <= after {
					break
				}
				var b bytes.Buffer
				if err := r.pages["question"].ExecuteTemplate(&b, "step", x); err != nil {
					r.log.ErrorContext(ctx, "a step cannot be written", "run", run, "error", err)
					return
				}
				if !send(event("step", s.Seq, string(bytes.Map(straight, b.Bytes())))) {
					return
				}
			}
		case <-alive.C:
			a := r.asks(q)
			if _, err := r.claim(ctx, q); err != nil || a.refused(p) != "" || t.back && a.refused(tenants.ChatAsk) != "" || !send(": the run goes on\n\n") {
				return
			}
		case err := <-ended:
			if err == nil {
				send(event("end", t.last, "over"))
			} else if ctx.Err() == nil {
				r.log.WarnContext(ctx, "the steps of a run cannot be followed", "run", run, "error", err)
			}
			return
		case <-ctx.Done():
			return
		case <-r.act.Std().Done():
			return
		}
	}
}

// incidentSteps is the stream of an investigation. It is of this incident twice: the incident has the run, and the
// run is about the incident.
func (r *row) incidentSteps(w nethttp.ResponseWriter, q *nethttp.Request) {
	a, id, run := r.asks(q), q.PathValue("id"), q.PathValue("run")
	if no := a.refused(tenants.IncidentsView); no != "" {
		nethttp.Error(w, no, nethttp.StatusForbidden)
		return
	}
	d, ok := r.incidents.get()
	runs, ok2 := r.runs.get()
	if !ok || !ok2 {
		nethttp.Error(w, "the service that has the steps does not answer", nethttp.StatusServiceUnavailable)
		return
	}
	of := func(ctx context.Context) (incidents.Run, error) {
		rec, err := d.Get(ctx, id)
		if err != nil {
			return incidents.Run{}, err
		}
		at := slices.IndexFunc(rec.Runs, func(x incidents.Run) bool { return x.ID == run })
		if at < 0 {
			return incidents.Run{}, incidents.ErrNotFound
		}
		return rec.Runs[at], nil
	}
	err := incidents.ErrNotFound
	if incidentID.MatchString(id) {
		_, err = of(q.Context())
	}
	var rec *harnesses.Record
	if err == nil {
		rec, err = a.investigation(runs, id, run)
	}
	switch {
	case errors.Is(err, incidents.ErrNotFound), errors.Is(err, harnesses.ErrNotFound):
		nethttp.Error(w, "the incident has no such investigation", nethttp.StatusNotFound)
	case err != nil:
		a.failed("the steps", err)
		nethttp.Error(w, "the service that has the steps does not answer", nethttp.StatusServiceUnavailable)
	default:
		r.stream(w, q, runs, run, tenants.IncidentsView, &transcript{back: a.back(rec.Task) == ""}, func(ctx context.Context) bool {
			x, err := of(ctx) // the row of the incidents ends a run after its agent has, or starts it again
			return err == nil && x.Over()
		})
	}
}
