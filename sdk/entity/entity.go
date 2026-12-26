// SPDX-License-Identifier: Apache-2.0

// Package entity is the entity reference <kind>:<id>: the correlation key, the change
// target and the plan target, and from P2 the estate key (07-c4-plugin-sdk.md §4.6;
// 00-decisions.md §8.1). It is a library, with no lifecycle and no registration.
package entity

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Kind is the kind of a reference. The list is closed (ADR-025).
type Kind string

const (
	Service   Kind = "service" // the first seven name an estate entity
	Host      Kind = "host"
	Cluster   Kind = "cluster"
	Namespace Kind = "namespace"
	Workload  Kind = "workload"
	Datastore Kind = "datastore"
	Device    Kind = "device"
	Unmapped  Kind = "unmapped" // the last three are key-only: a correlation key, never an entity or a target
	Control   Kind = "control"
	Storm     Kind = "storm"
)

// counts says how many parts the id of each kind has (04-c3-agent-fleet-gateway.md §2.8;
// 09-c3-estate-and-troubleshooting.md §2.1; ADR-025). A later kind is added there first, and no
// form changes, since the string is a key that is stored.
var counts = map[Kind][]int{
	Service:   {3},    // scope, namespace, name; the scope and the namespace may be empty
	Host:      {2, 3}, // see hostForms
	Cluster:   {1},    // name
	Namespace: {2},    // cluster, name
	Workload:  {4},    // cluster, namespace, workload kind, name
	Datastore: {1, 2}, // the declared name, or system and address
	Device:    {1},    // the declared target name
	Unmapped:  {1},    // alert fingerprint
	Control:   {1},    // control id
	Storm:     {1},    // start time, or "unmapped" for the overflow incident
}

// hostForms gives the number of parts of a host by its first part: agent/<collector id>,
// k8s/<cluster>/<node> and ext/<value>.
var hostForms = map[string]int{"agent": 2, "k8s": 3, "ext": 2}

// HostForms returns the first part of each form that the id of a host has, sorted.
func HostForms() []string { return slices.Sorted(maps.Keys(hostForms)) }

// MaxRef is the most bytes of a reference as String writes it. It is a key of tables,
// whose index takes no entry above 2,704 bytes, and a label that a sender chose can have any length (ADR-025).
const MaxRef = 1 << 10

// Ref is comparable and always canonical. Its only constructors are New and Parse
// (UnmarshalText calls Parse); the zero value means "no reference".
type Ref struct{ s string }

// workloads are the kinds that a cluster has for what runs a pod, and for the pod, in its own spelling. Some
// senders of labels write them in lower case, and one object is one reference (ADR-025).
var workloads = []string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "ReplicationController", "Job", "CronJob", "Pod"}

// New builds the reference of kind with the identifying parts, each spelled as its label spells it, but
// for the kind of a workload that a cluster has, which is spelled as there. It refuses an unknown kind, a
// number of parts that the kind does not have, and an empty part, but for the scope of a service that has
// neither an environment nor a cluster and the namespace of one that ships none (ADR-025 decision 3), and
// a reference above MaxRef.
func New(kind Kind, parts ...string) (Ref, error) {
	want, ok := counts[kind]
	if !ok {
		return Ref{}, fmt.Errorf("entity: unknown kind %q", kind)
	}
	if !slices.Contains(want, len(parts)) || kind == Host && hostForms[parts[0]] != len(parts) {
		return Ref{}, fmt.Errorf("entity: %q is no id of a %s", parts, kind)
	}
	esc := make([]string, len(parts))
	for i, p := range parts {
		if p == "" && !(kind == Service && i < 2) {
			return Ref{}, fmt.Errorf("entity: part %d of the id %q of a %s is empty", i+1, parts, kind)
		}
		if kind == Workload && i == 2 {
			if at := slices.IndexFunc(workloads, func(is string) bool { return strings.EqualFold(is, p) }); at >= 0 {
				p = workloads[at]
			}
		}
		esc[i] = url.PathEscape(p)
	}
	r := Ref{string(kind) + ":" + strings.Join(esc, "/")}
	if len(r.s) > MaxRef {
		return Ref{}, fmt.Errorf("entity: the id of a %s has %d bytes as a reference, and %d are the most", kind, len(r.s), MaxRef)
	}
	return r, nil
}

// Parse reads what String prints and refuses every other spelling of it, so one entity has
// one string.
func Parse(s string) (Ref, error) {
	kind, id, ok := strings.Cut(s, ":")
	if !ok {
		return Ref{}, fmt.Errorf("entity: %q is not <kind>:<id>", s)
	}
	parts := strings.Split(id, "/")
	for i, p := range parts {
		var err error
		if parts[i], err = url.PathUnescape(p); err != nil {
			return Ref{}, fmt.Errorf("entity: %q: %w", s, err)
		}
	}
	r, err := New(Kind(kind), parts...)
	if err != nil {
		return Ref{}, err
	}
	if r.s != s {
		return Ref{}, fmt.Errorf("entity: %q is not canonical: write %q", s, r.s)
	}
	return r, nil
}

// String returns the canonical form, "" for the zero value.
func (r Ref) String() string { return r.s }

// Kind returns the kind, "" for the zero value.
func (r Ref) Kind() Kind {
	kind, _, _ := strings.Cut(r.s, ":")
	return Kind(kind)
}

// Parts returns the identifying parts decoded, nil for the zero value.
func (r Ref) Parts() []string {
	_, id, ok := strings.Cut(r.s, ":")
	if !ok {
		return nil
	}
	parts := strings.Split(id, "/")
	for i, p := range parts {
		parts[i], _ = url.PathUnescape(p) // New escaped it
	}
	return parts
}

// KeyOnly reports whether r keys an incident and names no entity, so that nothing may take
// it as a target.
func (r Ref) KeyOnly() bool {
	k := r.Kind()
	return k == Unmapped || k == Control || k == Storm
}

// MarshalText returns the canonical form. The zero value is an error, since Parse reads
// back no empty string: a JSON field that may hold no reference is tagged omitzero.
func (r Ref) MarshalText() ([]byte, error) {
	if r.s == "" {
		return nil, fmt.Errorf("entity: no reference to write")
	}
	return []byte(r.s), nil
}

// UnmarshalText is Parse.
func (r *Ref) UnmarshalText(b []byte) error {
	v, err := Parse(string(b))
	if err != nil {
		return err
	}
	*r = v
	return nil
}
