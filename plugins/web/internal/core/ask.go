// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// A question of a person is a run of the kind ask, as that of POST /v1/ask is (plugins/ask-api): the same task
// through the same Dispatch, which has the slots, the budget and the refusals. A POST begins the run and
// redirects to its page, and the run goes on whether anybody looks or not. A run is shown to the person who
// asked and to nobody else, since what it read is what that person may.

const (
	askPath   = "/ui/ask"
	maxAsk    = 3*harnesses.MaxQuestion + 8<<10 // a form writes a byte as three at most
	beginTime = 40 * time.Second                // for a question to begin, within the minute that a request has
	lookEvery = 100 * time.Millisecond          // for whether it has
)

var (
	// runID is the form of the id of a run. What has another one is no run, and may be no text for a store.
	//
	//kernelcheck:allow-var a compiled pattern, which nothing writes
	runID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	// onceID is that of the number that each form has, as rand.Text makes it.
	//
	//kernelcheck:allow-var a compiled pattern, which nothing writes
	onceID = regexp.MustCompile(`^[A-Z2-7]{26}$`)
	// cited is the mark of a result in an answer.
	//
	//kernelcheck:allow-var a compiled pattern, which nothing writes
	cited = regexp.MustCompile(`\[(r[0-9]+)\]`)
)

// errLate is a question that no agent took in beginTime.
var errLate = errors.New("web: the question did not begin in time")

// askForm is what a question is sent with. Once is new for each form that is shown: the id of the run comes from
// it and from what is asked, so a form that is sent twice asks once.
type askForm struct{ Once, Follows, About, Question string }

type askPage struct {
	Form  askForm
	Title string // of the incident that it is about
	Says  string // why the question before was not taken
}

// about returns the title of an incident that a question is about, or the code and the sentence that say why the
// person cannot ask about it.
func (a *asker) about(id string) (title string, code int, no string) {
	if no := a.refused(tenants.IncidentsView); no != "" {
		return "", nethttp.StatusForbidden, no
	}
	rec, err := a.one(id)
	switch {
	case errors.Is(err, incidents.ErrNotFound):
		return "", nethttp.StatusNotFound, "There is no such incident."
	case err != nil:
		return "", nethttp.StatusServiceUnavailable, a.failed("incidents", err)
	}
	return rec.Title, 0, ""
}

// own returns a question that the person asked, or harnesses.ErrNotFound for that of another one and for a run
// that is no question.
func (a *asker) own(runs harnesses.Registry, id string) (*harnesses.Record, error) {
	if !runID.MatchString(id) {
		return nil, harnesses.ErrNotFound
	}
	who, _ := identities.FromContext(a.ctx)
	rec, err := runs.Get(a.ctx, id)
	if err == nil && (rec.Task.Kind != harnesses.Ask || rec.Task.Actor != who.Subject()) {
		err = harnesses.ErrNotFound
	}
	return rec, err
}

// ask is the page with an empty form, about an incident where the address names one.
func (r *row) ask(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	if _, ok := theOne(a, w, tenants.ChatAsk, &r.runs, "the questions"); !ok {
		return
	}
	p := askPage{Form: askForm{Once: rand.Text(), About: q.URL.Query().Get("about")}}
	if p.Form.About != "" {
		title, code, no := a.about(p.Form.About)
		if no != "" {
			heading := "Not available"
			if code == nethttp.StatusNotFound {
				heading = "Not found"
			}
			r.message(w, a, code, heading, no)
			return
		}
		p.Title = title
	}
	r.asking(w, a, nethttp.StatusOK, p)
}

func (r *row) asking(w nethttp.ResponseWriter, a *asker, code int, p askPage) {
	f := a.frame("Ask", "Ask", p)
	f.Watch = 0 // it shows nothing that gets old, and a person writes here
	r.render(w, code, "ask", "page", f)
}

// send begins the run of a question and redirects to its page. A question that cannot begin comes back in its
// form with the reason, and nothing sends it again but the person.
func (r *row) send(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	form, code, no := r.sent(w, q, maxAsk)
	if no != "" {
		r.message(w, a, code, "Not asked", no+" Nothing was asked.")
		return
	}
	runs, ok := theOne(a, w, tenants.ChatAsk, &r.runs, "the questions")
	if !ok {
		return
	}
	in := askForm{form.Get("once"), form.Get("follows"), form.Get("about"), typed(form, "question")}
	p := askPage{Form: in}
	p.Form.Once = rand.Text()
	refuse := func(code int, after time.Duration, says string) {
		if after > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(seconds(after)))
		}
		p.Says = says
		r.asking(w, a, code, p)
	}
	who, _ := identities.FromContext(q.Context())
	t := &harnesses.Task{Kind: harnesses.Ask, Agent: r.cfg.Pillar, Question: in.Question, Actor: who.Subject()}
	switch {
	case in.Follows != "":
		p.Form.About = "" // it is about what the question before it was about
		rec, err := a.own(runs, in.Follows)
		if err != nil {
			if errors.Is(err, harnesses.ErrNotFound) {
				p.Form.Follows = "" // or the form is refused for ever
			}
			refuse(a.refusal(err))
			return
		}
		t.Follows, t.Agent, t.Subject = rec.Task.Run, rec.Task.Agent, rec.Task.Subject
	case in.About != "":
		title, code, no := a.about(in.About)
		if no != "" {
			if code == nethttp.StatusNotFound {
				p.Form.About = ""
			}
			refuse(code, 0, no+" Nothing was asked.")
			return
		}
		p.Title = title
		t.Subject = incidents.Subject(in.About)
	}
	switch {
	case !onceID.MatchString(in.Once):
		refuse(nethttp.StatusBadRequest, 0, "The form was not whole, so nothing was asked. Send it again.")
		return
	case in.Question == "":
		refuse(nethttp.StatusBadRequest, 0, "There is no question. Write one.")
		return
	}
	if err := t.Check(); err != nil {
		refuse(a.refusal(err))
		return
	}
	t.Run = runOf(in.Once, who.Tenant(), t.Actor, t.Agent, t.Subject, t.Follows, t.Question)
	_, err := runs.Get(q.Context(), t.Run) // it is there where this form was sent before
	if errors.Is(err, harnesses.ErrNotFound) {
		err = r.begin(q.Context(), runs, t)
	}
	switch {
	case q.Context().Err() != nil: // the person has left
	case err != nil:
		refuse(a.refusal(err))
	default:
		nethttp.Redirect(w, q, askPath+"/"+t.Run, nethttp.StatusSeeOther)
	}
}

// runOf is the id of the run of a form. The person is a part of it, so nobody can name the run of another one.
func runOf(parts ...string) string {
	raw, _ := json.Marshal(parts) // of texts, which always have a form
	sum := sha256.Sum256(raw)
	return "web-" + hex.EncodeToString(sum[:20])
}

// begin hands a question to the dispatcher, and returns once its run has begun, or is recorded for the process
// that will work it, or is refused. Dispatch lasts as long as a run that this process works, so it is on a
// goroutine of the row: the run ends by itself or with the row, and not with the request.
func (r *row) begin(q context.Context, runs harnesses.Registry, t *harnesses.Task) error {
	h, _ := tenants.FromContext(q)
	ctx, cancel := context.WithCancel(tenants.With(r.act.Std(), h))
	done := make(chan error, 1)
	if !r.goes("a question", func(context.Context) error {
		defer cancel()
		_, err := runs.Dispatch(ctx, t)
		if err != nil && ctx.Err() == nil {
			r.log.InfoContext(ctx, "a question did not begin, or stopped with no result", "run", t.Run, "error", err)
		}
		done <- err
		return nil
	}) {
		cancel()
		return kernel.ErrInactive
	}
	refused, tick, late := (<-chan error)(done), time.NewTicker(lookEvery), time.NewTimer(beginTime)
	defer tick.Stop()
	defer late.Stop()
	for {
		select {
		case err := <-refused:
			if wait := (*harnesses.Wait)(nil); errors.As(err, &wait) && wait.Why == harnesses.Going {
				refused = nil // the same form was sent twice at once, and the other one begins it
				continue
			}
			return err
		case <-tick.C:
			if rec, err := runs.Get(q, t.Run); err == nil && !rec.Started.IsZero() {
				return nil
			}
		case <-late.C:
			cancel()
			return errLate
		case <-q.Done():
			return q.Err()
		}
	}
}

// refusal is the code, the time to wait and the sentence for a question that was not taken, as POST /v1/ask has
// them. The person gets what a person can cure, and the log the rest.
func (a *asker) refusal(err error) (int, time.Duration, string) {
	var wait *harnesses.Wait
	switch {
	case errors.As(err, &wait):
		code, why := nethttp.StatusServiceUnavailable, string(wait.Why)
		if wait.Why == harnesses.NoSlot || wait.Why == harnesses.NoBudget {
			code = nethttp.StatusTooManyRequests
		}
		if wait.What != "" {
			why += " (" + wait.What + ")"
		}
		after := max(wait.After, time.Second)
		return code, after, fmt.Sprintf("Your question did not begin: %s. It does not wait here. Send it again after %d seconds.", why, seconds(after))
	case errors.Is(err, harnesses.ErrTask):
		return nethttp.StatusBadRequest, 0, "Your question was not taken: " + strings.TrimPrefix(err.Error(), harnesses.ErrTask.Error()+": ") + "."
	case errors.Is(err, harnesses.ErrNotFound):
		return nethttp.StatusNotFound, 0, "You have no such question, so there is nothing to go on from."
	case errors.Is(err, errLate):
		return nethttp.StatusServiceUnavailable, time.Second, "Your question did not begin in time and was taken back. Send it again."
	case errors.Is(err, kernel.ErrInactive), errors.Is(err, tenanttrees.ErrNoTree), errors.Is(err, context.Canceled):
		return nethttp.StatusServiceUnavailable, time.Second, "A service of the site starts again. Send your question again in a moment."
	}
	a.r.log.WarnContext(a.ctx, "a question failed", "error", err)
	return nethttp.StatusInternalServerError, 0, "Your question failed, and the log of the site says why."
}

// seconds is d in whole seconds, rounded up.
func seconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// piece is a part of an answer: a text, or the mark of a result that the run has.
type piece struct{ Text, Ref string }

// paragraphs splits an answer, which is the text of a model, and finds the results that it names: those that the
// run has, in the order of the text, and the names of those that it has not, which stay text.
func paragraphs(text string, refs map[string]*step) (out [][]piece, named []*step, none []string) {
	for _, p := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		var pieces []piece
		at := 0
		for _, m := range cited.FindAllStringSubmatchIndex(p, -1) {
			ref := p[m[2]:m[3]]
			s := refs[ref]
			if s == nil {
				if !slices.Contains(none, ref) {
					none = append(none, ref)
				}
				continue
			}
			if !slices.Contains(named, s) {
				named = append(named, s)
			}
			pieces, at = append(pieces, piece{Text: p[at:m[0]]}, piece{Ref: ref}), m[1]
		}
		out = append(out, append(pieces, piece{Text: p[at:]}))
	}
	return out, named, none
}

type questionPage struct {
	Question   string
	Asked      time.Time
	About      string // the id of an incident
	Title      string // of that incident, "" where it cannot be read
	Follows    string
	Work       *work // while it goes on
	Answer     [][]piece
	Says       string   // where there is no answer
	Marks      []string // what code says of the answer
	Count      int      // of requests to a model and calls of tools
	Took       time.Duration
	Evidence   []*step // what the answer names
	Steps      []*step
	Note       string // in place of the steps
	By, Absent string // the harness that ran, and the one that was selected and did not come
	Form       *askForm
}

// question is the page of a run: its steps while it goes on, and then its answer.
func (r *row) question(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	runs, ok := theOne(a, w, tenants.ChatAsk, &r.runs, "the questions")
	if !ok {
		return
	}
	rec, err := a.own(runs, q.PathValue("run"))
	if err != nil {
		r.none(w, a, err, harnesses.ErrNotFound, "You have no such question.", "the questions")
		return
	}
	res := &rec.Result
	p := questionPage{Question: rec.Task.Question, Asked: rec.Asked, Follows: rec.Task.Follows, By: res.Harness, Absent: res.Instead}
	if id, ok := incidents.OfSubject(rec.Task.Subject); ok {
		p.About = id
		p.Title, _, _ = a.about(id)
	}
	t := &transcript{back: true} // it is the person's own
	if err := r.written(a.ctx, runs, rec, t); err != nil {
		p.Note = a.failed("the steps", err)
	}
	f := a.frame("Ask", "Ask", &p)
	if res.StoppedBy == "" {
		p.Work = &work{Live: fmt.Sprintf("%s/%s/steps?after=%d", askPath, url.PathEscape(rec.Task.Run), t.last), Since: rec.Started, Steps: t.steps, Note: p.Note, Waits: strings.TrimPrefix(rec.Waits, "harnesses: ")}
		r.render(w, nethttp.StatusOK, "question", "page", f)
		return
	}
	f.Watch = 0 // it has ended, and a person writes the next question here
	p.Steps, p.Count = t.steps, t.count
	if !rec.Started.IsZero() {
		p.Took = rec.Closed.Sub(rec.Started).Round(time.Second)
	}
	if res.Answer == nil {
		why := "it was stopped by " + string(res.StoppedBy)
		if res.StoppedBy == harnesses.Cancelled {
			why = "it was cancelled, as when a service of the site starts again"
		}
		p.Says = "The run ended without an answer: " + cmp.Or(strings.TrimPrefix(strings.TrimSuffix(res.Failure, "."), "harnesses: "), why) + "."
	} else {
		var none []string
		p.Answer, p.Evidence, none = paragraphs(res.Answer.Text, t.refs)
		if len(p.Answer) == 0 {
			p.Says = "The answer is empty."
		}
		p.Marks = marks(incidents.Run{StoppedBy: string(res.StoppedBy), Steps: t.count, Flags: flagsOf(res)})
		if len(none) > 0 && p.Note == "" {
			p.Marks = append(p.Marks, "The answer names results that the run does not have: "+strings.Join(none, ", ")+".")
		}
		p.Form = &askForm{Once: rand.Text(), Follows: rec.Task.Run}
	}
	r.render(w, nethttp.StatusOK, "question", "page", f)
}

// flagsOf are the marks that code set on an answer. One that a cap cut short is incomplete, whether its pillar
// names a checker or not.
func flagsOf(res *harnesses.Result) (out []string) {
	if res.Checked != nil {
		out = slices.Clone(res.Checked.Flags)
	}
	if res.StoppedBy.Partial() && !slices.Contains(out, incidents.Incomplete) {
		out = append(out, incidents.Incomplete)
	}
	return out
}

// questionSteps is the stream of a question of the person.
func (r *row) questionSteps(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	if no := a.refused(tenants.ChatAsk); no != "" {
		nethttp.Error(w, no, nethttp.StatusForbidden)
		return
	}
	runs, ok := r.runs.get()
	if !ok {
		nethttp.Error(w, "the service that runs the agent does not answer", nethttp.StatusServiceUnavailable)
		return
	}
	rec, err := a.own(runs, q.PathValue("run"))
	switch {
	case errors.Is(err, harnesses.ErrNotFound):
		nethttp.Error(w, "you have no such question", nethttp.StatusNotFound)
	case err != nil:
		a.failed("the questions", err)
		nethttp.Error(w, "the service that has the steps does not answer", nethttp.StatusServiceUnavailable)
	default:
		r.stream(w, q, runs, rec.Task.Run, tenants.ChatAsk, &transcript{back: true}, nil)
	}
}
