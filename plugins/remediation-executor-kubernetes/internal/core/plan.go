// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// args are the parameters of every action.
type args struct {
	Replicas *int64  `json:"replicas"`
	Pod      *string `json:"pod"`
}

// found is Plan.Resolved, which the approval binds to. lease-kubernetes reads it and before, and lets
// through what they say (ADR-019, the addition on the executor).
type found struct {
	UID string    `json:"uid"` // of the object that is written to: for delete-pod the pod
	To  *revision `json:"to,omitempty"`
	// ManagedBy is the label by which a GitOps controller owns the workload. That one undoes a scale and a
	// rollback when it reconciles, and whoever approves is to know (05-c3-pillars.md section 6.2).
	ManagedBy string `json:"managedBy,omitempty"`
}

// before is Plan.PreState: what the write is compared with and what a rollback goes back to.
type before struct {
	ResourceVersion string    `json:"resourceVersion"`
	Generation      int64     `json:"generation,omitempty"`
	Replicas        *int64    `json:"replicas,omitempty"`
	From            *revision `json:"from,omitempty"`
	Unschedulable   *bool     `json:"unschedulable,omitempty"`
}

// revision is one ReplicaSet of a Deployment.
type revision struct {
	ReplicaSet string `json:"replicaSet"`
	Revision   int64  `json:"revision"`
	Template   string `json:"template"` // the digest of what a write of it writes
}

// no is a refusal: the request changes nothing by coming again.
func no(what error, format string, a ...any) error {
	return fmt.Errorf("%w: %s", what, fmt.Sprintf(format, a...))
}

// check reads the parameters of the action by its schema.
func (x *executor) check(action string, raw json.RawMessage) (a args, err error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.Decode(new(any)) != io.EOF {
		return a, no(executors.ErrParams, "%s takes them by its schema and no other", action)
	}
	switch wants := (args{}); {
	case (a.Replicas != wants.Replicas) != (action == scale) || (a.Pod != wants.Pod) != (action == deletePod):
		return a, no(executors.ErrParams, "%s takes them by its schema and no other", action)
	case a.Replicas != nil && (*a.Replicas < 1 || *a.Replicas > int64(x.cfg.MaxReplicas)):
		return a, no(executors.ErrParams, "replicas must be from 1 to %d", x.cfg.MaxReplicas)
	case a.Pod != nil && !segment.MatchString(*a.Pod):
		return a, no(executors.ErrParams, "pod is no name of a pod")
	}
	return a, nil
}

func (x *executor) Plan(ctx context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	within, leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	p, err := x.plan(within, req)
	return p, x.ends(ctx, err)
}

func (x *executor) plan(ctx context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	spec, err := x.catalog.Action(req.Action)
	if err != nil {
		return nil, err
	}
	if err := spec.Takes(req.Target); err != nil {
		return nil, err
	}
	at := placeOf(req.Target)
	switch kinds := []string{"deployment", "statefulset"}; {
	case !segment.MatchString(at.name) || at.kind != "" && !segment.MatchString(at.space):
		return nil, no(executors.ErrTarget, "%s names no object of a cluster", req.Target)
	case req.Action == restart && resource(at.kind) == "", req.Action == scale && !slices.Contains(kinds, at.kind), req.Action == rollback && at.kind != "deployment":
		return nil, no(executors.ErrTarget, "%s does not take a workload of this kind", req.Action)
	}
	// Without a mechanism there is no lease, and nobody is asked to approve what cannot be done.
	kind, tenant := string(changes.KindOf(req.Target)), tenantOf(ctx)
	if !slices.ContainsFunc(x.mechs.Inventory(), func(r credentials.Registration) bool { return r.Name == kind && (r.Tenant == "" || r.Tenant == tenant) }) {
		return nil, no(executors.ErrTarget, "nothing makes a write credential for a target of the kind %q", kind)
	}
	a, err := x.reads(ctx, at.cluster)
	if err != nil {
		return nil, err
	}
	defer a.close()
	if x.cfg.RefuseManaged && (req.Action == scale || req.Action == rollback) {
		o, err := a.get(ctx, at.path())
		if by := managedBy(o); by != "" {
			return nil, no(executors.ErrTarget, "a GitOps controller owns the workload (%s) and would undo the change, which this site refuses: make it in the source", by)
		}
		if err != nil && codeOf(err) != http.StatusNotFound { // which is said below
			return nil, err
		}
	}
	// The parameters come last: whoever offers the action asks with none, and hears of the target first.
	in, err := x.check(req.Action, req.Params)
	if err != nil {
		return nil, err
	}
	f, b, blast, err := x.finds(ctx, a, req.Action, at, in)
	if codeOf(err) == http.StatusNotFound {
		return nil, no(executors.ErrTarget, "%s is not there", req.Target)
	}
	if err != nil {
		return nil, err
	}
	out := &executors.Plan{Blast: blast}
	if out.Resolved, err = json.Marshal(f); err == nil {
		out.PreState, err = json.Marshal(b)
	}
	return out, err
}

// finds reads what the action would write to.
func (x *executor) finds(ctx context.Context, a *api, action string, at place, in args) (f found, b before, blast []entity.Ref, err error) {
	if action == deletePod {
		f, b, err = findPod(ctx, a, at, *in.Pod)
		return f, b, nil, err
	}
	o, err := a.get(ctx, at.path())
	if err != nil {
		return f, b, nil, err
	}
	f.UID, b.ResourceVersion = o.Metadata.UID, o.Metadata.ResourceVersion
	switch action {
	case restart:
		b.Generation = o.Metadata.Generation
		switch {
		case o.Spec.Paused:
			err = no(executors.ErrTarget, "the rollout of the workload is paused, so a restart does nothing")
		case at.kind == "deployment" && o.Spec.Strategy.Type == "Recreate":
			err = no(executors.ErrTarget, "the Recreate strategy stops all pods before replacing them, so the restart is not rolling")
		case o.Spec.UpdateStrategy.Type == "OnDelete":
			err = no(executors.ErrTarget, "the workload replaces a pod only when that is deleted, so a restart does nothing")
		}
	case scale:
		n := o.replicas()
		b.Replicas, f.ManagedBy = &n, managedBy(o)
		if n == *in.Replicas {
			return f, b, nil, no(executors.ErrParams, "the workload has %d replicas already", n)
		}
		err = noAutoscaler(ctx, a, at)
	case rollback:
		f.ManagedBy = managedBy(o)
		if o.Spec.Paused {
			return f, b, nil, no(executors.ErrTarget, "the rollout of the workload is paused, so a rollback does nothing")
		}
		b.From, f.To, err = revisions(ctx, a, at, o)
	case cordon:
		mark := o.Spec.Unschedulable
		b.Unschedulable = &mark
		if mark {
			return f, b, nil, no(executors.ErrTarget, "the node is cordoned already")
		}
		blast, err = onNode(ctx, a, at)
	}
	return f, b, blast, err
}

// noAutoscaler refuses a workload that an autoscaler owns, which would scale it back.
func noAutoscaler(ctx context.Context, a *api, at place) error {
	all, err := a.list(ctx, "/apis/autoscaling/v2/namespaces/"+at.space+"/horizontalpodautoscalers", nil)
	if err != nil {
		return failed("the autoscalers", err)
	}
	for _, h := range all {
		if r := h.Spec.ScaleTargetRef; strings.EqualFold(r.Kind, at.kind) && r.Name == at.name {
			return no(executors.ErrTarget, "the autoscaler %s sets the replicas of the workload", h.Metadata.Name)
		}
	}
	return nil
}

// failed is an error of a read beside the target, whose absence says nothing about the target.
func failed(what string, err error) error { return errors.New(what + ": " + err.Error()) }

// The annotation with the revision of a Deployment and of its ReplicaSets, and the label that sets the pods
// of one ReplicaSet apart, which is in no template of the Deployment.
const (
	revisionAnnotation = "deployment.kubernetes.io/revision"
	hashLabel          = "pod-template-hash"
)

func revisionOf(o object) int64 {
	n, _ := strconv.ParseInt(o.Metadata.Annotations[revisionAnnotation], 10, 64)
	return n
}

// revisions returns the ReplicaSet that the Deployment runs and the one of the revision before.
func revisions(ctx context.Context, a *api, at place, d object) (from, to *revision, err error) {
	query := url.Values{}
	if s := metav1.FormatLabelSelector(d.Spec.Selector); d.Spec.Selector != nil && s != "<none>" {
		query.Set("labelSelector", s)
	}
	sets, err := a.list(ctx, strings.TrimSuffix(at.apps("replicasets", ""), "/"), query)
	if err != nil {
		return nil, nil, failed("the ReplicaSets", err)
	}
	current := revisionOf(d)
	_, now := template(d.Spec.Template)
	for _, rs := range sets {
		n, w := revisionOf(rs), rs.controller()
		if w == nil || w.UID != d.Metadata.UID || n == 0 {
			continue
		}
		_, sum := template(rs.Spec.Template)
		r := &revision{rs.Metadata.Name, n, sum}
		switch {
		case sum == now:
			// A retained ReplicaSet can match before the controller gives it the new revision.
			if n == current {
				from = r
			}
		case n < current && (to == nil || n > to.Revision):
			to = r
		}
	}
	switch {
	case from == nil || d.Status.ObservedGeneration < d.Metadata.Generation:
		return nil, nil, no(executors.ErrTarget, "the cluster has not taken up the last change of the Deployment yet")
	case to == nil:
		return nil, nil, no(executors.ErrTarget, "the Deployment has no revision before the one that it runs")
	}
	return from, to, nil
}

// template reads a pod template as a write of it writes it, with its digest.
func template(raw json.RawMessage) (map[string]any, string) {
	var t map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&t) != nil {
		return nil, ""
	}
	if m, _ := t["metadata"].(map[string]any); m != nil {
		if l, _ := m["labels"].(map[string]any); l != nil {
			delete(l, hashLabel)
		}
	}
	return t, digest(t)
}

func digest(t map[string]any) string {
	raw, _ := json.Marshal(t) // of decoded JSON: no error
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// findPod finds the pod under the workload: its controller is the workload, or a ReplicaSet of the
// workload.
func findPod(ctx context.Context, a *api, at place, name string) (f found, b before, err error) {
	pod, err := a.get(ctx, at.pod(name))
	if codeOf(err) == http.StatusNotFound {
		return f, b, no(executors.ErrParams, "there is no pod %s", name)
	}
	if err != nil {
		return f, b, err
	}
	w := pod.controller()
	is := func(w *owner) bool { return w != nil && strings.EqualFold(w.Kind, at.kind) && w.Name == at.name }
	switch {
	case w == nil:
		return f, b, no(executors.ErrParams, "no controller owns the pod %s, so nothing would bring it back", name)
	case pod.Metadata.DeletionTimestamp != "":
		return f, b, no(executors.ErrParams, "the pod %s is being deleted already", name)
	case !is(w) && w.Kind == "ReplicaSet":
		rs, err := a.get(ctx, at.apps("replicasets", w.Name))
		if err != nil {
			return f, b, failed("the ReplicaSet of the pod", err)
		}
		w = rs.controller()
	}
	if !is(w) {
		return f, b, no(executors.ErrParams, "the pod %s is not one of the workload", name)
	}
	return found{UID: pod.Metadata.UID}, before{ResourceVersion: pod.Metadata.ResourceVersion}, nil
}

// onNode are the workloads with a pod on the node that a new one of theirs may go to: a node that is
// cordoned takes none. A DaemonSet does not ask for the mark, and a Job that ends is no part of it.
func onNode(ctx context.Context, a *api, at place) (out []entity.Ref, err error) {
	pods, err := a.list(ctx, "/api/v1/pods", url.Values{"fieldSelector": {"spec.nodeName=" + at.name}})
	if err != nil {
		return nil, failed("the pods of the node", err)
	}
	for _, p := range pods {
		w := p.controller()
		if w == nil || w.Kind != "ReplicaSet" && w.Kind != "StatefulSet" {
			continue
		}
		kind, name := w.Kind, w.Name
		if hash := p.Metadata.Labels[hashLabel]; hash != "" { // a ReplicaSet of a Deployment has its name and this
			if of, ok := strings.CutSuffix(name, "-"+hash); ok {
				kind, name = "Deployment", of
			}
		}
		r, err := entity.New(entity.Workload, at.cluster, p.Metadata.Namespace, kind, name)
		if err == nil && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b entity.Ref) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

// managedBy returns the label or annotation by which a GitOps controller owns the object, or "". Whoever may
// write on the object chose the text, so what no plan may hold is a question mark.
func managedBy(o object) string {
	for _, k := range []string{"argocd.argoproj.io/instance", "argocd.argoproj.io/tracking-id", "kustomize.toolkit.fluxcd.io/name", "helm.toolkit.fluxcd.io/name"} {
		for _, in := range []map[string]string{o.Metadata.Labels, o.Metadata.Annotations} {
			if v := in[k]; v != "" {
				return k + "=" + strings.NewReplacer("\x00", "?", "\uFFFD", "?").Replace(strings.ToValidUTF8(v, "?"))
			}
		}
	}
	return ""
}
