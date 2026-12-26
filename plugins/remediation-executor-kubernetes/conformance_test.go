// SPDX-License-Identifier: Apache-2.0

package remediationexecutorkubernetes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	remediationexecutorkubernetes "github.com/mutex-solutions/aiops-platform/plugins/remediation-executor-kubernetes"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/conformance"
	executorsfake "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
)

type object = map[string]any

// shop is the way to an object of the namespace shop.
func shop(resource, name string) string {
	return "/apis/apps/v1/namespaces/shop/" + resource + "/" + name
}

func podAt(name string) string { return "/api/v1/namespaces/shop/pods/" + name }

func workload(app, image string, replicas int) string {
	return fmt.Sprintf(`{"spec":{"replicas":%d,"selector":{"matchLabels":{"app":%q}},"template":{"metadata":{"labels":{"app":%q}},"spec":{"containers":[{"name":"app","image":%q}]}}}}`, replicas, app, app, image)
}

// site is the row over a cluster, with the fakes of what it needs.
type site struct {
	testing.TB
	root    *kernel.Root
	row     *kernel.Fiber
	far     *kubetest.Server
	secrets *secretsfake.Fake
	reg     *executorsfake.Fake
}

// secret is the name of the read credential of each tenant.
const secret = "cluster-read"

// mount mounts the row with the cluster prod and an application on it, with the fake of executors where the
// suite does not bring its own, and with a mechanism for workloads and nodes unless bare.
func mount(t testing.TB, dispatcher, bare bool, cfg map[string]any) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), far: kubetest.New(t)}
	for _, w := range []struct {
		resource, name string
		replicas       int
	}{{"deployments", "web", 2}, {"statefulsets", "db", 3}, {"daemonsets", "logs", 0}, {"deployments", "api", 2}, {"statefulsets", "queue", 1}, {"deployments", "mail", 2}, {"deployments", "cart", 1}} {
		s.far.Add(shop(w.resource, w.name), workload(w.name, w.name+":1", w.replicas))
	}
	s.runsImage("mail", "mail:2")
	s.podOf("cart", "cart-1")
	s.far.Add("/api/v1/nodes/node-1", `{"spec":{}}`)
	var sp, ep kernel.Plugin
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: remediationexecutorkubernetes.ID}, true
	})
	_, dp := dialerfake.New()
	_, cp := credentialsfake.New()
	kerneltest.Mount(s.root, sp, dp, cp)
	if !bare {
		_, mp := credentialsfake.NewMechanism()
		kerneltest.Mount(s.root, mp)
	}
	s.secrets.Seed("acme", remediationexecutorkubernetes.ID, "", secret, []byte(s.far.Token(kubetest.Reader)+"\n"))
	if dispatcher {
		s.reg, ep = executorsfake.New()
		kerneltest.Mount(s.root, ep)
	}
	if cfg == nil {
		cfg = map[string]any{"clusters": map[string]any{"prod": s.cluster()}}
	}
	s.row = s.root.Plugin(remediationexecutorkubernetes.Plugin, cfg)
	return s
}

func (s *site) cluster() map[string]any {
	return map[string]any{"address": s.far.URL, "authority": s.far.Authority(), "credential": secret}
}

// runsImage deploys an image of the Deployment, as somebody does who releases it.
func (s *site) runsImage(name, image string) {
	s.far.Change(shop("deployments", name), func(o object) {
		o["spec"].(object)["template"].(object)["spec"] = object{"containers": []any{object{"name": "app", "image": image}}}
	})
}

func (s *site) image(name string) any {
	t := s.far.Get(shop("deployments", name))["spec"].(object)["template"].(object)
	return t["spec"].(object)["containers"].([]any)[0].(object)["image"]
}

// set is the ReplicaSet that the Deployment runs.
func (s *site) set(name string) string {
	s.Helper()
	d := s.far.Get(shop("deployments", name))
	for _, r := range s.sets(name) {
		if annotations(r)["deployment.kubernetes.io/revision"] == annotations(d)["deployment.kubernetes.io/revision"] {
			return meta(r)["name"].(string)
		}
	}
	s.Fatalf("the Deployment %s runs no ReplicaSet", name)
	return ""
}

func (s *site) sets(name string) (out []object) {
	return s.far.Under(shop("deployments", name), "replicasets")
}

func meta(o object) object        { m, _ := o["metadata"].(object); return m }
func annotations(o object) object { a, _ := meta(o)["annotations"].(object); return a }

// podOf adds a pod of the Deployment on node-1.
func (s *site) podOf(name, pod string) {
	set := s.set(name)
	hash := set[len(name)+1:]
	s.far.Add(podAt(pod), fmt.Sprintf(`{"metadata":{"labels":{"pod-template-hash":%q},"ownerReferences":[{"kind":"ReplicaSet","name":%q,"controller":true}]},"spec":{"nodeName":"node-1"}}`, hash, set))
}

// bearer is the client of a lease as lease-kubernetes gives it, less its bounds.
type bearer struct {
	token string
	far   http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.far.RoundTrip(r)
}

// lease is one of the account of the action.
func (s *site) lease(c changes.Claims) credentials.Lease {
	account := map[string]string{"rollout-restart": "lease-restart", "scale": "lease-scale", "rollback-replicaset": "lease-rollback", "delete-pod": "lease-delete-pod", "cordon-node": "lease-cordon"}[c.Action]
	return credentials.Through(bearer{s.far.Token(account), s.far.Client().Transport}, time.Now().Add(time.Minute))
}

func request(t testing.TB, action, target, params string) executors.PlanRequest {
	t.Helper()
	r, err := entity.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	return executors.PlanRequest{Executor: remediationexecutorkubernetes.Name, Action: action, Target: r, Params: json.RawMessage(params)}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func TestConformance(t *testing.T) { conformance.Run(t, MountExecutors) }

// MountExecutors is the mount that step 5 of plugin check looks up by its name: the row over a cluster.
func MountExecutors(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := mount(t, false, false, nil)
	const of = "workload:prod/shop/"
	return conformance.Contribution(s.row, conformance.World{
		Requests: []executors.PlanRequest{
			request(t, "rollout-restart", of+"Deployment/web", `{}`), request(t, "rollout-restart", of+"StatefulSet/db", ``), request(t, "rollout-restart", of+"DaemonSet/logs", `{}`),
			request(t, "scale", of+"Deployment/api", `{"replicas":5}`), request(t, "scale", of+"StatefulSet/queue", `{"replicas":3}`),
			request(t, "rollback-replicaset", of+"Deployment/mail", `{}`), request(t, "delete-pod", of+"Deployment/cart", `{"pod":"cart-1"}`), request(t, "cordon-node", "host:k8s/prod/node-1", `{}`)},
		Unfit: []executors.PlanRequest{
			request(t, "rollout-restart", of+"Deployment/web", `{"image":"x"}`), request(t, "rollout-restart", of+"Deployment/web", `[]`),
			request(t, "scale", of+"Deployment/api", `{}`), request(t, "scale", of+"Deployment/api", `{"replicas":"3"}`), request(t, "scale", of+"Deployment/api", `{"replicas":2.5}`),
			request(t, "scale", of+"Deployment/api", `{"replicas":0}`), request(t, "scale", of+"Deployment/api", `{"replicas":101}`), request(t, "scale", of+"Deployment/api", `{"replicas":3,"pod":"x"}`),
			request(t, "rollback-replicaset", of+"Deployment/mail", `{"revision":1}`), request(t, "delete-pod", of+"Deployment/cart", `{}`), request(t, "delete-pod", of+"Deployment/cart", `{"pod":"../secrets/x"}`),
			request(t, "delete-pod", of+"Deployment/cart", `{"pod":""}`), request(t, "cordon-node", "host:k8s/prod/node-1", `{"drain":true}`)},
		Traffic: s.far.Traffic, Break: s.far.Break, Blind: s.far.Blind, Stall: s.far.Stall, Lease: s.lease,
	}), s.root
}

func lend(l credentials.Lease) func(context.Context) (credentials.Lease, error) {
	return func(context.Context) (credentials.Lease, error) { return l, nil }
}

// lend gives the lease of a call for p.
func (s *site) lend(p changes.Plan) func(context.Context) (credentials.Lease, error) {
	return lend(s.lease(changes.Claims{Action: p.Action}))
}
