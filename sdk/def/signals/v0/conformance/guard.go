// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// sender is a contribution that records what it reads and answers with do.
type sender struct {
	routes []signals.Route
	mu     sync.Mutex
	do     func(context.Context, *signals.RawGroup) (*signals.Parsed, error)
	read   []string // the tenant and the payload of each call
}

func (s *sender) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: s.routes}, nil
}

func (s *sender) Parse(ctx context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
	h, _ := tenants.FromContext(ctx)
	s.mu.Lock()
	s.read = append(s.read, h.Tenant()+" "+raw.Family+" "+string(raw.Body))
	do := s.do
	s.mu.Unlock()
	return do(ctx, raw)
}

func (s *sender) calls() []string { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.read) }

func (s *sender) does(do func(context.Context, *signals.RawGroup) (*signals.Parsed, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.do = do
}

func plain() []signals.Route { return []signals.Route{{Family: "sample", Auth: signals.Bearer()}} }

// one is a parser of one alert, whose id is the payload.
func one(labels map[string]string) func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
	return func(_ context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
		return &signals.Parsed{Signals: []signals.Signal{alert(string(raw.Body), signals.Firing, labels)}}, nil
	}
}

func alert(id string, state signals.State, labels map[string]string) signals.Signal {
	return signals.Signal{Kind: signals.Alert, State: state, SourceID: id, IdempotencyKey: id + "@1", Labels: labels}
}

func registers(name string, i signals.Ingest) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/sender-" + name, Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error { return signals.Key.Of(c).Register(c, name, i) }})
}

func (e *env) adds(name string, routes []signals.Route, do func(context.Context, *signals.RawGroup) (*signals.Parsed, error)) (*sender, *kernel.Fiber) {
	e.t.Helper()
	s := &sender{routes: routes, do: do}
	return s, e.mount(registers(name, s))
}

// guard waits for the dispatcher and reads the registry through a consumer of the key.
func (e *env) guard() {
	e.t.Helper()
	e.active(e.s.fiber, "the dispatcher")
	_, _, e.reg = deftest.Consume(e.t, e.root, signals.Key)
}

// token makes a token of the tenant.
func (e *env) token(tenant string) string {
	e.t.Helper()
	_, text, err := e.reg.CreateToken(e.as(tenant), "sender")
	if err != nil {
		e.fail("CreateToken for %s: %v", tenant, err)
	}
	return text
}

// post sends a payload with the headers, which are a name and then a value.
func (e *env) post(path, token, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, signals.Prefix+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	return e.s.site.Do(r)
}

// takes posts a payload that has to be taken, and returns the id of its group and whether it was
// there before.
func (e *env) takes(path, token, body string) (id string, repeat bool) {
	e.t.Helper()
	w := e.post(path, token, body)
	var out struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil || out.ID == "" {
		e.fail("a payload to %s is answered %d %q, want 200 and the id of its group", path, w.Code, w.Body)
	}
	return out.ID, out.Duplicate
}

// reads runs the job of the group and returns what it says.
func (e *env) reads(tenant, id string) signals.Group {
	e.t.Helper()
	if err := e.s.site.Work(e.as(tenant), id); err != nil {
		e.fail("the job of the group: %v", err)
	}
	g, err := e.reg.Group(e.as(tenant), id)
	if err != nil {
		e.fail("Group of a payload that was read: %v", err)
	}
	return g
}

func (e *env) says(tenant, path, body string) signals.Stored {
	e.t.Helper()
	id, _ := e.takes(path, e.token(tenant), body)
	g := e.reads(tenant, id)
	if len(g.Signals) != 1 {
		e.fail("the group has %d signals, want 1", len(g.Signals))
	}
	return g.Signals[0]
}

// refuses fails the case unless the answer is code and nothing was kept for the tenants.
func (e *env) refuses(what string, w *httptest.ResponseRecorder, code int) {
	e.t.Helper()
	if w.Code != code {
		e.fail("%s is answered %d, want %d", what, w.Code, code)
	}
	if n := e.s.site.Held("acme") + e.s.site.Held("globex"); n != 0 {
		e.fail("%s is refused, and %d payloads are kept", what, n)
	}
}

func (e *env) puts(tenant string, m signals.Map) signals.Map {
	e.t.Helper()
	out, err := e.reg.PutMap(e.as(tenant), m)
	if err != nil || out.Version != m.Version+1 {
		e.fail("PutMap of %+v = %+v, %v; want the next version", m, out, err)
	}
	return out
}

// guarded are the cases of the guard that every dispatcher keeps around a contribution.
func guarded() (out []check) {
	for _, c := range deftest.GuardCases {
		out = append(out, check{"signals/guard-" + c.Name, func(e *env) {
			names, tokens := []string{"a", "b"}, map[string]string{"acme": e.token("acme"), "globex": e.token("globex")}
			var calls atomic.Int32
			c.Run(deftest.Guarded{Fail: e.fail, Mount: func(do func(context.Context) error) *kernel.Fiber {
				_, f := e.adds(names[0], plain(), func(ctx context.Context, _ *signals.RawGroup) (*signals.Parsed, error) {
					if err := do(ctx); err != nil {
						return nil, err
					}
					return &signals.Parsed{}, nil
				})
				names = names[1:]
				return f
			}, Call: func(ctx context.Context, tenant string, second bool) error {
				w := e.post(map[bool]string{false: "a", true: "b"}[second], tokens[tenant], fmt.Sprint("p", calls.Add(1)))
				var out struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
					return fmt.Errorf("the answer is %d %q", w.Code, w.Body)
				}
				return e.s.site.Work(withTenant(ctx, e.as(tenant)), out.ID)
			}}, e.t.Context())
		}})
	}
	return out
}

func withTenant(ctx, of context.Context) context.Context {
	h, _ := tenants.FromContext(of)
	return tenants.With(ctx, h)
}

var guards = append(guarded(), []check{
	{"signals/guard-register", func(e *env) {
		_, fa := e.adds("a", plain(), one(nil))
		_, fb := e.adds("b", plain(), one(nil))
		la, _ := fa.Effects(e.t.Context())
		lb, _ := fb.Effects(e.t.Context())
		if !slices.Contains(la, signals.Label("a")) || slices.Contains(la, signals.Label("b")) || !slices.Contains(lb, signals.Label("b")) {
			e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
		}
		for what, c := range map[string]struct {
			name string
			i    signals.Ingest
			want error
		}{
			"with no name": {"", &sender{routes: plain()}, tenants.ErrName}, "under a name that is taken": {"a", &sender{routes: plain()}, tenants.ErrName},
			"of nothing": {"c", nil, signals.ErrRoute}, "with no route": {"c", &sender{}, signals.ErrRoute},
			"with a map that is refused": {"c", &sender{routes: []signals.Route{{Family: "f", Auth: signals.Bearer(), DefaultLabelMap: signals.LabelMap{{To: "service", From: []string{"job"}}}}}}, signals.ErrRoute},
		} {
			f := e.root.Plugin(registers(c.name, c.i), nil)
			err := f.Await(e.t.Context())
			if st, _ := f.State(e.t.Context()); st != kernel.Failed || !errors.Is(err, c.want) {
				e.fail("a registration %s = %v, want %v", what, err, c.want)
			}
		}
		var names []string
		for _, r := range e.reg.Inventory() {
			names = append(names, r.Name)
		}
		if !slices.Equal(names, []string{"a", "b"}) {
			e.fail("after refused registrations Inventory = %v, want a and b", names)
		}
		token := e.token("acme")
		e.takes("a", token, "x")
		e.dispose(fa)
		if w := e.post("a", token, "y"); w.Code == http.StatusOK {
			e.fail("the route of a contribution that left takes a payload")
		}
		e.takes("b", token, "z")
	}},
	{"signals/guard-tree", func(e *env) {
		// The way to the acknowledgement never waits for the tree of a tenant.
		_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
		h, _ := tenants.FromContext(e.as("acme"))
		tree, err := roots.Tree(h)
		if err != nil {
			e.fail("Tree: %v", err)
		}
		f := tree.Plugin(registers("a", &sender{routes: plain()}), nil)
		if err := f.Await(e.t.Context()); !errors.Is(err, kernel.ErrScope) {
			e.fail("a contribution in the tree of a tenant registers: %v, want kernel.ErrScope", err)
		}
	}},
	{"signals/guard-token", func(e *env) {
		s, _ := e.adds("a", plain(), one(nil))
		token := e.token("acme")
		other, _ := signals.NewToken("acme")
		e.refuses("a request with no token", e.post("a", "", "x"), http.StatusUnauthorized)
		e.refuses("a token that nobody made", e.post("a", other, "x"), http.StatusUnauthorized)
		e.refuses("a token that names another tenant", e.post("a", strings.Replace(token, ".acme.", ".globex.", 1), "x"), http.StatusUnauthorized)
		e.refuses("a token in the path and in the header", e.post("a/"+token, token, "x"), http.StatusUnauthorized)
		id, _ := e.takes("a/"+token, "", "x") // a sender that sets no header
		if g := e.reads("acme", id); len(g.Signals) != 1 || g.Row != "a" || g.Family != "sample" {
			e.fail("the group is %+v", g)
		}
		if _, err := e.reg.Group(e.as("globex"), id); !errors.Is(err, signals.ErrUnknown) {
			e.fail("the group of acme for globex: %v, want ErrUnknown", err)
		}
		if got := s.calls(); !slices.Equal(got, []string{"acme sample x"}) {
			e.fail("the contribution read %q, want the payload once, for the tenant of the token", got)
		}
		list, err := e.reg.Tokens(e.as("acme"))
		if err != nil || len(list) != 1 || list[0].Name != "sender" || strings.Contains(fmt.Sprint(list), token) {
			e.fail("Tokens = %+v, %v; want the one, without its text", list, err)
		}
		if none, err := e.reg.Tokens(e.as("globex")); err != nil || len(none) != 0 {
			e.fail("the tokens of globex are %+v, %v", none, err)
		}
		if err := e.reg.RevokeToken(e.as("globex"), list[0].ID); !errors.Is(err, signals.ErrUnknown) {
			e.fail("globex revokes the token of acme: %v", err)
		}
		if err := e.reg.RevokeToken(e.as("acme"), list[0].ID); err != nil {
			e.fail("RevokeToken: %v", err)
		}
		if w := e.post("a", token, "y"); w.Code != http.StatusUnauthorized {
			e.fail("a token that was revoked is answered %d, want 401", w.Code)
		}
	}},
	{"signals/guard-signature", func(e *env) {
		sig := signals.Signature{Header: "X-Sig", Prefix: "sha256=", TimeHeader: "X-Time", Window: 5 * time.Minute}
		e.adds("a", []signals.Route{{Suffix: "signed", Family: "signed", Auth: signals.HMAC(sig)}, {Family: "sample", Auth: signals.Bearer()}}, one(nil))
		token, key := e.token("acme"), "between us"
		sign := func(key string, at time.Time, body string) []string {
			sec := strconv.FormatInt(at.Unix(), 10)
			mac := hmac.New(sha256.New, []byte(key))
			mac.Write([]byte(sec + ":" + body))
			return []string{"X-Sig", "sha256=" + hex.EncodeToString(mac.Sum(nil)), "X-Time", sec}
		}
		now := e.s.site.Now()
		e.refuses("a signature for a tenant with no secret", e.post("a/signed", token, "x", sign(key, now, "x")...), http.StatusUnauthorized)
		e.s.site.Secret("acme", "a/signed", []byte(key))
		e.refuses("a request with no signature", e.post("a/signed", token, "x"), http.StatusUnauthorized)
		e.refuses("a signature of another key", e.post("a/signed", token, "x", sign("other", now, "x")...), http.StatusUnauthorized)
		e.refuses("a signature of another body", e.post("a/signed", token, "y", sign(key, now, "x")...), http.StatusUnauthorized)
		e.refuses("a signature from before the window", e.post("a/signed", token, "x", sign(key, now.Add(-6*time.Minute), "x")...), http.StatusUnauthorized)
		e.refuses("a signature from after the window", e.post("a/signed", token, "x", sign(key, now.Add(6*time.Minute), "x")...), http.StatusUnauthorized)
		e.refuses("a signature with no token", e.post("a/signed", "", "x", sign(key, now, "x")...), http.StatusUnauthorized)
		e.refuses("the signature of acme with a token of globex", e.post("a/signed", e.token("globex"), "x", sign(key, now, "x")...), http.StatusUnauthorized)
		if w := e.post("a/signed", token, "x", sign(key, now.Add(-4*time.Minute), "x")...); w.Code != http.StatusOK {
			e.fail("a request that is signed inside the window is answered %d", w.Code)
		}
		e.takes("a", token, "x")
	}},
	{"signals/guard-busy", func(e *env) {
		late := plain()
		late[0].Busy = signals.Busy503
		s, _ := e.adds("a", plain(), one(nil))
		_, _ = e.adds("b", late, one(nil))
		token, other := e.token("acme"), e.token("globex")
		e.s.site.Busy("acme", true)
		for row, code := range map[string]int{"a": 429, "b": 503} {
			for range 2 {
				w := e.post(row, token, "x")
				e.refuses("with an empty bucket a payload", w, code)
				if after, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || after < 1 {
					e.fail("the busy answer %d has the Retry-After %q", code, w.Header().Get("Retry-After"))
				}
			}
			if n := e.s.site.Shed(row); n != 2 {
				e.fail("%d requests of the row %s are counted as shed, want 2", n, row)
			}
		}
		e.takes("a", other, "x") // the bucket is of one tenant
		e.s.site.Busy("acme", false)
		id, repeat := e.takes("a", token, "x")
		if repeat {
			e.fail("a payload that was shed is taken for a repeat")
		}
		e.reads("acme", id)
		if got := s.calls(); !slices.Equal(got, []string{"acme sample x"}) {
			e.fail("the contribution read %q", got)
		}
	}},
	{"signals/guard-admit", func(e *env) {
		e.adds("a", plain(), one(nil))
		token := e.token("acme")
		var heard []string
		var verdict signals.Verdict
		var fails error
		e.mount(kernel.Define(kernel.Plugin{ID: "conformance/admit", Hooks: []kernel.HookUse{signals.Admit.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
			signals.Admit.On(c, kernel.DefaultStage, func(ctx context.Context, a signals.Admission) (signals.Verdict, error) {
				h, _ := tenants.FromContext(ctx)
				heard = append(heard, fmt.Sprint(h.Tenant(), a))
				return verdict, fails
			})
			return nil
		}}))
		verdict = signals.Shed
		e.refuses("a payload that a listener sheds", e.post("a", token, "xyz"), 429)
		verdict, fails = signals.Allow, errors.New("conformance: the listener fails")
		e.refuses("a payload on which a listener fails", e.post("a", token, "xyz"), 429)
		fails = nil
		e.takes("a", token, "xyz")
		if want := fmt.Sprint("acme", signals.Admission{Row: "a", Family: "sample", Bytes: 3}); len(heard) != 3 || heard[0] != want {
			e.fail("the listener heard %q, want %q each time", heard, want)
		}
		if n := e.s.site.Shed("a"); n != 2 {
			e.fail("%d requests are counted as shed, want 2", n)
		}
	}},
	{"signals/guard-ack-first", func(e *env) {
		s, _ := e.adds("a", plain(), one(nil))
		id, _ := e.takes("a", e.token("acme"), "x")
		if got := s.calls(); len(got) != 0 || e.s.site.Held("acme") != 1 {
			e.fail("at the acknowledgement the contribution has read %q and %d payloads are kept; want none and 1", got, e.s.site.Held("acme"))
		}
		if _, err := e.reg.Group(e.as("acme"), id); !errors.Is(err, signals.ErrUnknown) {
			e.fail("a group that nobody has read: %v, want ErrUnknown", err)
		}
		e.reads("acme", id)
	}},
	{"signals/guard-repeat", func(e *env) {
		s, _ := e.adds("a", plain(), one(nil))
		_, _ = e.adds("b", plain(), one(nil))
		token := e.token("acme")
		id, repeat := e.takes("a", token, "x")
		again, twice := e.takes("a", token, "x")
		if repeat || !twice || again != id || e.s.site.Held("acme") != 1 {
			e.fail("one payload sent twice gives the groups %q, a repeat: %v, and %q, a repeat: %v, and %d are kept", id, repeat, again, twice, e.s.site.Held("acme"))
		}
		e.reads("acme", id)
		if _, twice = e.takes("a", token, "x"); !twice {
			e.fail("a payload that comes again after it was read is no repeat")
		}
		e.reads("acme", id)
		if got := s.calls(); len(got) != 1 {
			e.fail("the contribution read %q, want the payload once", got)
		}
		// Another row, another tenant and another payload are each their own.
		for _, c := range [][3]string{{"b", token, "x"}, {"a", e.token("globex"), "x"}, {"a", token, "y"}} {
			if _, repeat := e.takes(c[0], c[1], c[2]); repeat {
				e.fail("the payload %q to the row %s is a repeat of another one", c[2], c[0])
			}
		}
	}},
	{"signals/guard-size", func(e *env) {
		e.adds("a", plain(), one(nil))
		token := e.token("acme")
		e.refuses("a payload above the bound", e.post("a", token, strings.Repeat("x", signals.MaxBody+1)), http.StatusRequestEntityTooLarge)
		e.takes("a", token, strings.Repeat("x", signals.MaxBody))
	}},
	{"signals/guard-refused", func(e *env) {
		// A payload that is none of the family, or that a contribution reads as nothing that it may
		// say, is read once, stores nothing and does not count against the row.
		s, _ := e.adds("a", plain(), nil)
		token := e.token("acme")
		unmapped, _ := entity.New(entity.Unmapped, "f1")
		for i := range 20 {
			s.does(func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
				return nil, fmt.Errorf("line 1: %w", signals.ErrPayload)
			})
			if i%2 == 1 { // a target of a key-only kind
				s.does(func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
					return &signals.Parsed{Signals: []signals.Signal{alert("good", signals.Firing, nil), {Kind: signals.Change, State: signals.Firing, SourceID: "c", IdempotencyKey: "c",
						Change: &signals.ChangeDetail{Outcome: signals.Synced}, Targets: []entity.Ref{unmapped}}}}, nil
				})
			}
			if i%4 == 3 { // a time that no store writes
				s.does(func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
					late := alert("good", signals.Firing, nil)
					late.EndsAt = time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -3600))
					return &signals.Parsed{Signals: []signals.Signal{late}}, nil
				})
			}
			id, _ := e.takes("a", token, fmt.Sprint("p", i))
			for range 2 {
				if err := e.s.site.Work(e.as("acme"), id); err != nil {
					e.fail("the job of a payload that is refused ends with %v, and comes again", err)
				}
			}
			if _, err := e.reg.Group(e.as("acme"), id); !errors.Is(err, signals.ErrUnknown) {
				e.fail("the group of a payload that is refused: %v, want ErrUnknown", err)
			}
			if n := len(s.calls()); n != i+1 {
				e.fail("after %d payloads that are refused the contribution was called %d times", i+1, n)
			}
		}
		if _, err := e.reg.Latest(e.as("acme"), "a", "good"); !errors.Is(err, signals.ErrUnknown) {
			e.fail("a signal beside one that is refused is stored: %v", err)
		}
		s.does(one(nil))
		id, _ := e.takes("a", token, "good")
		e.reads("acme", id)
	}},
	{"signals/guard-maps", func(e *env) {
		family := plain()
		family[0].DefaultLabelMap = signals.LabelMap{{To: "service", From: []string{"app"}}, {To: "cluster", From: []string{"cluster"}}, {To: "severity", From: []string{"level"}}}
		labels := map[string]string{"app": "cart", "cluster": "prod", "level": "p2", "team": "payments", "machine": "db01:9100", "signal_type": "down", "rule_id": "workload-down", "correlation_key": "host:ext/x"}
		e.adds("a", family, one(labels))
		s := e.says("acme", "a", "first")
		if s.Canonical["service"] != "cart" || s.Canonical["cluster"] != "prod" || s.SignalType != "down" || s.RuleID != "workload-down" || s.Severity != "warning" || !reflect.DeepEqual(s.Labels, labels) {
			e.fail("with the map of the family the signal is %+v", s)
		}
		if s.Placement.Key.String() == "host:ext/x" || s.Placement.Key == (entity.Ref{}) {
			e.fail("the correlation key is %q, which the dispatcher alone sets", s.Placement.Key)
		}
		first := e.puts("acme", signals.Map{Kind: signals.Labels, Labels: signals.LabelMap{{To: "service", From: []string{"team"}}}})
		e.puts("acme", signals.Map{Kind: signals.Labels, Row: "a", Labels: signals.LabelMap{{Kind: entity.Host, From: []string{"machine"}, StripPort: true}}})
		e.puts("acme", signals.Map{Kind: signals.Severities, Words: map[string]string{"P2": "high"}})
		e.puts("acme", signals.Map{Kind: signals.Criticalities, Words: map[string]string{"service:prod//payments": "critical"}})
		s = e.says("acme", "a", "second")
		if s.Canonical["service"] != "payments" || s.Canonical["cluster"] != "prod" || s.Severity != "high" || len(s.Entities) != 1 || s.Entities[0].String() != "host:ext/db01" {
			e.fail("with the maps of the tenant after that of the family the signal is %+v", s)
		}
		if s.Placement.Key.String() == "service:prod//payments" && s.Criticality != "critical" {
			e.fail("the criticality of %s is %q, want what the tenant declared", s.Placement.Key, s.Criticality)
		}
		if s = e.says("globex", "a", "second"); s.Canonical["service"] != "cart" {
			e.fail("the maps of acme are used for globex: %+v", s)
		}
		// A map changes no signal that is stored, though it is sent again.
		old, err := e.reg.Latest(e.as("acme"), "a", "first")
		if err != nil || old.Canonical["service"] != "cart" || len(old.Maps) != 0 {
			e.fail("a map that came later changed a signal: %+v, %v", old, err)
		}
		if _, err := e.reg.PutMap(e.as("acme"), signals.Map{Kind: signals.Labels, Labels: first.Labels}); !errors.Is(err, signals.ErrStale) {
			e.fail("PutMap on an old version: %v, want ErrStale", err)
		}
		if _, err := e.reg.PutMap(e.as("acme"), signals.Map{Kind: signals.Labels, Version: 1, Labels: signals.LabelMap{{To: "service", From: []string{"alertname"}}}}); !errors.Is(err, signals.ErrMap) {
			e.fail("PutMap of a map that is refused: %v, want ErrMap", err)
		}
		if got, err := e.reg.Map(e.as("acme"), signals.Labels, ""); err != nil || got.Version != 1 || !reflect.DeepEqual(got.Labels, first.Labels) {
			e.fail("Map = %+v, %v; want version 1 as it was put", got, err)
		}
		if got, err := e.reg.Map(e.as("globex"), signals.Severities, ""); err != nil || got.Version != 0 {
			e.fail("the map of a tenant that has none = %+v, %v; want version 0", got, err)
		}
		if _, err := e.reg.Map(e.as("acme"), "colour", ""); !errors.Is(err, signals.ErrMap) {
			e.fail("a map of no kind: %v, want ErrMap", err)
		}
	}},
	{"signals/guard-normalize", func(e *env) {
		family := plain()
		family[0].DefaultLabelMap = signals.LabelMap{{To: "service", From: []string{"app"}}}
		e.adds("a", family, one(map[string]string{"app": "cart"}))
		e.mount(kernel.Define(kernel.Plugin{ID: "conformance/normalize", Hooks: []kernel.HookUse{signals.Normalize.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
			signals.Normalize.On(c, kernel.DefaultStage, func(_ context.Context, _ signals.Stored, next kernel.Next[signals.Stored]) (signals.Stored, error) {
				s, err := next()
				if err == nil && s.Canonical["service"] == "cart" {
					s.Canonical["component"] = "seen"
				}
				return s, err
			})
			return nil
		}}))
		if s := e.says("acme", "a", "x"); s.Canonical["service"] != "cart" || s.Canonical["component"] != "seen" {
			e.fail("a listener wraps the maps of the owner, and the signal is %+v", s)
		}
	}},
	{"signals/guard-again", func(e *env) {
		// A signal that is sent again in another payload is the same one, and its end is another.
		state, note := signals.Firing, "1"
		s, _ := e.adds("a", plain(), nil)
		s.does(func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
			a := alert("disk", state, nil)
			a.Annotations = map[string]string{"value": note}
			return &signals.Parsed{Truncated: 7, Signals: []signals.Signal{a}}, nil
		})
		first := e.says("acme", "a", "x")
		note = "2"
		again := e.says("acme", "a", "y")
		if first.ID == "" || again.ID != first.ID || again.Group == first.Group || again.Annotations["value"] != "2" {
			e.fail("a signal that comes again is %+v, and was %+v; want the same id with the new text", again, first)
		}
		state = signals.Resolved
		end := e.says("acme", "a", "z")
		last, err := e.reg.Latest(e.as("acme"), "a", "disk")
		if err != nil || end.ID == first.ID || last.ID != end.ID || last.State != signals.Resolved {
			e.fail("the last signal of the source is %+v, %v; want the resolved one %+v", last, err, end)
		}
		if got, err := e.reg.Get(e.as("acme"), first.ID); err != nil || got.State != signals.Firing {
			e.fail("Get of the firing one = %+v, %v", got, err)
		}
		if g, err := e.reg.Group(e.as("acme"), end.Group); err != nil || g.Truncated != 7 {
			e.fail("the group = %+v, %v; want the count that the sender left out", g, err)
		}
		for what, err := range map[string]error{"Get": second(e.reg.Get(e.as("globex"), first.ID)), "Latest": second(e.reg.Latest(e.as("globex"), "a", "disk"))} {
			if !errors.Is(err, signals.ErrUnknown) {
				e.fail("%s of a signal of acme for globex: %v, want ErrUnknown", what, err)
			}
		}
	}},
	{"signals/guard-ended", func(e *env) {
		// The jobs of two payloads run in any order: an alert whose end was read first is over.
		s, _ := e.adds("a", plain(), nil)
		s.does(func(_ context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
			return &signals.Parsed{Signals: []signals.Signal{alert("disk", signals.State(raw.Body), nil)}}, nil
		})
		token := e.token("acme")
		on, _ := e.takes("a", token, string(signals.Firing))
		time.Sleep(20 * time.Millisecond) // so that the end comes later by the clock of the dispatcher
		off, _ := e.takes("a", token, string(signals.Resolved))
		e.reads("acme", off)
		if g := e.reads("acme", on); len(g.Signals) != 1 || g.Signals[0].State != signals.Firing || g.Signals[0].Placement.Rule != "ended" {
			e.fail("an alert whose end was read before it is %+v, want it firing and placed as one that is over", g.Signals)
		}
		if last, err := e.reg.Latest(e.as("acme"), "a", "disk"); err != nil || last.State != signals.Resolved {
			e.fail("the last signal of an alert whose end was read first is %+v, %v", last, err)
		}
	}},
	{"signals/guard-snapshot", func(e *env) {
		taken := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
		want := signals.Snapshot{Cluster: "prod", Scanner: "scanner", Scope: "shop", TakenAt: taken}
		e.adds("a", plain(), func(context.Context, *signals.RawGroup) (*signals.Parsed, error) {
			return &signals.Parsed{CompleteSnapshot: true, Snapshot: &want}, nil
		})
		id, _ := e.takes("a", e.token("acme"), "x")
		if g := e.reads("acme", id); !g.CompleteSnapshot || g.Snapshot == nil || !reflect.DeepEqual(*g.Snapshot, want) || len(g.Signals) != 0 {
			e.fail("the group of a complete listing with no finding is %+v", g)
		}
	}},
	{"signals/guard-disabled", func(e *env) {
		s, _ := e.adds("a", plain(), one(nil))
		acme, globex := e.token("acme"), e.token("globex")
		id, _ := e.takes("a", globex, "before")
		e.s.site.Disable("", "globex")
		if w := e.post("a", globex, "after"); w.Code != http.StatusNotFound || e.s.site.Held("globex") != 1 {
			e.fail("a payload for a tenant that the row is disabled for is answered %d, and %d are kept", w.Code, e.s.site.Held("globex"))
		}
		_ = e.s.site.Work(e.as("globex"), id) // it waits, or is let go
		if got := s.calls(); len(got) != 0 {
			e.fail("the contribution reads %q for a tenant that it is disabled for", got)
		}
		id, _ = e.takes("a", acme, "x")
		e.reads("acme", id)
	}},
	{"signals/guard-tenants", func(e *env) {
		none := e.t.Context()
		_, _, create := e.reg.CreateToken(none, "x")
		for what, err := range map[string]error{"Get": second(e.reg.Get(none, "x")), "Latest": second(e.reg.Latest(none, "a", "x")), "Group": second(e.reg.Group(none, "x")), "CreateToken": create,
			"Tokens": second(e.reg.Tokens(none)), "RevokeToken": e.reg.RevokeToken(none, "x"), "Map": second(e.reg.Map(none, signals.Labels, "")), "PutMap": second(e.reg.PutMap(none, signals.Map{Kind: signals.Labels}))} {
			if !errors.Is(err, tenants.ErrNoTenant) {
				e.fail("%s under no handle: %v, want tenants.ErrNoTenant", what, err)
			}
		}
	}},
	{"signals/guard-release", func(e *env) {
		e.adds("a", plain(), one(nil))
		token, old := e.token("acme"), e.reg
		inactive := func(when string) {
			_, _, create := old.CreateToken(e.as("acme"), "x")
			for what, err := range map[string]error{"Get": second(old.Get(e.as("acme"), "x")), "Group": second(old.Group(e.as("acme"), "x")), "CreateToken": create, "Tokens": second(old.Tokens(e.as("acme"))),
				"PutMap": second(old.PutMap(e.as("acme"), signals.Map{Kind: signals.Labels}))} {
				if !errors.Is(err, kernel.ErrInactive) {
					e.fail("%s: %s = %v, want kernel.ErrInactive", when, what, err)
				}
			}
			if got := old.Inventory(); len(got) != 0 {
				e.fail("%s: Inventory = %v", when, got)
			}
		}
		if err := e.s.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.s.fiber, "the restarted dispatcher")
		inactive("on the first activation, with the second one ACTIVE")
		e.takes("a", token, "x") // the contribution registered again, and the token is kept
		_, _, old = deftest.Consume(e.t, e.root, signals.Key)
		e.dispose(e.s.fiber)
		inactive("after the dispatcher was disposed")
		if w := e.post("a", token, "y"); w.Code == http.StatusOK {
			e.fail("a dispatcher that left takes a payload")
		}
	}},
	{"signals/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[signals.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside signals.Registry: %v", doors)
		}
	}},
}...)

func second[T any](_ T, err error) error { return err }
