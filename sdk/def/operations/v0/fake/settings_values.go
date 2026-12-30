// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	ops "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func settingFault(row, field, text string) error {
	return &ops.FieldError{Row: row, Fields: map[string]string{field: text}}
}

func (f *Fake) settingsEdit(q ops.RowConfig, old keptSetting, back map[string]keptSetting, schema []byte) (keptSetting, error) {
	check := func(v any) error {
		if faults := ops.ReferenceErrors(v, schema); len(faults) != 0 {
			return &ops.FieldError{Row: q.Row, Fields: faults}
		}
		return nil
	}
	if back != nil {
		x := back[q.Row]
		if x.config.whole || len(x.config.values) != 0 {
			return x, check(x.config.values)
		}
		return x, nil
	}
	if q.Config != "" {
		if len(q.Set) != 0 || len(q.Unset) != 0 {
			return old, settingFault(q.Row, "", "Use either a whole config or field edits.")
		}
		if len(q.Config) > 1<<20 {
			return old, settingFault(q.Row, "", "The config is too large.")
		}
		var config map[string]any
		var err error
		if f.cfg.DecodeConfig != nil && !json.Valid([]byte(q.Config)) {
			config, err = f.cfg.DecodeConfig(q.Config)
		} else {
			var v any
			v, err = jsonSetting(q.Config, 1)
			config, _ = v.(map[string]any)
		}
		if err != nil || config == nil {
			return old, settingFault(q.Row, "", "Give one YAML mapping without anchors, tags or repeated keys.")
		}
		old.config = rowConfig{whole: true, values: config}
		return old, check(config)
	}
	if len(q.Set) == 0 && len(q.Unset) == 0 {
		return old, nil
	}
	values, size := map[string]any{}, 0
	for _, k := range slices.Sorted(maps.Keys(q.Set)) {
		raw := q.Set[k]
		size += len(k) + len(raw)
		if size > 1<<20 {
			return old, settingFault(q.Row, "", "The config is too large.")
		}
		if !utf8.ValidString(k) || strings.Contains(k, "${") {
			return old, settingFault(q.Row, "", "Use text field names without references.")
		}
		if slices.Contains(q.Unset, k) {
			return old, settingFault(q.Row, k, "Do not set and unset the same field.")
		}
		value, err := jsonSetting(string(raw), 2)
		if err != nil {
			return old, settingFault(q.Row, k, "Give one JSON value for this field.")
		}
		values[k] = value
	}
	if len(values) != 0 {
		if err := check(values); err != nil {
			return old, err
		}
	}
	next := make(map[string]any, len(old.config.values)+len(values))
	maps.Copy(next, old.config.values)
	for _, k := range q.Unset {
		delete(next, k)
	}
	maps.Copy(next, values)
	old.config.values = next
	return old, nil
}

var invalidSetting = errors.New("not a layer value")

func jsonSetting(text string, depth int) (any, error) {
	if len(text) > 1<<20 || !utf8.ValidString(text) || !json.Valid([]byte(text)) {
		return nil, invalidSetting
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	v, err := jsonValue(d, depth)
	if _, end := d.Token(); err == nil && end != io.EOF {
		err = invalidSetting
	}
	return v, err
}

// Read tokens so a duplicate cannot disappear into a map before validation.
func jsonValue(d *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, invalidSetting
	}
	t, err := d.Token()
	if err != nil {
		return nil, invalidSetting
	}
	switch t := t.(type) {
	case json.Delim:
		var out any
		if t == '{' {
			m := map[string]any{}
			for d.More() {
				key, _ := d.Token()
				k, ok := key.(string)
				if _, seen := m[k]; !ok || seen || strings.Contains(k, "${") {
					return nil, invalidSetting
				}
				if m[k], err = jsonValue(d, depth+1); err != nil {
					return nil, err
				}
			}
			out = m
		} else {
			list := []any{}
			for d.More() {
				v, err := jsonValue(d, depth+1)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			out = list
		}
		_, err := d.Token()
		return out, err
	case json.Number:
		if strings.ContainsAny(string(t), ".eE") {
			return t.Float64()
		}
		return t.Int64()
	case string:
		if name, ok := ops.SecretReference(t); ok {
			return launch.Ref{Scheme: "secret", Name: name}, nil
		}
	}
	return t, nil
}

// The fake checks the schema dialect without loading a plugin. Unknown keywords fail closed.
func schemaErrors(v any, raw []byte) map[string]string {
	s := map[string]any{}
	if len(raw) != 0 && (json.Unmarshal(raw, &s) != nil || s == nil) || !holdsSchema(s, true) {
		return map[string]string{"": "Cannot validate the plugin's config schema."}
	}
	if v == nil {
		v = map[string]any{}
	}
	out := map[string]string{}
	checkSchema(out, v, s, "", false)
	return out
}

func holdsSchema(s map[string]any, root bool) bool {
	for k, v := range s {
		switch k {
		case "$schema":
			if !root || v != "https://json-schema.org/draft/2020-12/schema" {
				return false
			}
		case "type":
			typ, _ := v.(string)
			if !slices.Contains([]string{"object", "array", "string", "integer", "number", "boolean"}, typ) {
				return false
			}
		case "properties":
			props, ok := v.(map[string]any)
			if !ok {
				return false
			}
			for _, sub := range props {
				if m, ok := sub.(map[string]any); !ok || !holdsSchema(m, false) {
					return false
				}
			}
		case "items", "additionalProperties":
			if _, ok := v.(bool); ok && k == "additionalProperties" {
				continue
			}
			if m, ok := v.(map[string]any); !ok || !holdsSchema(m, false) {
				return false
			}
		case "minimum", "maximum":
			if _, ok := v.(float64); !ok {
				return false
			}
		case "pattern":
			s, _ := v.(string)
			if _, err := regexp.Compile(s); s == "" || err != nil {
				return false
			}
		case "examples":
			if _, ok := v.([]any); !ok {
				return false
			}
		case "default", "title", "description", "x-aiops-tenant", "x-aiops-volatile", ops.SecretMark:
		default:
			return false
		}
	}
	return true
}

func checkSchema(out map[string]string, value any, s map[string]any, path string, marked bool) {
	const mismatch = "This value does not match the config schema."
	marked = marked || s[ops.SecretMark] == true
	child := func(k string) string {
		if marked {
			return path
		}
		if path == "" {
			return k
		}
		return path + "." + k
	}
	typ, _ := s["type"].(string)
	pattern, _ := s["pattern"].(string)
	if _, ref := value.(launch.Ref); ref {
		if typ != "" && typ != "string" {
			out[path] = mismatch
		}
		return
	}
	if _, ref := ops.SecretReference(value); ref {
		checkSchema(out, launch.Ref{}, s, path, marked)
		return
	}
	var have string
	var n float64
	switch x := value.(type) {
	case map[string]any:
		have = "object"
		if typ != "" && typ != have {
			out[path] = mismatch
			return
		}
		props, _ := s["properties"].(map[string]any)
		more, _ := s["additionalProperties"].(map[string]any)
		for k, v := range x {
			sub, ok := props[k].(map[string]any)
			if !ok {
				if s["additionalProperties"] == false {
					out[child(k)] = mismatch
					continue
				}
				sub = more
			}
			checkSchema(out, v, sub, child(k), marked)
		}
	case []any:
		have = "array"
		if typ != "" && typ != have {
			out[path] = mismatch
			return
		}
		sub, _ := s["items"].(map[string]any)
		if sub != nil {
			for i, v := range x {
				checkSchema(out, v, sub, child(strconv.Itoa(i)), marked)
			}
		}
	case string:
		have = "string"
		if pattern != "" {
			if re, err := regexp.Compile(pattern); err == nil && !re.MatchString(x) {
				out[path] = mismatch
			}
		}
	case bool:
		have = "boolean"
	case int:
		have, n = "integer", float64(x)
	case int64:
		have, n = "integer", float64(x)
	case float64:
		have, n = "number", x
	case nil:
	default:
		out[path] = mismatch
	}
	if typ != "" && have != typ && !(typ == "number" && have == "integer") {
		out[path] = mismatch
	}
	if have == "number" || have == "integer" {
		min, hasMin := s["minimum"].(float64)
		max, hasMax := s["maximum"].(float64)
		if hasMin && n < min || hasMax && n > max {
			out[path] = mismatch
		}
	}
}
