// SPDX-License-Identifier: Apache-2.0

package leasekubernetes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	leasekubernetes "github.com/mutex-solutions/aiops-platform/plugins/lease-kubernetes"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/conformance"
	credentialsfake "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
)

type object = map[string]any

const (
	web   = "/apis/apps/v1/namespaces/shop/deployments/web"
	db    = "/apis/apps/v1/namespaces/shop/statefulsets/db"
	logs  = "/apis/apps/v1/namespaces/shop/daemonsets/logs"
	pod   = "/api/v1/namespaces/shop/pods/web-1"
	node  = "/api/v1/nodes/node-1"
	other = "/apis/apps/v1/namespaces/shop/deployments/mail"
)

// site is the row over a cluster, with the fakes of what it needs and a ledger that holds its plans.
type site struct {
	testing.TB
	root    *kernel.Root
	row     *kernel.Fiber
	far     *kubetest.Server
	ledger  *changesfake.Fake
	led     changes.Changes
	secrets *secretsfake.Fake
	leases  *credentialsfake.Fake
	clock   *clockfake.Clock
}

// issuer is the name of the secret of the lease issuer.
const issuer = "lease-issuer"

// mount mounts the row with the cluster prod, and with the fake of credentials where the suite does not
// bring its own.
func mount(t testing.TB, dispatcher bool, cfg map[string]any) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), far: kubetest.New(t)}
	const workload = `{"spec":{"replicas":2,"selector":{"matchLabels":{"app":"x"}},"template":{"metadata":{"labels":{"app":"x"}},"spec":{"containers":[{"name":"app","image":"shop:1"}]}}}}`
	for _, path := range []string{web, db, logs, other} {
		s.far.Add(path, workload)
	}
	s.far.Add(pod, `{"spec":{"nodeName":"node-1"}}`)
	s.far.Add(node, `{"spec":{}}`)
	var lp, sp, cp, mp kernel.Plugin
	s.ledger, lp = changesfake.New()
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: leasekubernetes.ID}, true
	})
	s.clock, cp = clockfake.NewAt(time.Now())
	_, dp := dialerfake.New()
	kerneltest.Mount(s.root, lp, sp, cp, dp, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(changes.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.led = changes.Key.Of(c); return nil }}))
	for _, tenant := range []string{"acme", "globex"} {
		s.secrets.Seed(tenant, leasekubernetes.ID, "", issuer, []byte(s.far.Token(kubetest.Issuer)+"\n"))
	}
	if dispatcher {
		s.leases, mp = credentialsfake.New()
		kerneltest.Mount(s.root, mp)
	}
	if cfg == nil {
		cfg = map[string]any{"clusters": map[string]any{"prod": s.cluster()}}
	}
	s.row = s.root.Plugin(leasekubernetes.Plugin, cfg)
	return s
}

func (s *site) cluster() map[string]any {
	return map[string]any{"address": s.far.URL, "authority": s.far.Authority(), "issuer": issuer}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func meta(o object, key string) string { return fmt.Sprint(o["metadata"].(object)[key]) }

// plan is one of action on the object at path, which target names.
func (s *site) plan(action, target, path, params, more string) changes.Plan {
	s.Helper()
	o := s.far.Get(path)
	return changes.Plan{Executor: "kubernetes", Action: action, Target: ref(s, target), Params: json.RawMessage(params), Tier: 1, Rollback: "x",
		Resolved: json.RawMessage(`{"uid":"` + meta(o, "uid") + `"` + more + `}`),
		PreState: json.RawMessage(`{"resourceVersion":"` + meta(o, "resourceVersion") + `","replicas":2,"unschedulable":false,"from":{"template":"` + digest(s, o) + `"}}`)}
}

// claims has the ledger of the tenant hold a change of p, and returns what the token of its call says.
func (s *site) claims(tenant string, p changes.Plan) changes.Claims {
	s.Helper()
	c, err := s.led.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil {
		s.Fatal(err)
	}
	return changes.Claims{ChangeID: c.ID, Digest: p.Digest(), Action: p.Action, Target: p.Target, Expires: time.Now().Add(15 * time.Minute)}
}

// sends sends a request through the client of l, and returns the code and the text of the answer.
func sends(ctx context.Context, l credentials.Lease, method, url, media string, body any) (int, string, error) {
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, "", err
		}
		in = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, in)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", media)
	res, err := l.Client().RoundTrip(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	return res.StatusCode, string(text), err
}

const mergePatch, jsonPatch = "application/merge-patch+json", "application/json-patch+json"

func TestConformance(t *testing.T) { conformance.Run(t, MountCredentials) }

// MountCredentials is the mount that step 5 of plugin check looks up by its name: the row over a cluster,
// with a change that scales one workload.
func MountCredentials(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := mount(t, false, nil)
	p := s.plan("scale", "workload:prod/shop/Deployment/web", web, `{"replicas":3}`, "")
	version := meta(s.far.Get(web), "resourceVersion")
	c := s.claims("acme", p)
	s.claims("globex", p) // a change of the same name
	mail := c
	mail.Target = ref(t, "workload:prod/shop/Deployment/mail")
	return conformance.Contribution(s.row, conformance.Far{Claims: c, Other: mail, Use: func(ctx context.Context, l credentials.Lease, c changes.Claims) error {
		path := "/apis/apps/v1/namespaces/shop/deployments/" + c.Target.Parts()[3]
		n := 3
		if c.Rollback {
			n = 2
		}
		code, text, err := sends(ctx, l, http.MethodPatch, s.far.URL+path+"/scale", mergePatch,
			object{"metadata": object{"uid": meta(s.far.Get(path), "uid"), "resourceVersion": version}, "spec": object{"replicas": n}})
		if err != nil {
			return err
		}
		if code != http.StatusOK && code != http.StatusConflict { // which a second write of one version gets
			return fmt.Errorf("%d: %s", code, text)
		}
		return nil
	}}), s.root
}
