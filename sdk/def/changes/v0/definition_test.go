// SPDX-License-Identifier: Apache-2.0

package changes_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{changes.Key},
		Hooks:   []deftest.Hook{deftest.Gate(changes.PreDispatch, "window", "policy")},
		Provide: func(c *kernel.Context) error { return changes.Key.Provide(c, nil) }})
}

func ref(t *testing.T, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func plan(t *testing.T) changes.Plan {
	return changes.Plan{Executor: "world", Action: "scale", Target: ref(t, "workload:prod/shop/Deployment/web"), Params: json.RawMessage(`{"replicas":3,"note":{"b":[1,2.0],"a":"<x>"}}`),
		Resolved: json.RawMessage(`{"uid":"u-1"}`), PreState: json.RawMessage(`{"replicas":2}`), Blast: []entity.Ref{ref(t, "service:prod/shop/web"), ref(t, "cluster:prod")}, Tier: 1, Rollback: "scale back"}
}

// Undoing the action writes the original template, not the one the action chose.
func TestWhatARollbackToAReplicaSetWrites(t *testing.T) {
	p := changes.Plan{Action: "rollback-replicaset", Params: json.RawMessage(`{}`), Rollback: "roll forward",
		Resolved: json.RawMessage(`{"to":{"replicaSet":"api-old","revision":7,"template":"digest"}}`), PreState: json.RawMessage(`{"from":{"replicaSet":"api-now","revision":8}}`)}
	if got, want := p.Says(), [][2]string{{"parameters", ""}, {"ReplicaSet", "api-old"}, {"revision", "7"}, {"undo", "roll forward"}}; !slices.Equal(got, want) {
		t.Errorf("the action says %v, want %v", got, want)
	}
	p.RollbackOf = "c-1"
	if got, want := p.Says(), [][2]string{{"undoes", "c-1"}, {"writes back", string(p.PreState)}}; !slices.Equal(got, want) {
		t.Errorf("the rollback says %v, want %v", got, want)
	}
}

func TestDigest(t *testing.T) {
	p := plan(t)
	// The value is fixed: a ledger holds the digests of the release before.
	if got, want := hex.EncodeToString(func() []byte { d := p.Digest(); return d[:] }()), golden; got != want {
		t.Errorf("Digest = %s, want %s", got, want)
	}
	for name, do := range map[string]func(*changes.Plan){
		"nothing":       func(*changes.Plan) {},
		"the pre-state": func(p *changes.Plan) { p.PreState = nil },
		"the order of keys": func(p *changes.Plan) {
			p.Params = json.RawMessage(`{ "note": {"a":"\u003cx>", "b":[1, 2.0]}, "replicas":3 }`)
		},
		"the order of blast":  func(p *changes.Plan) { slices.Reverse(p.Blast) },
		"a trip through JSON": func(p *changes.Plan) { *p = trip(t, *p) },
	} {
		q := plan(t)
		do(&q)
		if q.Digest() != p.Digest() || !q.Remakes(p) {
			t.Errorf("a change of %s changes the digest", name)
		}
	}
	seen := map[[32]byte]string{p.Digest(): "nothing"}
	for name, do := range map[string]func(*changes.Plan){
		"executor": func(p *changes.Plan) { p.Executor = "x" }, "action": func(p *changes.Plan) { p.Action = "x" }, "target": func(p *changes.Plan) { p.Target = ref(t, "cluster:prod") },
		"params": func(p *changes.Plan) { p.Params = json.RawMessage(`{"replicas":4}`) }, "no params": func(p *changes.Plan) { p.Params = nil },
		"a number spelt otherwise": func(p *changes.Plan) { p.Params = json.RawMessage(strings.Replace(string(p.Params), "2.0", "2", 1)) },
		"resolved":                 func(p *changes.Plan) { p.Resolved = json.RawMessage(`{"uid":"u-2"}`) }, "blast": func(p *changes.Plan) { p.Blast = p.Blast[:1] },
		"tier": func(p *changes.Plan) { p.Tier = 2 }, "rollback": func(p *changes.Plan) { p.Rollback = changes.Noop }, "rollbackOf": func(p *changes.Plan) { p.RollbackOf = "c-1" },
		"window":        func(p *changes.Plan) { p.Window = time.Minute },
		"broken params": func(p *changes.Plan) { p.Params = json.RawMessage(`{`) }, "other broken params": func(p *changes.Plan) { p.Params = json.RawMessage(`[`) },
	} {
		q := plan(t)
		do(&q)
		if before, ok := seen[q.Digest()]; ok {
			t.Errorf("a change of %s and one of %s have one digest", name, before)
		}
		seen[q.Digest()] = name
		if remade := slices.Contains([]string{"resolved", "blast", "tier", "rollback", "window"}, name); q.Remakes(p) != remade {
			t.Errorf("a plan with another %s: Remakes = %v, want %v", name, !remade, remade)
		}
	}
	back := plan(t)
	back.RollbackOf = "c-1"
	other := back.Clone()
	other.Resolved = json.RawMessage(`{"uid":"u-2"}`)
	if !back.Remakes(back) || other.Remakes(back) {
		t.Error("a rollback is made again as another plan")
	}
}

// golden is the SHA-256 of {"action":"scale","blast":["cluster:prod","service:prod/shop/web"],"executor":"world",
// "params":{"note":{"a":"<x>","b":[1,2.0]},"replicas":3},"resolved":{"uid":"u-1"},"rollback":"scale back",
// "rollbackOf":"","target":"workload:prod/shop/Deployment/web","tier":1}, which is one line.
const golden = "4eb16dfda73899a6e691d4af95c401966aa67895fa6d928c4d178ec73ff59b90"

// What a rollback writes is its pre-state, so there the digest covers it.
func TestDigestOfARollback(t *testing.T) {
	back := plan(t)
	back.RollbackOf = "c-1"
	other, same := back.Clone(), back.Clone()
	other.PreState = json.RawMessage(`{"replicas":700}`)
	same.PreState = json.RawMessage(`{ "replicas": 2 }`)
	if other.Digest() == back.Digest() || other.Remakes(back) {
		t.Error("a rollback to another pre-state is the same plan")
	}
	if same.Digest() != back.Digest() || !same.Remakes(back) {
		t.Error("a space in the pre-state makes another plan")
	}
}

// A Go reader takes a key for a field whatever its case, and others do not.
func TestCheckOfKeysThatDifferByCase(t *testing.T) {
	for _, raw := range []string{`{"replicas":3,"Replicas":300}`, `{"a":[{"kind":1,"\u212Aind":2}]}`} {
		p := plan(t)
		p.Params = json.RawMessage(raw)
		if err := p.Check(); !errors.Is(err, changes.ErrPlan) {
			t.Errorf("Check of the parameters %s = %v, want changes.ErrPlan", raw, err)
		}
	}
}

func trip(t *testing.T, p changes.Plan) (q changes.Plan) {
	t.Helper()
	b, err := json.Marshal(p)
	if err == nil {
		err = json.Unmarshal(b, &q)
	}
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestCheckOfAPlan(t *testing.T) {
	bare := changes.Plan{Executor: "world", Action: "restart", Target: ref(t, "host:agent/7f3c"), Rollback: changes.Noop}
	for name, p := range map[string]changes.Plan{"a full plan": plan(t), "a bare plan": bare, "one that JSON carried": trip(t, bare)} {
		if err := p.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, do := range map[string]func(*changes.Plan){
		"no executor": func(p *changes.Plan) { p.Executor = "" }, "an action of two words": func(p *changes.Plan) { p.Action = "scale up" },
		"no target": func(p *changes.Plan) { p.Target = entity.Ref{} }, "a storm": func(p *changes.Plan) { p.Target = ref(t, "storm:x") },
		"no entity in the blast": func(p *changes.Plan) { p.Blast[0] = entity.Ref{} }, "tier 4": func(p *changes.Plan) { p.Tier = 4 }, "tier -1": func(p *changes.Plan) { p.Tier = -1 },
		"a window before the write": func(p *changes.Plan) { p.Window = -time.Second },
		"no rollback":               func(p *changes.Plan) { p.Rollback = "" }, "a rollback of two lines": func(p *changes.Plan) { p.Rollback = "a\nb" }, "a rollback of no change": func(p *changes.Plan) { p.RollbackOf = "a b" },
		"a list": func(p *changes.Plan) { p.Params = json.RawMessage(`["SECRET"]`) }, "two objects": func(p *changes.Plan) { p.Resolved = json.RawMessage(`{}{}`) },
		"a key twice": func(p *changes.Plan) { p.Params = json.RawMessage(`{"a":{"SECRET":1,"SECRET":2}}`) }, "half a pair": func(p *changes.Plan) { p.Params = json.RawMessage(`{"a":"\ud800"}`) },
		"a zero character": func(p *changes.Plan) { p.Resolved = json.RawMessage(`{"managedBy":"SECRET\u0000"}`) }, "one in a key": func(p *changes.Plan) { p.Params = json.RawMessage(`{"SECRET\u0000":1}`) },
		"no UTF-8": func(p *changes.Plan) { p.PreState = json.RawMessage("{\"a\":\"\xff\"}") }, "a deep one": func(p *changes.Plan) { p.Params = json.RawMessage(strings.Repeat(`{"a":`, 20000)) },
	} {
		p := plan(t)
		do(&p)
		if err := p.Check(); !errors.Is(err, changes.ErrPlan) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: Check = %v, want changes.ErrPlan with nothing of the input", name, err)
		}
	}
}

func TestClone(t *testing.T) {
	c := changes.Change{Plan: plan(t), Receipt: &changes.Receipt{Ref: "r"}}
	d := c.Clone()
	if !reflect.DeepEqual(d, c) {
		t.Fatalf("Clone = %+v, want %+v", d, c)
	}
	d.Plan.Params[0], d.Plan.Resolved[0], d.Plan.PreState[0], d.Plan.Blast[0], d.Receipt.Ref = 'x', 'x', 'x', entity.Ref{}, "x"
	if want := (changes.Change{Plan: plan(t), Receipt: &changes.Receipt{Ref: "r"}}); !reflect.DeepEqual(c, want) {
		t.Errorf("a change of the clone changes %+v", c)
	}
	if d := (changes.Change{}).Clone(); d.Receipt != nil {
		t.Error("the clone of a change with no receipt has one")
	}
}

// The moves are those of 03-c3-kernel.md section 8.4 and its addition on a rollback that does not
// complete, and there is no other.
func TestMoves(t *testing.T) {
	want := strings.Fields(`planned>pending_approval pending_approval>approved pending_approval>denied pending_approval>expired approved>applying approved>pending_approval
		applying>applied applying>pending_approval applying>failed applying>uncertain applied>verifying verifying>completed verifying>failed verifying>uncertain
		failed>rolling_back rolling_back>rolled_back rolling_back>failed`)
	var got []string
	for _, from := range changes.States() {
		for _, to := range changes.States() {
			if from.To(to) {
				got = append(got, string(from)+">"+string(to))
			}
		}
	}
	if slices.Sort(want); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("the moves are %v, want %v", got, want)
	}
	for v, s := range map[changes.Verdict]changes.State{changes.VerdictCleared: changes.Completed, changes.VerdictStillPresent: changes.Completed, changes.VerdictFailed: changes.Failed, changes.VerdictUncertain: changes.Uncertain, "": changes.Uncertain} {
		if v.State() != s {
			t.Errorf("the verdict %q ends in %s, want %s", v, v.State(), s)
		}
	}
}

func TestKindOf(t *testing.T) {
	for s, want := range map[string]changes.TargetKind{"workload:prod/shop/Deployment/web": "workload", "host:agent/7f3c": "host:agent", "host:ext/db": "host:ext",
		"cluster:prod": "cluster", "control:c-1": "", "unmapped:x": "", "storm:x": ""} {
		if got := changes.KindOf(ref(t, s)); got != want || got.Valid() != (want != "") {
			t.Errorf("KindOf(%s) = %q, want %q", s, got, want)
		}
	}
	if n := len(changes.TargetKinds()); n != 6+len(entity.HostForms()) || len(entity.HostForms()) != 3 {
		t.Errorf("there are %d kinds of target", n)
	}
	if changes.KindOf(entity.Ref{}) != "" || changes.TargetKind("host").Valid() {
		t.Error("no reference is a target, or a host with no form is a kind")
	}
}

func TestEventAndToken(t *testing.T) {
	b, err := json.Marshal(changes.Change{ID: "c-1", State: changes.Uncertain, Verdict: changes.VerdictUncertain, Reason: changes.NoData, Plan: plan(t)}.Event())
	if want := `{"changeId":"c-1","state":"uncertain","verdict":"uncertain","reason":"no_data"}`; err != nil || string(b) != want {
		t.Errorf("the event is %s, %v; want %s", b, err, want)
	}
	b, err = json.Marshal(struct{ T changes.ChangeToken }{"SECRET"})
	if got := fmt.Sprintf("%s %d %v", b, changes.ChangeToken("SECRET"), changes.ChangeToken("SECRET")); err != nil || strings.Contains(got, "SECRET") || strings.Contains(got, "83") {
		t.Errorf("a token prints as %s, %v", got, err)
	}
}
