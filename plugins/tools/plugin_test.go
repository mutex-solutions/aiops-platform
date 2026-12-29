// SPDX-License-Identifier: Apache-2.0

package tools_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	toolsrow "github.com/mutex-solutions/aiops-platform/plugins/tools"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var errDown = errors.New("test: down")

func TestConfig(t *testing.T) {
	if _, err := toolsrow.Plugin.Decode(map[string]any{}); err != nil {
		t.Errorf("the config with nothing in it: %v", err)
	}
	for _, cfg := range []map[string]any{{"maxOutput": int64(1 << 20)}, {"maxOutput": int64(10)}, {"leases": map[string]any{"perRun": int64(0)}}, {"leases": map[string]any{"perTenant": int64(-1)}},
		{"leases": map[string]any{"wait": "-1s"}}, {"guard": map[string]any{"deadline": "0s"}}, {"guard": map[string]any{"inFlight": int64(0)}}, {"guard": map[string]any{"breakAfter": int64(0)}}, {"guard": map[string]any{"rest": "0s"}}} {
		if _, err := toolsrow.Plugin.Decode(cfg); err == nil {
			t.Errorf("the config %v is taken", cfg)
		}
	}
}

// hang has p hold each call until release is called, and entered hears of each.
func (p *probe) hang() (entered chan struct{}, release func()) {
	entered, free := make(chan struct{}, 16), make(chan struct{})
	p.does(func(ctx context.Context) (*tools.InvokeResult, error) {
		entered <- struct{}{}
		select {
		case <-free:
			return &tools.InvokeResult{Body: "read"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	return entered, func() { close(free) }
}

// A call that finds no place waits for one, over every replica, and is refused when none comes.
func TestACallWaitsForItsPlace(t *testing.T) {
	cfg := map[string]any{"leases": map[string]any{"perRun": int64(1), "wait": "5s"}}
	s := newSite(t, cfg, nil, false)
	other := newSite(t, cfg, s, false)
	entered, release := s.adds("a", "").hang()
	p := other.adds("a", "")
	first := make(chan error, 1)
	go func() { _, err := s.invoke(s.as("acme"), "r-1", "a"); first <- err }()
	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("a call ends as %v and the tool was not called", err)
	}

	late := make(chan *tools.InvokeResult, 1)
	call := func() {
		r, err := other.invoke(other.as("acme"), "r-1", "a")
		if err != nil {
			r = &tools.InvokeResult{Status: tools.Status(err.Error())}
		}
		late <- r
	}
	go call()
	for range 200 { // of 50 ms and more, past the 5 s that a call waits
		select {
		case r := <-late:
			if r.Status != tools.Refused || !strings.Contains(r.Body, "less at once") || p.called() != 0 {
				t.Fatalf("a call that found no place = %+v, want it refused with a text that says to ask for less at once", r)
			}
			goto refused
		default:
			if other.clk.Pending() > 0 {
				other.clk.Advance(50 * time.Millisecond)
			}
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatal("a call waits for a place without end")
refused:
	go call()
	for other.clk.Pending() == 0 && len(late) == 0 {
		time.Sleep(time.Millisecond)
	}
	release()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case r := <-late:
			if r.Status != tools.OK || p.called() != 1 {
				t.Fatalf("a call that waited until a place was free = %+v, want it served", r)
			}
			if held := s.leases.Inventory(); len(held) != 0 {
				t.Errorf("after the calls the leases %v are held", held)
			}
			return
		case <-time.After(time.Millisecond):
			other.clk.Advance(50 * time.Millisecond)
		}
	}
}

// A place is given back however the call ends.
func TestAPlaceIsGivenBack(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, false)
	p := s.adds("a", "")
	ctx, cancel := context.WithCancel(s.as("acme"))
	for name, do := range map[string]func(context.Context) (*tools.InvokeResult, error){
		"served": nil, "failed": func(context.Context) (*tools.InvokeResult, error) { return nil, errDown }, "panicked": func(context.Context) (*tools.InvokeResult, error) { panic("SECRET") },
		"left": func(ctx context.Context) (*tools.InvokeResult, error) { cancel(); <-ctx.Done(); return nil, ctx.Err() },
	} {
		p.does(do)
		at := s.as("acme")
		if name == "left" {
			at = ctx
		}
		r, err := s.invoke(at, "r-1", "a")
		if name == "left" != errors.Is(err, context.Canceled) || name == "panicked" && (r.Status != tools.Failed || strings.Contains(r.Body, "SECRET")) {
			t.Errorf("a call that %s = %+v, %v", name, r, err)
		}
		if held := s.leases.Inventory(); len(held) != 0 {
			t.Errorf("after a call that %s the leases %v are held", name, held)
		}
	}
}

// A call that was made is on record, or nobody gets its answer.
func TestTheRecord(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, false)
	p := s.adds("a", "row-a")
	s.ends("r-1", "a", tools.OK)
	s.pii.Fail(errDown)
	if r, err := s.invoke(s.as("acme"), "r-2", "a"); r != nil || !errors.Is(err, errDown) {
		t.Errorf("with a scrub that fails Invoke = %+v, %v", r, err)
	}
	s.pii.Fail(nil)
	ctx, cancel := context.WithCancel(s.as("acme"))
	p.does(func(ctx context.Context) (*tools.InvokeResult, error) { cancel(); <-ctx.Done(); return nil, ctx.Err() })
	if r, err := s.invoke(ctx, "r-3", "a"); r != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Invoke of a caller that left = %+v, %v", r, err)
	}
	p.does(nil)
	s.ends("r-4", "bob@example.org", tools.Refused)
	s.pii.Fail(errDown)
	if r, err := s.invoke(s.as("acme"), "r-5", "nobody"); r != nil || !errors.Is(err, errDown) {
		t.Errorf("with a scrub that fails on a refusal Invoke = %+v, %v", r, err)
	}
	s.pii.Fail(nil)
	var got []string
	for _, r := range s.records("acme") {
		text := line(r)
		if strings.Contains(text, "SECRET") || strings.Contains(text, "bob@") {
			t.Errorf("the record %q holds a text of the call", text)
		}
		got = append(got, r.Detail["run"]+" "+r.Detail["status"])
	}
	if want := []string{"r-1 ok", "r-2 withheld", "r-3 cancelled", "r-4 refused", "r-5 withheld"}; !slices.Equal(got, want) {
		t.Errorf("the records say %q, want %q", got, want)
	}
	s.down.Store(&errDown)
	if r, err := s.invoke(s.as("acme"), "r-6", "a"); r != nil || !errors.Is(err, errDown) {
		t.Errorf("with a chain that takes no record Invoke = %+v, %v; want its error and no answer", r, err)
	}
}

// A call that the caller cancels while it waits for a place is on record as cancelled.
func TestACallCancelledBeforeTheToolIsOnRecord(t *testing.T) {
	s := newSite(t, map[string]any{"leases": map[string]any{"perTenant": int64(1), "wait": "5s"}}, nil, false)
	p := s.adds("a", "row-a")
	entered, release := p.hang()
	first := make(chan error, 1)
	go func() { _, err := s.invoke(s.as("acme"), "r-1", "a"); first <- err }()
	<-entered
	before := len(s.leases.TenantCalls())
	ctx, cancel := context.WithCancel(s.as("acme"))
	waited := make(chan error, 1)
	go func() { _, err := s.invoke(ctx, "r-2", "a"); waited <- err }()
	for len(s.leases.TenantCalls()) == before {
		runtime.Gosched()
	}
	cancel()
	if err := <-waited; !errors.Is(err, context.Canceled) {
		t.Errorf("Invoke of a caller that left while it waited = %v, want context.Canceled", err)
	}
	release()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range s.records("acme") {
		got = append(got, r.Detail["run"]+" "+r.Detail["status"])
	}
	slices.Sort(got)
	if want := []string{"r-1 ok", "r-2 cancelled"}; !slices.Equal(got, want) {
		t.Errorf("the records say %q, want %q", got, want)
	}
}

// The gate is asked of the committed generation: before one nobody can be asked, and a row that is
// to listen and is away denies.
func TestTheGateAndTheGeneration(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, true)
	p := s.adds("a", "")
	if r, err := s.invoke(s.as("acme"), "r-1", "a"); r != nil || !errors.Is(err, gate.ErrNoGeneration) {
		t.Errorf("before a generation is committed Invoke = %+v, %v; want gate.ErrNoGeneration", r, err)
	}
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "rules", Plugin: "test/rules", Hooks: []string{tools.PreExecute.Name()}, State: kernel.Failed}}})
	s.ends("r-1", "a", tools.Refused)
	if p.called() != 0 {
		t.Error("the tool was called")
	}
	if got := s.records("acme"); len(got) != 2 || got[0].Detail["status"] != "unasked" || got[1].Detail["deniedBy"] != "rules" {
		t.Errorf("the records are %v, want one of a gate that nobody could be asked for, and one that names the row rules", got)
	}
}

// A tool whose row is away is a failure of the tool, and one that fails is left alone for a while.
func TestAToolThatIsAway(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, false)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "b", Plugin: "test/b", State: kernel.Pending}}})
	s.ends("r-1", "b", tools.Unavailable)
	p := s.adds("a", "")
	p.does(func(context.Context) (*tools.InvokeResult, error) { return nil, errDown })
	for range 5 {
		s.ends("r-1", "a", tools.Failed)
	}
	p.does(nil)
	if r := s.ends("r-1", "a", tools.Unavailable); p.called() != 5 || !strings.Contains(r.Body, "left alone") {
		t.Errorf("after five failures the tool was called %d times and the answer is %q", p.called(), r.Body)
	}
	s.clk.Advance(16 * time.Second)
	s.ends("r-1", "a", tools.OK)
}

type noAuthz struct{ tenants.Authz }

func (noAuthz) Check(context.Context, string, tenants.Permission) error { return errDown }

// A policy that cannot be asked offers nothing.
func TestAuthzIsDown(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, false, kernel.Define(kernel.Plugin{ID: "test/authz", Provides: []kernel.AnyKey{tenants.AuthzKey},
		Apply: func(c *kernel.Context, _ any) error { return tenants.AuthzKey.Provide(c, tenants.Authz(noAuthz{})) }}))
	p := s.adds("a", "")
	if specs, err := s.reg.Specs(s.as("acme"), runOf("r-1")); specs != nil || err == nil {
		t.Errorf("Specs = %v, %v; want an error", specs, err)
	}
	if r, err := s.invoke(s.as("acme"), "r-1", "a"); r != nil || err == nil || p.called() != 0 {
		t.Errorf("Invoke = %+v, %v; want an error and no call", r, err)
	}
	if got := s.records("acme"); len(got) != 1 || got[0].Detail["run"] != "r-1" || got[0].Detail["status"] != "unasked" || strings.Contains(line(got[0]), "SECRET") {
		t.Errorf("the records are %v, want one for r-1 with the status unasked and no text of the call", got)
	}
}

// marked is an authz that keeps whether each check asked for what was seen last.
type marked struct {
	tenants.Authz
	seen *[]bool
}

func (m marked) Check(ctx context.Context, _ string, _ tenants.Permission) error {
	*m.seen = append(*m.seen, tenants.OfLastSeen(ctx))
	return nil
}

// The actor of a run is behind his request, so what his groups were last counts for the check of a tool, and
// for nothing that the tool asks (ADR-071 decision 6).
func TestTheMarkIsOfTheCheckAlone(t *testing.T) {
	var seen []bool
	s := newSite(t, map[string]any{}, nil, false, kernel.Define(kernel.Plugin{ID: "test/authz", Provides: []kernel.AnyKey{tenants.AuthzKey},
		Apply: func(c *kernel.Context, _ any) error {
			return tenants.AuthzKey.Provide(c, tenants.Authz(marked{seen: &seen}))
		}}))
	handed := true
	s.adds("a", "").does(func(ctx context.Context) (*tools.InvokeResult, error) {
		handed = tenants.OfLastSeen(ctx)
		return &tools.InvokeResult{Body: "read"}, nil
	})
	s.ends("r-1", "a", tools.OK)
	if len(seen) == 0 || slices.Contains(seen, false) || handed {
		t.Errorf("the checks have the mark %v, and the tool has it: %t", seen, handed)
	}
}

// A table that cannot be asked leaves the call on record with the same status.
func TestATableThatCannotBeAskedIsOnRecord(t *testing.T) {
	s := newSite(t, map[string]any{}, nil, false)
	p := s.adds("a", "")
	s.tenants.Break()
	if r, err := s.invoke(s.as("acme"), "r-1", "a"); r != nil || err == nil || p.called() != 0 {
		t.Errorf("Invoke = %+v, %v; want an error and no call", r, err)
	}
	if got := s.records("acme"); len(got) != 1 || got[0].Detail["run"] != "r-1" || got[0].Detail["status"] != "unasked" || strings.Contains(line(got[0]), "SECRET") {
		t.Errorf("the records are %v, want one for r-1 with the status unasked and no text of the call", got)
	}
}
