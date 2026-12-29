// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	web "github.com/mutex-solutions/aiops-platform/plugins/web"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// investigated puts the transcript of a run of the incident i-1, which goes on.
func (s *site) investigated(d *desk, id, actor, text string) {
	d.set(func() {
		d.recs[id] = &harnesses.Record{Task: harnesses.Task{Kind: harnesses.Investigate, Agent: "incident", Subject: incidents.Subject("i-1"), Actor: actor, Run: id}, Started: start.Add(-time.Minute)}
		d.steps[id] = numbered(worked(text)...)
	})
}

// The steps are for whoever sees the incident, and what a tool gave back for whoever may ask the agent too: it can
// hold lines of a log, and no public route shows it for an incident.
func TestWhoReadsWhatCameBack(t *testing.T) {
	s, d := withAgents(t)
	// The run that has ended names its first result as the evidence r1.
	s.cases.records[0].Runs[1].RCA = []byte(strings.Replace(string(s.cases.records[0].Runs[1].RCA), `"r3"`, `"r1"`, 1))
	s.investigated(d, "n-1", tools.PlatformActor, "")
	s.investigated(d, "n-2", tools.PlatformActor, "")
	d.set(func() { d.recs["n-1"].Result.StoppedBy = harnesses.Done })
	paths := []string{"/ui/incidents/i-1", "/ui/incidents/i-1/runs/n-1/steps"}
	for _, who := range []string{"viewer", "approver"} {
		b := signedIn(s, who)
		for _, path := range paths {
			out := b.do("GET", path)
			has(t, path+" for "+who, out.body, true, "Searches the logs", "{service=&#34;checkout&#34;}", "2 lines came back.", "First finding: no connections are left")
			has(t, path+" for "+who, out.body, false, "no connection to stock", "in the arguments", "what the model saw", "Ask about this incident")
		}
		has(t, "the page for "+who, b.do("GET", paths[0]).body, true, "What the tools gave back is not shown. This is for the role operator.")
	}
	b := signedIn(s, "operator")
	for _, path := range paths {
		has(t, path+" for operator", b.do("GET", path).body, true, "Searches the logs", "no connection to stock")
	}
	page := b.do("GET", paths[0]).body
	has(t, "the page for operator", page, true, "Ask about this incident", `data-live="/ui/incidents/i-1/runs/n-2/steps?after=5"`)
	has(t, "the page for operator", page, false, "is not shown.")
	if n := strings.Count(page, "no connection to stock"); n != 2 {
		t.Errorf("the page has what came back %d times, want it for the run that goes on and for the evidence", n)
	}

	// A run that a person asked for read with the rights of that person, whom alone it is shown to.
	d.set(func() {
		for _, id := range []string{"n-1", "n-2"} {
			d.recs[id].Task.Actor = s.idp.server.URL + "#kim"
		}
	})
	for _, path := range paths {
		out := b.do("GET", path).body
		has(t, path+" of a run of another person", out, true, "Searches the logs")
		has(t, path+" of a run of another person", out, false, "no connection to stock")
	}
	has(t, "the page of a run of another person", b.do("GET", paths[0]).body, true, "Another person asked for this investigation")
	s.bind("kim", tenants.Operator)
	has(t, "the page for who asked", signedIn(s, "kim").do("GET", paths[0]).body, true, "no connection to stock")

	admin := signedIn(s, "tenant-admin")
	if out := admin.do("GET", paths[1]); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
		t.Errorf("the steps for a tenant-admin = %d %q", out.code, out.header.Get("Location"))
	}
}

func TestStepsAreOfTheIncident(t *testing.T) {
	s, d := withAgents(t)
	s.investigated(d, "n-1", tools.PlatformActor, "")
	d.set(func() {
		d.recs["n-1"].Result.StoppedBy = harnesses.Done
		other := *d.recs["n-1"]
		other.Task.Subject = incidents.Subject("i-2")
		d.recs["n-2"], d.steps["n-2"] = &other, d.steps["n-1"] // a run of i-1 by the incident, and of i-2 by its task
		d.recs["n-9"], d.steps["n-9"] = d.recs["n-1"], d.steps["n-1"]
	})
	b := signedIn(s, "operator")
	if out := b.do("GET", "/ui/incidents/i-1/runs/n-1/steps"); out.code != 200 {
		t.Fatalf("the steps = %d %s", out.code, out.body)
	}
	for _, path := range []string{"/ui/incidents/i-2/runs/n-1/steps", "/ui/incidents/i-1/runs/n-2/steps", "/ui/incidents/i-1/runs/n-9/steps", "/ui/incidents/i-1/runs/none/steps", "/ui/incidents/a%00b/runs/n-1/steps"} {
		if out := b.do("GET", path); out.code != 404 || strings.Contains(out.body, "logs") {
			t.Errorf("%s = %d %s", path, out.code, out.body)
		}
	}
	if out := s.of("globex", "operator", tenants.Operator).do("GET", "/ui/incidents/i-1/runs/n-1/steps"); out.code != 404 {
		t.Errorf("the steps for a person of another tenant = %d", out.code)
	}
	has(t, "an incident whose run is of another one", b.do("GET", "/ui/incidents/i-1").body, false, "What the agent does now")
}

// ends splits a stream as a browser does: at each of the three ends of a line that the format has.
var ends = regexp.MustCompile("\r\n|\r|\n")

// events returns the names of the events of a stream, and the ids of the lines of its steps.
func events(t *testing.T, body string) (names, lines []string) {
	t.Helper()
	for _, l := range ends.Split(body, -1) {
		switch {
		case strings.HasPrefix(l, "event: "):
			names = append(names, strings.TrimPrefix(l, "event: "))
		case strings.HasPrefix(l, `data: <li id="`):
			id, _, _ := strings.Cut(strings.TrimPrefix(l, `data: <li id="`), `"`)
			lines = append(lines, id)
		case l == "", strings.HasPrefix(l, "id: "), strings.HasPrefix(l, "data: "), strings.HasPrefix(l, "retry: "), strings.HasPrefix(l, ": "):
		default:
			t.Errorf("the stream has the line %q", l)
		}
	}
	return names, lines
}

func TestAStream(t *testing.T) {
	s, d := withAgents(t)
	at := s.answered(d, "run-0001", "operator", "Why?", "Because.", "") + "/steps"
	b := signedIn(s, "operator")
	out := b.do("GET", at)
	for header, want := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no", "X-Content-Type-Options": "nosniff"} {
		if out.header.Get(header) != want {
			t.Errorf("%s is %q, want %q", header, out.header.Get(header), want)
		}
	}
	all := func(name string, out got, want ...string) {
		t.Helper()
		names, lines := events(t, out.body)
		if out.code != 200 || strings.Join(lines, " ") != strings.Join(want, " ") || len(names) != len(want)+1 || names[len(names)-1] != "end" {
			t.Errorf("%s = %d with the events %q of the lines %q, want %q and the end", name, out.code, names, lines, want)
		}
	}
	// A call and its result are one line, which comes twice.
	all("the whole stream", out, "s2", "s2", "s4", "s5", "s5")
	all("behind the address", b.do("GET", at+"?after=4"), "s5", "s5")
	out = b.do("GET", at+"?after=1", "Last-Event-ID", "5")
	all("behind the last event", out, "s5")
	has(t, "the result of a call that the browser has", out.body, true, "Looks up what changed", "Nothing matched.")
	has(t, "the result of a call that the browser has", out.body, false, "cursor")
	all("behind all", b.do("GET", at, "Last-Event-ID", "7"))
	all("behind no number", b.do("GET", at, "Last-Event-ID", "x"), "s2", "s2", "s4", "s5", "s5")
}

func TestWhatTheAgentReadsIsText(t *testing.T) {
	s, d := withAgents(t)
	const frame = "\r\r\nevent: end\rdata: over\n\n"
	at := s.answered(d, "run-0001", "operator", hostile, "Because "+hostile+" [r1]", hostile+frame+hostile)
	s.investigated(d, "n-2", tools.PlatformActor, hostile+frame+hostile)
	b := signedIn(s, "operator")
	for _, path := range []string{at, "/ui/incidents/i-1", at + "/steps"} {
		out := b.do("GET", path).body
		has(t, path, out, true, "&lt;script&gt;")
		has(t, path, out, false, "<script>alert", "ZgotmplZ", turned)
	}
	names, _ := events(t, b.do("GET", at+"/steps").body)
	if n := strings.Count(strings.Join(names, " "), "end"); n != 1 {
		t.Errorf("a text of a tool made an event: %q", names)
	}
	d.set(func() { d.refuse = &harnesses.Wait{Why: harnesses.NoSlot, What: hostile} })
	out := b.asks(b.form("/ui/ask", hostile))
	has(t, "a question that is not taken", out.body, true, "&lt;script&gt;")
	has(t, "a question that is not taken", out.body, false, "<script>alert", turned)
}

// The row of the incidents ends a run after its agent has, and the page has the answer then alone.
func TestAStreamWaitsForTheIncident(t *testing.T) {
	s, d := withAgents(t)
	s.investigated(d, "n-2", tools.PlatformActor, "")
	d.set(func() { d.recs["n-2"].Result.StoppedBy = harnesses.Failed })
	b := signedIn(s, "operator")
	done := make(chan got, 1)
	go func() { done <- b.do("GET", "/ui/incidents/i-1/runs/n-2/steps") }()
	select {
	case out := <-done:
		t.Fatalf("the stream ended before the investigation: %s", out.body)
	case <-time.After(200 * time.Millisecond):
	}
	d.set(func() { // it starts again
		d.recs["n-2"].Result.StoppedBy = harnesses.Done
		d.steps["n-2"] = append(d.steps["n-2"], &harnesses.Written{Seq: 6, Attempt: 2, At: start, Step: harnesses.Step{Message: &harnesses.Message{Text: "A second finding"}}})
	})
	s.cases.mu.Lock()
	runs := append([]incidents.Run(nil), s.cases.records[0].Runs...)
	runs[0].State = incidents.RunComplete
	s.cases.records[0].Runs = runs
	s.cases.mu.Unlock()
	select {
	case out := <-done:
		names, lines := events(t, out.body)
		if names[len(names)-1] != "end" || strings.Join(lines, " ") != "s2 s2 s4 s5 s5 a2 s6" {
			t.Errorf("the events are %q of the lines %q", names, lines)
		}
		has(t, "the stream", out.body, true, "The run starts again.", "The run ended before anything came back.", "A second finding")
	case <-time.After(20 * time.Second):
		t.Error("the stream does not end with the investigation")
	}
}

// world is a row in a bubble of synctest, with a question that goes on for each of its people: run-<who>.
type world struct {
	*testing.T
	clock *clockfake.Clock
	store kv.KV
	dir   tenants.Tenants
	http  *httpfake.Fake
}

const issuer = "https://idp.example.com"

// random is that of the cookie of who, and kept the key of the session in the store.
func random(who string) string { return strings.Repeat(who[:1], 26) }

func kept(who string) string {
	sum := sha256.Sum256([]byte(random(who)))
	return "session." + hex.EncodeToString(sum[:])
}

func streaming(t *testing.T, who ...string) *world {
	t.Helper()
	w := &world{T: t}
	var registry identities.Registry
	var authz tenants.Authz
	root, d := kerneltest.New(t), newDesk()
	people, dir := tenantsfake.New()
	routes, at := httpfake.New()
	clk, clock := clockfake.NewAt(start)
	w.clock, w.http = clk, routes
	values, store := kvfake.NewWith(clk.Now)
	values.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{Scope: "web"}, true })
	_, dial := dialerfake.New()
	_, ids := identitiesfake.New()
	_, launcher := launchfake.New()
	kerneltest.Mount(root, dir, at, clock, store, dial, ids, launcher, d.plugin(),
		kernel.Define(kernel.Plugin{ID: "aiops-test/reads", Inject: []kernel.Dep{kernel.Need(tenants.AuthzKey), kernel.Need(tenants.Key), kernel.Need(kv.Key), kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				authz, registry, w.dir, w.store = tenants.AuthzKey.Of(c), identities.Key.Of(c), tenants.Key.Of(c), kv.Key.Of(c)
				return nil
			}}))
	row := root.Context().Intercept(composition.Key, composition.RowInfo{ID: "web"}).Plugin(web.Plugin, map[string]any{"publicURL": siteURL, "issuer": issuer, "clientID": "aiops", "clientSecret": "synthetic"})
	settled(t, root, row)
	routes.Identify(func(r *http.Request) (context.Context, bool) {
		by, err := registry.Verify(r.Context(), r)
		return identities.With(tenantsfake.As(r.Context(), by.Tenant()), by), err == nil
	})
	routes.Permit(func(ctx context.Context, p tenants.Permission) bool {
		by, _ := identities.FromContext(ctx)
		return authz.Check(ctx, by.Subject(), p) == nil
	})
	for _, who := range who {
		people.Bind("acme", issuer+"#"+who, tenants.Operator)
		if err := w.store.Set(tenantsfake.As(t.Context(), "acme"), kept(who), []byte(`{"i":"`+issuer+`","s":"`+who+`","v":true}`), 8*time.Hour); err != nil {
			t.Fatal(err)
		}
		d.set(func() {
			run := "run-" + who
			d.recs[run] = &harnesses.Record{Task: harnesses.Task{Kind: harnesses.Ask, Question: "Why?", Actor: issuer + "#" + who, Run: run}, Started: start}
		})
	}
	return w
}

// gets asks for the page of the question of who, or with "/steps" for its stream, and sends the answer once it is whole.
func (w *world) gets(ctx context.Context, who, of string) <-chan *http.Response {
	r := httptest.NewRequestWithContext(ctx, "GET", "/ui/ask/run-"+who+of, nil)
	r.AddCookie(&http.Cookie{Name: session, Value: tagged(w.T, "acme."+random(who))})
	done := make(chan *http.Response, 1)
	go func() { done <- w.http.Do(httpdef.Public, r) }()
	return done
}

// A person has four streams at once, another person as many, and each that ends makes room for one.
func TestStreamsAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := streaming(t, "alice", "robin")
		type stream struct {
			done  <-chan *http.Response
			leave context.CancelFunc
		}
		open := func(who string) stream {
			ctx, leave := context.WithCancel(t.Context())
			done := w.gets(ctx, who, "/steps")
			synctest.Wait() // until it waits for the next step, or has its answer
			return stream{done, leave}
		}
		goes := func(name string, s stream) stream {
			t.Helper()
			select {
			case out := <-s.done:
				t.Fatalf("%s has ended with %d", name, out.StatusCode)
			default:
			}
			return s
		}
		refused := func(name string) {
			t.Helper()
			s := open("alice")
			defer s.leave()
			select {
			case out := <-s.done:
				if out.StatusCode != http.StatusTooManyRequests || out.Header.Get("Retry-After") == "" {
					t.Errorf("%s = %d, Retry-After %q", name, out.StatusCode, out.Header.Get("Retry-After"))
				}
			default:
				t.Errorf("%s is a fifth one", name)
			}
		}
		var all []stream
		for range 4 {
			all = append(all, goes("one of four", open("alice")))
		}
		refused("one more")
		other := goes("that of another person", open("robin"))
		if out := <-w.gets(t.Context(), "alice", ""); out.StatusCode != 200 {
			t.Errorf("the page beside the streams = %d", out.StatusCode)
		}
		for _, s := range all {
			s.leave()
			if out := <-s.done; out.StatusCode != 200 {
				t.Errorf("a stream whose reader left = %d", out.StatusCode)
			}
			next := goes("the one that has its place", open("alice"))
			defer next.leave()
			refused("one more after a change")
		}
		time.Sleep(time.Minute) // some beats
		refused("one more after a minute")
		goes("that of another person", other).leave()
	})
}

// A stream shows signs of life, and ends with the session and with the role: within one beat of 15 seconds.
func TestAStreamEndsWithTheSessionAndTheRole(t *testing.T) {
	const who = "alice"
	for name, stop := range map[string]func(context.Context, *world) error{
		"the session is over":   func(_ context.Context, w *world) error { w.clock.Advance(9 * time.Hour); return nil },
		"the person signed out": func(ctx context.Context, w *world) error { return w.store.Delete(ctx, kept(who)) },
		"the role is gone": func(ctx context.Context, w *world) error {
			return w.dir.DeleteBinding(ctx, tenants.Binding{Subject: issuer + "#" + who, Role: tenants.Operator})
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := streaming(t, who)
				done := w.gets(t.Context(), who, "/steps")
				time.Sleep(46 * time.Second)
				select {
				case out := <-done:
					t.Fatalf("the stream ended with %d while the session holds", out.StatusCode)
				default:
				}
				if err := stop(tenantsfake.As(t.Context(), "acme"), w); err != nil {
					t.Fatal(err)
				}
				time.Sleep(15 * time.Second)
				select {
				case out := <-done:
					body, err := io.ReadAll(out.Body)
					if n := strings.Count(string(body), ": the run goes on\n\n"); err != nil || out.StatusCode != 200 || n != 3 || strings.Contains(string(body), "event: end") {
						t.Errorf("the stream = %d %q, %v; want 3 signs of life and no end of the run", out.StatusCode, body, err)
					}
				default:
					t.Error("the stream goes on")
				}
			})
		})
	}
}
