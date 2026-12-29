// SPDX-License-Identifier: Apache-2.0

package changehub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// scaler is the executor "world" with the one action "scale", at the tier 2. It plans what the plan
// of the suite of changes says, and counts the plans.
type scaler struct {
	executors.Executor // whose writes no route reaches
	plans              atomic.Int32
	fails              atomic.Pointer[error]
	replicas           atomic.Int32 // what it finds
}

func (x *scaler) Describe(context.Context) (*executors.Spec, error) {
	return &executors.Spec{Actions: []executors.ActionSpec{{Name: "scale", Title: "Scale a workload", Tier: 2, Params: json.RawMessage(`{"type":"object"}`),
		Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: "scale back", Deadline: executors.MaxDeadline, Window: window}}}, nil
}

func (x *scaler) Plan(_ context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	x.plans.Add(1)
	if err := x.fails.Load(); err != nil {
		return nil, *err
	}
	if !strings.Contains(string(req.Params), `"replicas"`) {
		return nil, fmt.Errorf("%w: %s", executors.ErrParams, detail)
	}
	p := conformance.Plan()
	return &executors.Plan{Resolved: p.Resolved, PreState: json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, x.replicas.Load())), Blast: p.Blast}, nil
}

// detail is what an executor says of a refusal. It holds a credential, against the contract of the definition, and
// the scrub of these tests knows it.
const detail = "the token of the cluster is s3cr3t"

// routed is the row with http and a dispatcher of executors beside it. A request names its caller in
// the header As, "<tenant> <subject>". The listener asks the directory for the permission of the
// route, as http-server does. alice may ask, ann may approve, and vic may look, in both tenants.
type routed struct {
	*site
	http       *httpfake.Fake
	httpRow    kernel.Plugin
	listener   *kernel.Fiber
	dispatcher *kernel.Fiber
	world      *scaler
	registry   executors.Registry
}

func newRouted(t *testing.T) *routed {
	t.Helper()
	s := &routed{site: newSite(t, nil), world: &scaler{}}
	s.pii.Put("s3cr3t", "token")
	s.http, s.httpRow = httpfake.New()
	s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant, subject, ok := strings.Cut(r.Header.Get("As"), " ")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.Caller(tenant, subject, true)), ok
	})
	var authz tenants.Authz
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		who, _ := identities.FromContext(ctx)
		return authz.Check(ctx, who.Subject(), p) == nil
	})
	for _, tenant := range []string{"acme", "globex"} {
		for who, role := range map[string]tenants.Role{"alice": tenants.Operator, "ann": tenants.Approver, "vic": tenants.Viewer, "amy": tenants.TenantAdmin} {
			s.tenants.Bind(tenant, "fake#"+who, role)
		}
	}
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/authz", Inject: []kernel.Dep{kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error { authz = tenants.AuthzKey.Of(c); return nil }}), nil)
	s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/world", Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.registry = executors.Key.Of(c)
			return executors.Key.Of(c).Register(c, "world", s.world)
		}}), nil)
	s.listens()
	s.dispatches()
	return s
}

func (s *routed) settle() {
	s.Helper()
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *routed) listens() { s.Helper(); s.listener = s.root.Plugin(s.httpRow, nil); s.settle() }

func (s *routed) dispatches() {
	s.Helper()
	_, row := executorsfake.New()
	row.Inject = append(slices.Clone(row.Inject), kernel.Need(changes.Key)) // as remediation has it, by which each of the two rows waits for the other
	s.dispatcher = s.root.Plugin(row, nil)
	s.settle()
}

func (s *routed) ends(f *kernel.Fiber) {
	s.Helper()
	if err := f.Dispose(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.settle()
}

// asks makes the request "METHOD /path" of the caller and returns the status and the body.
func (s *routed) asks(as, route, body string) (int, string) {
	s.Helper()
	method, path, _ := strings.Cut(route, " ")
	r := httptest.NewRequestWithContext(s.Context(), method, path, strings.NewReader(body))
	if as != "" {
		r.Header.Set("As", as)
	}
	resp := s.http.Do(httpdef.Public, r)
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	if resp.StatusCode < 300 && (resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/json") {
		s.Errorf("%s answers with the header %v", route, resp.Header)
	}
	if (resp.StatusCode == 503) != (resp.Header.Get("Retry-After") != "") {
		s.Errorf("%s = %d with the header %v", route, resp.StatusCode, resp.Header)
	}
	return resp.StatusCode, string(b)
}

func (s *routed) wants(as, route, body string, code int, says string) {
	s.Helper()
	if got, text := s.asks(as, route, body); got != code || strings.TrimSpace(text) != says {
		s.Errorf("%s as %q with %s = %d %q, want %d %q", route, as, body, got, text, code, says)
	}
}

// entry is the contract of an answer: a client reads these names.
type entry struct {
	ID, State, Reason, Verdict, Requester, Digest string
	Tier                                          int
	Plan                                          changes.Plan
	Receipt                                       *struct{ Ref, Detail string }
	Created, Updated                              string
}

// answers is what a request that succeeds gets.
func answers[T any](s *routed, as, route, body string, code int) (out T) {
	s.Helper()
	got, text := s.asks(as, route, body)
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); got != code || err != nil {
		s.Fatalf("%s as %q = %d %q, %v; want %d", route, as, got, text, err, code)
	}
	return out
}

const (
	post  = "POST /v1/changes"
	scale = `{"executor": "world", "action": "scale", "target": "workload:prod/shop/Deployment/web", "params": {"replicas": 3}}`
)

// nothing says that no change of the tenants was proposed.
func (s *routed) nothing(why string) {
	s.Helper()
	for _, tenant := range []string{"acme", "globex"} {
		if all, err := s.hub.List(s.as(tenant), changes.Filter{}); err != nil || len(all) != 0 {
			s.Errorf("%s: %s has the changes %+v, %v", why, tenant, all, err)
		}
	}
}

// A request over the route is that of a row in the process: the dispatcher plans the action, and the
// ledger has the plan for the caller, asks for its approval at the tier of the catalogue and writes
// the record of it. It approves nothing.
func TestARequestOverTheRouteIsOneInTheProcess(t *testing.T) {
	s := newRouted(t)
	s.world.replicas.Store(2)
	target, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.registry.Plan(s.as("globex"), &executors.PlanRequest{Executor: "world", Action: "scale", Target: target, Params: json.RawMessage(`{"replicas": 3}`)})
	if err != nil {
		t.Fatal(err)
	}
	inside := s.propose("globex", p)

	got := answers[entry](s, "acme alice", post, scale, 201)
	c := s.get("acme", got.ID)
	if c.Requester != inside.Requester || c.Requester != "fake#alice" || c.Tier != 2 || c.State != inside.State || c.State != changes.PendingApproval || c.Plan.Digest() != inside.Plan.Digest() {
		t.Errorf("over the route the change is %+v, and in the process %+v", c, inside)
	}
	if !slices.Equal(s.steps("acme", c.ID), s.steps("globex", inside.ID)) || s.records("acme", c.ID)[0].Actor != "fake#alice" {
		t.Errorf("the chain has %+v for the route, and %+v for the process", s.records("acme", c.ID), s.records("globex", inside.ID))
	}
	if k := s.floor.Tickets("acme"); len(k) != 1 || k[0].Requester != "fake#alice" || k[0].Asked != 2 || k[0].State != "open" || len(k[0].Decisions) != 0 {
		t.Errorf("the floor has the tickets %+v, want one of alice at the tier 2 with no vote", k)
	}
	digest := c.Plan.Digest()
	if got.State != "pending_approval" || got.Requester != "fake#alice" || got.Digest != fmt.Sprintf("%x", digest) || got.Tier != 2 || got.Receipt != nil || got.Created == "" || got.Updated == "" || got.Plan.Digest() != digest || string(got.Plan.PreState) != `{"replicas":2}` {
		t.Errorf("the change %+v reads %+v", c, got)
	}

	s.votes(s.floor.Approve)(t, "acme", c.ID)
	s.report("acme", s.dispatch("acme", c.ID, c.Plan), applied)
	if got := answers[entry](s, "acme vic", "GET /v1/changes/"+c.ID, "", 200); got.State != "applied" || got.Receipt == nil || got.Receipt.Ref != "r-1" || got.Receipt.Detail != "3 replicas" {
		t.Errorf("the applied change reads %+v", got)
	}
}

func TestTheSenderChangeHasItsOwnLedgerEntry(t *testing.T) {
	s := newRouted(t)
	cluster, err := entity.New(entity.Cluster, "prod")
	if err != nil {
		t.Fatal(err)
	}
	namespace, err := entity.New(entity.Namespace, "prod", "shop")
	if err != nil {
		t.Fatal(err)
	}
	at := s.clock.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	targets := []entity.Ref{namespace, cluster}
	s.lands("acme", "gitops", signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: "storefront", IdempotencyKey: "storefront-r1", StartsAt: at,
		Targets: targets, Change: &signals.ChangeDetail{Source: "argo-cd", App: "storefront", Revision: "r1", Outcome: signals.Synced, Summary: "sync finished"}})
	list, err := s.hub.Candidates(s.as("acme"), changes.Scope{Key: namespace, Began: at})
	if err != nil || len(list.List) != 1 {
		t.Fatalf("the ledger candidates are %+v, %v", list, err)
	}
	id := list.List[0].ID
	route := "GET /v1/changes/" + id
	type external struct {
		ID, Source, App, Revision, Outcome, Actor, Summary string
		Targets                                            []entity.Ref
		At                                                 time.Time
	}
	got := answers[external](s, "acme vic", route, "", 200)
	if got.ID != id || got.Source != "argo-cd" || got.App != "storefront" || got.Revision != "r1" || got.Outcome != "synced" || got.Actor != "automation" || got.Summary != "sync finished" || !slices.Equal(got.Targets, targets) || !got.At.Equal(at) {
		t.Errorf("the reported change reads %+v", got)
	}
	s.wants("globex vic", route, "", 404, changes.ErrUnknown.Error())
}

// A body says what is asked for and nothing else: who asks is the caller, the tenant is that of the
// caller, and what the executor finds, with the tier and the rollback, is the word of the dispatcher.
func TestABodyNamesTheActionAlone(t *testing.T) {
	s := newRouted(t)
	const says = `the body is no JSON object {"executor", "action", "target", "params"}: the dispatcher of executors plans the rest, and the caller of the request is who asks`
	for _, more := range []string{`"requester": "fake#bob"`, `"subject": null`, `"tenant": "globex"`, `"tier": 0`, `"plan": {}`, `"resolved": {}`, `"preState": {}`, `"blast": []`, `"rollback": "noop"`,
		`"rollbackOf": "a"`, `"window": 1`, `"state": "approved"`, `"vote": "approve"`, `"approved": true`} {
		s.wants("acme alice", post, strings.TrimSuffix(scale, "}")+", "+more+"}", 400, says)
	}
	for _, body := range []string{"", "null", "[]", "[" + scale + "]", scale + scale, scale + "x", `{"executor": 1}`, `{"target": "web"}`} {
		if code, text := s.asks("acme alice", post, body); code != 400 {
			t.Errorf("a request with the body %q = %d %q, want 400", body, code, text)
		}
	}
	s.wants("acme alice", post, scale+strings.Repeat(" ", 65<<10), 413, "the body is over 65536 bytes")
	if n := s.world.plans.Load(); n != 0 {
		t.Errorf("the executor made %d plans for requests that are none", n)
	}
	s.nothing("after refusals")

	got := answers[entry](s, "acme alice", post+"?tenant=globex&subject=fake%23bob&tier=0", scale, 201)
	if c := s.get("acme", got.ID); c.Requester != "fake#alice" || c.Tier != 2 {
		t.Errorf("a request with another caller in its query gives %+v", c)
	}
}

// What the request gets wrong is told to who sent it, with the texts of the definitions and the words of the
// executor, scrubbed, and leaves no change. A request that is no plan does not reach the executor, whose breaker counts what
// its plans fail on.
func TestARequestThatDoesNotFitIsRefused(t *testing.T) {
	s := newRouted(t)
	for name, c := range map[string]struct {
		old, new string
		says     string
		plans    int32
	}{
		"no executor":              {`"world"`, `""`, "changes: the plan is not valid: it needs the name of an executor and of an action", 0},
		"another executor":         {`"world"`, `"moon"`, "the tenant has no such executor", 0},
		"another action":           {`"scale"`, `"restart"`, executors.ErrAction.Error(), 0},
		"a target of another kind": {"workload:prod/shop/Deployment/web", "namespace:prod/shop", executors.ErrTarget.Error() + `: "scale" takes [workload] and not "namespace:prod/shop"`, 0},
		"no parameter":             {`{"replicas": 3}`, `null`, executors.ErrParams.Error() + ": " + s.pii.Scrub("acme", detail), 1},
		"parameters that are none": {`{"replicas": 3}`, `[3]`, "changes: the plan is not valid: params: it is no JSON object", 0},
		"a parameter twice":        {`{"replicas": 3}`, `{"replicas": 3, "Replicas": 30}`, "changes: the plan is not valid: params: a key is there twice, or once more in another case", 0},
	} {
		before := s.world.plans.Load()
		s.wants("acme alice", post, strings.Replace(scale, c.old, c.new, 1), 400, c.says)
		if n := s.world.plans.Load() - before; n != c.plans {
			t.Errorf("%s: the executor made %d plans, want %d", name, n, c.plans)
		}
	}
	s.nothing("after refusals")
}

// What an executor refuses to do on a target that its action takes is a change that is denied for the reason of the
// executor: who asked is told, and whoever reads the change, its event and so the timeline of an incident. Nobody
// is asked for an approval, and the chain does not hold the words.
func TestAnExecutorThatRefusesSaysWhy(t *testing.T) {
	s := newRouted(t)
	err := fmt.Errorf("%w: the Recreate strategy stops all pods before replacing them: %s", executors.ErrTarget, detail)
	s.world.fails.Store(&err)
	why := s.pii.Scrub("acme", "the Recreate strategy stops all pods before replacing them: "+detail)
	code, text := s.asks("acme alice", post, scale)
	l := answers[struct{ Changes []entry }](s, "acme vic", "GET /v1/changes", "", 200)
	if len(l.Changes) != 1 {
		t.Fatalf("%d %s leaves the changes %+v", code, text, l.Changes)
	}
	c := l.Changes[0]
	if want := executors.ErrTarget.Error() + ": " + why + " (on record as the change " + c.ID + ")"; code != 400 || strings.TrimSpace(text) != want {
		t.Errorf("the refusal is %d %q, want 400 %q", code, text, want)
	}
	if c = answers[entry](s, "acme vic", "GET /v1/changes/"+c.ID, "", 200); c.State != "denied" || c.Reason != why || c.Requester != "fake#alice" || c.Tier != 2 || c.Plan.Action != "scale" || strings.Contains(why, "s3cr3t") {
		t.Errorf("the change reads %+v", c)
	}
	s.runDue()
	if got, want := s.told("acme", c.ID), []string{"change.verdict denied  " + why}; !slices.Equal(got, want) {
		t.Errorf("the outbox holds %q, want %q", got, want)
	}
	if k := s.floor.Tickets("acme"); len(k) != 0 {
		t.Errorf("somebody is asked to approve it: %+v", k)
	}
	if got := fmt.Sprint(s.records("acme", c.ID)); strings.Contains(got, "Recreate") || !strings.Contains(got, "change.denied") {
		t.Errorf("the chain has %s", got)
	}
	if c := answers[struct{ Changes []entry }](s, "globex vic", "GET /v1/changes", "", 200); len(c.Changes) != 0 {
		t.Errorf("another tenant reads %+v", c)
	}
}

// An executor that cannot plan, and a process with no dispatcher, are no fault of the request.
func TestARequestThatNobodyCanPlanMayComeAgain(t *testing.T) {
	s := newRouted(t)
	err := errors.New(detail)
	s.world.fails.Store(&err)
	s.wants("acme alice", post, scale, 503, "the action cannot be planned now: try again")
	s.world.fails.Store(nil)
	s.ends(s.dispatcher)
	s.wants("acme alice", post, scale, 503, "no dispatcher of executors runs in this process")
	s.nothing("with no plan")
	answers[struct{ Changes []entry }](s, "acme alice", "GET /v1/changes", "", 200)
	s.dispatches()
	answers[entry](s, "acme alice", post, scale, 201)
}

// A change of another tenant is one that nobody has, and so is an id that no change has.
func TestAChangeOfAnotherTenantIsNotFound(t *testing.T) {
	s := newRouted(t)
	mine := answers[entry](s, "acme alice", post, scale, 201)
	unknown := changes.ErrUnknown.Error()
	s.wants("globex alice", "GET /v1/changes/"+mine.ID, "", 404, unknown)
	s.wants("globex alice", "GET /v1/changes?after="+mine.ID, "", 404, unknown)
	for _, id := range []string{"none", "NONE", "a.b", "%00", "a%2Fb", strings.Repeat("a", 41)} {
		s.wants("acme alice", "GET /v1/changes/"+id, "", 404, unknown)
		s.wants("acme alice", "GET /v1/changes?after="+id, "", 404, unknown)
	}
	if l := answers[struct{ Changes []entry }](s, "globex alice", "GET /v1/changes", "", 200); l.Changes == nil || len(l.Changes) != 0 {
		t.Errorf("globex reads the changes %+v", l)
	}
}

// Who acts on incidents asks for a change, and whoever sees them reads it. An approver, and an
// administrator of the tenant, asks for none.
func TestEachRouteOfTheChangesAsksForItsPermission(t *testing.T) {
	s := newRouted(t)
	c := answers[entry](s, "acme alice", post, scale, 201)
	for _, route := range []string{post, "GET /v1/changes", "GET /v1/changes/" + c.ID} {
		s.wants("", route, scale, 401, "unauthorized")
		for _, who := range []string{"nobody", "amy"} {
			s.wants("acme "+who, route, scale, 403, "forbidden")
		}
	}
	for _, who := range []string{"ann", "vic"} {
		s.wants("acme "+who, post, scale, 403, "forbidden")
		answers[entry](s, "acme "+who, "GET /v1/changes/"+c.ID, "", 200)
	}
	if all, err := s.hub.List(s.as("acme"), changes.Filter{}); err != nil || len(all) != 1 {
		t.Errorf("the ledger has %+v, %v; want the one of alice", all, err)
	}
}

// The list has the filters and the pages of the ledger.
func TestTheListOfTheChangesHasPages(t *testing.T) {
	s := newRouted(t)
	var ids []string
	for i := range 3 {
		ids = append(ids, answers[entry](s, "acme alice", post, strings.Replace(scale, "3", fmt.Sprint(3+i), 1), 201).ID)
	}
	slices.Reverse(ids)
	s.votes(s.floor.Deny)(t, "acme", ids[1])
	for query, want := range map[string][]string{"": ids, "?limit=2": ids[:2], "?limit=2&after=" + ids[1]: ids[2:], "?state=denied": ids[1:2], "?state=denied&state=pending_approval": ids,
		"?state=approved": nil, "?rollbackOf=" + ids[0]: nil} {
		var got []string
		l := answers[struct{ Changes []entry }](s, "acme vic", "GET /v1/changes"+query, "", 200)
		for _, c := range l.Changes {
			got = append(got, c.ID)
		}
		if l.Changes == nil || !slices.Equal(got, want) {
			t.Errorf("the list %q has %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"limit=0", "limit=101", "limit=x", "state=open", "state="} {
		if code, text := s.asks("acme vic", "GET /v1/changes?"+query, ""); code != 400 {
			t.Errorf("a list with %s = %d %q, want 400", query, code, text)
		}
	}
}

// The ledger outlives the listener and the dispatcher: a restart of either ends no open call, whose
// token would be void with the activation that signed it.
func TestTheLedgerOutlivesItsRoutes(t *testing.T) {
	s := newRouted(t)
	c := answers[entry](s, "acme alice", post, scale, 201)
	s.votes(s.floor.Approve)(t, "acme", c.ID)
	token := s.dispatch("acme", c.ID, c.Plan)
	s.ends(s.listener)
	s.ends(s.dispatcher)
	s.listens()
	s.dispatches()
	s.report("acme", token, applied)
	if got := answers[entry](s, "acme vic", "GET /v1/changes/"+c.ID, "", 200); got.State != "applied" {
		t.Errorf("after the restarts the change reads %+v", got)
	}
	s.ends(s.fiber)
	if got := s.http.Inventory(); len(got) != 0 {
		t.Errorf("the ledger left the routes %q", got)
	}
	s.boot()
	answers[entry](s, "acme alice", post, strings.Replace(scale, "3", "4", 1), 201)
}
