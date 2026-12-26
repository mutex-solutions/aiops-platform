// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
)

// restartedFrom is the annotation of a pod template that a restart writes: the resource version that the
// workload had. No other write of it has that one, so it says whose restart is there.
const restartedFrom = "aiops/restarted-from"

const (
	mergePatch = "application/merge-patch+json"
	jsonPatch  = "application/json-patch+json"
)

type fields = map[string]any

// planned is a plan of the row as it reads its own.
type planned struct {
	place
	action string
	undo   bool // go back to b
	in     args
	f      found
	b      before
}

func (x *executor) read(p changes.Plan) (w planned, err error) {
	spec, err := x.catalog.Action(p.Action)
	if err == nil {
		err = spec.Takes(p.Target)
	}
	if err != nil {
		return w, err
	}
	w = planned{place: placeOf(p.Target), action: p.Action, undo: p.RollbackOf != ""}
	if w.in, err = x.check(p.Action, p.Params); err != nil {
		return w, err
	}
	if json.Unmarshal(p.Resolved, &w.f) != nil || json.Unmarshal(p.PreState, &w.b) != nil || w.f.UID == "" || w.b.ResourceVersion == "" ||
		w.action == scale && w.b.Replicas == nil || w.action == rollback && (w.f.To == nil || w.b.From == nil) || w.action == cordon && w.b.Unschedulable == nil {
		return w, fmt.Errorf("%w: the plan is none of this executor", executors.ErrSpec)
	}
	return w, nil
}

// replicas, set and mark are what the write leaves: what was asked for, or for an undo what was there.
func (w planned) replicas() int64 {
	if w.undo {
		return *w.b.Replicas
	}
	return *w.in.Replicas
}

func (w planned) set() *revision {
	if w.undo {
		return w.b.From
	}
	return w.f.To
}

func (w planned) mark() bool { return !w.undo || *w.b.Unschedulable }

func (x *executor) Apply(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	return x.writeOnce(ctx, req)
}

func (x *executor) Rollback(ctx context.Context, req *executors.RollbackRequest) (*changes.Receipt, error) {
	if a, err := x.catalog.Action(req.Plan.Action); err == nil && a.Rollback == changes.Noop {
		_, leave, err := x.enter(ctx)
		defer leave()
		if err != nil {
			return nil, err
		}
		return &changes.Receipt{Ref: changes.Noop, Detail: "nothing is undone: " + a.Title + " cannot be"}, nil
	}
	return x.writeOnce(ctx, (*executors.ApplyRequest)(req))
}

func (x *executor) writeOnce(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	within, leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	r, err := x.write(within, req)
	return r, x.ends(ctx, err)
}

// refused is the error of a call that wrote nothing.
func refused(err error) error { return fmt.Errorf("%w: %w", executors.ErrRefused, err) }

// write makes the write of the plan through the lease. It looks at the object first, so a second call with
// the token finds the write of the first and makes none.
func (x *executor) write(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	w, err := x.read(req.Plan)
	if err != nil {
		return nil, refused(err)
	}
	l, err := req.Lease(ctx)
	if err != nil {
		return nil, refused(err)
	}
	if !l.Valid(time.Now()) || l.Client() == nil {
		return nil, refused(fmt.Errorf("the lease holds no client for a cluster"))
	}
	a, err := x.writes(w.cluster, l)
	if err != nil {
		return nil, refused(err)
	}
	defer a.close()
	path := w.path()
	switch w.action {
	case scale:
		path += "/scale"
	case deletePod:
		path = w.pod(*w.in.Pod)
	}
	var tpl fields
	if w.action == rollback { // which the plan holds the digest of alone
		if tpl, err = x.templateOf(ctx, w); err != nil {
			return nil, refused(err)
		}
	}
	// An undo writes on the version that it finds, and looks again where that is not the last one any
	// more. An apply writes on the version of the plan alone.
	for try := 0; ; try++ {
		o, err := a.get(ctx, path)
		if w.action == scale && o.Spec.Replicas == nil { // a Scale leaves out a count of 0, and not of 1
			o.Spec.Replicas = new(int64)
		}
		switch {
		case codeOf(err) == http.StatusNotFound && w.action == deletePod, err == nil && w.action == deletePod && (o.Metadata.UID != w.f.UID || o.Metadata.DeletionTimestamp != ""):
			return &changes.Receipt{Ref: w.f.UID, Detail: "the pod " + *w.in.Pod + " is gone"}, nil
		case err != nil:
			return nil, refused(err)
		case o.Metadata.UID != w.f.UID:
			return nil, refused(fmt.Errorf("another object has the name now"))
		case w.shows(o):
			return &changes.Receipt{Ref: o.Metadata.ResourceVersion, Detail: w.says() + ", which was there"}, nil
		}
		version := w.b.ResourceVersion
		if w.undo {
			version = o.Metadata.ResourceVersion
		}
		method, media, body := w.body(version, tpl)
		var after object
		if !l.Valid(time.Now()) {
			return nil, refused(errors.New("the lease ended before the write"))
		}
		err = a.do(ctx, method, path, nil, media, body, &after)
		switch code := codeOf(err); {
		case err == nil && w.action == deletePod:
			return &changes.Receipt{Ref: w.f.UID, Detail: w.says()}, nil
		case err == nil:
			return &changes.Receipt{Ref: after.Metadata.ResourceVersion, Detail: w.says()}, nil
		case code == http.StatusConflict && w.undo && try < 5:
		case code >= 400 && code < 500: // the cluster did not take it
			return nil, refused(err)
		default: // it may have
			return nil, err
		}
	}
}

// body is the one write of the action, as the lease knows it (ADR-019, the addition on the executor).
func (w planned) body(version string, tpl fields) (method, media string, body any) {
	meta := fields{"uid": w.f.UID, "resourceVersion": version}
	switch w.action {
	case restart:
		return http.MethodPatch, mergePatch, fields{"metadata": meta, "spec": fields{"template": fields{"metadata": fields{"annotations": fields{restartedFrom: version}}}}}
	case scale:
		return http.MethodPatch, mergePatch, fields{"metadata": meta, "spec": fields{"replicas": w.replicas()}}
	case rollback:
		return http.MethodPatch, jsonPatch, []any{fields{"op": "test", "path": "/metadata/uid", "value": w.f.UID},
			fields{"op": "replace", "path": "/metadata/resourceVersion", "value": version}, fields{"op": "replace", "path": "/spec/template", "value": tpl}}
	case deletePod:
		return http.MethodDelete, "application/json", fields{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": meta}
	}
	return http.MethodPatch, mergePatch, fields{"metadata": meta, "spec": fields{"unschedulable": w.mark()}}
}

// shows reports whether the object has what the write leaves in it, whether the pods follow or not.
func (w planned) shows(o object) bool {
	switch w.action {
	case restart:
		var t struct {
			Metadata struct{ Annotations map[string]string }
		}
		return json.Unmarshal(o.Spec.Template, &t) == nil && t.Metadata.Annotations[restartedFrom] == w.b.ResourceVersion
	case scale:
		return o.replicas() == w.replicas()
	case rollback:
		_, sum := template(o.Spec.Template)
		return sum == w.set().Template
	case cordon:
		return o.Spec.Unschedulable == w.mark()
	}
	return false
}

// says is what the write did, for the timeline.
func (w planned) says() string {
	switch w.action {
	case restart:
		return "the rollout is restarted"
	case scale:
		return fmt.Sprintf("the workload is scaled to %d replicas", w.replicas())
	case rollback:
		return fmt.Sprintf("the Deployment runs the template of %s, revision %d", w.set().ReplicaSet, w.set().Revision)
	case deletePod:
		return "the pod " + *w.in.Pod + " is deleted"
	}
	return fmt.Sprintf("the node has the mark unschedulable %v", w.mark())
}

// templateOf reads the template that a rollback writes from its ReplicaSet, with the read credential: the
// lease is for the Deployment alone.
func (x *executor) templateOf(ctx context.Context, w planned) (fields, error) {
	a, err := x.reads(ctx, w.cluster)
	if err != nil {
		return nil, err
	}
	defer a.close()
	rs, err := a.get(ctx, w.apps("replicasets", w.set().ReplicaSet))
	if err != nil {
		return nil, err
	}
	t, sum := template(rs.Spec.Template)
	if sum != w.set().Template {
		return nil, fmt.Errorf("the ReplicaSet %s has not the template of the plan any more", w.set().ReplicaSet)
	}
	return t, nil
}

func (x *executor) Verify(ctx context.Context, req *executors.ReadbackRequest) (*executors.Readback, error) {
	within, leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	w, err := x.read(req.Plan)
	if err != nil {
		return nil, err
	}
	there, detail, err := x.verify(within, w)
	if ended := x.ends(ctx, err); err != nil && ended != err {
		return nil, ended
	}
	switch {
	case err != nil:
		return &executors.Readback{State: executors.Unreadable, Detail: err.Error()}, nil
	case there:
		return &executors.Readback{State: executors.Applied, Detail: detail}, nil
	}
	return &executors.Readback{State: executors.NotApplied, Detail: detail}, nil
}

// verify reads the object back: the rollout is complete, the replicas are at the target, the node has its
// mark, the pod is gone (05-c3-pillars.md section 5.6).
func (x *executor) verify(ctx context.Context, w planned) (there bool, detail string, err error) {
	a, err := x.reads(ctx, w.cluster)
	if err != nil {
		return false, "", err
	}
	defer a.close()
	path := w.path()
	if w.action == deletePod {
		path = w.pod(*w.in.Pod)
	}
	o, err := a.get(ctx, path)
	gone := codeOf(err) == http.StatusNotFound || err == nil && o.Metadata.UID != w.f.UID
	switch {
	case err != nil && !gone:
		return false, "", err
	case w.action == deletePod && gone:
		return true, "the pod " + *w.in.Pod + " is gone", nil
	case w.action == deletePod:
		return false, "the pod " + *w.in.Pod + " is still there", nil
	case gone:
		return false, "the object of the plan is not there any more", nil
	case !w.shows(o):
		return false, "the object does not show the write", nil
	case w.action == cordon:
		return true, w.says(), nil
	}
	done, detail := o.rolledOut(w.kind)
	return done, w.says() + ": " + detail, nil
}

// rolledOut reports whether the pods of the workload are those of its template and all there, by the
// fields that kubectl rollout status reads.
func (o object) rolledOut(kind string) (bool, string) {
	s, n := o.Status, o.replicas()
	updated, ready := s.UpdatedReplicas, s.AvailableReplicas
	want, others := n, s.Replicas-n
	switch kind {
	case "statefulset":
		want, ready = max(n-o.Spec.UpdateStrategy.RollingUpdate.Partition, 0), s.ReadyReplicas
		if o.Spec.UpdateStrategy.Type == "OnDelete" {
			want = 0
		}
	case "daemonset":
		n = s.DesiredNumberScheduled
		want, others, updated, ready = n, 0, s.UpdatedNumberScheduled, s.NumberAvailable
	}
	detail := fmt.Sprintf("%d of %d pods are up to date and %d are ready", updated, n, ready)
	return s.ObservedGeneration >= o.Metadata.Generation && updated >= want && others <= 0 && ready >= n, detail
}
