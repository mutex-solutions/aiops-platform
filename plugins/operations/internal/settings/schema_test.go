// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func TestValidateUsesSDKSchemaWithoutQuotingValues(t *testing.T) {
	schema := []byte(`{
		"type":"object", "title":"Example", "additionalProperties":false,
		"properties":{
			"number":{"type":"integer","minimum":800,"maximum":900},
			"floating":{"type":"integer"},
			"with: punctuation":{"type":"array","items":{"type":"boolean"}},
			"auth":{"type":"object","description":"Authentication","additionalProperties":{
				"type":"string","pattern":"^ok$","x-aiops-secret":true}},
			"markedMap":{"type":"object","x-aiops-secret":true,"additionalProperties":false},
			"wrongRefType":{"type":"boolean"}
		}
	}`)
	cfg := map[string]any{
		"number":            int64(7654321),
		"floating":          87654.3,
		"with: punctuation": []any{"array-sentinel"},
		"auth":              map[string]any{"token": "literal-sentinel"},
		"markedMap":         map[string]any{"hidden-key-sentinel": "nested-sentinel"},
		"wrongRefType":      launch.Ref{Scheme: "secret", Name: "ref-sentinel"},
		"unknown":           "unknown-sentinel",
	}
	const message = "This value does not match the config schema."
	want := map[string]string{"number": message, "floating": message, "with: punctuation.0": message,
		"auth.token": message, "markedMap": message, "wrongRefType": message, "unknown": message}
	err := Validate("row", cfg, schema)
	var fe *def.FieldError
	if !errors.As(err, &fe) || !errors.Is(err, def.ErrUsage) || fe.Row != "row" || !maps.Equal(fe.Fields, want) {
		t.Fatal("schema errors did not appear at the expected config paths")
	}
	serialized, _ := json.Marshal(fe)
	for _, text := range append([]string{err.Error(), string(serialized)}, slicesOfMessages(fe.Fields)...) {
		for _, value := range []string{"7654321", "87654.3", "800", "900", "^ok$", "sentinel"} {
			if strings.Contains(text, value) {
				t.Fatal("a schema refusal exposed a value or SDK diagnostic")
			}
		}
	}
}

func slicesOfMessages(fields map[string]string) []string {
	out := make([]string, 0, len(fields))
	for _, text := range fields {
		out = append(out, text)
	}
	return out
}

func TestValidateReferenceStringsWithoutLookingUpValues(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{
		"auth":{"type":"string","pattern":"^abc$","x-aiops-secret":true},
		"older":{"type":"string","pattern":"^abc$"}}}`)
	if err := Validate("row", map[string]any{
		"auth":  "${secret:valid}",
		"older": launch.Ref{Scheme: "env", Name: "AIOPS_OLDER"},
	}, schema); err != nil {
		t.Fatal("the unresolved strings should not be matched against a value pattern")
	}
	if err := Validate("row", nil, schema); err != nil {
		t.Fatal("an absent config should validate like an empty object")
	}
	for _, invalid := range []string{`{"schema-sentinel":true}`, `{"type":"schema-sentinel"}`, `{"pattern":"[schema-sentinel"}`} {
		err := Validate("row", map[string]any{}, []byte(invalid))
		var fe *def.FieldError
		if !errors.As(err, &fe) || fe.Fields[""] == "" || strings.Contains(err.Error(), "sentinel") {
			t.Fatal("an unreadable schema should return a static whole-config refusal")
		}
	}
}

func TestManifestOfReadsMetadataAndScrubsMalformedYAML(t *testing.T) {
	m, err := ManifestOf([]byte(`id: sample/receiver
registers: [{key: identities, major: 0}]
capabilities: {network: ['config:/url', 'example.test']}
configSchema:
  type: object
  properties:
    url: {type: string, description: An endpoint}
    token: {type: string, x-aiops-secret: true}
`))
	if err != nil || m.ID != "sample/receiver" || len(m.Network) != 2 || len(m.Registers) != 1 ||
		m.Registers[0] != "identities" || !strings.Contains(string(m.Schema), `"x-aiops-secret":true`) {
		t.Fatal("a manifest should return the schema, registers and network entries")
	}
	for _, text := range []string{"id: manifest-sentinel", "id: sample/receiver\nconfigSchema: manifest-sentinel"} {
		if _, err := ManifestOf([]byte(text)); !errors.Is(err, def.ErrRefused) || strings.Contains(err.Error(), "sentinel") {
			t.Fatal("a manifest refusal should carry no input")
		}
	}
}
