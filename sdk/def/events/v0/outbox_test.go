// SPDX-License-Identifier: Apache-2.0

package events_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
)

// Outbox is a namespace that a provider can declare, each of its functions is granted to
// one role of a provider, and its SQL and the constants name one schema and one channel.
func TestOutboxIsADeclarableNamespace(t *testing.T) {
	entries, err := durable.Spec{DefinitionOwned: []durable.DefinitionOwned{{Key: events.Key, Namespace: events.Outbox}}}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if e := entries[0].(map[string]any); e["key"] != "events" || e["name"] != "events_outbox" || e["version"] != int64(1) {
		t.Errorf("the manifest entry is %v", e)
	}
	last := events.Outbox.Steps[len(events.Outbox.Steps)-1].Functions
	if !strings.Contains(last, "pg_notify('"+events.Doorbell+"'") {
		t.Errorf("no function rings the doorbell %s", events.Doorbell)
	}
	var made, granted []string
	for _, m := range regexp.MustCompile(`CREATE OR REPLACE FUNCTION (\w+)\.(\w+)\(`).FindAllStringSubmatch(last, -1) {
		if m[1] != events.OutboxName {
			t.Errorf("function %s is made in the schema %s", m[2], m[1])
		}
		made = append(made, m[2])
	}
	for _, f := range slices.Concat(events.Outbox.Caller.Execute, events.Outbox.Maintain.Execute) {
		name, _, _ := strings.Cut(f, "(")
		granted = append(granted, name)
	}
	slices.Sort(made)
	slices.Sort(granted)
	if !slices.Equal(made, granted) {
		t.Errorf("the SQL makes %v and the two roles of a provider execute %v", made, granted)
	}
}
