// SPDX-License-Identifier: Apache-2.0

package toolkubernetesread_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	toolkubernetesread "github.com/mutex-solutions/aiops-platform/plugins/tool-kubernetes-read"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// now is the time of every test.
var now = time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)

type object = map[string]any

// server is a local stand-in for an API server. It speaks TLS, asks for a token, and answers with the
// objects that a test gave it as the real one does: a list with its selectors and its limit, a table for
// whoever accepts one, the tail of a log, and a Status for an error.
type server struct {
	*httptest.Server
	token string

	mu      sync.Mutex
	objects map[string][]object // by the path of the collection, such as /apis/apps/v1/deployments
	logs    map[string][]string // by namespace/pod, each line with its time
	asked   []*http.Request
	writes  int
	answer  http.HandlerFunc // in place of everything else
}

func serve(t *testing.T) *server {
	s := &server{token: "token-of-acme", objects: map[string][]object{}, logs: map[string][]string{}}
	s.Server = httptest.NewUnstartedServer(s)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *server) add(collection string, objs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[collection] = s.objects[collection][:len(s.objects[collection]):len(s.objects[collection])]
	for _, raw := range objs {
		var o object
		if err := json.Unmarshal([]byte(raw), &o); err != nil {
			panic(raw + ": " + err.Error())
		}
		s.objects[collection] = append(s.objects[collection], o)
	}
}

func (s *server) answers(h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = h
}

// requests returns the path and the query of each request.
func (s *server) requests() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.asked {
		u, _ := url.PathUnescape(r.URL.RequestURI())
		out = append(out, r.Method+" "+u)
	}
	return out
}

func status(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(object{"kind": "Status", "apiVersion": "v1", "metadata": object{}, "status": "Failure", "message": message, "reason": reason, "code": code})
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked = append(s.asked, r)
	if r.Method != http.MethodGet {
		s.writes++
	}
	other, token := s.answer, s.token
	s.mu.Unlock()
	if other != nil {
		other(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		status(w, 401, "Unauthorized", "Unauthorized: "+r.Header.Get("Authorization"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	collection, namespace, name, sub := split(r.URL.Path)
	all, ok := s.objects[collection]
	q := r.URL.Query()
	if sub == "log" {
		s.log(w, namespace+"/"+name, q)
		return
	}
	if !ok {
		http.NotFound(w, r) // a group that the server does not have
		return
	}
	match, err := labels.Parse(q.Get("labelSelector"))
	if err != nil {
		status(w, 400, "BadRequest", err.Error())
		return
	}
	var found []any
	for _, o := range all {
		meta, _ := o["metadata"].(object)
		set := labels.Set{}
		for k, v := range asObject(meta["labels"]) {
			set[k] = fmt.Sprint(v)
		}
		switch {
		case namespace != "" && meta["namespace"] != namespace, name != "" && meta["name"] != name, !match.Matches(set):
		case !selects(q.Get("fieldSelector"), o):
		case name != "":
			reply(w, o)
			return
		default:
			found = append(found, o)
		}
	}
	if name != "" {
		status(w, 404, "NotFound", fmt.Sprintf("%s %q not found", collection[strings.LastIndex(collection, "/")+1:], name))
		return
	}
	meta := object{"resourceVersion": "7"}
	if limit, _ := strconv.Atoi(q.Get("limit")); limit > 0 && len(found) > limit {
		meta["continue"] = "next"
		if q.Get("labelSelector") == "" {
			meta["remainingItemCount"] = len(found) - limit
		}
		found = found[:limit]
	}
	if !strings.Contains(r.Header.Get("Accept"), "as=Table") {
		reply(w, object{"kind": "List", "apiVersion": "v1", "metadata": meta, "items": found})
		return
	}
	rows := []any{}
	for _, o := range found {
		m := asObject(asObject(o)["metadata"])
		rows = append(rows, object{"cells": []any{m["name"], len(asObject(asObject(o)["data"])), "5d"}, "object": object{"kind": "PartialObjectMetadata", "apiVersion": "meta.k8s.io/v1", "metadata": m}})
	}
	reply(w, object{"kind": "Table", "apiVersion": "meta.k8s.io/v1", "metadata": meta, "rows": rows,
		"columnDefinitions": []any{object{"name": "Name", "type": "string"}, object{"name": "Data", "type": "integer"}, object{"name": "Age", "type": "string"}}})
}

// selects reports whether o has the value that a field selector asks for, of the fields that the API has of a pod
// and of an event.
func selects(field string, o object) bool {
	name, value, _ := strings.Cut(field, "=")
	has := object{"involvedObject.name": asObject(o["involvedObject"])["name"], "source": asObject(o["source"])["component"], "spec.nodeName": asObject(o["spec"])["nodeName"]}
	return field == "" || fmt.Sprint(has[name]) == value
}

func asObject(v any) object { o, _ := v.(object); return o }

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// split reads a path of the API.
func split(path string) (collection, namespace, name, sub string) {
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	head := 2 // api/v1
	if p[0] == "apis" {
		head = 3
	}
	rest := p[head:]
	if len(rest) > 2 && rest[0] == "namespaces" {
		namespace, rest = rest[1], rest[2:]
	}
	collection = "/" + strings.Join(append(slices.Clone(p[:head]), rest[0]), "/")
	if len(rest) > 1 {
		name = rest[1]
	}
	if len(rest) > 2 {
		sub = rest[2]
	}
	return collection, namespace, name, sub
}

// log is the tail of a log, as the kubelet cuts it.
func (s *server) log(w http.ResponseWriter, pod string, q url.Values) {
	lines, ok := s.logs[pod]
	switch {
	case !ok:
		status(w, 404, "NotFound", "pods \""+pod+"\" not found")
		return
	case q.Get("container") == "":
		status(w, 400, "BadRequest", "a container name must be specified for pod "+pod+", choose one of: [app proxy]")
		return
	}
	since, _ := time.Parse(time.RFC3339, q.Get("sinceTime"))
	lines = slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		at, _, _ := strings.Cut(l, " ")
		t, _ := time.Parse(time.RFC3339Nano, at)
		return t.Before(since)
	})
	if n, _ := strconv.Atoi(q.Get("tailLines")); len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	text := strings.Join(lines, "\n")
	if text != "" {
		text += "\n"
	}
	if n, _ := strconv.Atoi(q.Get("limitBytes")); len(text) > n {
		text = text[:n]
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(text))
}

// kubeconfig is one for the server with token.
func (s *server) kubeconfig(token string) []byte {
	return kubeconfig(s.URL, s.ca(), "token: "+token, "")
}

func (s *server) ca() string {
	pemText := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	return base64.StdEncoding.EncodeToString(pemText)
}

// kubeconfig is one for the server at address, whose user and cluster have the lines user and cluster.
func kubeconfig(address, ca, user, cluster string) []byte {
	return []byte(`apiVersion: v1
kind: Config
current-context: site
contexts:
- {name: site, context: {cluster: site, user: reader}}
clusters:
- name: site
  cluster:
    server: ` + address + `
    certificate-authority-data: ` + ca + cluster + `
users:
- name: reader
  user:
    ` + user + "\n")
}

// secret is the name of the kubeconfig of each tenant.
const secret = "cluster"

// site is the row with the fakes of what it needs.
type site struct {
	*testing.T
	root    *kernel.Root
	row     *kernel.Fiber
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
	tools   *toolsfake.Fake
}

// mount mounts the row with cfg, and with the fake of tools where the suite does not bring its own.
func mount(t *testing.T, cfg map[string]any, dispatcher bool) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t)}
	var dp, sp, tp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: toolkubernetesread.ID}, true
	})
	_, cp := clockfake.NewAt(now)
	kerneltest.Mount(s.root, dp, sp, cp)
	if dispatcher {
		s.tools, tp = toolsfake.New()
		kerneltest.Mount(s.root, tp)
	}
	s.row = s.root.Plugin(toolkubernetesread.Plugin, cfg)
	return s
}

// runs fails the test unless the row loads.
func (s *site) runs() {
	s.Helper()
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// holds stores a kubeconfig of tenant.
func (s *site) holds(tenant string, kubeconfig []byte) {
	s.secrets.Seed(tenant, toolkubernetesread.ID, "", secret, kubeconfig)
}

// open is the row over srv, with a kubeconfig of the tenant acme.
func open(t *testing.T, srv *server, cfg map[string]any) *site {
	t.Helper()
	all := map[string]any{"kubeconfig": secret}
	maps.Copy(all, cfg)
	s := mount(t, all, true)
	s.runs()
	s.holds("acme", srv.kubeconfig("token-of-acme"))
	return s
}

func (s *site) tool() tools.Tool {
	s.Helper()
	t, ok := s.tools.Contribution(toolkubernetesread.Name)
	if !ok {
		s.Fatal("the row registers no tool")
	}
	return t
}

// call invokes the tool for tenant as a dispatcher reads its answer.
func (s *site) call(ctx context.Context, tenant string, args object) (*tools.InvokeResult, error) {
	raw, _ := json.Marshal(args)
	r, err := s.tool().Invoke(tenantsfake.As(ctx, tenant), &tools.InvokeRequest{Name: toolkubernetesread.Name, Args: raw})
	return tools.Answer(r, err), err
}

// ends fails the test unless a call for acme ends as want, and returns its text with its notes.
func (s *site) ends(want tools.Status, args object) string {
	s.Helper()
	r, _ := s.call(s.Context(), "acme", args)
	if r.Status != want {
		s.Fatalf("the call %v = %s: %s; want %s", args, r.Status, r.Body, want)
	}
	return strings.Join(append([]string{r.Body}, r.Notes...), "\n")
}

const pod = `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"checkout-1","namespace":"shop","uid":"p1","labels":{"app":"checkout"}},"status":{"phase":"Running"}}`

// agent is a pod that was killed for its memory and is there again.
const agent = `{"metadata":{"name":"agent-1","namespace":"infra","uid":"p2"},"spec":{"nodeName":"node-1","containers":[{"name":"agent","env":[{"name":"KEY","value":"hunter2"}]}]},` +
	`"status":{"containerStatuses":[{"name":"agent","restartCount":2,"state":{"running":{"startedAt":"2026-12-23T07:41:12Z"}},` +
	`"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"message":"hunter2","startedAt":"2026-12-23T06:30:03Z","finishedAt":"2026-12-23T07:41:10Z"}}}]}}`

const deployment = `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"checkout","namespace":"shop","uid":"d1"},` +
	`"spec":{"replicas":4,"selector":{"matchLabels":{"app":"checkout"}},"template":{"spec":{"containers":[{"name":"app","image":"checkout:2.9.0"}]}}},` +
	`"status":{"replicas":4,"updatedReplicas":4,"readyReplicas":3}}`

// shop fills srv with an application.
func shop(srv *server) {
	srv.add("/api/v1/pods", pod, agent)
	srv.add("/api/v1/nodes", `{"apiVersion":"v1","kind":"Node","metadata":{"name":"node-1"}}`)
	srv.add("/apis/apps/v1/deployments", deployment)
	srv.add("/apis/apps/v1/replicasets",
		`{"metadata":{"name":"checkout-old","namespace":"shop","labels":{"app":"checkout"},"creationTimestamp":"2026-12-20T07:00:00Z","annotations":{"deployment.kubernetes.io/revision":"40"},"ownerReferences":[{"uid":"d1"}]},`+
			`"spec":{"replicas":0,"template":{"spec":{"containers":[{"name":"app","image":"checkout:2.8.1","resources":{"limits":{"memory":"1Gi"}}}]}}},"status":{"replicas":0}}`,
		`{"metadata":{"name":"checkout-new","namespace":"shop","labels":{"app":"checkout"},"creationTimestamp":"2026-12-23T07:09:31Z","annotations":{"deployment.kubernetes.io/revision":"41","kubernetes.io/change-cause":"release 2.9"},"ownerReferences":[{"uid":"d1"}]},`+
			`"spec":{"replicas":4,"template":{"spec":{"containers":[{"name":"app","image":"checkout:2.9.0","resources":{"limits":{"memory":"512Mi","cpu":"1"}}}]}}},"status":{"replicas":4,"readyReplicas":3}}`,
		`{"metadata":{"name":"canary","namespace":"shop","labels":{"app":"checkout"},"ownerReferences":[{"uid":"d2"}]},"spec":{"replicas":1}}`)
	srv.add("/api/v1/events",
		`{"metadata":{"name":"a","namespace":"shop"},"involvedObject":{"kind":"Pod","namespace":"shop","name":"checkout-1"},"type":"Warning","reason":"BackOff","message":"back-off restarting\nfailed container","count":12,"lastTimestamp":"2026-12-23T07:30:00Z"}`,
		`{"metadata":{"name":"b","namespace":"shop"},"involvedObject":{"kind":"Node","name":"node-1"},"type":"Normal","reason":"NodeReady","message":"ready","eventTime":"2026-12-23T07:45:00.000000Z","series":{"count":3,"lastObservedTime":"2026-12-23T07:50:00.000000Z"}}`,
		`{"metadata":{"name":"c","namespace":"shop"},"involvedObject":{"kind":"Pod","namespace":"shop","name":"checkout-1"},"type":"Normal","reason":"Pulled","message":"pulled","firstTimestamp":"2026-12-23T04:00:00Z","lastTimestamp":"2026-12-23T04:00:00Z"}`)
	srv.logs["shop/checkout-1"] = []string{"2026-12-23T06:00:00.5Z old", "2026-12-23T07:57:31.1Z loading", "2026-12-23T07:57:40.2Z out of memory", "2026-12-23T07:57:41.3Z the end"}
}

// calls are one call of each operation, which the shop answers.
func calls() []object {
	return []object{
		{"operation": "get", "kind": "Pod", "namespace": "shop", "name": "checkout-1"},
		{"operation": "list", "kind": "Pod", "selector": object{"app": "checkout"}},
		{"operation": "events", "since": "2026-12-23T07:00:00Z", "limit": 10},
		{"operation": "logs", "namespace": "shop", "pod": "checkout-1", "container": "app", "since": "2026-12-23T07:00:00Z", "limit": 2},
		{"operation": "rollout", "kind": "Deployment", "namespace": "shop", "name": "checkout"},
		{"operation": "node", "name": "node-1", "since": "2026-12-23T07:00:00Z", "limit": 10},
	}
}

// refused are calls that fit the spec and are past a bound, or for something that is not there to read.
func refused() []object {
	return []object{
		{"operation": "list", "kind": "Pod", "limit": 101},
		{"operation": "get", "kind": "Pod", "name": "checkout-1"},
		{"operation": "events", "since": "2026-12-23T07:00:00Z", "limit": 201},
		{"operation": "events", "since": "2026-12-22T07:59:59Z", "limit": 10},
		{"operation": "events", "since": "2026-12-23T08:00:01Z", "limit": 10},
		{"operation": "events", "since": "an hour ago", "limit": 10},
		{"operation": "logs", "namespace": "shop", "pod": "", "since": "2026-12-23T07:00:00Z", "limit": 10},
		{"operation": "logs", "namespace": "shop", "pod": "checkout-1", "container": "app", "since": "2026-12-21T08:00:00Z", "limit": 10},
		{"operation": "logs", "namespace": "shop", "pod": "checkout-1", "since": "2026-12-23T07:00:00Z", "limit": 10},
		{"operation": "rollout", "kind": "CronJob", "namespace": "shop", "name": "checkout"},
		{"operation": "list", "kind": "Pod", "selector": object{"no label": "x"}},
		{"operation": "node", "name": "node-1", "since": "2026-12-23T07:00:00Z", "limit": 101},
		{"operation": "node", "name": "node-1", "since": "2026-12-22T07:59:59Z", "limit": 10},
		{"operation": "node", "name": "node-1", "since": "2026-12-23T07:00:00Z", "until": "2026-12-23T06:59:59Z", "limit": 10},
		{"operation": "node", "name": "node-1", "since": "2026-12-23T07:00:00Z", "until": "at noon", "limit": 10},
		{"operation": "list", "kind": "Ingress"}, // which the stand-in does not serve
	}
}

func requests(all []object) (out []tools.InvokeRequest) {
	for _, a := range all {
		raw, _ := json.Marshal(a)
		out = append(out, tools.InvokeRequest{Name: toolkubernetesread.Name, Args: raw})
	}
	return out
}

func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name: the row over the stand-in.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	srv := serve(t)
	shop(srv)
	s := mount(t, map[string]any{"kubeconfig": secret}, false)
	kubeconfig := srv.kubeconfig("token-of-acme")
	s.holds("acme", kubeconfig)
	s.holds("globex", kubeconfig)
	return conformance.Contribution(s.row, conformance.World{
		Calls:   requests(calls()),
		Refused: requests(refused()),
		Traffic: func() (all, writes int) {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return len(srv.asked), srv.writes
		},
		Break: func() {
			srv.answers(func(w http.ResponseWriter, _ *http.Request) { status(w, 500, "InternalError", "etcd is away") })
		},
		Stall: func() func() {
			end := make(chan struct{})
			srv.answers(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case <-end:
				case <-r.Context().Done():
				}
			})
			return func() { close(end) }
		},
		Lack: func(tenant string) { lack(t, s, tenant) },
	}), s.root
}

// lack takes the kubeconfig of tenant, as an operator deletes a secret.
func lack(t *testing.T, s *site, tenant string) {
	t.Helper()
	if err := s.secrets.Reconcile(tenantsfake.As(t.Context(), tenant), durable.OpPurge, toolkubernetesread.ID); err != nil {
		t.Fatal(err)
	}
}
