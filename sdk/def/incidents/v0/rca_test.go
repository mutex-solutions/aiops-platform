// SPDX-License-Identifier: Apache-2.0

package incidents_test

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The schema, the text and the type have the same keys, and the schema is one that a server which holds
// an answer to it takes: each object is closed and asks for all that it has.
func TestTheKeysOfTheRCA(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(incidents.RCASchema(), &schema); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(schema["properties"].(map[string]any)))
	if schema["title"] != incidents.RCAv1 || len(keys) != 8 {
		t.Errorf("the schema %v has the keys %v", schema["title"], keys)
	}
	var closed func(at string, s map[string]any)
	closed = func(at string, s map[string]any) {
		if p, ok := s["properties"].(map[string]any); ok {
			var asks []string
			for _, k := range s["required"].([]any) {
				asks = append(asks, k.(string))
			}
			if slices.Sort(asks); s["additionalProperties"] != false || !slices.Equal(asks, slices.Sorted(maps.Keys(p))) {
				t.Errorf("%s is open, or asks for %v alone", at, asks)
			}
			for k, v := range p {
				closed(at+"."+k, v.(map[string]any))
			}
		}
		if i, ok := s["items"].(map[string]any); ok {
			closed(at+"[]", i)
		}
	}
	closed("rca", schema)
	var said, typed []string
	for _, l := range strings.Split(incidents.RCAKeys, "\n")[1:] {
		k, _, _ := strings.Cut(l, ": ")
		said = append(said, k)
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[incidents.RCA]()) {
		k, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		typed = append(typed, k)
	}
	slices.Sort(said)
	if !slices.Equal(said, keys) {
		t.Errorf("the text asks for %v, and the schema for %v", said, keys)
	}
	for _, k := range keys {
		if !slices.Contains(typed, k) {
			t.Errorf("the type has no %s", k)
		}
	}
}

func TestTheNamesOfAnAlert(t *testing.T) {
	host, err := entity.New(entity.Host, "ext", "db01")
	if err != nil {
		t.Fatal(err)
	}
	service, err := entity.New(entity.Service, "prod", "shop", "other")
	if err != nil {
		t.Fatal(err)
	}
	a := incidents.Told{Said: signals.Stored{Canonical: map[string]string{"service": "cart"}, Entities: []entity.Ref{host, service}}}
	if got, want := a.Labels(), map[string]string{"service": "cart", "host": "db01"}; !maps.Equal(got, want) {
		t.Errorf("the names are %v, want %v", got, want)
	}
	if len(a.Said.Canonical) != 1 || len((incidents.Told{}).Labels()) != 0 {
		t.Error("the labels of the signal are changed, or an alert of none has some")
	}
}

// What a runbook matches is the labels and what the rule says of itself, and the scope of an incident
// begins with its first alert, opened late or not.
func TestTheTraitsAndTheScope(t *testing.T) {
	opened := time.Date(2027, 1, 12, 9, 14, 0, 0, time.UTC)
	told := func(start time.Time) incidents.Told {
		return incidents.Told{Said: signals.Stored{Signal: signals.Signal{StartsAt: start}, Canonical: map[string]string{"cluster": "prod"}, RuleID: "host-down", RulePack: "host-basics"}}
	}
	first := told(opened.Add(-time.Hour))
	if got, want := first.Traits(), map[string]string{"cluster": "prod", "rule_id": "host-down", "rule_pack": "host-basics"}; !maps.Equal(got, want) {
		t.Errorf("the traits are %v, want %v", got, want)
	}
	if len(first.Said.Canonical) != 1 {
		t.Errorf("the labels of the signal became %v", first.Said.Canonical)
	}
	key, err := entity.Parse("host:agent/n-1")
	if err != nil {
		t.Fatal(err)
	}
	r := incidents.Record{Incident: incidents.Incident{Key: key}, Entities: []entity.Ref{key}, Opened: opened}
	if s := incidents.ScopeOf(r, []incidents.Told{told(opened.Add(time.Minute)), first}); s.Key != key || len(s.Entities) != 1 || !s.Began.Equal(opened.Add(-time.Hour)) {
		t.Errorf("the scope is %+v", s)
	}
	if s := incidents.ScopeOf(r, nil); !s.Began.Equal(opened) {
		t.Errorf("the scope of an incident with no alert begins at %s", s.Began)
	}
}
