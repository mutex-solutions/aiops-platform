// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	kjson "k8s.io/apimachinery/pkg/util/json"

	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/readtool"
)

// asTable asks the API server for the table that it prints for people: a few cells for an object, and
// nothing of the values that the tool withholds.
const asTable = "application/json;as=Table;v=v1;g=meta.k8s.io"

// read is one call on its way.
type read struct {
	args
	ctx     context.Context
	cluster *cluster
	kind    kind
	now     time.Time
	since   time.Time
	until   time.Time
	over    []string // the note on fields that the operation does not take
}

// at is the name of an object with its namespace.
func at(namespace, name string) string { return strings.TrimPrefix(namespace+"/"+name, "/") }

// within says in words which namespace a call reads.
func within(namespace string) string {
	if namespace == "" {
		return "all namespaces"
	}
	return "the namespace " + namespace
}

// nothing is the body of an answer that found nothing, with why.
func nothing(why string) string { return tools.Nothing + "\n" + why }

func number(n int64) string { return strconv.FormatInt(n, 10) }

// errAnswer is an answer of the cluster that is not what its API gives.
var errAnswer = errors.New("the answer of the cluster is not what its API gives")

func decode(raw []byte, v any) error {
	if json.Unmarshal(raw, v) != nil {
		return errAnswer
	}
	return nil
}

// object reads the object in raw, a number with no fraction as an integer.
func object(raw []byte) (obj map[string]any, err error) {
	if kjson.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, errAnswer
	}
	return obj, nil
}

func (r *read) get() (answer, error) {
	a := answer{asked: "get " + r.Kind + " " + at(r.Namespace, r.Name)}
	raw, err := r.cluster.get(r.ctx, r.kind, r.Namespace, r.Name, "", "", nil)
	if errors.Is(err, errGone) {
		a.body = nothing("There is no such object.")
		return a, nil
	}
	if err != nil {
		return a, err
	}
	obj, err := object(raw)
	if err != nil {
		return a, err
	}
	withhold(obj)
	a.body, a.notes = text(obj)
	return a, nil
}

func (r *read) list() (answer, error) {
	a := answer{asked: "list " + r.Kind}
	if !r.kind.wide {
		a.asked += " in " + within(r.Namespace)
	}
	match, err := labels.ValidatedSelectorFromSet(r.Selector)
	if err != nil {
		return a, refuse("The selector holds a name or a value that no label has.")
	}
	if !match.Empty() {
		a.asked += " with " + match.String()
	}
	raw, err := r.cluster.get(r.ctx, r.kind, r.Namespace, "", "", asTable, map[string]string{"labelSelector": match.String(), "limit": number(r.Limit)})
	if err != nil {
		return a, err
	}
	var t metav1.Table
	if kjson.Unmarshal(raw, &t) != nil || t.Kind != "Table" {
		return a, errors.New("the cluster does not give a table of its objects")
	}
	// The API server bounds the list, and one that does not is held to the limit here.
	if int64(len(t.Rows)) > r.Limit {
		t.Rows, t.Continue = t.Rows[:r.Limit], "more"
	}
	if len(t.Rows) == 0 {
		a.body = tools.Nothing
		return a, nil
	}
	all := !r.kind.wide && r.Namespace == ""
	var head []string
	if all {
		head = append(head, "Namespace")
	}
	for _, c := range t.ColumnDefinitions {
		head = append(head, c.Name)
	}
	lines := []string{strings.Join(head, " | ")}
	for _, row := range t.Rows {
		var cells []string
		if all {
			var of struct{ Metadata struct{ Namespace string } }
			_ = json.Unmarshal(row.Object.Raw, &of)
			cells = append(cells, of.Metadata.Namespace)
		}
		for _, c := range row.Cells {
			cells = append(cells, oneLine(fmt.Sprint(c)))
		}
		lines = append(lines, strings.Join(cells, " | "))
	}
	a.body = strings.Join(lines, "\n")
	if t.Continue != "" {
		more := "more"
		if t.RemainingItemCount != nil {
			more = number(*t.RemainingItemCount) + " more"
		}
		a.notes = append(a.notes, fmt.Sprintf("The first %d are shown, and the cluster has %s. Name a namespace or a selector.", len(t.Rows), more))
	}
	return a, nil
}

// event is what the tool reads of an Event of the core API.
type event struct {
	Metadata                      metav1.ObjectMeta
	InvolvedObject                struct{ Kind, Namespace, Name, UID string }
	Source                        struct{ Host string }
	Type, Reason, Message, Action string
	Count                         int64
	EventTime                     metav1.MicroTime
	FirstTimestamp, LastTimestamp metav1.Time
	Series                        *struct {
		Count            int64
		LastObservedTime metav1.MicroTime
	}
}

// last is when e was seen last. A client writes one of the times or another.
func (e *event) last() time.Time {
	out := e.LastTimestamp.Time
	seen := []time.Time{e.EventTime.Time}
	if e.Series != nil {
		seen = append(seen, e.Series.LastObservedTime.Time)
	}
	for _, t := range seen {
		if t.After(out) {
			out = t
		}
	}
	if out.IsZero() {
		out = e.Metadata.CreationTimestamp.Time
	}
	return out.UTC()
}

// says is e on one line, without its time.
func (e *event) says() string {
	times := e.Count
	if e.Series != nil {
		times = max(times, e.Series.Count)
	}
	line := fmt.Sprintf("%s %s %s %s", cmp.Or(e.Type, "Normal"), e.InvolvedObject.Kind, at(e.InvolvedObject.Namespace, e.InvolvedObject.Name), e.Reason)
	if times > 1 {
		line += fmt.Sprintf(" (%d times)", times)
	}
	return line + ": " + oneLine(e.Message)
}

// events reads every event that matches and sorts them here: the API gives them by name and a page of
// it holds any of them, so a limit in the request would leave out the newest.
func (r *read) events() (answer, error) {
	a := answer{asked: "events in " + within(r.Namespace), from: r.since, to: r.now}
	params := map[string]string{}
	if r.Name != "" {
		a.asked += " about " + r.Name
		params["fieldSelector"] = fields.OneTermEqualSelector("involvedObject.name", r.Name).String()
	}
	a.asked += " since " + r.since.Format(time.RFC3339)
	raw, err := r.cluster.get(r.ctx, kinds()["Event"], r.Namespace, "", "", "", params)
	if err != nil {
		return a, err
	}
	var list struct{ Items []event }
	if err := decode(raw, &list); err != nil {
		return a, err
	}
	found := slices.DeleteFunc(list.Items, func(e event) bool { return e.last().Before(r.since) })
	if len(found) == 0 {
		a.body = nothing("The cluster keeps an event for an hour by default.")
		return a, nil
	}
	slices.SortStableFunc(found, func(a, b event) int { return b.last().Compare(a.last()) })
	if more := int64(len(found)) - r.Limit; more > 0 {
		found = found[:r.Limit]
		a.notes = append(a.notes, fmt.Sprintf("The newest %d are shown, and the cluster has %d older ones in this time.", r.Limit, more))
	}
	var lines []string
	for _, e := range found {
		lines = append(lines, e.last().Format(time.RFC3339)+" "+e.says())
	}
	a.body = strings.Join(lines, "\n")
	return a, nil
}

// maxLine is the bytes of one line, as the telemetry logs tool has it.
const maxLine = 2 << 10

// oneLine is s on one line and with no control that the answer could enact.
func oneLine(s string) string {
	s, _ = readtool.OneLine(strings.Join(strings.Fields(s), " "), maxLine)
	return s
}

func (r *read) logs() (answer, error) {
	a := answer{asked: "logs of the pod " + at(r.Namespace, r.Pod), from: r.since, to: r.now}
	params := map[string]string{"container": r.Container, "sinceTime": r.since.Format(time.RFC3339), "timestamps": "true",
		"tailLines": number(r.Limit + 1), "limitBytes": number(r.cluster.most)} // one line more, to know that there are more
	if r.Container != "" {
		a.asked += ", container " + r.Container
	}
	if r.Previous {
		a.asked, params["previous"] = a.asked+", before its last restart", "true"
	}
	a.asked += ", since " + r.since.Format(time.RFC3339)
	raw, err := r.cluster.get(r.ctx, kinds()["Pod"], r.Namespace, r.Pod, "log", "", params)
	if errors.Is(err, errGone) {
		a.body = nothing("There is no such pod.")
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if int64(len(raw)) >= r.cluster.most {
		a.notes = append(a.notes, fmt.Sprintf("The log is cut at %d bytes, and its newest lines are missing. Ask for fewer lines.", len(raw)))
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if more := int64(len(lines)) - r.Limit; more > 0 {
		lines = lines[more:]
		a.notes = append(a.notes, fmt.Sprintf("The last %d lines are shown, and the log has more in this time.", r.Limit))
	}
	cut := 0
	for i, line := range lines {
		var short bool
		if lines[i], short = readtool.OneLine(line, maxLine); short {
			cut++
		}
	}
	if cut > 0 {
		a.notes = append(a.notes, fmt.Sprintf("%d lines are longer than %d bytes and are cut there.", cut, maxLine))
	}
	if a.body = strings.Join(lines, "\n"); a.body == "" {
		a.body = nothing("The log has no line in this time.")
	}
	return a, nil
}

// revision is what rollout reads of a ReplicaSet or a ControllerRevision.
type revision struct {
	Metadata metav1.ObjectMeta
	Revision int64
	Spec     struct {
		Replicas *int64
		Template template
	}
	Status struct{ Replicas, ReadyReplicas int64 }
	Data   struct{ Spec struct{ Template template } }
}

// template is what rollout shows of a pod template.
type template struct {
	Spec struct{ InitContainers, Containers []container }
}

type container struct {
	Name, Image string
	Resources   map[string]any
}

// The annotations by which a Deployment counts its ReplicaSets, and in which a person says why.
const (
	revisionNote = "deployment.kubernetes.io/revision"
	causeNote    = "kubernetes.io/change-cause"
)

func (r *read) rollout() (answer, error) {
	a := answer{asked: "rollout of " + r.Kind + " " + at(r.Namespace, r.Name)}
	children, ok := map[string]kind{"Deployment": kinds()["ReplicaSet"], "StatefulSet": controllerRevision(), "DaemonSet": controllerRevision()}[r.Kind]
	if !ok {
		return a, refuse("A %s has no rollout. A Deployment, a StatefulSet and a DaemonSet have one.", r.Kind)
	}
	raw, err := r.cluster.get(r.ctx, r.kind, r.Namespace, r.Name, "", "", nil)
	if errors.Is(err, errGone) {
		a.body = nothing("There is no such object.")
		return a, nil
	}
	if err != nil {
		return a, err
	}
	var of struct {
		Metadata metav1.ObjectMeta
		Spec     struct{ Selector *metav1.LabelSelector }
	}
	obj, err := object(raw)
	if err == nil {
		err = decode(raw, &of)
	}
	if err != nil {
		return a, err
	}
	match, err := metav1.LabelSelectorAsSelector(of.Spec.Selector)
	if err != nil {
		return a, errors.New("the selector of the object does not parse")
	}
	withhold(obj)
	if spec, ok := obj["spec"].(map[string]any); ok {
		delete(spec, "template") // it is that of a revision
	}
	a.body, a.notes = text(obj)

	raw, err = r.cluster.get(r.ctx, children, r.Namespace, "", "", "", map[string]string{"labelSelector": match.String()})
	var no *denied
	if errors.As(err, &no) { // the object alone still says how far the rollout is
		a.notes = append(a.notes, "The revisions are not shown. "+no.Error())
		return a, nil
	}
	var list struct{ Items []revision }
	if err == nil {
		err = decode(raw, &list)
	}
	if err != nil {
		return a, err
	}
	own := slices.DeleteFunc(list.Items, func(v revision) bool {
		return !slices.ContainsFunc(v.Metadata.OwnerReferences, func(o metav1.OwnerReference) bool { return o.UID == of.Metadata.UID })
	})
	slices.SortStableFunc(own, func(a, b revision) int { return cmp.Compare(b.number(), a.number()) })
	lines := []string{"revisions, the newest first:"}
	for _, v := range own {
		lines = append(lines, v.line())
	}
	if len(own) == 0 {
		lines = []string{"It has no revision yet."}
	}
	a.body += strings.Join(lines, "\n")
	return a, nil
}

func (v *revision) number() int64 {
	if n, err := strconv.ParseInt(v.Metadata.Annotations[revisionNote], 10, 64); err == nil {
		return n
	}
	return v.Revision
}

// line is one revision: when it was made, what runs of it, and what it runs.
func (v *revision) line() string {
	out := fmt.Sprintf("- revision %d, %s, made %s", v.number(), v.Metadata.Name, v.Metadata.CreationTimestamp.UTC().Format(time.RFC3339))
	pods := v.Spec.Template
	if v.Spec.Replicas != nil {
		out += fmt.Sprintf(", %d of %d ready", v.Status.ReadyReplicas, *v.Spec.Replicas)
	} else {
		pods = v.Data.Spec.Template
	}
	if why := v.Metadata.Annotations[causeNote]; why != "" {
		out += ", because: " + shown(why)
	}
	for _, c := range slices.Concat(pods.Spec.InitContainers, pods.Spec.Containers) {
		out += fmt.Sprintf("\n  %s: image %s", c.Name, c.Image)
		for _, part := range []string{"requests", "limits"} {
			if of, ok := c.Resources[part].(map[string]any); ok && len(of) > 0 {
				out += ", " + part + " " + strings.Trim(strings.TrimPrefix(fmt.Sprint(of), "map"), "[]") // sorted by its keys
			}
		}
	}
	return out
}
