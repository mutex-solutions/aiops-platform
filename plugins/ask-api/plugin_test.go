// SPDX-License-Identifier: Apache-2.0

package askapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	askapi "github.com/mutex-solutions/aiops-platform/plugins/ask-api"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the row over the fakes of harnesses and http. A request names its caller in the header As,
// "<tenant> <subject>", of whom bob may not ask.
type site struct {
	*testing.T
	http *httpfake.Fake
	runs *harnessesfake.Fake
	reg  harnesses.Registry
	row  *kernel.Fiber
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t}
	root := kerneltest.New(t)
	var routes, runs kernel.Plugin
	s.http, routes = httpfake.New()
	s.runs, runs = harnessesfake.New()
	kerneltest.Mount(root, routes, runs, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = harnesses.Key.Of(c); return nil }}))
	if s.row = root.Plugin(askapi.Plugin, nil); s.row.Await(t.Context()) != nil {
		t.Fatal("the row did not start")
	}
	s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant, subject, ok := strings.Cut(r.Header.Get("As"), " ")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.Caller(tenant, subject, true)), ok
	})
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		who, _ := identities.FromContext(ctx)
		return p == tenants.ChatAsk && who.Subject() != "fake#bob"
	})
	return s
}

type event struct {
	name string
	data string
}

// asks makes a request of the caller and returns the answer and its events.
func (s *site) asks(as, route, body string) (*nethttp.Response, string, []event) {
	s.Helper()
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequestWithContext(s.Context(), method, path, strings.NewReader(body))
	r.Header.Set("As", as)
	resp := s.http.Do(httpdef.Public, r)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	var out []event
	for _, part := range strings.Split(strings.TrimSuffix(string(b), "\n\n"), "\n\n") {
		name, data, _ := strings.Cut(part, "\n")
		out = append(out, event{strings.TrimPrefix(name, "event: "), strings.TrimPrefix(data, "data: ")})
	}
	return resp, string(b), out
}

func (s *site) script() {
	s.runs.Script(&harnesses.Step{Message: &harnesses.Message{Text: "so far\n\nevent: end"}}, &harnesses.Step{Answer: &harnesses.Answer{Text: "because [r1]", StoppedBy: harnesses.Done}})
}

func names(all []event) (out []string) {
	for _, e := range all {
		out = append(out, e.name)
	}
	return out
}

func run(t *testing.T, all []event) string {
	t.Helper()
	var is struct{ Run string }
	if len(all) == 0 || json.Unmarshal([]byte(all[0].data), &is) != nil || is.Run == "" {
		t.Fatalf("the first event names no run: %+v", all)
	}
	return is.Run
}

func TestAQuestion(t *testing.T) {
	s := newSite(t)
	s.script()
	resp, text, got := s.asks("acme alice", "POST /v1/ask", `{"question": "why?", "subject": "service:a"}`)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" || !slices.Equal(names(got), []string{"run", "step", "step", "end"}) {
		t.Fatalf("the answer is %d %v %q", resp.StatusCode, resp.Header, text)
	}
	var end harnesses.Result
	if err := json.Unmarshal([]byte(got[3].data), &end); err != nil || end.Answer == nil || end.Answer.Text != "because [r1]" || end.Run != run(t, got) {
		t.Errorf("the end is %s, %v; want the result of the run", got[3].data, err)
	}
	var step harnesses.Written
	if err := json.Unmarshal([]byte(got[1].data), &step); err != nil || step.Seq != 1 || step.Message == nil {
		t.Errorf("the first step is %s, %v", got[1].data, err)
	}
	id := run(t, got)
	rec, err := s.reg.Get(tenantsfake.As(t.Context(), "acme"), id)
	if err != nil || rec.Task != (harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Subject: "service:a", Question: "why?", Actor: "fake#alice", Run: id}) {
		t.Errorf("the run is %+v, %v; want the question of the caller, for the pillar of the config", rec, err)
	}
	// The run again, and what is behind a step.
	if _, _, again := s.asks("acme alice", "GET /v1/ask/"+id, ""); !slices.Equal(again, got) {
		t.Errorf("GET gives %+v, want the same events", again)
	}
	if _, _, rest := s.asks("acme alice", "GET /v1/ask/"+id+"?after=1", ""); !slices.Equal(names(rest), []string{"run", "step", "end"}) {
		t.Errorf("GET behind the first step gives %v", names(rest))
	}
	// Nobody else sees that it is there.
	for _, as := range []string{"acme carol", "globex alice"} {
		if resp, text, _ := s.asks(as, "GET /v1/ask/"+id, ""); resp.StatusCode != 404 || strings.Contains(text, "why") {
			t.Errorf("the run for %s = %d %q, want 404", as, resp.StatusCode, text)
		}
	}
	if resp, _, _ := s.asks("acme carol", "POST /v1/ask", `{"question": "and then?", "follows": "`+id+`"}`); resp.StatusCode != 404 {
		t.Errorf("a question that follows that of another = %d, want 404", resp.StatusCode)
	}
	if resp, _, _ := s.asks("acme alice", "POST /v1/ask", `{"question": "and then?", "follows": "`+id+`"}`); resp.StatusCode != 200 {
		t.Errorf("a question that follows the first = %d, want 200", resp.StatusCode)
	}
	for _, route := range []string{"POST /v1/ask", "GET /v1/ask/" + id} {
		if resp, _, _ := s.asks("acme bob", route, `{"question": "why?"}`); resp.StatusCode != 403 {
			t.Errorf("%s of one who may not ask = %d, want 403", route, resp.StatusCode)
		}
	}
}

func TestRefusals(t *testing.T) {
	s := newSite(t)
	for body, want := range map[string]int{"": 400, `{}`: 400, `{"question": 1}`: 400, `{"question": "a", "actor": "fake#root"}`: 400, `{"question": "a"} {}`: 400,
		`{"question": "` + strings.Repeat("a", harnesses.MaxQuestion+8<<10) + `"}`: 413} {
		if resp, text, _ := s.asks("acme alice", "POST /v1/ask", body); resp.StatusCode != want {
			t.Errorf("the body %.40q = %d %q, want %d", body, resp.StatusCode, text, want)
		}
	}
	for _, path := range []string{"run-that-is-none", "run-that-is-none?after=-1", "run-that-is-none?after=x"} {
		want := 400
		if !strings.Contains(path, "?") {
			want = 404
		}
		if resp, _, _ := s.asks("acme alice", "GET /v1/ask/"+path, ""); resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}
	for why, want := range map[harnesses.Reason]int{harnesses.NoSlot: 429, harnesses.NoBudget: 429, harnesses.Paused: 503, harnesses.NoHarness: 503} {
		s.runs.Refuse(&harnesses.Wait{Why: why, After: 90 * time.Second})
		resp, text, _ := s.asks("acme alice", "POST /v1/ask", `{"question": "why?"}`)
		if resp.StatusCode != want || resp.Header.Get("Retry-After") != "90" || !strings.Contains(text, string(why)) {
			t.Errorf("a question while %s = %d %q %v, want %d and when to try again", why, resp.StatusCode, text, resp.Header, want)
		}
	}
}

// A question whose dispatch finds the tree of the tenant not mounted is told to come again, and nothing
// that the error says reaches the caller.
func TestAQuestionWhileTheRowsOfTheTenantStart(t *testing.T) {
	s := newSite(t)
	const detail = "the directory is away"
	s.runs.Refuse(fmt.Errorf("%s: %w", detail, tenanttrees.ErrNoTree))
	resp, text, _ := s.asks("acme alice", "POST /v1/ask", `{"question": "why?"}`)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "1" || strings.TrimSpace(text) != "the rows of the tenant start: try again" ||
		strings.Contains(text, detail) || strings.Contains(text, tenanttrees.ErrNoTree.Error()) {
		t.Errorf("a question while the rows start = %d %q %v; want 503, Retry-After 1 and the words alone", resp.StatusCode, text, resp.Header)
	}
}

// A run that another process works is followed there too.
func TestAQuestionThatIsHandedOver(t *testing.T) {
	s := newSite(t)
	s.script()
	s.runs.HandOver(true)
	go func() {
		for t.Context().Err() == nil {
			_ = s.runs.Work(tenantsfake.As(t.Context(), "acme"), s.reg)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if resp, text, got := s.asks("acme alice", "POST /v1/ask", `{"question": "why?"}`); resp.StatusCode != 200 || !slices.Equal(names(got), []string{"run", "step", "step", "end"}) {
		t.Errorf("the answer is %d %q", resp.StatusCode, text)
	}
}

// A run that gives no answer ends with what it did, and a question may go on from it.
func TestAQuestionWithNoAnswer(t *testing.T) {
	s := newSite(t)
	s.runs.Script(&harnesses.Step{Message: &harnesses.Message{Text: "the disk is full"}})
	_, text, got := s.asks("acme alice", "POST /v1/ask", `{"question": "why?"}`)
	var end harnesses.Result
	if last := got[len(got)-1]; last.name != "end" || json.Unmarshal([]byte(last.data), &end) != nil || end.Answer != nil || !strings.Contains(end.Digest, "the disk is full") {
		t.Fatalf("a run with no answer gives %q, want its digest", text)
	}
	s.script()
	if resp, text, _ := s.asks("acme alice", "POST /v1/ask", `{"question": "and then?", "follows": "`+end.Run+`"}`); resp.StatusCode != 200 || !strings.Contains(text, "because") {
		t.Errorf("a question that follows it = %d %q, want its answer", resp.StatusCode, text)
	}
}

// A client that leaves once it has the id of its run finds the answer there later, and an explicit cancel
// ends a run. One that leaves before it has the id leaves nothing behind.
func TestAClientThatLeaves(t *testing.T) {
	type client struct {
		*httptest.ResponseRecorder
		leave context.CancelFunc
	}
	for name, do := range map[string]func(t *testing.T, h hang, ask func() client, call func(method, run string) *httptest.ResponseRecorder){
		"with the id": func(t *testing.T, h hang, ask func() client, call func(string, string) *httptest.ResponseRecorder) {
			c := ask()
			id := (<-h.got).Run.ID
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if !strings.HasPrefix(c.Body.String(), "event: run\ndata: {\"run\":\""+id+"\"}\n\n") {
				t.Fatalf("after two seconds the client has %q, want the id of its run", c.Body)
			}
			c.leave()
			synctest.Wait()
			close(h.release)
			synctest.Wait()
			if got := call("GET", id).Body.String(); !strings.Contains(got, "event: end\n") || !strings.Contains(got, `"text":"because"`) {
				t.Errorf("the run of a client that left is %q, want its answer", got)
			}
		},
		"before the id": func(t *testing.T, h hang, ask func() client, call func(string, string) *httptest.ResponseRecorder) {
			c := ask()
			id := (<-h.got).Run.ID
			c.leave()
			synctest.Wait()
			if got := call("GET", id).Body.String(); !strings.Contains(got, `"stoppedBy":"cancelled"`) {
				t.Errorf("the run that nobody knows of is %q, want it cancelled", got)
			}
		},
		"with a cancel": func(t *testing.T, h hang, ask func() client, call func(string, string) *httptest.ResponseRecorder) {
			c := ask()
			id := (<-h.got).Run.ID
			time.Sleep(2 * time.Second)
			for range 2 { // the second one finds it ended
				if got := call("DELETE", id); got.Code != nethttp.StatusNoContent {
					t.Errorf("DELETE = %d %q, want 204", got.Code, got.Body)
				}
				synctest.Wait()
			}
			if got := c.Body.String(); !strings.Contains(got, "event: end\n") || !strings.Contains(got, `"stoppedBy":"cancelled"`) {
				t.Errorf("the client of a run that was cancelled has %q, want its end", got)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := hang{make(chan *harnesses.Request, 1), make(chan struct{})}
				runs, p := harnessesfake.New()
				d, _ := serve(t, p, kernel.Define(kernel.Plugin{ID: "test/loop", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
					Apply: func(c *kernel.Context, _ any) error {
						return harnesses.Key.Of(c).Register(c, harnessesfake.Default, h)
					}}))
				do(t, h, func() client {
					in, leave := context.WithCancel(t.Context())
					c := client{httptest.NewRecorder(), leave}
					go d.ServeHTTP(c, httptest.NewRequestWithContext(in, "POST", "/v1/ask", strings.NewReader(`{"question": "why?"}`)))
					return c
				}, func(method, run string) *httptest.ResponseRecorder {
					w := httptest.NewRecorder()
					d.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, "/v1/ask/"+run, nil))
					return w
				})
				synctest.Wait()
				if held := runs.Inventory(); !slices.Equal(held, []string{harnesses.Label(harnessesfake.Default)}) {
					t.Errorf("after it the dispatcher holds %v, want the harness alone", held)
				}
			})
		})
	}
}

// A person cancels a run of his own, and one that another process works says so.
func TestWhoMayCancel(t *testing.T) {
	s := newSite(t)
	s.runs.HandOver(true)
	const run = "run-00000001"
	if _, err := s.reg.Dispatch(tenantsfake.As(t.Context(), "acme"), &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Actor: "fake#alice", Run: run}); err != nil {
		t.Fatal(err)
	}
	for as, want := range map[string]int{"acme alice": 409, "acme carol": 404, "globex alice": 404, "acme bob": 403} {
		if resp, text, _ := s.asks(as, "DELETE /v1/ask/"+run, ""); resp.StatusCode != want {
			t.Errorf("DELETE of %s = %d %q, want %d", as, resp.StatusCode, text, want)
		}
	}
}

// unloading is the context of a request that the row unloads under: do runs as the request makes a
// context of its own of it, which is after the row took the request and before it follows the run.
type unloading struct {
	context.Context
	once sync.Once
	do   func()
}

func (u *unloading) Done() <-chan struct{} {
	u.once.Do(u.do)
	return u.Context.Done()
}

// A request that the row took just as it unloads is told to come again.
func TestARequestThatTheRowUnloadsUnder(t *testing.T) {
	for _, route := range []string{"POST /v1/ask", "GET /v1/ask/"} {
		s := newSite(t)
		s.script()
		if strings.HasPrefix(route, "GET") {
			_, _, got := s.asks("acme alice", "POST /v1/ask", `{"question": "why?"}`)
			route += run(t, got)
		}
		began := false
		s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
			return &unloading{Context: identities.With(tenantsfake.As(r.Context(), "acme"), identitiesfake.Caller("acme", "alice", true)), do: func() {
				go func() { _ = s.row.Dispose(context.WithoutCancel(t.Context())) }()
				for !began {
					st, err := s.row.State(t.Context())
					if began = st == kernel.Unloading; err != nil {
						t.Errorf("the state of the row: %v", err)
						return
					}
				}
			}}, true
		})
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s panics: %v", route, p)
				}
			}()
			if resp, text, _ := s.asks("acme alice", route, `{"question": "why?"}`); !began || resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "1" {
				t.Errorf("%s = %d %q %v, the row unloads: %v; want 503 and when to try again", route, resp.StatusCode, text, resp.Header, began)
			}
		}()
	}
}

// door is the provider of http with a real server of the standard library behind it, where every caller
// is alice of acme.
type door struct{ nethttp.ServeMux }

func (d *door) Handle(_ *kernel.Context, r httpdef.Route) error {
	d.ServeMux.HandleFunc(r.Pattern, func(w nethttp.ResponseWriter, q *nethttp.Request) {
		r.Handler.ServeHTTP(w, q.WithContext(identities.With(tenantsfake.As(q.Context(), "acme"), identitiesfake.Caller("acme", "alice", true))))
	})
	return nil
}

func serve(t *testing.T, ps ...kernel.Plugin) (*door, *kernel.Fiber) {
	t.Helper()
	root := kerneltest.New(t)
	d := &door{}
	kerneltest.Mount(root, append(ps, kernel.Define(kernel.Plugin{ID: "test/door", Provides: []kernel.AnyKey{httpdef.Key},
		Apply: func(c *kernel.Context, _ any) error { return httpdef.Key.Provide(c, httpdef.Routes(d)) }}))...)
	row := root.Plugin(askapi.Plugin, nil)
	if err := row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d, row
}

// Selection can take the whole minute that the server gives an ordinary request.
type selecting struct {
	harnesses.Registry
	wait *harnesses.Wait
	left chan struct{}
}

func (s selecting) Dispatch(ctx context.Context, task *harnesses.Task) (*harnesses.Result, error) {
	if s.wait == nil {
		return &harnesses.Result{Run: task.Run}, nil
	}
	select {
	case <-time.After(61 * time.Second):
		return nil, s.wait
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s selecting) Get(ctx context.Context, _ string) (*harnesses.Record, error) {
	if s.wait != nil && s.wait.Why == harnesses.NoSlot { // a slow read must not hold back the refusal
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Minute):
		}
	}
	if s.wait != nil {
		return nil, harnesses.ErrNotFound
	}
	return &harnesses.Record{}, nil
}

func (s selecting) Follow(ctx context.Context, run string, _ int64, _ func(*harnesses.Written) error) (*harnesses.Record, error) {
	defer close(s.left)
	if s.wait == nil {
		<-time.After(16 * time.Second)
		return &harnesses.Record{Result: harnesses.Result{Run: run, StoppedBy: harnesses.Done}}, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

type timed struct {
	*httptest.ResponseRecorder
	read, write time.Time
	expired     bool
	onRead      func()
	onWrite     func()
}

func (w *timed) SetReadDeadline(at time.Time) error {
	w.read = at
	if w.onRead != nil {
		w.onRead()
	}
	return nil
}

func (w *timed) SetWriteDeadline(at time.Time) error {
	w.expired = w.expired || !time.Now().Before(w.write)
	w.write = at
	if w.onWrite != nil {
		w.onWrite()
	}
	return nil
}

func question(t *testing.T, wait *harnesses.Wait, unload bool) *timed {
	t.Helper()
	s := selecting{wait: wait, left: make(chan struct{})}
	d, row := serve(t, kernel.Define(kernel.Plugin{ID: "test/selecting", Provides: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Provide(c, s) }}))
	until := time.Now().Add(time.Minute)
	w := &timed{ResponseRecorder: httptest.NewRecorder(), read: until, write: until}
	if unload {
		w.onRead = func() { // after Follow starts, before the watcher starts
			if err := row.Dispose(t.Context()); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
	}
	d.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/v1/ask", strings.NewReader(`{"question":"why?"}`)))
	synctest.Wait()
	select {
	case <-s.left:
	default:
		t.Error("the follower did not start or did not leave")
	}
	return w
}

func TestAHeartbeatWaitsForTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for why, code := range map[harnesses.Reason]int{harnesses.NoHarness: 503, harnesses.NoSlot: 429} {
			w := question(t, &harnesses.Wait{Why: why, After: 5 * time.Second}, false)
			if w.Code != code || w.Header().Get("Retry-After") != "5" || !strings.Contains(w.Body.String(), string(why)) || w.Flushed {
				t.Errorf("after selection got %d %v %q, want %d before the stream", w.Code, w.Header(), w.Body, code)
			}
			if !w.read.IsZero() || w.expired || !time.Now().Before(w.write) {
				t.Errorf("the request outlasted its deadlines: read %v, write %v, expired %t", w.read, w.write, w.expired)
			}
		}
		w := question(t, nil, false)
		if !strings.HasPrefix(w.Body.String(), "event: run\n") || !strings.Contains(w.Body.String(), "\n\n: the run goes on\n\nevent: end\n") {
			t.Errorf("a quiet run got %q, want a heartbeat before its end", w.Body)
		}
	})
}

func TestUnloadBetweenFollowerAndWatcherRefusesTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := question(t, &harnesses.Wait{Why: harnesses.NoHarness}, true)
		if w.Code != 503 || w.Header().Get("Retry-After") != "1" || w.Flushed {
			t.Errorf("unload got %d %v %q, want 503 with a second to wait", w.Code, w.Header(), w.Body)
		}
	})
}

// The handler does not return while its watcher is still in the writer. A watcher that hears of the end of the
// handler first writes nothing, so the request is made until one does.
func TestTheHandlerWaitsForItsWatcher(t *testing.T) {
	for range 200 {
		if watched(t) {
			return
		}
	}
	t.Error("no watcher came to the writer")
}

// watched cancels a request, holds its watcher in the writer and says whether it came there.
func watched(t *testing.T) (came bool) {
	synctest.Test(t, func(t *testing.T) {
		s := selecting{wait: &harnesses.Wait{Why: harnesses.NoHarness, After: 5 * time.Second}, left: make(chan struct{})}
		d, _ := serve(t, kernel.Define(kernel.Plugin{ID: "test/selecting", Provides: []kernel.AnyKey{harnesses.Key},
			Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Provide(c, s) }}))
		until := time.Now().Add(time.Minute)
		arm, release, in := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
		w := &timed{ResponseRecorder: httptest.NewRecorder(), read: until, write: until}
		w.onWrite = func() {
			select {
			case <-arm:
				in <- struct{}{}
				<-release
			default:
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			d.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/v1/ask", strings.NewReader(`{"question":"why?"}`)))
		}()
		synctest.Wait()
		close(arm)
		cancel()
		synctest.Wait()
		came = len(in) > 0
		select {
		case <-returned:
			if came {
				t.Error("the handler returned while its watcher was still in the writer")
			}
		default:
		}
		close(release)
		synctest.Wait()
		select {
		case <-returned:
		default:
			t.Error("the handler did not return after its watcher")
		}
	})
	return came
}

// A client that stops to read holds neither the row nor its connection.
func TestAClientThatDoesNotRead(t *testing.T) {
	runs, p := harnessesfake.New()
	d, row := serve(t, p)
	var steps []*harnesses.Step
	for range 1000 { // far more than the buffers of a connection
		steps = append(steps, &harnesses.Step{Message: &harnesses.Message{Text: strings.Repeat("a", 32<<10)}})
	}
	runs.Script(append(steps, &harnesses.Step{Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})...)
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	const body = `{"question": "why?"}`
	if _, err := fmt.Fprintf(conn, "POST /v1/ask HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 12)
	if _, err := io.ReadFull(conn, head); err != nil || string(head) != "HTTP/1.1 200" {
		t.Fatalf("the answer begins with %q, %v", head, err)
	}
	time.Sleep(500 * time.Millisecond) // the stream has filled the connection by then
	within, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	begun := time.Now()
	err = errors.Join(row.Dispose(within), row.Await(within))
	if st, _ := row.State(t.Context()); err != nil || st != kernel.Disposed {
		t.Errorf("after %s the row is %s: %v; want it gone at once", time.Since(begun), st, err)
	}
}

// hang is a harness that answers once it is released, and else waits for the end of its run.
type hang struct {
	got     chan *harnesses.Request
	release chan struct{}
}

func (hang) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/hang", Version: "1", Kinds: harnesses.Kinds()}
}

func (h hang) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	h.got <- req
	select {
	case <-h.release:
		return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})
	case <-ctx.Done():
		return ctx.Err()
	}
}
