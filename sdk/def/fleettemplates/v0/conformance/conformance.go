// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the fleetTemplates definition
// (04-c3-agent-fleet-gateway.md section 8; 07-c4-plugin-sdk.md section 8.2). The obligations half
// is what a template owes and runs with the recording fake as its dispatcher; the guard half is
// what the dispatcher owes and runs on the real one and on the fake. The suite names no agent and
// no store: the caller of Dispatcher and Contribution hands it the parser of the configuration
// where it may link one, and what the suite reads itself it reads with fake.Scan, by strings,
// brackets and comments.
//
// Every template of S7 is a pipeline of a host, so the obligations hold each to the stamp of its
// identity; a template that is about something else needs a case of its own here first. The cases
// of a template that is off for one tenant arrive with the table of S4b, under a raised revision.
//
// A failed case prints one line, which starts with its id.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Subject is the implementation under test, made by Dispatcher or Contribution.
type Subject struct {
	fiber *kernel.Fiber
	guard bool
	parse func(string) error
}

// Dispatcher names the fiber of a dispatcher under test, which provides fleettemplates.Key: Run
// runs the guard half on it. parse is the parser of the configuration it writes, fake.Scan for none.
func Dispatcher(f *kernel.Fiber, parse ...func(string) error) Subject {
	return Subject{f, true, parser(parse)}
}

// Contribution names the fiber of a template under test, mounted on a root where nothing
// provides fleettemplates.Key: Run runs the obligations half on it, with the fake.
func Contribution(f *kernel.Fiber, parse ...func(string) error) Subject {
	return Subject{f, false, parser(parse)}
}

func parser(parse []func(string) error) func(string) error {
	if len(parse) > 0 {
		return parse[0]
	}
	return func(text string) error { _, _, err := fake.Scan(text); return err }
}

// Mount mounts the implementation under test on a root of its own. Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Obligations and Guards are the ids of the cases of each half, in their order.
var Obligations, Guards = ids(obligations), ids(guards)

func ids(cs []check) (out []string) {
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

// Run runs the half that the subject of the first mount asks for.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if !s.guard {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "fleettemplates", deftest.Half(s.guard))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "fleettemplates/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

var systems = []string{"linux", "windows"}

var obligations = []check{
	{"fleettemplates/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, fleettemplates.Label(e.spec.Name)) {
			e.fail("the row does not hold the registration %q in its ledger: %v", fleettemplates.Label(e.spec.Name), labels)
		}
		if err := e.spec.Check(); err != nil {
			e.fail("the Spec is refused: %v", err)
		}
	}},
	{"fleettemplates/compose", func(e *env) {
		for tier, os := range e.points() {
			out, err := e.reg.Compose(e.t.Context(), e.input(tier, os, e.enabled(nil)))
			if err == nil {
				err = e.s.parse(out.Content)
			}
			if err != nil {
				e.fail("on tier %s and %s it does not compose to a text that parses: %v", tier, os, err)
			}
			if body := e.body(); e.s.parse(body) != nil {
				e.fail("on tier %s and %s its block does not parse alone: %v", tier, os, e.s.parse(body))
			}
		}
	}},
	{"fleettemplates/unknown-field", func(e *env) {
		if e.spec.Feature == "" {
			return // no document has a block for it
		}
		if _, err := e.reg.Validate(e.t.Context(), e.enabled(map[string]any{"noSuchField": true})); !errors.Is(err, fleettemplates.ErrDocument) {
			e.fail("a document with the field noSuchField = %v, want ErrDocument", err)
		}
	}},
	{"fleettemplates/stable", func(e *env) {
		for tier, os := range e.points() {
			in := e.input(tier, os, e.enabled(nil))
			a, errA := e.reg.Compose(e.t.Context(), in)
			b, errB := e.reg.Compose(e.t.Context(), in)
			if errA != nil || errB != nil || a != b {
				e.fail("on tier %s and %s one input composed to %s, %v and %s, %v; want one text twice", tier, os, a.Hash, errA, b.Hash, errB)
			}
		}
	}},
	{"fleettemplates/identity", func(e *env) {
		for tier, os := range e.points() {
			_, _ = e.reg.Compose(e.t.Context(), e.input(tier, os, e.enabled(nil)))
			code, values, err := fake.Scan(e.body())
			all := code + "\n" + strings.Join(values, "\n")
			if err != nil || !strings.Contains(all, "fleet_collector_id") || !strings.Contains(all, "host_name") && !strings.Contains(all, "host.name") {
				e.fail("on tier %s and %s the block does not stamp fleet_collector_id and the name of the host (%v)", tier, os, err)
			}
			if strings.Contains(all, "host_id") || strings.Contains(all, "host.id") {
				e.fail("on tier %s and %s the block names host_id, which passes through as its sender set it", tier, os)
			}
			for _, r := range e.spec.Receivers {
				if !strings.Contains(code, "argument."+string(r)+".value") {
					e.fail("on tier %s and %s the block does not use its receiver %s", tier, os, r)
				}
			}
		}
	}},
	{"fleettemplates/release", func(e *env) {
		before := e.reg.Version(e.t.Context())
		e.dispose(e.s.fiber)
		if slices.Contains(e.reg.Inventory(), e.spec.Name) || e.reg.Version(e.t.Context()) == before {
			e.fail("the registration %q outlived its row", e.spec.Name)
		}
	}},
}

// hostile are strings that end a literal, a list or a block where they are not escaped.
var hostile = []string{`/var/log/"app"/*.log`, "a\"]\n}\n}\nevil \"x\" {\n", `${sys.env("HOME")}`, `C:\logs\`, "tab\tnul\x00del\x7f",
	"`raw`", "/* never */ // ends", "h\u00e9llo\u2028\U0001f600", "'", "\\u0022", ""}

var guards = []check{
	{"fleettemplates/guard-register", func(e *env) {
		f := e.mount(row(e.probe))
		if got := e.reg.Inventory(); !slices.Equal(got, []string{"probe", fleettemplates.SelfMonitoring}) {
			e.fail("Inventory = %v, want the two names, sorted", got)
		}
		if labels, _ := f.Effects(e.t.Context()); !slices.Contains(labels, fleettemplates.Label("probe")) {
			e.fail("the registration is no effect of its row: %v", labels)
		}
		for _, bad := range []fleettemplates.Spec{{}, e.probe.spec, with(e.probe.spec, func(s *fleettemplates.Spec) { s.Name = "other" }),
			with(e.probe.spec, func(s *fleettemplates.Spec) { s.Name, s.Feature = "env", "env" }),
			with(e.probe.spec, func(s *fleettemplates.Spec) { s.Name, s.Feature, s.Floor = "low", "low", "D" })} {
			if err := e.refused(row(&template{spec: bad})); !errors.Is(err, fleettemplates.ErrTemplate) {
				e.fail("Register(%+v) = %v, want ErrTemplate", bad, err)
			}
		}
		if got := e.reg.Inventory(); len(got) != 2 {
			e.fail("a refused registration is listed: %v", got)
		}
	}},
	{"fleettemplates/guard-writers", func(e *env) {
		for tier, os := range points(fleettemplates.TierC) {
			_, values, err := fake.Scan(e.compose(e.input(tier, os)).Content)
			for value, n := range map[string]int{"/etc/aiops-agent/client_secret": 4, "metrics:write": 2, "logs:write": 2, "traces:write": 1, "profiles:write": 1} {
				if got := count(values, value); err != nil || got != n {
					e.fail("with nothing enabled on tier %s and %s the text holds %q %d times, want %d: the four writers are always written, each with its credential and its scopes (%v)", tier, os, value, got, n, err)
				}
			}
		}
	}},
	{"fleettemplates/guard-literal", func(e *env) {
		e.mount(row(e.probe))
		benign, _, _ := fake.Scan(e.compose(e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true, "files": []any{"x"}}))).Content)
		for _, h := range hostile {
			out := e.compose(e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true, "files": []any{h}})))
			code, values, err := fake.Scan(out.Content)
			if err != nil || code != benign || !slices.Contains(values, h) || e.s.parse(out.Content) != nil {
				e.fail("the string %q is no literal of what was composed (%v)", h, err)
			}
		}
	}},
	{"fleettemplates/guard-self-monitoring", func(e *env) {
		e.mount(row(e.probe))
		e.dispose(e.self)
		out, err := e.reg.Compose(e.t.Context(), e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true})))
		if !errors.Is(err, fleettemplates.ErrSelfMonitoring) || out != (fleettemplates.Output{}) {
			e.fail("Compose without %s = %q, %v; want no output and ErrSelfMonitoring", fleettemplates.SelfMonitoring, out.Content, err)
		}
	}},
	{"fleettemplates/guard-key", func(e *env) {
		e.mount(row(e.probe))
		d := doc(0, "probe", map[string]any{"enabled": true})
		linux, windows := e.input("C", "linux", d), e.input("C", "windows", d)
		a, b := e.compose(linux), e.compose(windows)
		if linux.Key() == windows.Key() || a.Content == b.Content {
			e.fail("two hosts that differ in collector.os alone have one key or one text")
		}
		if again := e.compose(linux); again != a || fleettemplates.NewOutput(a.Content) != a {
			e.fail("one input composed to %s and %s, or a hash is not that of its text", a.Hash, again.Hash)
		}
		e.mount(row(&template{spec: fleettemplates.Spec{Name: "more", Feature: "more", Floor: "C", Digest: "1"}}))
		if _, err := e.reg.Compose(e.t.Context(), linux); !errors.Is(err, fleettemplates.ErrStale) {
			e.fail("Compose of an input made before the set of templates changed = %v, want ErrStale", err)
		}
		if now := e.input("C", "linux", d); now.Key() == linux.Key() {
			e.fail("a changed set of templates leaves the key")
		}
	}},
	{"fleettemplates/guard-digest", func(e *env) {
		seen := map[string]bool{}
		for i, change := range []func(*fleettemplates.Spec){func(*fleettemplates.Spec) {}, func(s *fleettemplates.Spec) { s.Digest = "2" },
			func(s *fleettemplates.Spec) { s.Default = true }, func(s *fleettemplates.Spec) { s.Floor = "B" }} {
			f := e.mount(row(&template{spec: with(e.probe.spec, change)}))
			seen[e.reg.Version(e.t.Context())] = true
			if len(seen) != i+1 {
				e.fail("the version does not change with the content, the default and the floor of a template")
			}
			e.dispose(f)
		}
	}},
	{"fleettemplates/guard-document", func(e *env) {
		e.mount(row(e.probe))
		d, err := e.reg.Validate(e.t.Context(), doc(3, "probe", map[string]any{"enabled": true}))
		if err != nil || d.Metadata.Priority != 3 || d.Features["probe"]["journal"] != true || d.Features["probe"]["files"] != nil {
			e.fail("Validate = %+v, %v; want the document with the defaults of its block", d, err)
		}
		b, _ := json.Marshal(d)
		if again, err := e.reg.Validate(e.t.Context(), b); err != nil || fmt.Sprint(again) != fmt.Sprint(d) {
			e.fail("Validate of what it returned = %+v, %v; want the same document", again, err)
		}
		if _, err := e.reg.Validate(e.t.Context(), doc(0, "gone", map[string]any{"enabled": false})); err != nil {
			e.fail("a document that switches off a key with no template = %v", err)
		}
		good := string(doc(0, "probe", map[string]any{"enabled": true}))
		for _, bad := range []string{"", "[]", good + "{}", strings.Replace(good, "aiops/v1", "v2", 1), strings.Replace(good, "AgentFeatures", "X", 1),
			strings.Replace(good, `"suite"`, `"A name"`, 1), strings.Replace(good, `"matchers":[]`, `"matchers":["env=~\"(\""]`, 1),
			strings.Replace(good, `"metadata"`, `"meta"`, 1), strings.Replace(good, "probe", "gone", 1), strings.Replace(good, "probe", "team", 1),
			strings.Replace(good, "true", `"yes"`, 1), strings.Replace(good, "true", `true,"color":1`, 1), strings.Replace(good, "true", `true,"optIn":1`, 1)} {
			if _, err := e.reg.Validate(e.t.Context(), []byte(bad)); !errors.Is(err, fleettemplates.ErrDocument) {
				e.fail("Validate(%s) = %v, want ErrDocument", bad, err)
			}
		}
	}},
	{"fleettemplates/guard-merge", func(e *env) {
		e.mount(row(e.probe))
		low := doc(1, "probe", map[string]any{"enabled": true, "files": []any{"low"}, "journal": false})
		high := doc(2, "probe", map[string]any{"enabled": true})
		off := doc(3, "probe", map[string]any{"enabled": false})
		e.compose(e.input("A", "linux", low, high))
		if got := e.probe.last().Fields; got["files"] != "" || got["journal"] != "true" {
			e.fail("the fields are %v; want the block of the higher priority, whole and never merged", got)
		}
		n := e.probe.called()
		e.compose(e.input("A", "linux", low, off, high))
		e.compose(e.input("A", "linux"))
		if e.probe.called() != n {
			e.fail("a feature that is switched off, or off by default, is composed")
		}
	}},
	{"fleettemplates/guard-tier", func(e *env) {
		e.mount(row(e.probe))
		for _, c := range []struct {
			tier fleettemplates.Tier
			ask  bool
			want bool
		}{{"A", false, true}, {"B", false, false}, {"B", true, true}, {"C", true, false}} {
			n := e.probe.called()
			e.compose(e.input(c.tier, "linux", doc(0, "probe", map[string]any{"enabled": true, "optIn": c.ask})))
			if got := e.probe.called() > n; got != c.want {
				e.fail("on tier %s with optIn %v a template of the floor A is composed: %v, want %v", c.tier, c.ask, got, c.want)
			}
		}
	}},
	{"fleettemplates/guard-parse", func(e *env) {
		e.mount(row(e.probe))
		for _, body := range []string{"}\nevil \"x\" {", "a = \"", "/* no end", "b {"} {
			e.probe.set(func(context.Context, fleettemplates.Values) (string, error) { return body, nil })
			out, err := e.reg.Compose(e.t.Context(), e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true})))
			if err == nil || out != (fleettemplates.Output{}) {
				e.fail("Compose with a template that writes %q = %q, %v; want an error and no output", body, out.Content, err)
			}
			e.probe.set(nil) // a success, so that no breaker opens
			e.compose(e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true})))
		}
	}},
	{"fleettemplates/guard-effect", func(e *env) {
		var late *kernel.Context
		f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { late = c; return nil }}))
		e.dispose(f)
		if err := e.reg.Register(late, e.probe.spec, e.probe); !errors.Is(err, kernel.ErrInactiveEffect) {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
	}},
	{"fleettemplates/guard-dispose", func(e *env) {
		f := e.mount(row(e.probe))
		d := doc(0, "probe", map[string]any{"enabled": true})
		in := e.input("A", "linux", d)
		e.dispose(f)
		if got := e.reg.Inventory(); slices.Contains(got, "probe") {
			e.fail("Inventory = %v after the row was disposed", got)
		}
		in.Composer = e.reg.Version(e.t.Context())
		if e.compose(in); e.probe.called() != 0 {
			e.fail("a template was called after its row was disposed")
		}
	}},
	{"fleettemplates/guard-release", func(e *env) {
		old, in := e.reg, e.input("A", "linux")
		if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		_ = e.root.Settle(e.t.Context())
		deftest.Active(e.t, e.s.fiber)
		e.released(old, in) // while the second activation serves
		e.dispose(e.s.fiber)
		e.released(old, in)
	}},
	{"fleettemplates/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[fleettemplates.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside its interface: %v", doors)
		}
	}},
	{"fleettemplates/guard-lease", func(e *env) {
		h := newHeld()
		e.probe.set(h.body)
		disposed := make(chan struct{})
		f := e.mount(row(e.probe, disposed))
		in, out := e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true})), make(chan error, 1)
		go func() { _, err := e.reg.Compose(e.t.Context(), in); out <- err }()
		<-h.entered
		_ = f.Dispose(e.t.Context())
		select {
		case <-disposed:
			close(h.release)
			e.fail("the row was disposed while a call of its template was in flight")
		case <-time.After(leaseWait):
		}
		close(h.release)
		if err := <-out; err != nil {
			e.fail("the call in flight while its row was disposed = %v", err)
		}
	}},
	{"fleettemplates/guard-deadline", func(e *env) {
		e.probe.set(func(ctx context.Context, _ fleettemplates.Values) (string, error) {
			if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > time.Minute {
				return "", errors.New("no deadline within a minute")
			}
			<-ctx.Done()
			return "", ctx.Err()
		})
		e.mount(row(e.probe))
		in := e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true}))
		far, cancel := context.WithTimeout(e.t.Context(), time.Hour)
		defer cancel()
		if _, err := e.reg.Compose(far, in); !errors.Is(err, context.DeadlineExceeded) {
			e.fail("Compose with a template that waits for the end of its context = %v, want context.DeadlineExceeded", err)
		}
	}},
	{"fleettemplates/guard-cap", func(e *env) {
		h := newHeld()
		e.probe.set(h.body)
		e.mount(row(e.probe))
		in := e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true}))
		ctx, cancel := context.WithCancel(e.t.Context())
		var wg sync.WaitGroup
		for range bound {
			wg.Go(func() { _, _ = e.reg.Compose(ctx, in) })
		}
		<-h.entered
		time.Sleep(capWait)
		n := len(h.entered) + 1
		cancel()
		close(h.release)
		wg.Wait()
		if n == bound {
			e.fail("%d calls of one row were in flight at once: the dispatcher has no cap", n)
		}
		if e.compose(in); e.probe.called() == 0 {
			e.fail("the row is not called after its calls returned")
		}
	}},
	{"fleettemplates/guard-breaker", func(e *env) {
		failing, entered := errors.New("the template failed"), make(chan struct{})
		e.probe.set(func(ctx context.Context, _ fleettemplates.Values) (string, error) {
			entered <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		})
		e.mount(row(e.probe))
		in := e.input("A", "linux", doc(0, "probe", map[string]any{"enabled": true}))
		for range bound {
			ctx, cancel := context.WithCancel(e.t.Context())
			go func() { <-entered; cancel() }()
			if _, err := e.reg.Compose(ctx, in); !errors.Is(err, context.Canceled) {
				e.fail("Compose that its caller cancelled while a template ran = %v, want context.Canceled", err)
			}
		}
		e.probe.set(func(context.Context, fleettemplates.Values) (string, error) { return "", failing })
		for i := 0; ; i++ {
			if _, err := e.reg.Compose(e.t.Context(), in); i > 0 && errors.Is(err, fleettemplates.ErrWithheld) {
				break
			} else if !errors.Is(err, failing) || i > bound {
				e.fail("call %d of a failing template = %v; want its error, and ErrWithheld once the breaker opens, which no cancelled call opens", i+1, err)
			}
		}
		e.compose(e.input("A", "linux")) // the breaker is the row's: the others compose
		e.probe.set(nil)
		for end := time.Now().Add(trialWait); ; time.Sleep(trialWait / 1000) {
			if _, err := e.reg.Compose(e.t.Context(), in); err == nil {
				break
			} else if !errors.Is(err, fleettemplates.ErrWithheld) || time.Now().After(end) {
				e.fail("with the template sound again Compose = %v; want ErrWithheld, then within %s a trial that closes the breaker", err, trialWait)
			}
		}
	}},
}

// leaseWait is how long a dispatcher with no lease has to dispose a row with a call in flight,
// capWait how long one with no cap has to start every call, and trialWait how long an open breaker
// has to let a trial through; bound is above any cap and any count of failures of a dispatcher.
const (
	leaseWait = 500 * time.Millisecond
	capWait   = 500 * time.Millisecond
	trialWait = 10 * time.Second
	bound     = 64
)

// env is what one case runs on. The guard half has a row self with the template SelfMonitoring,
// and probe, a template of the floor A with the fields files and journal that no row holds yet.
type env struct {
	t     *testing.T
	id    string
	root  *kernel.Root
	s     Subject
	reg   fleettemplates.Registry
	self  *kernel.Fiber
	probe *template
	rec   *fake.Registry
	spec  fleettemplates.Spec // the obligations half: of the one template of the row
}

func (e *env) fail(format string, a ...any) { e.t.Helper(); e.t.Fatalf(e.id+": "+format, a...) }

func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	_ = e.root.Settle(e.t.Context())
	names := rec.Inventory()
	if st, _ := e.s.fiber.State(e.t.Context()); st != kernel.Active || len(names) != 1 {
		e.fail("the row is %s and registered %v; want it ACTIVE with one template: %v", st, names, e.s.fiber.Await(e.t.Context()))
	}
	e.reg, e.rec = rec, rec
	e.spec, _, _ = rec.Contribution(names[0])
	if e.spec.Name != fleettemplates.SelfMonitoring {
		e.mount(row(&template{spec: selfSpec}))
	}
}

func (e *env) guard() {
	e.t.Helper()
	deftest.Active(e.t, e.s.fiber)
	_, _, e.reg = deftest.Consume(e.t, e.root, fleettemplates.Key)
	e.self = e.mount(row(&template{spec: selfSpec}))
	e.probe = &template{spec: fleettemplates.Spec{Name: "probe", Feature: "probe", Floor: "A", OptIn: true, Digest: "1",
		Receivers: []fleettemplates.Signal{fleettemplates.Logs}, Fields: json.RawMessage(
			`{"type":"object","additionalProperties":false,"properties":{"files":{"type":"array","items":{"type":"string"}},"journal":{"type":"boolean","default":true}}}`)}}
}

var selfSpec = fleettemplates.Spec{Name: fleettemplates.SelfMonitoring, Floor: "C", Digest: "1"}

func with(s fleettemplates.Spec, change func(*fleettemplates.Spec)) fleettemplates.Spec {
	change(&s)
	return s
}

// points are the tiers that a template of the floor runs on without asking, on each system.
func points(floor fleettemplates.Tier) func(func(fleettemplates.Tier, string) bool) {
	return func(yield func(fleettemplates.Tier, string) bool) {
		for _, tier := range []fleettemplates.Tier{"A", "B", "C"} {
			for _, os := range systems {
				if tier <= floor && !yield(tier, os) {
					return
				}
			}
		}
	}
}

// points adds the tier below the floor of a template that a document may ask for.
func (e *env) points() func(func(fleettemplates.Tier, string) bool) {
	floor := e.spec.Floor
	if e.spec.OptIn {
		floor = fleettemplates.Tier(floor[0] + 1)
	}
	return points(floor)
}

// doc is a features document with one block.
func doc(priority int, key string, block map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "features": map[string]any{key: block},
		"metadata": map[string]any{"name": "suite", "matchers": []string{}, "priority": priority}})
	return b
}

// enabled is the document that enables the template under test, or one with no block for a
// template that is always on.
func (e *env) enabled(more map[string]any) []byte {
	block := map[string]any{"enabled": true}
	if e.spec.OptIn {
		block["optIn"] = true
	}
	maps.Copy(block, more)
	if e.spec.Feature == "" {
		return doc(0, "gone", map[string]any{"enabled": false})
	}
	return doc(0, e.spec.Feature, block)
}

// input is the input of a host with the documents, validated, at the version of now.
func (e *env) input(tier fleettemplates.Tier, os string, docs ...[]byte) fleettemplates.Input {
	e.t.Helper()
	in := fleettemplates.Input{Tier: tier, OS: os, Arch: "amd64", AgentMinor: "1.21", Composer: e.reg.Version(e.t.Context())}
	for i, d := range docs {
		v, err := e.reg.Validate(e.t.Context(), d)
		if err != nil {
			e.fail("Validate(%s) = %v", d, err)
		}
		in.Pipelines = append(in.Pipelines, fleettemplates.Selected{Revision: fmt.Sprint("r", i), Document: v})
	}
	return in
}

// compose composes in, which the parser of the caller must read.
func (e *env) compose(in fleettemplates.Input) fleettemplates.Output {
	e.t.Helper()
	out, err := e.reg.Compose(e.t.Context(), in)
	if err == nil {
		err = e.s.parse(out.Content)
	}
	if err != nil {
		e.fail("Compose on tier %s and %s = %v", in.Tier, in.OS, err)
	}
	return out
}

// body calls the template under test once more, with the values of its last call.
func (e *env) body() string {
	e.t.Helper()
	calls := e.rec.Calls()
	i := len(calls) - 1
	for ; i >= 0 && calls[i].Name != e.spec.Name; i-- {
	}
	_, x, _ := e.rec.Contribution(e.spec.Name)
	if i < 0 {
		e.fail("the template was not called")
	}
	b, err := x.Body(e.t.Context(), calls[i].Values)
	if err != nil {
		e.fail("Body = %v", err)
	}
	return b
}

// released holds old, the registry of an activation that is over, to kernel.ErrInactive.
func (e *env) released(old fleettemplates.Registry, in fleettemplates.Input) {
	e.t.Helper()
	var live *kernel.Context
	e.mount(kernel.Define(kernel.Plugin{ID: "conformance/live", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
	_, errCompose := old.Compose(e.t.Context(), in)
	_, errValidate := old.Validate(e.t.Context(), doc(0, "gone", map[string]any{"enabled": false}))
	errRegister := old.Register(live, e.probe.spec, e.probe)
	for _, err := range []error{errCompose, errValidate, errRegister} {
		if !errors.Is(err, kernel.ErrInactive) || len(old.Inventory()) != 0 || old.Version(e.t.Context()) != "" {
			e.fail("a released registry answers Compose = %v, Validate = %v, Register = %v, Inventory = %v; want kernel.ErrInactive and nothing listed", errCompose, errValidate, errRegister, old.Inventory())
		}
	}
}

func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", p.ID, st, err)
	}
	return f
}

func (e *env) refused(p kernel.Plugin) error {
	e.t.Helper()
	return deftest.Failure(e.t, e.root.Plugin(p, nil))
}

func (e *env) dispose(f *kernel.Fiber) { e.t.Helper(); deftest.Dispose(e.t, e.root, f) }

// template is a template of the suite. It writes one block with its values, or what set says.
type template struct {
	spec fleettemplates.Spec
	mu   sync.Mutex
	do   func(context.Context, fleettemplates.Values) (string, error)
	got  []fleettemplates.Values
}

func (x *template) set(do func(context.Context, fleettemplates.Values) (string, error)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.do = do
}

func (x *template) called() int { x.mu.Lock(); defer x.mu.Unlock(); return len(x.got) }

func (x *template) last() fleettemplates.Values {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.got[len(x.got)-1]
}

func (x *template) Body(ctx context.Context, v fleettemplates.Values) (string, error) {
	x.mu.Lock()
	x.got = append(x.got, v)
	do := x.do
	x.mu.Unlock()
	if do != nil {
		return do(ctx, v)
	}
	b := fmt.Sprintf("probe \"suite\" {\n\ton = [%q, %q, %q]\n", x.spec.Name, v.OS, v.Tier)
	for _, name := range slices.Sorted(maps.Keys(v.Fields)) {
		b += "\t" + name + " = " + v.Fields[name] + "\n"
	}
	return b + "}", nil
}

// row is a row that registers x. It closes each of disposed when its effects are disposed.
func row(x *template, disposed ...chan struct{}) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/template-" + x.spec.Name, Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			for _, d := range disposed {
				c.Defer("conformance/disposed", func(context.Context) error { close(d); return nil })
			}
			return fleettemplates.Key.Of(c).Register(c, x.spec, x)
		}})
}

// held is a body that waits for release, whatever its context.
type held struct{ entered, release chan struct{} }

func newHeld() *held { return &held{make(chan struct{}, 2*bound), make(chan struct{})} }

func (h *held) body(context.Context, fleettemplates.Values) (string, error) {
	h.entered <- struct{}{}
	<-h.release
	return "", nil
}

func count(all []string, one string) (n int) {
	for _, s := range all {
		if s == one {
			n++
		}
	}
	return n
}
