// SPDX-License-Identifier: Apache-2.0

package leasekubernetes_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	leasekubernetes "github.com/mutex-solutions/aiops-platform/plugins/lease-kubernetes"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
)

func digest(t testing.TB, o object) string {
	t.Helper()
	spec, _ := o["spec"].(object)
	raw, err := json.Marshal(spec["template"])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// runs waits for the row and returns its mechanism for kind.
func (s *site) runs(kind changes.TargetKind) credentials.Mechanism {
	s.Helper()
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	m, ok := s.leases.Contribution(kind)
	if !ok {
		s.Fatalf("the row has no mechanism for %s", kind)
	}
	return m
}

// leased returns a lease for the call that c names.
func (s *site) leased(tenant string, c changes.Claims) credentials.Lease {
	s.Helper()
	l, err := s.runs(changes.KindOf(c.Target)).Write(s.as(tenant), c)
	if err != nil {
		s.Fatal(err)
	}
	return l
}

// minted are the tokens that the cluster gave for leases.
func (s *site) minted() (out []string) {
	for _, t := range s.far.Tokens() {
		if strings.HasPrefix(t, "token-of-lease-") {
			out = append(out, t)
		}
	}
	return out
}

type write struct {
	method, path, media string
	body                func() any
}

// Each action of the catalogue has its own account and one write: the one that the plan says, with the
// get of the same object. Every other request ends before it is sent.
func TestALeaseIsForOneWrite(t *testing.T) {
	newer := `{"metadata":{"labels":{"app":"x"}},"spec":{"containers":[{"name":"app","image":"shop:0"}]}}`
	var template any
	if err := json.Unmarshal([]byte(newer), &template); err != nil {
		t.Fatal(err)
	}
	to := digest(t, object{"spec": object{"template": template}})
	const deployment, onNode = "workload:prod/shop/Deployment/web", "host:k8s/prod/node-1"
	for _, c := range []struct {
		action, target, path, params, more string
		account                            string
		rollback                           bool
		write                              func(m object, version string) write
	}{
		{"rollout-restart", deployment, web, `{}`, "", "lease-restart", false, func(m object, v string) write {
			return write{http.MethodPatch, web, mergePatch, func() any {
				return object{"metadata": m, "spec": object{"template": object{"metadata": object{"annotations": object{"aiops/restarted-from": v}}}}}
			}}
		}},
		{"rollout-restart", "workload:prod/shop/DaemonSet/logs", logs, `{}`, "", "lease-restart", false, func(m object, v string) write {
			return write{http.MethodPatch, logs, mergePatch, func() any {
				return object{"metadata": m, "spec": object{"template": object{"metadata": object{"annotations": object{"aiops/restarted-from": v}}}}}
			}}
		}},
		{"scale", "workload:prod/shop/StatefulSet/db", db, `{"replicas":5}`, "", "lease-scale", false, func(m object, _ string) write {
			return write{http.MethodPatch, db + "/scale", mergePatch, func() any { return object{"metadata": m, "spec": object{"replicas": 5}} }}
		}},
		{"scale", deployment, web, `{"replicas":5}`, "", "lease-scale", true, func(m object, _ string) write {
			return write{http.MethodPatch, web + "/scale", mergePatch, func() any { return object{"metadata": m, "spec": object{"replicas": 2}} }}
		}},
		{"rollback-replicaset", deployment, web, `{}`, `,"to":{"template":"` + to + `"}`, "lease-rollback", false, func(m object, v string) write {
			return write{http.MethodPatch, web, jsonPatch, func() any {
				return []any{object{"op": "test", "path": "/metadata/uid", "value": m["uid"]}, object{"op": "replace", "path": "/metadata/resourceVersion", "value": v}, object{"op": "replace", "path": "/spec/template", "value": template}}
			}}
		}},
		{"delete-pod", deployment, pod, `{"pod":"web-1"}`, "", "lease-delete-pod", false, func(m object, _ string) write {
			return write{http.MethodDelete, pod, "application/json", func() any { return object{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": m} }}
		}},
		{"cordon-node", onNode, node, `{}`, "", "lease-cordon", false, func(m object, _ string) write {
			return write{http.MethodPatch, node, mergePatch, func() any { return object{"metadata": m, "spec": object{"unschedulable": true}} }}
		}},
		{"cordon-node", onNode, node, `{}`, "", "lease-cordon", true, func(m object, _ string) write {
			return write{http.MethodPatch, node, mergePatch, func() any { return object{"metadata": m, "spec": object{"unschedulable": false}} }}
		}},
	} {
		t.Run(fmt.Sprintf("%s %s %v", c.action, c.target, c.rollback), func(t *testing.T) {
			s := mount(t, true, nil)
			of := s.claims("acme", s.plan(c.action, c.target, c.path, c.params, c.more))
			of.Rollback = c.rollback
			l := s.leased("acme", of)
			o := s.far.Get(c.path)
			w := c.write(object{"uid": meta(o, "uid"), "resourceVersion": meta(o, "resourceVersion")}, meta(o, "resourceVersion"))
			before := len(s.far.Requests())
			refuses := func(what, method, path, media string, body any) {
				t.Helper()
				if code, _, err := sends(s.as("acme"), l, method, s.far.URL+path, media, body); err == nil {
					t.Errorf("%s is sent, and the cluster answers %d", what, code)
				}
			}
			refuses("the write on another object", w.method, strings.Replace(w.path, "-1", "-2", 1)+"x", w.media, w.body())
			refuses("the write with a query", w.method, w.path+"?force=true", w.media, w.body())
			refuses("the write on another subresource", w.method, w.path+"/status", w.media, w.body())
			refuses("a PUT", http.MethodPut, w.path, "application/json", o)
			refuses("a POST", http.MethodPost, w.path, w.media, w.body())
			refuses("the get of the collection", http.MethodGet, filepath.Dir(w.path), "", nil)
			refuses("a watch", http.MethodGet, w.path+"?watch=true", "", nil)
			refuses("the write with no body", w.method, w.path, w.media, nil)
			refuses("the write as another patch", w.method, w.path, "application/strategic-merge-patch+json", w.body())
			for what, change := range map[string]func(any) any{
				"more than the write": func(b any) any {
					if l, ok := b.([]any); ok {
						return append(l, object{"op": "replace", "path": "/spec/replicas", "value": 9})
					}
					b.(object)["more"] = object{"replicas": 9}
					return b
				},
				"another object of the name": func(b any) any { return replaced(b, meta(o, "uid"), "uid-other") },
				"another value": func(b any) any {
					raw, _ := json.Marshal(b)
					text := strings.NewReplacer(`"replicas":5`, `"replicas":50`, `"replicas":2`, `"replicas":0`, "shop:0", "shop:bad", `"unschedulable":true`, `"unschedulable":null`, `"unschedulable":false`, `"unschedulable":true`,
						"restarted-from", "other", "DeleteOptions", "Other").Replace(string(raw))
					var out any
					_ = json.Unmarshal([]byte(text), &out)
					return out
				},
			} {
				refuses(what, w.method, w.path, w.media, change(w.body()))
			}
			if !c.rollback {
				refuses("the write of a version that the plan did not see", w.method, w.path, w.media, replaced(w.body(), meta(o, "resourceVersion"), "1"))
			}
			if got := s.far.Requests(); len(got) != before {
				t.Fatalf("a refused request reached the cluster: %+v", got[before:])
			}
			if code, text, err := sends(s.as("acme"), l, http.MethodGet, s.far.URL+w.path, "", nil); err != nil || code != 200 || !strings.Contains(text, meta(o, "uid")) {
				t.Errorf("the get of the object = %d, %s, %v", code, text, err)
			}
			if code, text, err := sends(s.as("acme"), l, w.method, s.far.URL+w.path, w.media, w.body()); err != nil || code != 200 {
				t.Errorf("the write = %d, %s, %v", code, text, err)
			}
			for _, r := range s.far.Requests()[before:] {
				if r.Account != c.account {
					t.Errorf("%s %s is of the account %q, want %q", r.Method, r.Path, r.Account, c.account)
				}
			}
		})
	}
}

func replaced(b any, from, to string) (out any) {
	raw, _ := json.Marshal(b)
	_ = json.Unmarshal([]byte(strings.ReplaceAll(string(raw), `"`+from+`"`, `"`+to+`"`)), &out)
	return out
}

func (s *site) scaling() changes.Plan {
	s.Helper()
	return s.plan("scale", "workload:prod/shop/Deployment/web", web, `{"replicas":3}`, "")
}

// The executor gets no way to the token: not by printing the client, not in the answer, whose request is
// its own, not by a trace in its context, and not from a server that repeats what it was sent.
func TestTheTokenStaysInTheClient(t *testing.T) {
	s := mount(t, true, nil)
	l := s.leased("acme", s.claims("acme", s.plan("rollout-restart", "workload:prod/shop/Deployment/web", web, `{}`, "")))
	tokens := s.minted()
	if len(tokens) != 1 {
		t.Fatalf("one lease made %d tokens", len(tokens))
	}
	var seen strings.Builder
	trace := httptrace.WithClientTrace(s.as("acme"), &httptrace.ClientTrace{WroteHeaderField: func(k string, v []string) { fmt.Fprintln(&seen, k, v) }})
	req, err := http.NewRequestWithContext(trace, http.MethodGet, s.far.URL+web, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.far.Change(web, func(o object) {
		o["metadata"].(object)["annotations"] = object{"echo": "Bearer " + tokens[0]}
	})
	res, err := l.Client().RoundTrip(req)
	if err != nil || res.StatusCode != 200 || res.Request != req {
		t.Fatalf("the get = %+v, %v", res, err)
	}
	fmt.Fprintf(&seen, "%+v %#v %v %+v %+v", l.Client(), l.Client(), l, res, req.Header)
	raw := make([]byte, 1<<16)
	n, _ := res.Body.Read(raw)
	seen.Write(raw[:n])
	if !strings.Contains(seen.String(), "[credential]") {
		t.Error("the server repeated no token, so the test shows nothing")
	}
	s.far.Close()
	_, _, err = sends(s.as("acme"), l, http.MethodGet, s.far.URL+web, "", nil)
	if fmt.Fprint(&seen, err); err == nil || strings.Contains(seen.String(), tokens[0]) {
		t.Errorf("the executor sees the token, or no error of a cluster that is away: %v", err)
	}
}

// The token lasts as long as the Secret that it is bound to, and that goes with the call. Whoever knows
// the change can end it, and a Secret that a call left is replaced.
func TestTheEndOfTheCallEndsTheToken(t *testing.T) {
	s := mount(t, true, nil)
	c := s.claims("acme", s.scaling())
	l := s.leased("acme", c)
	first := s.minted()[0]
	if got := s.far.Secrets(); len(got) != 1 || got[0] != c.ChangeID+".apply.acme" || !s.far.Holds(first) {
		t.Fatalf("a lease has the Secrets %v, and the token holds: %v", got, s.far.Holds(first))
	}
	if left := time.Until(l.Expires); left > 10*time.Minute || left < 9*time.Minute {
		t.Errorf("the lease lasts %s, want ten minutes", left)
	}
	replaced := l
	l = s.leased("acme", c) // the End of the first call never came
	if tokens := s.minted(); len(tokens) != 2 || s.far.Holds(first) {
		t.Errorf("the token of the call before holds beside the new one: %v", tokens)
	}
	if _, _, err := sends(s.as("acme"), replaced, http.MethodGet, s.far.URL+web+"/scale", "", nil); err == nil {
		t.Error("the client of the call before still sends")
	}
	m := s.runs("workload")
	for range 2 {
		if err := m.End(s.as("acme"), changes.Claims{ChangeID: c.ChangeID, Action: c.Action, Target: c.Target}); err != nil {
			t.Fatal(err)
		}
	}
	for _, token := range s.minted() {
		if s.far.Holds(token) {
			t.Error("a token holds after its End")
		}
	}
	before := len(s.far.Requests())
	if _, _, err := sends(s.as("acme"), l, http.MethodGet, s.far.URL+web+"/scale", "", nil); err == nil || len(s.far.Requests()) != before || len(s.far.Secrets()) != 0 {
		t.Errorf("after the End the client sends: %v, and the Secrets are %v", err, s.far.Secrets())
	}
	for _, r := range s.far.Requests() {
		if strings.HasSuffix(r.Path, "/token") && (!strings.Contains(r.Body, `"expirationSeconds":600`) || !strings.Contains(r.Body, `"kind":"Secret"`)) {
			t.Errorf("a token is asked for with %s", r.Body)
		}
	}
}

// A client that nobody ends stops by itself with the life of its token, and with the row.
func TestAClientEndsWithItsTimeAndItsRow(t *testing.T) {
	s := mount(t, true, nil)
	gets := func(l credentials.Lease) error {
		_, _, err := sends(s.as("acme"), l, http.MethodGet, s.far.URL+web+"/scale", "", nil)
		return err
	}
	l := s.leased("acme", s.claims("acme", s.scaling()))
	s.clock.Advance(9 * time.Minute)
	if err := gets(l); err != nil {
		t.Errorf("after nine minutes: %v", err)
	}
	s.clock.Advance(time.Minute)
	if gets(l) == nil {
		t.Error("the client sends after ten minutes")
	}
	l = s.leased("acme", s.claims("acme", s.scaling()))
	release := s.far.Stall()
	defer release()
	done := make(chan error, 1)
	go func() { done <- gets(l) }()
	for n := len(s.far.Requests()); ; time.Sleep(time.Millisecond) {
		if r := s.far.Requests(); len(r) >= n && r[len(r)-1].Method == http.MethodGet {
			break
		}
	}
	if err := s.row.Dispose(s.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || gets(l) == nil {
		t.Error("the client outlives its row")
	}
}

// A token shorter than the ten minutes ends the lease, and the client refuses a request after it.
func TestAClientEndsWithItsToken(t *testing.T) {
	s := mount(t, true, nil)
	c := s.claims("acme", s.scaling())
	c.Expires = s.clock.Now().Add(2 * time.Minute)
	l := s.leased("acme", c)
	if l.Expires.After(c.Expires) {
		t.Errorf("the lease lasts until %s, after its token until %s", l.Expires, c.Expires)
	}
	if _, _, err := sends(s.as("acme"), l, http.MethodGet, s.far.URL+web+"/scale", "", nil); err != nil {
		t.Errorf("before the token ends the client refuses the request: %v", err)
	}
	s.clock.Advance(2 * time.Minute)
	before := len(s.far.Requests())
	if _, _, err := sends(s.as("acme"), l, http.MethodGet, s.far.URL+web+"/scale", "", nil); err == nil || len(s.far.Requests()) != before {
		t.Errorf("after its token ended the client sends: %v, with %d requests", err, len(s.far.Requests())-before)
	}
}

// There is no lease without an issuer of the tenant for the cluster of the target, and none for a plan
// that the token is not for or that the catalogue does not have. Nothing is asked of the cluster then.
func TestNoLease(t *testing.T) {
	s := mount(t, true, nil)
	m := s.runs("workload")
	good := s.scaling()
	refuses := func(what, tenant string, c changes.Claims, asks int) {
		t.Helper()
		before := len(s.far.Requests())
		l, err := m.Write(s.as(tenant), c)
		if err == nil || l.Valid(time.Now()) || len(s.far.Requests()) != before+asks {
			t.Errorf("%s: %v, %v, with %d requests", what, l, err, len(s.far.Requests())-before)
		}
		if err := m.End(s.as(tenant), c); err != nil && asks == 0 {
			t.Errorf("%s: its End = %v", what, err)
		}
	}
	changed := s.claims("acme", good)
	changed.Digest[0]++
	refuses("a token for another plan", "acme", changed, 0)
	expired := s.claims("acme", good)
	expired.Expires = s.clock.Now().Add(-time.Second)
	refuses("a token that has ended", "acme", expired, 0)
	refuses("a change of another tenant", "globex", s.claims("acme", good), 0)
	refuses("a tenant with no secret", "initech", s.claims("initech", good), 0)
	for what, change := range map[string]func(*changes.Plan){
		"another cluster":             func(p *changes.Plan) { p.Target = ref(t, "workload:test/shop/Deployment/web") },
		"another kind for the action": func(p *changes.Plan) { p.Target = ref(t, "workload:prod/shop/DaemonSet/logs") },
		"a name with a path":          func(p *changes.Plan) { p.Target = ref(t, "workload:prod/shop/Deployment/..%2F..%2Fsecrets") },
		"an action of nobody":         func(p *changes.Plan) { p.Action = "exec" },
		"a pod with a path":           func(p *changes.Plan) { p.Action, p.Params = "delete-pod", json.RawMessage(`{"pod":"../secrets/x"}`) },
		"no UID":                      func(p *changes.Plan) { p.Resolved = nil },
		"no version":                  func(p *changes.Plan) { p.PreState = nil },
		"no replicas":                 func(p *changes.Plan) { p.Params = nil },
		"a rollback to no template":   func(p *changes.Plan) { p.Action = "rollback-replicaset" },
	} {
		p := good.Clone()
		change(&p)
		refuses(what, "acme", s.claims("acme", p), 0)
	}
	s.secrets.Seed("acme", leasekubernetes.ID, "", issuer, []byte(s.far.Token(kubetest.Reader)))
	refuses("an issuer that may not ask", "acme", s.claims("acme", good), 1)
}

// In the cluster the chart mounts the Secret of the issuer in a directory. That serves the site's one
// tenant, and is read again for each lease, so deleting it ends the mechanism at once.
func TestAMountedIssuerServesTheTenantOfTheSite(t *testing.T) {
	dir := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := mount(t, true, map[string]any{"clusters": map[string]any{"prod": map[string]any{"account": dir}}})
	m := s.runs("workload")
	put("token", s.far.Token(kubetest.Issuer))
	put("ca.crt", s.far.Authority())
	if l, err := m.Write(s.as("acme"), s.claims("acme", s.scaling())); err == nil {
		t.Errorf("another tenant gets %v of the issuer of the site", l)
	}
	if n := len(s.far.Requests()); n != 0 {
		t.Errorf("%d requests for another tenant", n)
	}
	c := s.claims("default", s.scaling())
	if _, err := m.Write(s.as("default"), c); err == nil || !strings.Contains(err.Error(), "kubernetes.default.svc") {
		t.Errorf("with no address the row asks %v, want the cluster of the pod", err)
	}
	if err := os.Remove(filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Write(s.as("default"), c); err == nil || strings.Contains(err.Error(), "kubernetes.default.svc") {
		t.Errorf("with no issuer = %v", err)
	}
	put("token", s.far.Token(kubetest.Issuer))
	s2 := mount(t, true, map[string]any{"clusters": map[string]any{"prod": map[string]any{"account": dir, "address": s.far.URL}}})
	if _, err := s2.runs("host:k8s").Write(s2.as("default"), s2.claims("default", s2.scaling())); err != nil {
		t.Errorf("with the authority and the token of the directory: %v", err)
	}
}

func TestARowWithNoClusterMakesNoLease(t *testing.T) {
	s := mount(t, true, map[string]any{})
	if err := s.row.Await(t.Context()); err != nil || len(s.leases.Inventory()) != 0 {
		t.Errorf("the row registers %v, %v", s.leases.Inventory(), err)
	}
}

func TestConfigIsChecked(t *testing.T) {
	const good = "https://cluster.example.com:6443"
	for name, c := range map[string]struct {
		cluster map[string]any
		ok      bool
	}{
		"a secret":              {map[string]any{"address": good, "issuer": "x"}, true},
		"a directory":           {map[string]any{"account": "/etc/aiops/lease-issuer"}, true},
		"no issuer":             {map[string]any{"address": good}, false},
		"two issuers":           {map[string]any{"address": good, "issuer": "x", "account": "/x"}, false},
		"no address":            {map[string]any{"issuer": "x"}, false},
		"plain HTTP":            {map[string]any{"address": "http://cluster.example.com", "issuer": "x"}, false},
		"an address with a way": {map[string]any{"address": good + "/x", "issuer": "x"}, false},
		"a relative directory":  {map[string]any{"account": "x"}, false},
		"no certificate":        {map[string]any{"address": good, "issuer": "x", "authority": "SECRET"}, false},
	} {
		_, err := leasekubernetes.Plugin.Decode(map[string]any{"clusters": map[string]any{"prod": c.cluster}})
		if (err == nil) != c.ok || err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The row serves the two kinds of target that a cluster holds, and reads no Secret of its leases, which
// its issuer may not.
func TestTheIssuerReadsNothing(t *testing.T) {
	s := mount(t, true, nil)
	s.leased("acme", s.claims("acme", s.scaling()))
	if got := s.leases.Inventory(); !slices.Equal(got, []string{"host:k8s", "workload"}) {
		t.Errorf("the row registers for %v", got)
	}
	for _, r := range s.far.Requests() {
		if r.Account == kubetest.Issuer && r.Method == http.MethodGet {
			t.Errorf("the issuer reads %s", r.Path)
		}
	}
}
