// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// SecretReference reads an unresolved launcher reference or its exact spelling in an edit.
func SecretReference(v any) (string, bool) {
	var name string
	switch x := v.(type) {
	case launch.Ref:
		if x.Scheme != "secret" {
			return "", false
		}
		name = x.Name
	case string:
		s, ok := strings.CutPrefix(x, "${secret:")
		if !ok || !strings.HasSuffix(s, "}") {
			return "", false
		}
		name = s[:len(s)-1]
	}
	if len(name) == 0 || len(name) > 128 {
		return "", false
	}
	for i, c := range name {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && strings.ContainsRune("._-", c)) {
			return "", false
		}
	}
	return name, true
}

// ConfigDigest hashes the typed config tree as the launcher does for a row's revision.
func ConfigDigest(config any) string {
	stamp := sha256.Sum256(configBytes(nil, config))
	return hex.EncodeToString(stamp[:])
}

func configBytes(out []byte, v any) []byte {
	text := func(b []byte, s string) []byte { return append(binary.AppendUvarint(b, uint64(len(s))), s...) }
	switch v := v.(type) {
	case nil:
		return append(out, 'n')
	case bool:
		if v {
			return append(out, 't')
		}
		return append(out, 'f')
	case int:
		return configBytes(out, int64(v))
	case int64:
		return binary.BigEndian.AppendUint64(append(out, 'i'), uint64(v))
	case float64:
		if v == 0 {
			v = 0 // fold negative zero
		}
		return binary.BigEndian.AppendUint64(append(out, 'd'), math.Float64bits(v))
	case launch.Ref:
		return text(text(append(out, 'r'), v.Scheme), v.Name)
	case string:
		if name, ok := SecretReference(v); ok {
			return configBytes(out, launch.Ref{Scheme: "secret", Name: name})
		}
		return text(append(out, 's'), v)
	case []any:
		out = binary.AppendUvarint(append(out, 'l'), uint64(len(v)))
		for _, x := range v {
			out = configBytes(out, x)
		}
		return out
	case map[string]any:
		out = binary.AppendUvarint(append(out, 'm'), uint64(len(v)))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			out = configBytes(text(out, k), v[k])
		}
		return out
	}
	return append(out, 'n') // not a launcher tree value
}

type configSchema map[string]any

func schemaOf(raw []byte) configSchema {
	var s configSchema
	_ = json.Unmarshal(raw, &s)
	return s
}

func (s configSchema) sub(key string) configSchema {
	props, _ := s["properties"].(map[string]any)
	if p, ok := props[key].(map[string]any); ok {
		return p
	}
	more, _ := s["additionalProperties"].(map[string]any)
	return more
}

func (s configSchema) items() configSchema {
	x, _ := s["items"].(map[string]any)
	return x
}

func (s configSchema) secret() bool { return s[SecretMark] == true }

// ReferenceErrors checks submitted or restored values for reference syntax and secret marks.
// A partial config, as in Set, checks only the keys it supplies.
func ReferenceErrors(config any, schema []byte) map[string]string {
	out := map[string]string{}
	walkConfig(config, schemaOf(schema), nil, func(v any, schema configSchema, path []string) bool {
		if _, ok := SecretReference(v); ok {
			return false
		}
		if schema.secret() {
			out[fieldPath(path)] = "Write a complete secret reference."
			return false
		}
		s, text := v.(string)
		_, ref := v.(launch.Ref)
		if ref || text && strings.Contains(s, "${") {
			out[fieldPath(path)] = "Only complete secret references are allowed."
		}
		return true
	})
	return out
}

func fieldPath(path []string) string { return strings.Join(path, ".") }

func walkConfig(v any, s configSchema, path []string, visit func(any, configSchema, []string) bool) {
	if !visit(v, s, path) {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			walkConfig(e, s.sub(k), append(path, k), visit)
		}
	case []any:
		for i, e := range x {
			walkConfig(e, s.items(), append(path, strconv.Itoa(i)), visit)
		}
	}
}

// SiteLayerOf projects launcher provenance without exposing a path for the ordinary layers.
func SiteLayerOf(l launch.Layer) (out SiteLayer) {
	switch l.Number {
	case 1:
		out.Layer = LayerBundle
	case 2:
		out.Layer = LayerProfile
	case 3:
		out.Layer = LayerSite
	case 4:
		file, _ := strings.CutPrefix(l.Source, "patch:")
		out.Layer, out.File = LayerPatch, "/"+strings.TrimPrefix(cmp.Or(file, l.File), "/")
	}
	return out
}

// SettingsFor projects the composed row and schema onto the Settings read, hiding marked literals.
func SettingsFor(row launch.Row, added string, schema []byte, registers []string) RowSettings {
	s := schemaOf(schema)
	props, _ := s["properties"].(map[string]any)
	config, _ := row.Config.(map[string]any)
	names := map[string]any{}
	maps.Copy(names, props)
	maps.Copy(names, config)
	out := RowSettings{
		Row: row.ID, Plugin: row.Plugin, Added: added, Enabled: row.Enabled, Schema: slices.Clone(schema),
		Fields: make([]SettingField, 0, len(names)), Digest: ConfigDigest(row.Config),
		TwoPeople: SettingsTwoPeople(row, registers),
	}
	for _, k := range slices.Sorted(maps.Keys(names)) {
		field := SettingField{Name: k}
		v, set := config[k]
		field.Set = set
		sub := s.sub(k)
		if set {
			by := row.ConfigBy
			if own, ok := row.ConfigFields[k]; ok {
				by = own
			}
			field.By = SiteLayerOf(by)
		}
		if set {
			walkConfig(v, sub, nil, func(v any, schema configSchema, _ []string) bool {
				if schema.secret() || s.secret() {
					_, ref := v.(launch.Ref)
					_, secret := SecretReference(v)
					field.Hidden = field.Hidden || !ref && !secret
				}
				return !field.Hidden
			})
			if !field.Hidden {
				field.Value, _ = json.Marshal(displayConfig(v))
			}
		}
		out.Fields = append(out.Fields, field)
	}
	return out
}

// SettingsTwoPeople reports whether the row can say who a person is.
func SettingsTwoPeople(row launch.Row, registers []string) bool {
	sensitive := func(key string) bool { return key == "identities" || key == "chatSurfaces" }
	return slices.ContainsFunc(registers, sensitive) || slices.ContainsFunc(row.Registers, sensitive)
}

func displayConfig(v any) any {
	switch x := v.(type) {
	case launch.Ref:
		return x.String()
	case float64:
		s := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0" // a subsequent Set must still read it as a float
		}
		return json.Number(s)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = displayConfig(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = displayConfig(e)
		}
		return out
	default:
		return v
	}
}
