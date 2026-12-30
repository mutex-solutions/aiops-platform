// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
)

const (
	maxSettingsSchema = 128 << 10
	maxSettingFields  = 96
	maxSettingDepth   = 16
)

type settingSchema map[string]any

func schemaOf(v any) settingSchema {
	m, _ := v.(map[string]any)
	return m
}

func (s settingSchema) properties() settingSchema { return schemaOf(s["properties"]) }
func (s settingSchema) kind() string              { v, _ := s["type"].(string); return v }
func (s settingSchema) marked() bool {
	v, found := s[operations.SecretMark]
	return found && v != false // an invalid marker is not permission to keep a value
}

func parseSettingSchema(raw []byte) (settingSchema, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > maxSettingsSchema {
		return nil, false
	}
	v, err := settingJSON(raw)
	return schemaOf(v), err == nil && schemaOf(v) != nil && settingTreeDepth(v, 0)
}

func settingJSON(raw []byte) (v any, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	err = d.Decode(&v)
	if err == nil && !json.Valid(raw) {
		err = errSettingText
	}
	return v, err
}

func settingTreeDepth(v any, depth int) bool {
	if depth > maxSettingDepth {
		return false
	}
	switch v := v.(type) {
	case map[string]any:
		for _, x := range v {
			if !settingTreeDepth(x, depth+1) {
				return false
			}
		}
	case []any:
		for _, x := range v {
			if !settingTreeDepth(x, depth+1) {
				return false
			}
		}
	}
	return true
}

// hasMarked visits schema nodes, not arbitrary defaults or examples. For keywords outside the
// field table it is deliberately conservative: an opaque description is never saved on sign-in.
func hasMarked(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		if schemaOf(v).marked() {
			return true
		}
		for k, x := range v {
			var marked bool
			if k == "properties" {
				for _, child := range schemaOf(x) {
					marked = marked || hasMarked(child)
				}
			} else if k != "default" && k != "examples" {
				marked = hasMarked(x)
			}
			if marked {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, hasMarked)
	}
	return false
}

func hasMarkedSchema(s settingSchema) bool { return hasMarked(map[string]any(s)) }

const settingReference = "Use a secret name as ${secret:<name>}, not the secret itself."

func unknownSettingMarks(s settingSchema) bool {
	for k, child := range s {
		switch k {
		case "properties", "items", "additionalProperties", "default", "examples":
		default:
			if hasMarked(child) {
				return true
			}
		}
	}
	return false
}

// checkSettingValue never includes the value or an untrusted parser diagnostic in a refusal.
func checkSettingValue(s settingSchema, v any) string {
	if s.marked() {
		text, _ := v.(string)
		name, prefix := strings.CutPrefix(text, "${secret:")
		name, suffix := strings.CutSuffix(name, "}")
		if !prefix || !suffix || secrets.CheckName(name) != nil {
			return settingReference
		}
		return ""
	}
	// A mark that an unsupported schema applicator hides is not safe to accept as a literal.
	if unknownSettingMarks(s) {
		return settingReference
	}
	switch v := v.(type) {
	case string:
		if strings.Contains(v, "${env:") || strings.Contains(v, "${file:") {
			return "Settings cannot read the server's environment or files."
		}
	case map[string]any:
		for k, x := range v {
			if no := checkSettingValue(nil, k); no != "" {
				return no
			}
			child, ok := s.properties()[k]
			if !ok {
				child = s["additionalProperties"]
			}
			if no := checkSettingValue(schemaOf(child), x); no != "" {
				return no
			}
		}
	case []any:
		for _, x := range v {
			if no := checkSettingValue(schemaOf(s["items"]), x); no != "" {
				return no
			}
		}
	}
	return ""
}

//kernelcheck:allow-var an error, which nothing writes
var errSettingText = errors.New("settings: not a single JSON-compatible YAML value")

func settingYAML(text string) (any, error) {
	d := yaml.NewDecoder(strings.NewReader(text))
	var n, more yaml.Node
	if d.Decode(&n) != nil || d.Decode(&more) != io.EOF || len(n.Content) != 1 {
		return nil, errSettingText
	}
	return settingYAMLValue(n.Content[0], 0)
}

func settingYAMLValue(n *yaml.Node, depth int) (any, error) {
	if depth > maxSettingDepth || n.Anchor != "" {
		return nil, errSettingText
	}
	switch n.Kind {
	case yaml.MappingNode:
		if n.Tag != "!!map" {
			break
		}
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Anchor != "" {
				return nil, errSettingText
			}
			if _, exists := m[key.Value]; exists {
				return nil, errSettingText
			}
			v, err := settingYAMLValue(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			m[key.Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		if n.Tag != "!!seq" {
			break
		}
		out := make([]any, 0, len(n.Content))
		for _, child := range n.Content {
			v, err := settingYAMLValue(child, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str":
			return n.Value, nil
		case "!!null":
			return nil, nil
		case "!!bool":
			return strings.EqualFold(n.Value, "true"), nil
		case "!!int", "!!float":
			t := strings.ReplaceAll(n.Value, "_", "")
			if number, ok := settingNumber(t); ok && (n.Tag == "!!float" || !strings.ContainsAny(t, ".eE")) {
				return number, nil
			}
			// YAML-only hex/octal and decimal spellings use the parser's numeric decoding.
			var value any
			if n.Decode(&value) == nil {
				if b, err := json.Marshal(value); err == nil {
					if number, ok := settingNumber(string(b)); ok {
						return number, nil
					}
				}
			}
		}
	}
	return nil, errSettingText
}

func settingNumber(v string) (json.Number, bool) {
	if v == "" || !strings.ContainsRune("-0123456789", rune(v[0])) || !json.Valid([]byte(v)) {
		return "", false
	}
	return json.Number(v), true
}

func yamlSettingNode(v any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode}
	switch v := v.(type) {
	case string:
		n.Tag, n.Value = "!!str", v
	case json.Number:
		n.Tag, n.Value = "!!int", string(v)
		if strings.ContainsAny(n.Value, ".eE") {
			n.Tag = "!!float"
		}
	case bool:
		n.Tag, n.Value = "!!bool", strconv.FormatBool(v)
	case map[string]any:
		n.Kind, n.Tag = yaml.MappingNode, "!!map"
		for _, k := range slices.Sorted(maps.Keys(v)) {
			n.Content = append(n.Content, yamlSettingNode(k), yamlSettingNode(v[k]))
		}
	case []any:
		n.Kind, n.Tag = yaml.SequenceNode, "!!seq"
		for _, x := range v {
			n.Content = append(n.Content, yamlSettingNode(x))
		}
	default:
		n.Tag, n.Value = "!!null", "null"
	}
	return n
}

func printSettingYAML(n *yaml.Node) string {
	var out bytes.Buffer
	e := yaml.NewEncoder(&out)
	e.SetIndent(2)
	if e.Encode(n) != nil || e.Close() != nil {
		return ""
	}
	return out.String()
}

func settingMatches(v, other any) bool {
	a, _ := json.Marshal(v)
	b, _ := json.Marshal(other)
	return bytes.Equal(a, b)
}
