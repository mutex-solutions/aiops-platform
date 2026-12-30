// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

func TestSettingsHideTheWholeFieldWhenAnElementIsMarked(t *testing.T) {
	schema := []byte(`{"properties":{"list":{"items":{"properties":{"token":{"x-aiops-secret":true}}}},"float":{"type":"number"}}}`)
	row := launch.Row{Config: map[string]any{"float": float64(1), "list": []any{map[string]any{"token": "private-literal", "alongside": "second-value"}}}}
	s := SettingsFor(row, "sample/added", schema, nil)
	if len(s.Fields) != 2 || string(s.Fields[0].Value) != "1.0" || !s.Fields[1].Hidden || len(s.Fields[1].Value) != 0 {
		t.Fatal("a literal in an array element must hide its top-level setting")
	}
	row.Config.(map[string]any)["list"] = []any{map[string]any{"token": launch.Ref{Scheme: "secret", Name: "token"}}}
	s = SettingsFor(row, "sample/added", schema, nil)
	if s.Fields[1].Hidden || !strings.Contains(string(s.Fields[1].Value), "${secret:token}") {
		t.Fatal("a marked reference should still be shown as text")
	}
}

func TestWantsUsesNetworkPointersWithoutPublishingMarkedAddresses(t *testing.T) {
	schema := []byte(`{"properties":{"entries":{"additionalProperties":{"type":"string"}},"marked":{"x-aiops-secret":true}}}`)
	r := WantRow{Row: launch.Row{ID: "row", Plugin: "sample/receiver", Config: map[string]any{
		"key":     launch.Ref{Scheme: "secret", Name: "test"},
		"url":     "https://name:pass@example.test/a?key=value#fragment",
		"entries": map[string]any{"where/now": "listen.example.test:8443"},
		"marked":  "https://hidden.example.test",
	}}, Schema: schema, Network: []string{"config:/entries/where~1now", "config:/marked", "https://example.test/a", "loop.example.test"}}
	got := WantsFor([]WantRow{r})
	if len(got) != 1 || !slices.Equal(got[0].To, []string{"https://example.test/a", "listen.example.test:8443", "loop.example.test"}) {
		t.Fatal("the addresses should contain only unmarked destinations without credentials")
	}
}

func TestReferencePolicyMessagesDoNotIncludeValues(t *testing.T) {
	schema := []byte(`{"properties":{"marked":{"additionalProperties":{"x-aiops-secret":true}}}}`)
	fields := ReferenceErrors(map[string]any{
		"env": "${env:private-example}", "file": "${file:private-example}", "flag": "${flag:private-example}",
		"mixed": "${secret:private-example}/suffix", "marked": map[string]any{"token": "private-example"},
		"ok": "${secret:private-example}",
	}, schema)
	err := &FieldError{Row: "row", Fields: fields}
	encoded, _ := json.Marshal(err)
	if len(fields) != 5 || fields["marked.token"] == "" || strings.Contains(err.Error(), "private-example") || strings.Contains(string(encoded), "private-example") {
		t.Fatal("reference errors should name the field without quoting what it holds")
	}
	for _, message := range fields {
		if strings.Contains(message, "private-example") {
			t.Fatal("a field message disclosed its value")
		}
	}
}
