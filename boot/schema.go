// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"maps"
	"slices"
	"strings"
)

const (
	schemaSettingsAPI    = "0.7"
	schemaSecretMark     = "x-aiops-secret"
	schemaSettingsAPIReq = "configSchema uses title, description or " + schemaSecretMark + ": requires pluginApi " + schemaSettingsAPI + " or later"
)

func hasSchemaSettingsAPI(version string) bool {
	major, minor, ok := majorMinor(version)
	wantMajor, wantMinor, _ := majorMinor(schemaSettingsAPI)
	return ok && (major > wantMajor || major == wantMajor && minor >= wantMinor)
}

// walkSchema visits subschemas, not data in defaults or examples.
func walkSchema(s map[string]any, path, name string, visit func(map[string]any, string, string)) {
	visit(s, path, name)
	props, _ := s["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(props)) {
		if sub, ok := props[name].(map[string]any); ok {
			at := path + "/" + strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
			walkSchema(sub, at, name, visit)
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		if sub, ok := s[key].(map[string]any); ok {
			walkSchema(sub, path+"/*", "", visit)
		}
	}
}

func schemaHasSettings(schema map[string]any) bool {
	found := false
	walkSchema(schema, "", "", func(s map[string]any, _, _ string) {
		for _, key := range []string{"title", "description", schemaSecretMark} {
			if _, ok := s[key]; ok {
				found = true
			}
		}
	})
	return found
}

// UnmarkedSecretFields lists the paths of the fields that are named like a credential and have no mark of one.
func UnmarkedSecretFields(schema map[string]any) (out []string) {
	walkSchema(schema, "", "", func(s map[string]any, path, name string) {
		if name == "" || s[schemaSecretMark] == true {
			return
		}
		name = strings.ToLower(name)
		for _, word := range []string{"token", "secret", "password", "passwd", "dsn", "credential", "apikey", "privatekey"} {
			if strings.Contains(name, word) {
				out = append(out, path)
				return
			}
		}
	})
	return out
}
