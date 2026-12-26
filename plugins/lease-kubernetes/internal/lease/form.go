// SPDX-License-Identifier: Apache-2.0

package lease

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// restartedFrom is the annotation of a pod template that a restart writes: the resource version that the
// workload had, which no other write of it has (ADR-019, the addition on the executor).
const restartedFrom = "aiops/restarted-from"

// form is the one write that a lease lets through. Its body is made here from the plan, and an executor
// gives what the plan cannot know alone: the resource version that a rollback found, and the template
// of which the plan has the digest.
type form struct {
	account, method, path, media string
	version                      string // of the object, where the plan fixes it
	template                     string // the digest of the template, where the write has one
	body                         func(version string, template any) any
}

// revision is one ReplicaSet in a plan.
type revision struct {
	Template string `json:"template"` // the SHA-256 of its pod template with no label pod-template-hash, in hex
}

// planned is what the row reads of a plan: that of params, resolved and preState which a write is made of.
type planned struct {
	params struct {
		Replicas *int64 `json:"replicas"`
		Pod      string `json:"pod"`
	}
	resolved struct {
		UID string   `json:"uid"`
		To  revision `json:"to"`
	}
	before struct {
		ResourceVersion string   `json:"resourceVersion"`
		Replicas        *int64   `json:"replicas"`
		Unschedulable   bool     `json:"unschedulable"`
		From            revision `json:"from"`
	}
}

// segment is the form of the name of an object, so no name leads a path of the API elsewhere.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var segment = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// resource is the collection of a kind of workload that an action of the catalogue writes to, or "".
func resource(kind string) string {
	switch kind {
	case "deployment", "statefulset", "daemonset":
		return kind + "s"
	}
	return ""
}

// formOf is the table of ADR-019 decisions 2 and 7: the account, the path and the body of each action
// on the target of the plan, and of its rollback.
func formOf(p changes.Plan, rollback bool) (f form, err error) {
	bad := func(what string) (form, error) {
		return form{}, fmt.Errorf("lease-kubernetes: no lease for %q on %s: %s", p.Action, p.Target, what)
	}
	var in planned
	for _, x := range []struct {
		raw  json.RawMessage
		into any
	}{{p.Params, &in.params}, {p.Resolved, &in.resolved}, {p.PreState, &in.before}} {
		if len(x.raw) > 0 && json.Unmarshal(x.raw, x.into) != nil {
			return bad("the plan is none of an action on a cluster")
		}
	}
	uid := in.resolved.UID
	if uid == "" || in.before.ResourceVersion == "" {
		return bad("the plan does not say which object it found")
	}
	if !rollback {
		f.version = in.before.ResourceVersion
	}
	meta := func(version string) object { return object{"uid": uid, "resourceVersion": version} }
	f.method, f.media = http.MethodPatch, "application/merge-patch+json"
	parts, onNode := p.Target.Parts(), changes.KindOf(p.Target) == "host:k8s"
	if onNode && p.Action == "cordon-node" {
		name := parts[2]
		if !segment.MatchString(name) {
			return bad("the name is none of a node")
		}
		f.account, f.path = "lease-cordon", "/api/v1/nodes/"+name
		mark := !rollback || in.before.Unschedulable
		f.body = func(version string, _ any) any {
			return object{"metadata": meta(version), "spec": object{"unschedulable": mark}}
		}
		return f, nil
	}
	if p.Target.Kind() != entity.Workload {
		return bad("the action does not take this target")
	}
	space, kind, name := parts[1], strings.ToLower(parts[2]), parts[3]
	if !segment.MatchString(space) || !segment.MatchString(name) {
		return bad("the names are none of a workload")
	}
	path := "/apis/apps/v1/namespaces/" + space + "/" + resource(kind) + "/" + name
	scales := kind == "deployment" || kind == "statefulset"
	switch {
	case p.Action == "rollout-restart" && !rollback && resource(kind) != "":
		f.account, f.path = "lease-restart", path
		f.body = func(version string, _ any) any {
			return object{"metadata": meta(version), "spec": object{"template": object{"metadata": object{"annotations": object{restartedFrom: version}}}}}
		}
	case p.Action == "scale" && scales:
		n := in.params.Replicas
		if rollback {
			n = in.before.Replicas
		}
		if n == nil || *n < 0 {
			return bad("the plan does not say how many replicas")
		}
		f.account, f.path = "lease-scale", path+"/scale"
		f.body = func(version string, _ any) any {
			return object{"metadata": meta(version), "spec": object{"replicas": *n}}
		}
	case p.Action == "rollback-replicaset" && kind == "deployment":
		f.account, f.path, f.media, f.template = "lease-rollback", path, "application/json-patch+json", in.resolved.To.Template
		if rollback {
			f.template = in.before.From.Template
		}
		if f.template == "" {
			return bad("the plan does not say which template")
		}
		f.body = func(version string, template any) any {
			return []any{object{"op": "test", "path": "/metadata/uid", "value": uid}, object{"op": "replace", "path": "/metadata/resourceVersion", "value": version},
				object{"op": "replace", "path": "/spec/template", "value": template}}
		}
	case p.Action == "delete-pod" && !rollback:
		if !segment.MatchString(in.params.Pod) {
			return bad("the plan names no pod")
		}
		f.account, f.method, f.path, f.media = "lease-delete-pod", http.MethodDelete, "/api/v1/namespaces/"+space+"/pods/"+in.params.Pod, "application/json"
		f.body = func(version string, _ any) any {
			return object{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": meta(version)}
		}
	default:
		return bad("it is none of the catalogue for this target")
	}
	return f, nil
}

// admits returns the body to send for req: nothing for the get of the object, and for the write the form
// as it is made here. It returns errOutside for every other request. The address of req does not
// matter, since the client sends to the cluster of the lease alone.
func (f form) admits(req *http.Request, body []byte) ([]byte, error) {
	if req.URL.EscapedPath() != f.path || req.URL.RawQuery != "" || req.Method != http.MethodGet && req.Method != f.method {
		return nil, fmt.Errorf("%w: %s of another path", errOutside, req.Method)
	}
	if req.Method == http.MethodGet {
		if len(body) > 0 {
			return nil, fmt.Errorf("%w: a GET with a body", errOutside)
		}
		return nil, nil
	}
	given, err := decode(body)
	if err != nil || req.Header.Get("Content-Type") != f.media {
		return nil, fmt.Errorf("%w: a body of another form", errOutside)
	}
	version, template := f.version, any(nil)
	if version == "" {
		version, _ = find(given, "resourceVersion").(string)
	}
	if f.template != "" {
		if template = find(given, "/spec/template"); digest(template) != f.template {
			return nil, fmt.Errorf("%w: a template that is not the one of the plan", errOutside)
		}
	}
	made, err := json.Marshal(f.body(version, template))
	if err != nil {
		return nil, err
	}
	want, err := decode(made)
	if err != nil || version == "" || !reflect.DeepEqual(given, want) {
		return nil, fmt.Errorf("%w: a body that the plan does not say", errOutside)
	}
	return made, nil
}

// find returns what a merge patch has under the key of its metadata, or a JSON patch as the value for the
// path that ends in key.
func find(given any, key string) any {
	switch x := given.(type) {
	case object:
		m, _ := x["metadata"].(object)
		return m[key]
	case []any:
		for _, op := range x {
			if o, _ := op.(object); o != nil {
				if p, _ := o["path"].(string); strings.HasSuffix(p, key) {
					return o["value"]
				}
			}
		}
	}
	return nil
}

// digest is the SHA-256 of a pod template as encoding/json writes it, in hex.
func digest(template any) string {
	raw, err := json.Marshal(template)
	if _, ok := template.(object); !ok || err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func decode(raw []byte) (v any, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&v); err == nil && d.More() {
		err = errors.New("there is more than one value")
	}
	return v, err
}
