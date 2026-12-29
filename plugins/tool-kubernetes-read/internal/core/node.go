// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

// placed is what the operation node reads of a pod: its name and when its containers ran, and nothing of its spec.
type placed struct {
	Metadata metav1.ObjectMeta
	Status   struct{ InitContainerStatuses, ContainerStatuses, EphemeralContainerStatuses []ran }
}

// ran is a container with its last two runs.
type ran struct {
	Name             string
	RestartCount     int64
	State, LastState phase
}

// phase is a run of a container, or neither of the two while it waits for one. The message of an end is not read: it may
// be the last lines of a log.
type phase struct {
	Running    *struct{ StartedAt metav1.Time }
	Terminated *struct {
		Reason                string
		ExitCode              int64
		StartedAt, FinishedAt metav1.Time
	}
}

// moment is something that happened on a node.
type moment struct {
	at   time.Time
	says string
}

// moments are the starts and the ends of the containers of p, those of one container the oldest first.
func (p *placed) moments() (out []moment) {
	for _, c := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses, p.Status.EphemeralContainerStatuses) {
		who, restarts := fmt.Sprintf("Pod %s, container %s: ", at(p.Metadata.Namespace, p.Metadata.Name), c.Name), c.RestartCount
		for _, run := range []phase{c.State, c.LastState} { // the newest first, each with one restart less
			var from time.Time
			switch {
			case run.Terminated != nil:
				from = run.Terminated.StartedAt.Time
				out = append(out, moment{run.Terminated.FinishedAt.Time, who + fmt.Sprintf("ended, %s, exit code %d", oneLine(cmp.Or(run.Terminated.Reason, "no reason given")), run.Terminated.ExitCode)})
			case run.Running != nil:
				from = run.Running.StartedAt.Time
			default:
				continue
			}
			says := "started"
			if restarts > 0 {
				says = fmt.Sprintf("restarted (restart %d)", restarts)
			}
			out, restarts = append(out, moment{from, who + says}), restarts-1
		}
	}
	slices.Reverse(out)
	return out
}

// told reports whether e is a start or an end on the node name. The kubelet of the node says those of its containers.
func (e *event) told(name string) bool {
	return e.Source.Host == name && slices.Contains([]string{"Started", "Killing", "Preempting", "Evicted", "SystemOOM", "Rebooted"}, e.Reason)
}

// node reads what started, ended or restarted on a node: from the state of the pods that are there, and from the events of the
// kubelet what that state does not have, such as the start of a pod that is gone.
func (r *read) node() (answer, error) {
	a := answer{asked: fmt.Sprintf("starts and ends on the node %s from %s to %s", r.Name, r.since.Format(time.RFC3339), r.until.Format(time.RFC3339)), from: r.since, to: r.until,
		notes: []string{"Of a container the cluster keeps the last two runs, and of a pod that is gone the events alone, for an hour by default."}}
	raw, err := r.cluster.get(r.ctx, kinds()["Pod"], "", "", "", "", map[string]string{"fieldSelector": fields.OneTermEqualSelector("spec.nodeName", r.Name).String()})
	var pods struct{ Items []placed }
	if err == nil {
		err = decode(raw, &pods)
	}
	if err != nil {
		return a, err
	}
	var found []moment
	there := map[string]bool{}
	for _, p := range pods.Items {
		there[string(p.Metadata.UID)], found = true, append(found, p.moments()...)
	}
	raw, err = r.cluster.get(r.ctx, kinds()["Event"], "", "", "", "", map[string]string{"fieldSelector": "source=kubelet"})
	var list struct{ Items []event }
	if err == nil {
		err = decode(raw, &list)
	}
	var no refusal
	if errors.As(err, &no) { // the pods alone still say the most
		a.notes = append(a.notes, "The events are not read. "+string(no))
	} else if err != nil {
		return a, err
	}
	for _, e := range list.Items {
		if e.told(r.Name) && (e.Reason != "Started" || !there[e.InvolvedObject.UID]) {
			found = append(found, moment{e.last(), e.says()})
		}
	}
	found = slices.DeleteFunc(found, func(m moment) bool { return m.at.Before(r.since) || m.at.After(r.until) })
	switch {
	case len(found) == 0 && len(pods.Items) == 0:
		a.body = nothing("No pod is on a node of this name.")
		return a, nil
	case len(found) == 0:
		a.body = nothing("Nothing started or ended on the node in this time.")
		return a, nil
	}
	slices.SortStableFunc(found, func(a, b moment) int { return a.at.Compare(b.at) })
	if more := int64(len(found)) - r.Limit; more > 0 {
		found = found[more:]
		a.notes = append(a.notes, fmt.Sprintf("The last %d are shown, and the node has %d earlier ones in this time.", r.Limit, more))
	}
	lines := make([]string, len(found))
	for i, m := range found {
		lines[i] = m.at.UTC().Format(time.RFC3339) + " " + m.says
	}
	a.body = strings.Join(lines, "\n")
	return a, nil
}
