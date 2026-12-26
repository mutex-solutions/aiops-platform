// SPDX-License-Identifier: Apache-2.0

// Package kubetest is an API server of a cluster that runs inside a test, over TLS on the loopback
// interface, with its objects in memory. It answers what the rows that write to a cluster ask: an
// object and a list, a merge patch and a JSON patch with their two preconditions, the scale
// subresource, the end of a pod, and a token bound to a Secret. Each request needs a token, and
// each account may do what the roles of ADR-019 decision 2 give it and nothing else. In place of the
// controllers a rollout is done with the request that asks for it. Only test code imports it, and
// what it lacks only a real cluster shows: admission, the caches of tokens and the time that things
// take.
package kubetest

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The accounts that a token may be of beside those of the leases.
const (
	Reader    = "reader"
	Issuer    = "aiops-lease-issuer"
	Namespace = "aiops-leases" // of the leases
)

// Object is an object of the API.
type Object = map[string]any

// Request is one that the server answered.
type Request struct{ Account, Method, Path, Type, Body string }

// Server is a running API server.
type Server struct {
	*httptest.Server

	mu      sync.Mutex
	n       int               // the last resource version, UID and revision given
	objects map[string]Object // by path
	tokens  map[string]grant
	log     []Request
	idle    bool
	breaks  bool
	blind   bool
	stalled chan struct{}
}

type grant struct {
	account, secret, uid string // bound to that Secret where it names one
	ends                 time.Time
}

// roles are the verbs of each account by its resources, those of decision 2 with get beside them.
var roles = map[string]map[string][]string{
	Reader: {"deployments": {"GET"}, "statefulsets": {"GET"}, "daemonsets": {"GET"}, "replicasets": {"GET"}, "pods": {"GET"}, "nodes": {"GET"}, "horizontalpodautoscalers": {"GET"}},
	Issuer: {"serviceaccounts/token": {"POST"}, "secrets": {"POST", "DELETE"}},

	"lease-restart":    {"deployments": {"GET", "PATCH"}, "statefulsets": {"GET", "PATCH"}, "daemonsets": {"GET", "PATCH"}},
	"lease-scale":      {"deployments/scale": {"GET", "PATCH"}, "statefulsets/scale": {"GET", "PATCH"}},
	"lease-rollback":   {"deployments": {"GET", "PATCH"}},
	"lease-delete-pod": {"pods": {"GET", "DELETE"}},
	"lease-cordon":     {"nodes": {"GET", "PATCH"}},
}

// New starts a server that ends with the test.
func New(t testing.TB) *Server {
	s := &Server{objects: map[string]Object{}, tokens: map[string]grant{}}
	s.Server = httptest.NewTLSServer(s)
	t.Cleanup(s.Close)
	return s
}

// Authority is the certificate of the server in PEM.
func (s *Server) Authority() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}

// Token returns a new token of account that does not end.
func (s *Server) Token(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token(grant{account: account, ends: time.Now().Add(24 * time.Hour)})
}

func (s *Server) token(g grant) string {
	text := "token-of-" + g.account + "-" + rand.Text()
	s.tokens[text] = g
	return text
}

// Tokens returns every token so far.
func (s *Server) Tokens() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.tokens))
}

// Holds reports whether the server takes the token now.
func (s *Server) Holds(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.who(token)
	return ok
}

func (s *Server) who(token string) (account string, ok bool) {
	g, ok := s.tokens[token]
	if ok && g.secret != "" {
		ok = field(s.objects[secrets+"/"+g.secret], "metadata", "uid") == g.uid
	}
	return g.account, ok && time.Now().Before(g.ends)
}

const secrets = "/api/v1/namespaces/" + Namespace + "/secrets"

// Secrets returns the names of the Secrets that are there now.
func (s *Server) Secrets() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for path := range s.objects {
		if name, ok := strings.CutPrefix(path, secrets+"/"); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// Requests returns every request so far.
func (s *Server) Requests() []Request { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.log) }

// Traffic returns how many requests came until now, and how many of them write to something else than
// the leases.
func (s *Server) Traffic() (all, writes int) {
	for _, r := range s.Requests() {
		all++
		if r.Method != http.MethodGet && !strings.Contains(r.Path, "/"+Namespace+"/") {
			writes++
		}
	}
	return all, writes
}

// Break has the next write be done and answered with an error.
func (s *Server) Break() { s.mu.Lock(); defer s.mu.Unlock(); s.breaks = true }

// Pause, while on, has the controllers do nothing, so no rollout ends and no pod comes back.
func (s *Server) Pause(on bool) { s.mu.Lock(); defer s.mu.Unlock(); s.idle = on }

// Blind, while on, has every read fail.
func (s *Server) Blind(on bool) { s.mu.Lock(); defer s.mu.Unlock(); s.blind = on }

// Stall has each request hang until release is called.
func (s *Server) Stall() (release func()) {
	stop := make(chan struct{})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stalled = stop
	return sync.OnceFunc(func() { s.mu.Lock(); defer s.mu.Unlock(); s.stalled = nil; close(stop) })
}

// Add puts the object in JSON at path, such as /api/v1/nodes/node-1, with the name and the namespace of
// the path and a UID, and lets the controllers see it.
func (s *Server) Add(path, raw string) Object {
	var o Object
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		panic(raw + ": " + err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.add(path, o))
}

func (s *Server) add(path string, o Object) Object {
	at := place(path)
	m := child(o, "metadata")
	m["name"] = at.name
	if at.namespace != "" {
		m["namespace"] = at.namespace
	}
	s.n++
	m["uid"], m["generation"] = fmt.Sprint("uid-", s.n), 1.0
	s.objects[path] = o
	s.settle(at, o)
	return o
}

// Change has do change the object at path, as somebody else would.
func (s *Server) Change(path string, do func(Object)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objects[path]
	do(o)
	s.changed(place(path), o)
}

// Get returns the object at path, or nil.
func (s *Server) Get(path string) Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.objects[path])
}

// Under returns the objects of a resource in the namespace of path that the object there controls.
func (s *Server) Under(path, resource string) (out []Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := field(s.objects[path], "metadata", "uid")
	for _, at := range slices.Sorted(maps.Keys(s.objects)) {
		owners, _ := field(s.objects[at], "metadata", "ownerReferences").([]any)
		if p := place(at); p.resource == resource && p.namespace == place(path).namespace && len(owners) == 1 && owners[0].(Object)["uid"] == uid {
			out = append(out, clone(s.objects[at]))
		}
	}
	return out
}

// Remove takes the object at path away.
func (s *Server) Remove(path string) { s.mu.Lock(); defer s.mu.Unlock(); delete(s.objects, path) }

type at struct{ collection, namespace, resource, name, sub string }

// place reads a path of the API.
func place(path string) (p at) {
	seg := strings.Split(strings.Trim(path, "/"), "/")
	head := 2
	if seg[0] == "apis" {
		head = 3
	}
	rest := seg[min(head, len(seg)):]
	if len(rest) > 2 && rest[0] == "namespaces" {
		p.namespace, rest = rest[1], rest[2:]
	}
	rest = append(rest, "", "", "")
	p.resource, p.name, p.sub = rest[0], rest[1], rest[2]
	p.collection = "/" + strings.Join(seg[:min(head, len(seg))], "/")
	if p.namespace != "" {
		p.collection += "/namespaces/" + p.namespace
	}
	p.collection += "/" + p.resource
	return p
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func status(w http.ResponseWriter, code int, message string) {
	reason := map[int]string{401: "Unauthorized", 403: "Forbidden", 404: "NotFound", 409: "Conflict", 422: "Invalid", 500: "InternalError"}[code]
	answer(w, code, Object{"kind": "Status", "apiVersion": "v1", "metadata": Object{}, "status": "Failure", "message": message, "reason": reason, "code": code})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	account, ok := s.who(token)
	s.log = append(s.log, Request{account, r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(body)})
	stalled := s.stalled
	s.mu.Unlock()
	if stalled != nil {
		select {
		case <-stalled:
		case <-r.Context().Done():
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := place(r.URL.Path)
	what := strings.TrimSuffix(p.resource+"/"+p.sub, "/")
	switch {
	case !ok:
		status(w, 401, "Unauthorized")
		return
	case !slices.Contains(roles[account][what], r.Method) || account == Issuer && (p.namespace != Namespace || p.resource == "serviceaccounts" && roles[p.name] == nil):
		status(w, 403, fmt.Sprintf("%s %q is forbidden: User %q cannot %s it", p.resource, p.name, account, r.Method))
		return
	case r.Method == http.MethodGet && s.blind:
		status(w, 500, "the store of the cluster is away")
		return
	}
	code, out := s.serve(p, r, body)
	if s.breaks && r.Method != http.MethodGet && code < 300 {
		s.breaks = false
		code, out = 500, "the server broke off"
	}
	if code >= 300 {
		status(w, code, fmt.Sprint(out))
		return
	}
	answer(w, code, out)
}

func (s *Server) serve(p at, r *http.Request, body []byte) (int, any) {
	path := p.collection + "/" + p.name
	o := s.objects[path]
	var given any
	if len(body) > 0 && json.Unmarshal(body, &given) != nil {
		return 400, "the body is no JSON"
	}
	switch {
	case p.sub == "token":
		return s.mints(p, given)
	case r.Method == http.MethodPost:
		in, _ := given.(Object)
		name, _ := field(in, "metadata", "name").(string)
		if s.objects[p.collection+"/"+name] != nil {
			return 409, fmt.Sprintf("%s %q already exists", p.resource, name)
		}
		return 201, s.add(p.collection+"/"+name, in)
	case p.name == "":
		return 200, s.list(p, r)
	case o == nil:
		return 404, fmt.Sprintf("%s %q not found", p.resource, p.name)
	case r.Method == http.MethodGet && p.sub == "scale":
		return 200, scale(o)
	case r.Method == http.MethodGet:
		return 200, o
	case r.Method == http.MethodDelete:
		in, _ := given.(Object)
		if err := holds(o, Object{"metadata": in["preconditions"]}); err != "" {
			return 409, err
		}
		delete(s.objects, path)
		s.recreate(p, o)
		return 200, o
	}
	return s.patch(p, path, o, r.Header.Get("Content-Type"), given)
}

func (s *Server) mints(p at, given any) (int, any) {
	in, _ := given.(Object)
	ref, _ := field(in, "spec", "boundObjectRef").(Object)
	seconds, _ := field(in, "spec", "expirationSeconds").(float64)
	name, _ := ref["name"].(string)
	switch held := s.objects[secrets+"/"+name]; {
	case seconds < 600:
		return 422, "may not specify a duration less than 10 minutes"
	case ref["kind"] != "Secret" || held == nil || field(held, "metadata", "uid") != ref["uid"]:
		return 409, "the bound object is not there"
	}
	ends := time.Now().Add(time.Duration(seconds) * time.Second)
	token := s.token(grant{p.name, name, ref["uid"].(string), ends})
	return 201, Object{"kind": "TokenRequest", "apiVersion": "authentication.k8s.io/v1", "spec": in["spec"], "status": Object{"token": token, "expirationTimestamp": ends.UTC().Format(time.RFC3339)}}
}

func (s *Server) list(p at, r *http.Request) any {
	items := []any{}
	labels, node := r.URL.Query().Get("labelSelector"), strings.TrimPrefix(r.URL.Query().Get("fieldSelector"), "spec.nodeName=")
	for _, path := range slices.Sorted(maps.Keys(s.objects)) {
		o, q := s.objects[path], place(path)
		has, _ := field(o, "metadata", "labels").(Object)
		fits := q.resource == p.resource && (p.namespace == "" || q.namespace == p.namespace) && (node == "" || field(o, "spec", "nodeName") == node)
		for _, l := range strings.Split(labels, ",") {
			if k, v, ok := strings.Cut(l, "="); ok && has[k] != v {
				fits = false
			}
		}
		if fits {
			items = append(items, o)
		}
	}
	return Object{"kind": "List", "apiVersion": "v1", "metadata": Object{"resourceVersion": strconv.Itoa(s.n)}, "items": items}
}

func scale(o Object) Object {
	m, spec := child(o, "metadata"), Object{}
	if n := field(o, "spec", "replicas"); n != 0.0 { // which the server leaves out
		spec["replicas"] = n
	}
	return Object{"kind": "Scale", "apiVersion": "autoscaling/v1", "metadata": Object{"name": m["name"], "namespace": m["namespace"], "uid": m["uid"], "resourceVersion": m["resourceVersion"]},
		"spec": spec, "status": Object{"replicas": field(o, "status", "replicas")}}
}

// holds compares the preconditions of a write with the object, as the store does.
func holds(o, given Object) string {
	for _, k := range []string{"uid", "resourceVersion"} {
		if v := field(given, "metadata", k); v != nil && v != field(o, "metadata", k) {
			return "the object has been modified; please apply your changes to the latest version and try again"
		}
	}
	return ""
}

func (s *Server) patch(p at, path string, o Object, media string, given any) (int, any) {
	next := clone(o)
	switch in := given.(type) {
	case Object:
		if media != "application/merge-patch+json" {
			return 415, "the media type is not that of the patch"
		}
		if p.sub == "scale" {
			in = Object{"metadata": in["metadata"], "spec": Object{"replicas": field(in, "spec", "replicas")}}
		}
		merge(next, clone(in))
	case []any:
		if media != "application/json-patch+json" {
			return 415, "the media type is not that of the patch"
		}
		for _, op := range in {
			do, _ := op.(Object)
			keys := strings.Split(strings.TrimPrefix(fmt.Sprint(do["path"]), "/"), "/")
			parent, last := next, keys[len(keys)-1]
			for _, k := range keys[:len(keys)-1] {
				parent = child(parent, k)
			}
			switch do["op"] {
			case "test":
				if !reflect.DeepEqual(parent[last], do["value"]) {
					return 422, "the server rejected our request due to an error in our request"
				}
			case "replace":
				parent[last] = do["value"]
			default:
				return 422, "no such operation"
			}
		}
	}
	if err := holds(o, next); err != "" {
		return 409, err
	}
	if !reflect.DeepEqual(next, o) {
		s.objects[path] = next
		s.changed(p, next)
	}
	if p.sub == "scale" {
		return 200, scale(next)
	}
	return 200, next
}

func (s *Server) changed(p at, o Object) {
	m := child(o, "metadata")
	g, _ := m["generation"].(float64)
	m["generation"] = g + 1
	s.settle(p, o)
}

// settle does what the controllers do with a workload that changed, and gives the object its version.
func (s *Server) settle(p at, o Object) {
	defer func() { s.n++; child(o, "metadata")["resourceVersion"] = strconv.Itoa(s.n) }()
	spec, st := child(o, "spec"), child(o, "status")
	if s.idle || !slices.Contains([]string{"deployments", "statefulsets", "daemonsets"}, p.resource) {
		return
	}
	st["observedGeneration"] = field(o, "metadata", "generation")
	if p.resource == "daemonsets" {
		st["desiredNumberScheduled"], st["updatedNumberScheduled"], st["numberAvailable"] = 2.0, 2.0, 2.0
		return
	}
	for _, k := range []string{"replicas", "updatedReplicas", "readyReplicas", "availableReplicas"} {
		st[k] = spec["replicas"]
	}
	if p.resource == "deployments" {
		s.revise(p, o)
	}
}

// revise gives a Deployment the ReplicaSet of its template, an earlier one or a new one, as the newest
// revision.
func (s *Server) revise(p at, o Object) {
	template := child(child(o, "spec"), "template")
	var mine Object
	last := 0.0
	sets := strings.TrimSuffix(p.collection, "deployments") + "replicasets/"
	for path, rs := range s.objects {
		owners, _ := field(rs, "metadata", "ownerReferences").([]any)
		if !strings.HasPrefix(path, sets) || len(owners) != 1 || owners[0].(Object)["uid"] != field(o, "metadata", "uid") {
			continue
		}
		n, _ := strconv.ParseFloat(fmt.Sprint(child(child(rs, "metadata"), "annotations")["deployment.kubernetes.io/revision"]), 64)
		last = max(last, n)
		t := clone(child(child(rs, "spec"), "template"))
		delete(child(child(t, "metadata"), "labels"), "pod-template-hash")
		w := clone(template)
		child(child(w, "metadata"), "labels")
		if reflect.DeepEqual(t, w) {
			mine = rs
		}
	}
	if mine == nil || fmt.Sprint(last) != child(child(mine, "metadata"), "annotations")["deployment.kubernetes.io/revision"] {
		last++
	}
	if mine == nil {
		s.n++
		hash := fmt.Sprintf("%06x", 0xabc000+s.n)
		t := clone(template)
		child(child(t, "metadata"), "labels")["pod-template-hash"] = hash
		labels := clone(child(child(t, "metadata"), "labels"))
		mine = Object{"metadata": Object{"labels": labels, "ownerReferences": []any{Object{"kind": "Deployment", "apiVersion": "apps/v1", "name": p.name, "uid": field(o, "metadata", "uid"), "controller": true}}},
			"spec": Object{"template": t}}
		s.add(sets+p.name+"-"+hash, mine)
	}
	for _, x := range []Object{mine, o} {
		child(child(x, "metadata"), "annotations")["deployment.kubernetes.io/revision"] = fmt.Sprint(last)
	}
}

// recreate gives the owner of a pod another one.
func (s *Server) recreate(p at, pod Object) {
	owners, _ := field(pod, "metadata", "ownerReferences").([]any)
	if s.idle || p.resource != "pods" || len(owners) == 0 {
		return
	}
	again, name := clone(pod), p.name
	if owners[0].(Object)["kind"] != "StatefulSet" {
		name = name[:strings.LastIndex(name, "-")+1] + strings.ToLower(rand.Text()[:5])
	}
	s.add(p.collection+"/"+name, again)
}

func merge(into, from Object) {
	for k, v := range from {
		if v == nil {
			delete(into, k)
		} else if in, ok := v.(Object); ok {
			merge(child(into, k), in)
		} else {
			into[k] = v
		}
	}
}

// child returns the object at k of o, which it makes where there is none.
func child(o Object, k string) Object {
	c, ok := o[k].(Object)
	if !ok {
		c = Object{}
		o[k] = c
	}
	return c
}

// field returns what is at keys, or nil.
func field(o Object, keys ...string) any {
	for _, k := range keys[:len(keys)-1] {
		o, _ = o[k].(Object)
	}
	return o[keys[len(keys)-1]]
}

func clone(o Object) (out Object) {
	raw, err := json.Marshal(o)
	if err == nil {
		err = json.NewDecoder(bytes.NewReader(raw)).Decode(&out)
	}
	if err != nil {
		panic(err)
	}
	return out
}
