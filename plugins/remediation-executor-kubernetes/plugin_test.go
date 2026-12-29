// SPDX-License-Identifier: Apache-2.0

package remediationexecutorkubernetes_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	remediationexecutorkubernetes "github.com/mutex-solutions/aiops-platform/plugins/remediation-executor-kubernetes"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
)

func (s *site) executor() executors.Executor {
	s.Helper()
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	x, ok := s.reg.Contribution(remediationexecutorkubernetes.Name)
	if !ok {
		s.Fatal("the row registers no executor")
	}
	return x
}

// plans returns the plan that the dispatcher makes of what the executor finds.
func (s *site) plans(req executors.PlanRequest) (changes.Plan, error) {
	s.Helper()
	x := s.executor()
	found, err := x.Plan(s.as("acme"), &req)
	if err != nil {
		return changes.Plan{}, err
	}
	spec, err := x.Describe(s.as("acme"))
	if err != nil {
		s.Fatal(err)
	}
	a, err := spec.Action(req.Action)
	if err != nil {
		s.Fatal(err)
	}
	p, err := a.Plan(&req, found)
	if err != nil {
		s.Fatal(err)
	}
	return p, nil
}

func (s *site) planned(action, target, params string) changes.Plan {
	s.Helper()
	p, err := s.plans(request(s, action, target, params))
	if err != nil {
		s.Fatal(err)
	}
	return p
}

// call is a call for p, whose lease is one of the account of the action.
func (s *site) call(p changes.Plan) *executors.ApplyRequest {
	return &executors.ApplyRequest{Token: "token", ChangeID: "change-1", Plan: p, Lease: s.lend(p)}
}

func (s *site) undo(p changes.Plan) *executors.RollbackRequest {
	p.RollbackOf = "change-1"
	return &executors.RollbackRequest{Token: "token-2", ChangeID: "change-2", Plan: p, Lease: s.lend(p)}
}

func (s *site) state(p changes.Plan) executors.ReadState {
	s.Helper()
	r, err := s.executor().Verify(s.as("acme"), &executors.ReadbackRequest{Plan: p})
	if err != nil {
		s.Fatal(err)
	}
	return r.State
}

const (
	web  = "workload:prod/shop/Deployment/web"
	mail = "workload:prod/shop/Deployment/mail"
	cart = "workload:prod/shop/Deployment/cart"
	node = "host:k8s/prod/node-1"
)

// The catalogue is the five actions of 05-c3-pillars.md section 6.2, with their tiers and rollbacks.
func TestTheCatalogue(t *testing.T) {
	spec, err := mount(t, true, false, nil).executor().Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range spec.Actions {
		got = append(got, fmt.Sprintf("%s L%d %v %v", a.Name, a.Tier, a.Targets, a.Rollback == changes.Noop))
		if a.Window < 5*time.Minute {
			t.Errorf("the checks after %s have %s, and a sender may take minutes to say that an alert is over", a.Name, a.Window)
		}
	}
	if want := []string{"rollout-restart L1 [workload] true", "scale L1 [workload] false", "rollback-replicaset L2 [workload] false", "delete-pod L1 [workload] true", "cordon-node L2 [host:k8s] false"}; !slices.Equal(got, want) {
		t.Errorf("the catalogue is %q, want %q", got, want)
	}
}

// What cannot be done is refused before anybody is asked to approve it, and nothing is written.
func TestWhatAPlanRefuses(t *testing.T) {
	deployment := func(name string) string { return shop("deployments", name) }
	owned := func(kind, name string) string {
		return fmt.Sprintf(`{"metadata":{"ownerReferences":[{"kind":%q,"name":%q,"controller":true}]}}`, kind, name)
	}
	for name, c := range map[string]struct {
		action, target, params string
		before                 func(s *site)
		want                   error
		says                   string
	}{
		"a workload that is not there": {"rollout-restart", "workload:prod/shop/Deployment/none", ``, nil, executors.ErrTarget, "is not there"},
		"a cluster with no entry":      {"rollout-restart", "workload:test/shop/Deployment/web", ``, nil, executors.ErrTarget, `"test"`},
		"a node with a path":           {"cordon-node", "host:k8s/prod/..%2Fpods", ``, nil, executors.ErrTarget, "names no object"},
		"a kind with no rollout":       {"rollout-restart", "workload:prod/shop/CronJob/web", ``, nil, executors.ErrTarget, "kind"},
		"a DaemonSet to scale":         {"scale", "workload:prod/shop/DaemonSet/logs", `{"replicas":2}`, nil, executors.ErrTarget, "kind"},
		"a StatefulSet to roll back":   {"rollback-replicaset", "workload:prod/shop/StatefulSet/db", ``, nil, executors.ErrTarget, "kind"},
		"a rollout that is paused": {"rollout-restart", web, ``, func(s *site) {
			s.far.Change(deployment("web"), func(o object) { o["spec"].(object)["paused"] = true })
		}, executors.ErrTarget, "paused"},
		"a restart that stops every pod first": {"rollout-restart", web, ``, func(s *site) {
			s.far.Change(deployment("web"), func(o object) { o["spec"].(object)["strategy"] = object{"type": "Recreate"} })
		}, executors.ErrTarget, "Recreate"},
		"a rollback that is paused": {"rollback-replicaset", mail, ``, func(s *site) {
			s.far.Change(deployment("mail"), func(o object) { o["spec"].(object)["paused"] = true })
		}, executors.ErrTarget, "paused"},
		"a workload that replaces no pod": {"rollout-restart", "workload:prod/shop/DaemonSet/logs", ``, func(s *site) {
			s.far.Change(shop("daemonsets", "logs"), func(o object) { o["spec"].(object)["updateStrategy"] = object{"type": "OnDelete"} })
		}, executors.ErrTarget, "deleted"},
		"a workload that an autoscaler owns": {"scale", web, `{"replicas":4}`, func(s *site) {
			s.far.Add("/apis/autoscaling/v2/namespaces/shop/horizontalpodautoscalers/web-hpa", `{"spec":{"scaleTargetRef":{"kind":"Deployment","name":"web"}}}`)
		}, executors.ErrTarget, "web-hpa"},
		"the replicas that are there":  {"scale", web, `{"replicas":2}`, nil, executors.ErrParams, "already"},
		"a Deployment of one revision": {"rollback-replicaset", web, ``, nil, executors.ErrTarget, "no revision before"},
		"a change that is not taken up": {"rollback-replicaset", mail, ``, func(s *site) {
			s.far.Pause(true)
			s.runsImage("mail", "mail:3")
		}, executors.ErrTarget, "not taken up"},
		"a return to a retained template before the controller sees it": {"rollback-replicaset", mail, ``, func(s *site) {
			s.runsImage("mail", "mail:3")
			s.far.Pause(true)
			s.runsImage("mail", "mail:1")
		}, executors.ErrTarget, "not taken up"},
		"an unobserved generation with the same template": {"rollback-replicaset", mail, ``, func(s *site) {
			s.far.Pause(true)
			s.far.Change(deployment("mail"), func(o object) { o["spec"].(object)["replicas"] = 3.0 })
		}, executors.ErrTarget, "not taken up"},
		"a matching template of another revision": {"rollback-replicaset", mail, ``, func(s *site) {
			s.far.Change(shop("replicasets", s.set("mail")), func(o object) { annotations(o)["deployment.kubernetes.io/revision"] = "3" })
		}, executors.ErrTarget, "not taken up"},
		"a pod that is not there":   {"delete-pod", cart, `{"pod":"cart-9"}`, nil, executors.ErrParams, "no pod"},
		"a pod of another workload": {"delete-pod", web, `{"pod":"cart-1"}`, nil, executors.ErrParams, "not one of the workload"},
		"a pod that nobody owns": {"delete-pod", web, `{"pod":"bare"}`, func(s *site) { s.far.Add(podAt("bare"), `{}`) }, executors.ErrParams,
			"nothing would bring it back"},
		"a pod of another kind of the name": {"delete-pod", web, `{"pod":"web-0"}`, func(s *site) { s.far.Add(podAt("web-0"), owned("StatefulSet", "web")) }, executors.ErrParams, "not one of the workload"},
		"a pod that is leaving": {"delete-pod", cart, `{"pod":"cart-1"}`, func(s *site) {
			s.far.Change(podAt("cart-1"), func(o object) { meta(o)["deletionTimestamp"] = "2026-12-24T07:00:00Z" })
		}, executors.ErrParams, "already"},
		"a node that is cordoned": {"cordon-node", node, ``, func(s *site) {
			s.far.Change("/api/v1/nodes/node-1", func(o object) { o["spec"] = object{"unschedulable": true} })
		}, executors.ErrTarget, "already"},
	} {
		s := mount(t, true, false, nil)
		if c.before != nil {
			c.before(s)
		}
		p, err := s.plans(request(t, c.action, c.target, c.params))
		if !errors.Is(err, c.want) || !strings.Contains(fmt.Sprint(err), c.says) {
			t.Errorf("%s: %+v, %v; want %v that says %q", name, p, err, c.want, c.says)
		}
		if _, writes := s.far.Traffic(); writes != 0 {
			t.Errorf("%s: the plan writes", name)
		}
	}
}

// Whoever offers the actions has each planned with no parameters: one that needs a value says so only where the
// target can be written to.
func TestThePlanRefusesTheTargetFirst(t *testing.T) {
	for what, c := range map[string]struct {
		target string
		leases bool // whether something makes a write credential
		want   error
	}{"a cluster with no entry": {"workload:test/shop/Deployment/web", true, executors.ErrTarget}, "no mechanism of leases": {web, false, executors.ErrTarget}, "a target that is fine": {web, true, executors.ErrParams}} {
		s := mount(t, true, !c.leases, nil)
		for _, action := range []string{"scale", "delete-pod"} {
			if _, err := s.plans(request(t, action, c.target, ``)); !errors.Is(err, c.want) {
				t.Errorf("%s with no parameters, %s: %v, want %v", action, what, err, c.want)
			}
		}
	}
}

// With no mechanism for the kind of the target, or no credential of the tenant, no action is offered.
func TestNoActionIsOfferedThatCannotBeDone(t *testing.T) {
	req := request(t, "rollout-restart", web, ``)
	s := mount(t, true, true, nil)
	if _, err := s.plans(req); !errors.Is(err, executors.ErrTarget) || !strings.Contains(err.Error(), "write credential") {
		t.Errorf("with no mechanism of leases: %v", err)
	}
	s = mount(t, true, false, nil)
	if _, err := s.executor().Plan(s.as("globex"), &req); !errors.Is(err, executors.ErrTarget) {
		t.Errorf("for a tenant with no credential: %v", err)
	}
	if all, _ := s.far.Traffic(); all != 0 {
		t.Errorf("a tenant with no credential reaches the cluster with %d requests", all)
	}
	s = mount(t, true, false, map[string]any{})
	if _, err := s.plans(req); !errors.Is(err, executors.ErrTarget) {
		t.Errorf("a row with no cluster: %v", err)
	}
}

// A plan holds the UID of the object and what is written, which the approval binds to, and the state
// before, which it does not. So an object that took the place of another needs a new approval, and one
// that only moved on does not (ADR-019 decision 8).
func TestWhatAPlanHolds(t *testing.T) {
	s := mount(t, true, false, nil)
	d := s.far.Get(shop("deployments", "web"))
	is := func(p changes.Plan, resolved, before string) {
		t.Helper()
		if string(p.Resolved) != resolved || string(p.PreState) != before {
			t.Errorf("the plan of %s holds %s and %s, want %s and %s", p.Action, p.Resolved, p.PreState, resolved, before)
		}
	}
	first := s.planned("rollout-restart", web, ``)
	is(first, fmt.Sprintf(`{"uid":%q}`, meta(d)["uid"]), fmt.Sprintf(`{"resourceVersion":%q,"generation":%v}`, meta(d)["resourceVersion"], meta(d)["generation"]))
	s.far.Change(shop("deployments", "web"), func(o object) {
		meta(o)["labels"] = object{"kustomize.toolkit.fluxcd.io/name": "shop"}
	})
	d = s.far.Get(shop("deployments", "web"))
	if again := s.planned("rollout-restart", web, ``); again.Digest() != first.Digest() || string(again.PreState) == string(first.PreState) {
		t.Errorf("after another change of the object the plan is %s, %s", again.Resolved, again.PreState)
	}
	is(s.planned("scale", web, `{"replicas":4}`), fmt.Sprintf(`{"uid":%q,"managedBy":"kustomize.toolkit.fluxcd.io/name=shop"}`, meta(d)["uid"]), fmt.Sprintf(`{"resourceVersion":%q,"replicas":2}`, meta(d)["resourceVersion"]))
	// Whoever may annotate the object writes what he likes there, and that keeps no write from being offered.
	s.far.Change(shop("deployments", "web"), func(o object) {
		meta(o)["labels"] = object{}
		meta(o)["annotations"] = object{"argocd.argoproj.io/tracking-id": "shop\x00\uFFFD"}
	})
	if p := s.planned("scale", web, `{"replicas":4}`); p.Check() != nil || !strings.Contains(string(p.Resolved), `"managedBy":"argocd.argoproj.io/tracking-id=shop??"`) {
		t.Errorf("with an odd annotation the plan holds %s: %v", p.Resolved, p.Check())
	}
	s.far.Remove(shop("deployments", "web"))
	s.far.Add(shop("deployments", "web"), workload("web", "web:1", 2))
	if again := s.planned("rollout-restart", web, ``); again.Digest() == first.Digest() {
		t.Error("another object of the name has the digest of the first")
	}

	var resolved struct {
		To struct{ ReplicaSet, Template string }
	}
	var before struct{ From struct{ ReplicaSet string } }
	p := s.planned("rollback-replicaset", mail, ``)
	if err := errors.Join(json.Unmarshal(p.Resolved, &resolved), json.Unmarshal(p.PreState, &before)); err != nil {
		t.Fatal(err)
	}
	if now := s.set("mail"); before.From.ReplicaSet != now || resolved.To.ReplicaSet == now || resolved.To.ReplicaSet == "" || len(resolved.To.Template) != 64 {
		t.Errorf("the plan of a rollback goes from %+v to %+v, and the Deployment runs %s", before, resolved, now)
	}
	s.runsImage("mail", "mail:3")
	if again := s.planned("rollback-replicaset", mail, ``); again.Digest() == p.Digest() {
		t.Error("after another release the rollback that was approved still holds")
	}
}

// The plan of a scale and of a rollback warns that a GitOps controller owns the workload, with the application that
// it is of, and a site may have the executor refuse the two, before their parameters are read. What such a
// controller does not undo goes on.
func TestAWorkloadThatAGitOpsControllerOwns(t *testing.T) {
	marks := map[string]object{
		"argocd.argoproj.io/tracking-id=mail-app:apps/Deployment:shop/mail": {"annotations": object{"argocd.argoproj.io/tracking-id": "mail-app:apps/Deployment:shop/mail"}},
		"argocd.argoproj.io/instance=mail-app":                              {"labels": object{"argocd.argoproj.io/instance": "mail-app"}},
		"kustomize.toolkit.fluxcd.io/name=mail-app":                         {"labels": object{"kustomize.toolkit.fluxcd.io/name": "mail-app"}},
		"helm.toolkit.fluxcd.io/name=mail-app":                              {"labels": object{"helm.toolkit.fluxcd.io/name": "mail-app"}},
	}
	for mark, on := range marks {
		s := mount(t, true, false, nil)
		if w := s.planned("scale", mail, `{"replicas":4}`).Warning(); w != "" {
			t.Errorf("with no mark the plan warns %q", w)
		}
		s.far.Change(shop("deployments", "mail"), func(o object) {
			for where, keys := range on {
				for k, v := range keys.(object) {
					if meta(o)[where] == nil {
						meta(o)[where] = object{}
					}
					meta(o)[where].(object)[k] = v
				}
			}
		})
		for action, params := range map[string]string{"scale": `{"replicas":4}`, "rollback-replicaset": ``} {
			if w := s.planned(action, mail, params).Warning(); !strings.Contains(w, mark) || !strings.Contains(w, "undoes this write") {
				t.Errorf("the plan of %s on a workload with %s warns %q", action, mark, w)
			}
		}
		if err := errors.Join(s.row.Dispose(t.Context()), s.root.Settle(t.Context())); err != nil { // the name is free then
			t.Fatal(err)
		}
		s.row = s.root.Plugin(remediationexecutorkubernetes.Plugin, map[string]any{"clusters": map[string]any{"prod": s.cluster()}, "refuseManaged": true})
		for _, req := range [][2]string{{"scale", `{"replicas":4}`}, {"scale", ``}, {"rollback-replicaset", ``}} {
			if _, err := s.plans(request(t, req[0], mail, req[1])); !errors.Is(err, executors.ErrTarget) || !strings.Contains(err.Error(), mark) {
				t.Errorf("a site that refuses it, %s with %q: %v", req[0], req[1], err)
			}
		}
		s.planned("rollout-restart", mail, ``)
		s.planned("scale", web, `{"replicas":4}`)
		if _, err := s.plans(request(t, "scale", "workload:prod/shop/Deployment/none", `{"replicas":4}`)); !errors.Is(err, executors.ErrTarget) || !strings.Contains(err.Error(), "is not there") {
			t.Errorf("a workload that is not there: %v", err)
		}
	}
}

// A cordon says which workloads get no new pod on the node: those whose pod would come back.
func TestTheBlastRadiusOfACordon(t *testing.T) {
	s := mount(t, true, false, nil)
	for i, o := range []string{"StatefulSet db", "DaemonSet logs", "Job backup", "ReplicaSet lone"} {
		kind, name, _ := strings.Cut(o, " ")
		s.far.Add(podAt(fmt.Sprint(name, "-", i)), fmt.Sprintf(`{"metadata":{"ownerReferences":[{"kind":%q,"name":%q,"controller":true}]},"spec":{"nodeName":"node-1"}}`, kind, name))
	}
	s.podOf("cart", "cart-2")
	s.podOf("web", "web-1")
	s.far.Change(podAt("web-1"), func(o object) { o["spec"] = object{"nodeName": "node-2"} })
	var got []string
	for _, r := range s.planned("cordon-node", node, ``).Blast {
		got = append(got, r.String())
	}
	if want := []string{cart, "workload:prod/shop/ReplicaSet/lone", "workload:prod/shop/StatefulSet/db"}; !slices.Equal(got, want) {
		t.Errorf("the cordon touches %q, want %q", got, want)
	}
}

// Each action writes one thing, with the account of its lease. A plan and a read-back read with the
// credential of the row, and what writes is the lease alone.
func TestWhoReadsAndWhoWrites(t *testing.T) {
	s := mount(t, true, false, nil)
	x := s.executor()
	for _, c := range [][3]string{{"rollout-restart", web, ``}, {"scale", web, `{"replicas":4}`}, {"rollback-replicaset", mail, ``}, {"delete-pod", cart, `{"pod":"cart-1"}`}, {"cordon-node", node, ``}} {
		begin := len(s.far.Requests())
		p := s.planned(c[0], c[1], c[2])
		planned := len(s.far.Requests())
		if _, err := x.Apply(s.as("acme"), s.call(p)); err != nil {
			t.Fatalf("%s: %v", c[0], err)
		}
		applied := len(s.far.Requests())
		if got := s.state(p); got != executors.Applied {
			t.Errorf("%s reads %s", c[0], got)
		}
		writes := 0
		for i, r := range s.far.Requests()[begin:] {
			if r.Method != http.MethodGet {
				writes++
			}
			if during := i+begin >= planned && i+begin < applied; r.Method != http.MethodGet && !strings.HasPrefix(r.Account, "lease-") || !during && r.Account != kubetest.Reader {
				t.Errorf("%s: the account %q sends %s %s", c[0], r.Account, r.Method, r.Path)
			}
		}
		if writes != 1 {
			t.Errorf("%s makes %d writes", c[0], writes)
		}
	}
	if s.image("mail") != "mail:1" {
		t.Errorf("after the rollback the Deployment runs %v", s.image("mail"))
	}
	if pods := s.far.Get(podAt("cart-1")); pods != nil {
		t.Error("the pod is there")
	}
}

// An apply writes on the version that the plan saw. Where the object moved on, or another has its name,
// it is refused before it acted, and so is a write that the cluster does not take.
func TestAWriteThatIsNotTakenIsRefused(t *testing.T) {
	path := shop("deployments", "web")
	for name, between := range map[string]func(s *site, call *executors.ApplyRequest){
		"another version": func(s *site, _ *executors.ApplyRequest) {
			s.far.Change(path, func(o object) { meta(o)["labels"] = object{"x": "y"} })
		},
		"another object": func(s *site, _ *executors.ApplyRequest) {
			s.far.Remove(path)
			s.far.Add(path, workload("web", "web:1", 2))
		},
		"no object": func(s *site, _ *executors.ApplyRequest) { s.far.Remove(path) },
		"a lease of another account": func(s *site, call *executors.ApplyRequest) {
			call.Lease = s.lend(changes.Plan{Action: "cordon-node"})
		},
		"a plan of somebody else": func(_ *site, call *executors.ApplyRequest) { call.Plan.Resolved = nil },
	} {
		for _, action := range [][2]string{{"rollout-restart", ``}, {"scale", `{"replicas":4}`}} {
			s := mount(t, true, false, nil)
			p := s.planned(action[0], web, action[1])
			call := s.call(p)
			between(s, call)
			before := fmt.Sprint(s.far.Get(path))
			if r, err := s.executor().Apply(s.as("acme"), call); r != nil || !errors.Is(err, executors.ErrRefused) {
				t.Errorf("%s with %s = %+v, %v; want executors.ErrRefused", action[0], name, r, err)
			}
			if fmt.Sprint(s.far.Get(path)) != before {
				t.Errorf("%s with %s changed the workload", action[0], name)
			}
		}
	}
}

// lateLease holds a read until the time given, and refuses every write that reaches it.
type lateLease struct {
	next   http.RoundTripper
	until  time.Time
	writes int
}

func (l *lateLease) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		l.writes++
		return nil, errors.New("the lease has ended")
	}
	res, err := l.next.RoundTrip(r)
	time.Sleep(time.Until(l.until))
	return res, err
}

// A lease that ends while an object is read writes nothing after it, so the call is refused.
func TestAWriteAfterTheLeaseEndsIsRefused(t *testing.T) {
	for _, undo := range []bool{false, true} {
		s := mount(t, true, false, nil)
		path := shop("deployments", "web")
		p := s.planned("scale", web, `{"replicas":4}`)
		if undo {
			s.far.Change(path, func(o object) { o["spec"].(object)["replicas"] = 3.0 })
		}
		before := fmt.Sprint(s.far.Get(path))
		end := time.Now().Add(time.Second)
		client := &lateLease{next: s.lease(changes.Claims{Action: "scale"}).Client(), until: end}
		lease := lend(credentials.Through(client, end))
		var r *changes.Receipt
		var err error
		if undo {
			req := s.undo(p)
			req.Lease = lease
			r, err = s.executor().Rollback(s.as("acme"), req)
		} else {
			req := s.call(p)
			req.Lease = lease
			r, err = s.executor().Apply(s.as("acme"), req)
		}
		if r != nil || !errors.Is(err, executors.ErrRefused) {
			t.Errorf("undo %v after the lease ended = %+v, %v; want executors.ErrRefused", undo, r, err)
		}
		if client.writes != 0 {
			t.Errorf("undo %v after the lease ended sends %d writes", undo, client.writes)
		}
		if fmt.Sprint(s.far.Get(path)) != before {
			t.Errorf("undo %v after the lease ended changed the workload", undo)
		}
	}
	s := mount(t, true, false, nil)
	p := s.planned("scale", web, `{"replicas":4}`)
	client := &lateLease{next: s.lease(changes.Claims{Action: "scale"}).Client(), until: time.Now()}
	req := s.call(p)
	req.Lease = lend(credentials.Through(client, time.Now().Add(time.Minute)))
	if r, err := s.executor().Apply(s.as("acme"), req); r != nil || err == nil || errors.Is(err, executors.ErrRefused) || client.writes == 0 {
		t.Errorf("a write that the client refuses = %+v, %v after %d writes; want an error that is not ErrRefused", r, err, client.writes)
	}
}

// cutLease has the cluster take a write, and then the row unloads before the answer is back.
type cutLease struct {
	next   http.RoundTripper
	unload func()
}

func (l cutLease) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := l.next.RoundTrip(r)
	if err != nil || r.Method == http.MethodGet {
		return res, err
	}
	_ = res.Body.Close()
	l.unload()
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// A write that the end of the row cuts may be there, so its call is lost, and has not failed.
func TestAWriteThatTheRowCutsIsLost(t *testing.T) {
	s := mount(t, true, false, nil)
	x, req := s.executor(), s.call(s.planned("scale", web, `{"replicas":4}`))
	gone := make(chan error, 1)
	client := cutLease{s.lease(changes.Claims{Action: "scale"}).Client(), func() { go func() { gone <- s.row.Dispose(s.Context()) }() }}
	req.Lease = lend(credentials.Through(client, time.Now().Add(time.Minute)))
	r, err := x.Apply(s.as("acme"), req)
	if o := executors.Outcome(r, err); o.Result != changes.ResultLost {
		t.Errorf("a write that was cut is %+v", o)
	}
	if n := s.far.Get(shop("deployments", "web"))["spec"].(object)["replicas"]; n != 4.0 {
		t.Errorf("the workload has %v replicas", n)
	}
	if err := <-gone; err != nil {
		t.Error(err)
	}
}

// An undo goes back to the state of the plan, on whatever version it finds, and a count of zero is one.
func TestAnUndoGoesBackToTheStateBefore(t *testing.T) {
	s := mount(t, true, false, nil)
	x := s.executor()
	path := shop("deployments", "web")
	s.far.Change(path, func(o object) { o["spec"].(object)["replicas"] = 0.0 })
	p := s.planned("scale", web, `{"replicas":1}`)
	if _, err := x.Apply(s.as("acme"), s.call(p)); err != nil {
		t.Fatal(err)
	}
	if got := s.far.Get(path)["spec"].(object)["replicas"]; got != 1.0 || s.state(p) != executors.Applied {
		t.Fatalf("the workload has %v replicas", got)
	}
	s.far.Change(path, func(o object) { meta(o)["labels"] = object{"x": "y"} })
	if _, err := x.Rollback(s.as("acme"), s.undo(p)); err != nil {
		t.Fatal(err)
	}
	back := p
	back.RollbackOf = "change-1"
	if got := s.far.Get(path)["spec"].(object)["replicas"]; got != 0.0 || s.state(back) != executors.Applied || s.state(p) != executors.NotApplied {
		t.Errorf("after the undo the workload has %v replicas", got)
	}

	// Another object of the name is left alone, though it has the state to go back to.
	s.far.Remove(path)
	s.far.Add(path, workload("web", "web:1", 0))
	if r, err := x.Rollback(s.as("acme"), s.undo(p)); r != nil || !errors.Is(err, executors.ErrRefused) {
		t.Errorf("an undo on another object = %+v, %v; want executors.ErrRefused", r, err)
	}

	now := s.set("mail")
	p = s.planned("rollback-replicaset", mail, ``)
	if _, err := x.Apply(s.as("acme"), s.call(p)); err != nil || s.image("mail") != "mail:1" {
		t.Fatalf("the rollback leaves %v, %v", s.image("mail"), err)
	}
	if _, err := x.Rollback(s.as("acme"), s.undo(p)); err != nil || s.image("mail") != "mail:2" || s.set("mail") != now {
		t.Errorf("the undo of the rollback leaves %v of %s, %v; want mail:2 of %s", s.image("mail"), s.set("mail"), err, now)
	}
	// A ReplicaSet that is gone is not written from memory.
	p = s.planned("rollback-replicaset", mail, ``)
	for _, rs := range s.sets("mail") {
		s.far.Remove(shop("replicasets", meta(rs)["name"].(string)))
	}
	if r, err := x.Apply(s.as("acme"), s.call(p)); r != nil || !errors.Is(err, executors.ErrRefused) || s.image("mail") != "mail:2" {
		t.Errorf("a rollback to a ReplicaSet that is gone = %+v, %v, and the Deployment runs %v", r, err, s.image("mail"))
	}
}

// The write is there once the pods follow. A rollout that is under way when it is asked for is not.
func TestARolloutThatIsUnderWayIsNotThereYet(t *testing.T) {
	for _, c := range [][3]string{{"rollout-restart", web, ``}, {"rollout-restart", "workload:prod/shop/StatefulSet/db", ``}, {"rollout-restart", "workload:prod/shop/DaemonSet/logs", ``},
		{"scale", web, `{"replicas":4}`}, {"scale", web, `{"replicas":1}`}, {"rollback-replicaset", mail, ``}} {
		s := mount(t, true, false, nil)
		p := s.planned(c[0], c[1], c[2])
		s.far.Pause(true)
		if _, err := s.executor().Apply(s.as("acme"), s.call(p)); err != nil {
			t.Fatal(err)
		}
		if got := s.state(p); got != executors.NotApplied {
			t.Errorf("%s of %s whose pods do not follow reads %s", c[0], c[1], got)
		}
	}
	s := mount(t, true, false, nil)
	s.far.Remove(shop("deployments", "web"))
	s.far.Add(shop("deployments", "web"), workload("web", "web:1", 2))
	p := s.planned("rollout-restart", web, ``)
	s.far.Remove(shop("deployments", "web"))
	if got := s.state(p); got != executors.NotApplied {
		t.Errorf("a workload that is gone reads %s", got)
	}
}

// The account of the pod serves the one tenant of a site, and is read for each call, since the kubelet
// renews its token.
func TestTheAccountOfThePodServesTheTenantOfTheSite(t *testing.T) {
	dir := t.TempDir()
	s := mount(t, true, false, map[string]any{"clusters": map[string]any{"prod": map[string]any{"account": dir, "address": "https://127.0.0.1:1"}}})
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("ca.crt", s.far.Authority())
	put("token", "first-secret")
	req := request(t, "rollout-restart", web, ``)
	if _, err := s.plans(req); !errors.Is(err, executors.ErrTarget) {
		t.Errorf("another tenant reads with the account of the pod: %v", err)
	}
	if _, err := s.executor().Plan(s.as("default"), &req); err == nil || errors.Is(err, executors.ErrTarget) || strings.Contains(err.Error(), "secret") {
		t.Errorf("a cluster that is away = %v, want an error that is no refusal and holds no token", err)
	}
	s = mount(t, true, false, map[string]any{"clusters": map[string]any{"prod": map[string]any{"account": dir}}})
	if _, err := s.executor().Plan(s.as("default"), &req); err == nil || !strings.Contains(err.Error(), "kubernetes.default.svc") {
		t.Errorf("with no address the row asks %v, want the cluster of the pod", err)
	}
	put("token", s.far.Token(kubetest.Reader))
	at := mount(t, true, false, map[string]any{"clusters": map[string]any{"prod": map[string]any{"account": dir, "address": s.far.URL}}})
	if _, err := at.executor().Plan(at.as("default"), &req); err != nil {
		t.Errorf("with the account of the directory: %v", err)
	}
}

// A lease that holds a bare credential, or that has ended, is none for a cluster.
func TestALeaseWithNoClientIsRefused(t *testing.T) {
	s := mount(t, true, false, nil)
	call := s.call(s.planned("rollout-restart", web, ``))
	for name, l := range map[string]credentials.Lease{"bare": credentials.Bare([]byte("x"), time.Now().Add(time.Minute)), "ended": credentials.Through(http.NewFileTransport(nil), time.Now().Add(-time.Minute)), "none": {}} {
		call.Lease = lend(l)
		if r, err := s.executor().Apply(s.as("acme"), call); r != nil || !errors.Is(err, executors.ErrRefused) {
			t.Errorf("a lease that is %s: %+v, %v", name, r, err)
		}
	}
	if _, writes := s.far.Traffic(); writes != 0 {
		t.Error("a call with no client writes")
	}
}

func TestConfigIsChecked(t *testing.T) {
	const good = "https://cluster.example.com:6443"
	for name, c := range map[string]struct {
		cluster map[string]any
		ok      bool
	}{
		"a secret":              {map[string]any{"address": good, "credential": "x"}, true},
		"the account of a pod":  {map[string]any{"account": "/var/run/secrets/kubernetes.io/serviceaccount"}, true},
		"no credential":         {map[string]any{"address": good}, false},
		"two credentials":       {map[string]any{"address": good, "credential": "x", "account": "/x"}, false},
		"no address":            {map[string]any{"credential": "x"}, false},
		"plain HTTP":            {map[string]any{"address": "http://cluster.example.com", "credential": "x"}, false},
		"an address with a way": {map[string]any{"address": good + "/x", "credential": "x"}, false},
		"a relative directory":  {map[string]any{"account": "x"}, false},
		"no certificate":        {map[string]any{"address": good, "credential": "x", "authority": "SECRET"}, false},
	} {
		_, err := remediationexecutorkubernetes.Plugin.Decode(map[string]any{"clusters": map[string]any{"prod": c.cluster}})
		if (err == nil) != c.ok || err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, c := range []struct {
		actions []any
		want    int
	}{{nil, 5}, {[]any{"scale", "cordon-node"}, 2}, {[]any{"scale", "scale"}, 0}, {[]any{"exec"}, 0}} {
		cfg := map[string]any{}
		if c.actions != nil {
			cfg["actions"] = c.actions
		}
		if _, err := remediationexecutorkubernetes.Plugin.Decode(cfg); (err == nil) != (c.want > 0) {
			t.Errorf("actions %v: %v", c.actions, err)
		} else if err == nil {
			s := mount(t, true, false, cfg)
			if spec, err := s.executor().Describe(s.as("acme")); err != nil || len(spec.Actions) != c.want {
				t.Errorf("a row with the actions %v offers %+v, %v", c.actions, spec, err)
			}
		}
	}
	for window, good := range map[string]bool{"0s": false, "1s": true, "25h": false} {
		if _, err := remediationexecutorkubernetes.Plugin.Decode(map[string]any{"window": window}); (err == nil) != good {
			t.Errorf("window %s: %v", window, err)
		}
	}
	for n, good := range map[int64]bool{0: false, 1: true, 10_000: true, 10_001: false} {
		if _, err := remediationexecutorkubernetes.Plugin.Decode(map[string]any{"maxReplicas": n}); (err == nil) != good {
			t.Errorf("maxReplicas %d: %v", n, err)
		}
	}
}
