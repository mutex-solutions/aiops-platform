// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	leasekubernetes "github.com/mutex-solutions/aiops-platform/plugins/lease-kubernetes"
	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	executorkubernetes "github.com/mutex-solutions/aiops-platform/plugins/remediation-executor-kubernetes"
	verifyalertcleared "github.com/mutex-solutions/aiops-platform/plugins/verify-alert-cleared"
	verifyreadback "github.com/mutex-solutions/aiops-platform/plugins/verify-readback"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalsuite "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
)

// clusterSite is the write path to a cluster, row by row: approval, change-hub, credential-lease with
// lease-kubernetes, remediation with remediation-executor-kubernetes, and the two checks, on the real rows
// of sql, jobs, events, audit and clock. The cluster, the incidents and the stored signals stand in.
type clusterSite struct {
	*hubSite
	reg       executors.Registry
	far       *kubetest.Server
	incidents *incidentsfake.Fake
	signals   *signalsfake.Fake
}

// teller is a sender whose payload is the list of its signals.
type teller struct{}

func (teller) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: []signals.Route{{Family: "test", Auth: signals.Bearer()}}}, nil
}

func (teller) Parse(_ context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
	p := &signals.Parsed{}
	return p, json.Unmarshal(raw.Body, &p.Signals)
}

func newClusterSite(t *testing.T, window string) *clusterSite {
	t.Helper()
	dir, tp := tenantsfake.NewDirectory("default")
	for _, who := range append([]string{"alice"}, voters...) {
		dir.Bind("acme", "fake#"+who, tenants.Approver)
	}
	row := changehub.New()
	s := &clusterSite{far: kubetest.New(t), hubSite: &hubSite{approvalSite: newApprovalSite(t, approvalsuite.Config(approvalsuite.Table()), func(root *kernel.Root) { kerneltest.Mount(root, tp) },
		ahead(row), ahead(credentiallease.Plugin), ahead(remediation.Plugin))}}
	const workload = `{"spec":{"replicas":2,"selector":{"matchLabels":{"app":"x"}},"template":{"metadata":{"labels":{"app":"x"}},"spec":{"containers":[{"name":"app","image":"shop:1"}]}}}}`
	for _, name := range []string{"web", "api", "mail"} {
		s.far.Add("/apis/apps/v1/namespaces/shop/deployments/"+name, workload)
	}
	s.far.Change("/apis/apps/v1/namespaces/shop/deployments/mail", func(o kubetest.Object) {
		o["spec"].(kubetest.Object)["template"].(kubetest.Object)["spec"] = kubetest.Object{"containers": []any{kubetest.Object{"name": "app", "image": "shop:2"}}}
	})
	s.far.Add("/api/v1/namespaces/shop/pods/db-0", `{"metadata":{"ownerReferences":[{"kind":"StatefulSet","name":"db","controller":true}]},"spec":{"nodeName":"node-1"}}`)
	s.far.Add("/api/v1/nodes/node-1", `{"spec":{}}`)

	var sp, ip, gp kernel.Plugin
	store, sp := secretsfake.New()
	store.Modules(s.launcher.TableFn)
	store.Seed("acme", leasekubernetes.ID, "", "issuer", []byte(s.far.Token(kubetest.Issuer)))
	store.Seed("acme", executorkubernetes.ID, "", "reader", []byte(s.far.Token(kubetest.Reader)))
	s.incidents, ip = incidentsfake.New()
	s.signals, gp = signalsfake.New()
	_, dp := dialerfake.New()
	kerneltest.Mount(s.root, sp, ip, gp, dp, kernel.Define(kernel.Plugin{ID: "aiops-test/teller", Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error { return signals.Key.Of(c).Register(c, "teller", teller{}) }}))
	s.hub = s.mount(row, nil, moduleOf(t, row))
	cluster := func(key, secret string) map[string]any {
		return map[string]any{"prod": map[string]any{"address": s.far.URL, "authority": s.far.Authority(), key: secret}}
	}
	for _, p := range []struct {
		plugin kernel.Plugin
		config any
	}{{credentiallease.Plugin, nil}, {remediation.Plugin, nil}, {verifyreadback.Plugin, nil}, {verifyalertcleared.Plugin, nil}, {leasekubernetes.Plugin, map[string]any{"clusters": cluster("issuer", "issuer")}},
		{executorkubernetes.Plugin, map[string]any{"clusters": cluster("credential", "reader"), "window": window}}} {
		if err := s.mount(p.plugin, p.config, moduleOf(t, p.plugin)).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/surface", Inject: []kernel.Dep{kernel.Need(changes.Key), kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.led, s.reg = changes.Key.Of(c), executors.Key.Of(c)
			return nil
		}}))
	return s
}

// proposes does what a surface does for alice with an action that an incident offers: it has the dispatcher
// plan it, proposes that, and ties the change to the incident, whose one alert has the id of the target.
func (s *clusterSite) proposes(action, target, params string) changes.Change {
	s.T.Helper()
	ref, err := entity.Parse(target)
	if err != nil {
		s.T.Fatal(err)
	}
	s.hears(target, signals.Firing)
	in := s.incidents.Apply("acme", signals.Placement{Key: ref, Fingerprint: target, Rule: correlator.Open})
	p, err := s.reg.Plan(s.as("acme"), &executors.PlanRequest{Executor: executorkubernetes.Name, Action: action, Target: ref, Params: json.RawMessage(params)})
	if err != nil {
		s.T.Fatal(err)
	}
	c, err := s.led.Propose(s.as("acme"), identitiesfake.Caller("acme", "alice", true), p)
	if err != nil || c.State != changes.PendingApproval {
		s.T.Fatalf("the proposed change is %+v, %v", c, err)
	}
	s.incidents.Tie("acme", in.ID, c.ID, incidents.Alert{Row: "teller", SourceID: target})
	return c
}

func (s *clusterSite) hears(alert string, state signals.State) {
	s.T.Helper()
	x := signals.Signal{Kind: signals.Alert, State: state, SourceID: alert, IdempotencyKey: alert, StartsAt: time.Now().Add(-time.Hour)}
	if state == signals.Resolved {
		x.EndsAt = time.Now()
	}
	raw, err := json.Marshal([]signals.Signal{x})
	if err == nil {
		_, err = s.signals.Deliver(s.as("acme"), "teller", raw)
	}
	if err != nil {
		s.T.Fatal(err)
	}
}

func (s *clusterSite) get(id string) changes.Change {
	s.T.Helper()
	c, err := s.led.Get(s.as("acme"), id)
	if err != nil {
		s.T.Fatal(err)
	}
	return c
}

func (s *clusterSite) spec(path string) kubetest.Object {
	spec, _ := s.far.Get(path)["spec"].(kubetest.Object)
	return spec
}

// TestTheFiveActionsOnDSN is the way of each action of the catalogue: alice proposes what the dispatcher
// planned, somebody else approves, and from there on nobody does anything. One write reaches the cluster for
// each, with a token of the account of the action that ends with the call. Once the alert is over the
// change is cleared.
func TestTheFiveActionsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newClusterSite(t, "1m")
	all := map[string]changes.Change{}
	for _, a := range [][3]string{{"rollout-restart", "workload:prod/shop/Deployment/web", ``}, {"scale", "workload:prod/shop/Deployment/api", `{"replicas":5}`}, {"rollback-replicaset", "workload:prod/shop/Deployment/mail", ``},
		{"delete-pod", "workload:prod/shop/StatefulSet/db", `{"pod":"db-0"}`}, {"cordon-node", "host:k8s/prod/node-1", ``}} {
		all[a[0]] = s.proposes(a[0], a[1], a[2])
	}
	if _, writes := s.far.Traffic(); writes != 0 || len(s.far.Secrets()) != 0 {
		t.Errorf("five proposals made %d writes and the leases %v", writes, s.far.Secrets())
	}
	pod := s.far.Get("/api/v1/namespaces/shop/pods/db-0")
	for _, c := range all {
		s.votes(approval.VoteApprove)(t, "acme", c.ID)
	}
	for _, c := range all {
		s.awaits(c.ID, changes.PendingApproval, changes.Approved, changes.Applying, changes.Applied)
		s.hears(c.Plan.Target.String(), signals.Resolved)
	}
	for action, c := range all {
		s.awaits(c.ID, steps...)
		if got := s.get(c.ID); got.State != changes.Completed || got.Verdict != changes.VerdictCleared || got.Receipt == nil {
			t.Errorf("%s ends as %+v", action, got)
		}
	}
	template, _ := s.spec("/apis/apps/v1/namespaces/shop/deployments/web")["template"].(kubetest.Object)
	if !strings.Contains(fmt.Sprint(template), "aiops/restarted-from") {
		t.Errorf("the template of the restarted workload is %v", template)
	}
	if n := s.spec("/apis/apps/v1/namespaces/shop/deployments/api")["replicas"]; n != 5.0 {
		t.Errorf("the scaled workload has %v replicas", n)
	}
	if spec := fmt.Sprint(s.spec("/apis/apps/v1/namespaces/shop/deployments/mail")); !strings.Contains(spec, "shop:1") {
		t.Errorf("the workload that was rolled back is %s", spec)
	}
	if again := s.far.Get("/api/v1/namespaces/shop/pods/db-0"); again == nil || fmt.Sprint(again["metadata"]) == fmt.Sprint(pod["metadata"]) {
		t.Errorf("the pod is %v", again)
	}
	if s.spec("/api/v1/nodes/node-1")["unschedulable"] != true {
		t.Error("the node is not cordoned")
	}
	writes := map[string]int{}
	for _, r := range s.far.Requests() {
		if r.Method != http.MethodGet && r.Account != kubetest.Issuer {
			writes[r.Account]++
		}
	}
	if want := map[string]int{"lease-restart": 1, "lease-scale": 1, "lease-rollback": 1, "lease-delete-pod": 1, "lease-cordon": 1}; !maps.Equal(writes, want) {
		t.Errorf("five approvals made the writes %v, want %v", writes, want)
	}
	leaves(t, s)
}

// leaves fails the test where a lease outlived its call, or a credential of the cluster is in a table.
func leaves(t *testing.T, s *clusterSite) {
	t.Helper()
	if n := s.count("credential_lease.lease WHERE NOT ended"); n != 0 || len(s.far.Secrets()) != 0 {
		t.Errorf("%d leases outlive their calls, with the Secrets %v", n, s.far.Secrets())
	}
	for _, token := range s.far.Tokens() {
		if strings.HasPrefix(token, "token-of-lease-") && s.far.Holds(token) {
			t.Error("the cluster still takes the token of a lease")
		}
	}
	for _, table := range []string{"change_hub.change_record", "change_hub.change_receipt", "audit_chain.audit_event", "events_outbox.outbox", "jobs_queue.river_job", "credential_lease.lease"} {
		if n := s.count(table + " t WHERE position('token-of-' in t::text) > 0"); n != 0 {
			t.Errorf("%s holds a credential", table)
		}
	}
}

// TestTheVerdictsOnAClusterOnDSN: the alert still fires when the window ends. Where the pods followed, the
// condition remains and the change completes. Where they did not, the write did not take: the ledger asks
// for the rollback, a person approves it, and the workload has the replicas of before.
func TestTheVerdictsOnAClusterOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newClusterSite(t, "3s")
	const api = "/apis/apps/v1/namespaces/shop/deployments/api"
	c := s.proposes("rollout-restart", "workload:prod/shop/Deployment/web", ``)
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, steps...)
	if got := s.get(c.ID); got.State != changes.Completed || got.Verdict != changes.VerdictStillPresent {
		t.Errorf("a restart that did not help ends as %+v", got)
	}

	s.far.Pause(true)
	c = s.proposes("scale", "workload:prod/shop/Deployment/api", `{"replicas":9}`)
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, steps...)
	if got := s.get(c.ID); got.Verdict != changes.VerdictFailed || !slices.Contains([]changes.State{changes.Failed, changes.RollingBack}, got.State) {
		t.Fatalf("a scale whose pods never came ends as %+v", got)
	}
	s.awaitsNone(t, "change_hub.change_record WHERE state = 'planned'")
	backs, err := s.led.List(s.as("acme"), changes.Filter{RollbackOf: c.ID})
	if err != nil || len(backs) != 1 || s.spec(api)["replicas"] != 9.0 {
		t.Fatalf("the rollbacks are %+v, %v, and before one is approved the workload has %v replicas", backs, err, s.spec(api)["replicas"])
	}
	s.far.Pause(false)
	s.votes(approval.VoteApprove)(t, "acme", backs[0].ID)
	s.awaits(backs[0].ID, steps...)
	if got := s.get(backs[0].ID); got.Receipt == nil || s.spec(api)["replicas"] != 2.0 {
		t.Errorf("the rollback ends as %+v, and the workload has %v replicas", got, s.spec(api)["replicas"])
	}
	leaves(t, s)

	// Between the approval and the dispatch the workload is another one: nothing is written.
	c = s.proposes("scale", "workload:prod/shop/Deployment/api", `{"replicas":4}`)
	s.far.Remove(api)
	s.far.Add(api, `{"spec":{"replicas":2,"template":{}}}`)
	_, before := s.far.Traffic()
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.until("the change goes back", func() bool { return s.column(c.ID, "reason") != "" })
	if got, _ := s.led.Get(s.as("acme"), c.ID); got.State != changes.PendingApproval || got.Receipt != nil {
		t.Errorf("a change of a workload that was replaced is %+v", got)
	}
	if _, writes := s.far.Traffic(); writes != before {
		t.Error("it was written")
	}
}
