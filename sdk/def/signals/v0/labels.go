// SPDX-License-Identifier: Apache-2.0

package signals

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// CanonicalLabels are the names that the platform reads (05-c3-pillars.md section 5.1; ADR-026).
// What names one thing in one place, and so may key an incident, comes first.
func CanonicalLabels() []string {
	return slices.Concat(identities, []string{"component", "resource", "severity"})
}

var (
	identities = []string{"service", "workload", "workload_kind", "node", "fleet_collector_id", "host_name", "host_id", "cluster", "namespace", "env"}
	// placement says where something is, and not what.
	placement = []string{"cluster", "namespace", "env"}
	// lifted are the labels of a shipped rule, which the owner alone reads.
	lifted = []string{"rule_id", "rule_pack", "signal_type", "pillar"}
	// passing are no name of a thing: they are one in many places, or change while it does not.
	passing = []string{"job", "alertname", "severity", "priority", "summary", "description", "message"}
)

// LabelMap is the label map of a family or of a tenant: rules that each give one canonical label,
// or one entity.
type LabelMap []Rule

// Rule takes the first label of From that is not empty.
type Rule struct {
	// To is a canonical label, "" where Kind is set.
	To   string   `json:"to" title:"Destination label" description:"Canonical label to write from the matched value; leave blank when setting an entity kind instead."`
	From []string `json:"from" title:"Source labels" description:"List the source label names in order; if none has a value, this rule writes nothing."`
	// Kind makes the value the name of an entity of that kind, placed by the canonical labels: a
	// host is one of the form ext.
	Kind entity.Kind `json:"kind" title:"Entity kind" description:"Entity kind, such as service or host, to name from the matched value; leave blank when writing a destination label."`
	// StripPort takes the port off the value.
	StripPort bool `json:"stripPort" title:"Strip port" description:"Remove a trailing port from the matched value; leave off to keep the value as received."`
}

// CheckDefault returns an error that matches ErrMap for a map that no family may ship.
func (m LabelMap) CheckDefault() error { return m.check(false) }

// check holds a map to the refusals of ADR-047 decision 79. perRow says that it is the map of a
// tenant for one row, the only one that may take instance for a host.
func (m LabelMap) check(perRow bool) error {
	for i, r := range m {
		bad := func(format string, a ...any) error {
			return fmt.Errorf("%w: labels[%d]: %s", ErrMap, i, fmt.Sprintf(format, a...))
		}
		host := r.Kind == entity.Host || slices.Contains([]string{"node", "fleet_collector_id", "host_name", "host_id"}, r.To)
		named := r.Kind == entity.Service || r.Kind == entity.Workload || r.To == "service" || r.To == "workload" || host
		switch {
		case (r.To == "") == (r.Kind == ""):
			return bad("it needs one of to and kind")
		case len(r.From) == 0 || slices.Contains(r.From, ""):
			return bad("it needs the names of source labels")
		case slices.Contains(lifted, r.To):
			return bad("%s is lifted from a rule that ships with the platform, and no map gives it", r.To)
		case r.To != "" && !slices.Contains(CanonicalLabels(), r.To):
			return bad("%q is no canonical label", r.To)
		case r.Kind != "" && !slices.Contains([]entity.Kind{entity.Service, entity.Host, entity.Cluster, entity.Namespace, entity.Workload, entity.Datastore, entity.Device}, r.Kind):
			return bad("%q is no kind of entity that a label can name", r.Kind)
		}
		for _, from := range r.From {
			identity := r.Kind != "" || slices.Contains(identities, r.To)
			switch {
			case identity && slices.Contains(passing, from):
				return bad("%s names no one thing, and is no source of an identity", from)
			case named && slices.Contains(placement, from):
				return bad("%s says where something is, and is no source of a service, a workload or a host", from)
			case from == "instance" && identity && !(perRow && r.Kind == entity.Host && r.StripPort):
				return bad("instance names a host in the map of a tenant for one row alone, by kind and with stripPort")
			}
		}
	}
	return nil
}

// Apply maps labels into canonical, over what is there, and returns it with the entities that the
// rules name. An entity that the canonical labels do not place is left out.
func (m LabelMap) Apply(labels, canonical map[string]string) (map[string]string, []entity.Ref) {
	out := maps.Clone(canonical)
	if out == nil {
		out = map[string]string{}
	}
	value := func(r Rule) string {
		for _, from := range r.From {
			if v := strings.TrimSpace(labels[from]); v != "" {
				if host, _, err := net.SplitHostPort(v); r.StripPort && err == nil {
					return host
				}
				return v
			}
		}
		return ""
	}
	for _, r := range m {
		if v := value(r); r.To != "" && v != "" {
			out[r.To] = v
		}
	}
	var named []entity.Ref
	for _, r := range m { // with every label in place
		if v := value(r); r.Kind != "" && v != "" {
			if ref, err := place(r.Kind, v, out); err == nil && !slices.Contains(named, ref) {
				named = append(named, ref)
			}
		}
	}
	return out, named
}

// place is the entity of kind with the name, where canonical says that it is.
func place(kind entity.Kind, name string, canonical map[string]string) (entity.Ref, error) {
	switch cluster, ns := canonical["cluster"], canonical["namespace"]; kind {
	case entity.Service:
		return ServiceOf(name, canonical)
	case entity.Host:
		return entity.New(kind, "ext", name)
	case entity.Namespace:
		return entity.New(kind, cluster, name)
	case entity.Workload:
		return entity.New(kind, cluster, ns, canonical["workload_kind"], name)
	}
	return entity.New(kind, name)
}

// ServiceOf is the reference of the service name: its scope is the environment, or else the
// cluster (05-c3-pillars.md section 5.1).
func ServiceOf(name string, canonical map[string]string) (entity.Ref, error) {
	scope := canonical["env"]
	if scope == "" {
		scope = canonical["cluster"]
	}
	return entity.New(entity.Service, scope, canonical["namespace"], name)
}

// MapKind is a kind of map that a tenant has.
type MapKind string

// The kinds of maps.
const (
	Labels        MapKind = "label"       // Map.Labels
	Severities    MapKind = "severity"    // Map.Words: a word of a sender to one of SeverityWords
	Criticalities MapKind = "criticality" // Map.Words: an entity reference to one of CriticalityWords
)

// Map is one version of a map of a tenant.
type Map struct {
	Kind    MapKind           `json:"kind"`
	Row     string            `json:"row,omitempty"` // of a label map: the row whose signals it maps, "" for all
	Version int               `json:"version"`
	Labels  LabelMap          `json:"labels,omitempty"`
	Words   map[string]string `json:"words,omitempty"`
	By      string            `json:"by,omitempty"` // who wrote it, which the provider sets
	At      time.Time         `json:"at,omitzero"`
}

// SeverityWords are the severities, the gravest first.
func SeverityWords() []string { return []string{"critical", "high", "warning", "info"} }

// CriticalityWords are what an entity can be declared, the highest first (ADR-026 decision 4). One
// that nobody declares is normal.
func CriticalityWords() []string { return []string{"critical", "high", "normal", "low"} }

// Check returns an error that matches ErrMap, or nil.
func (m Map) Check() error {
	words := map[MapKind][]string{Severities: SeverityWords(), Criticalities: CriticalityWords()}[m.Kind]
	switch {
	case m.Kind != Labels && words == nil:
		return fmt.Errorf("%w: %q is no kind of map", ErrMap, m.Kind)
	case m.Kind == Labels && m.Words != nil || m.Kind != Labels && (m.Labels != nil || m.Row != ""):
		return fmt.Errorf("%w: a label map has labels and may have a row, and no other map has either", ErrMap)
	case m.Version < 0:
		return fmt.Errorf("%w: the version is below 0", ErrMap)
	case m.Kind == Labels:
		return m.Labels.check(m.Row != "")
	}
	for _, from := range slices.Sorted(maps.Keys(m.Words)) {
		if !slices.Contains(words, m.Words[from]) {
			return fmt.Errorf("%w: %q is given %q, which is none of %v", ErrMap, from, m.Words[from], words)
		}
		if ref, err := entity.Parse(from); m.Kind == Criticalities && (err != nil || ref.KeyOnly()) {
			return fmt.Errorf("%w: %q is no reference of an entity", ErrMap, from)
		}
	}
	return nil
}

// spellings are the words of common senders for a severity, for a tenant whose map says nothing.
var spellings = map[string]string{"critical": "critical", "fatal": "critical", "emergency": "critical", "page": "critical", "high": "high", "error": "high", "major": "high",
	"warning": "warning", "warn": "warning", "medium": "warning", "minor": "warning", "info": "info", "informational": "info", "notice": "info", "low": "info", "none": "info"}

// Severity is the severity that the sender's word stands for: what the map of the tenant says,
// else what the word means in general. An alert with no word, or with one that nobody knows, is a
// warning: it is not quiet, and it pages nobody.
func (m Map) Severity(word string) string {
	word = strings.ToLower(strings.TrimSpace(word))
	for from, to := range m.Words {
		if strings.ToLower(from) == word && word != "" {
			return to
		}
	}
	if to := spellings[word]; to != "" {
		return to
	}
	return "warning"
}

// Normalized returns s with what its labels say after the default map of its family and then the
// label maps of the tenant, in their order, and with what the rule of the platform lifts. It is
// the whole of what the owner does on Normalize.
func Normalized(s Stored, family LabelMap, severity Map, tenant ...Map) Stored {
	s.Canonical, s.Entities = family.Apply(s.Labels, nil)
	s.Maps = map[string]int{}
	for _, m := range tenant {
		var named []entity.Ref
		if s.Canonical, named = m.Labels.Apply(s.Labels, s.Canonical); len(named) > 0 {
			s.Entities = named // the tenant's word goes before that of the family
		}
		if m.Version > 0 {
			s.Maps[strings.TrimSuffix(string(Labels)+"/"+m.Row, "/")] = m.Version
		}
	}
	word := s.Canonical["severity"]
	if word == "" && s.Finding != nil {
		word = s.Finding.Severity
	}
	s.Severity = severity.Severity(word)
	if severity.Version > 0 {
		s.Maps[string(Severities)] = severity.Version
	}
	delete(s.Canonical, "severity")
	s.RuleID, s.RulePack, s.SignalType, s.Pillar = s.Labels["rule_id"], s.Labels["rule_pack"], s.Labels["signal_type"], s.Labels["pillar"]
	if !slices.Contains(SignalTypes(), s.SignalType) {
		s.SignalType = "" // an unknown one is none (ADR-026 decision 3)
	}
	if s.Pillar == "" {
		s.Pillar = "incident"
	}
	if name := s.Canonical["service"]; s.Kind == Change && name != "" {
		if ref, err := ServiceOf(name, s.Canonical); err == nil && !slices.Contains(s.Targets, ref) {
			s.Targets = append(slices.Clone(s.Targets), ref)
		}
	}
	return s
}
