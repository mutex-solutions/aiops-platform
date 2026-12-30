// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// Manifest is the part of a kept or release manifest that settings reads.
type Manifest struct {
	ID                 string
	Schema             []byte
	Network, Registers []string
}

// ManifestOf reads a manifest's schema and destinations without returning any of its text in an error.
func ManifestOf(data []byte) (Manifest, error) {
	var m struct {
		ID           string
		ConfigSchema map[string]any `yaml:"configSchema"`
		Capabilities struct{ Network []string }
		Registers    []struct{ Key string }
	}
	bad := func() (Manifest, error) {
		return Manifest{}, fmt.Errorf("%w: cannot read the plugin's settings manifest", def.ErrRefused)
	}
	if yaml.Unmarshal(data, &m) != nil {
		return bad()
	}
	owner, name, _ := strings.Cut(m.ID, "/")
	if !def.BundleName(owner) || len(owner) > 128 || !def.BundleName(name) || len(name) > 128 {
		return bad()
	}
	out := Manifest{ID: m.ID, Network: m.Capabilities.Network}
	if m.ConfigSchema != nil {
		var err error
		if out.Schema, err = json.Marshal(m.ConfigSchema); err != nil {
			return bad()
		}
	}
	for _, r := range m.Registers {
		if r.Key == "" {
			return bad()
		}
		out.Registers = append(out.Registers, r.Key)
	}
	return out, nil
}

// Validate checks the composed tree against the same schema dialect the SDK uses. Reference policy,
// separate from schema validation, is checked on the values being written with def.ReferenceErrors.
func Validate(row string, config any, schema []byte) error {
	bad := func() error {
		return &def.FieldError{Row: row, Fields: map[string]string{"": "Cannot validate the plugin's config schema."}}
	}
	s := map[string]any{}
	if len(schema) != 0 && (json.Unmarshal(schema, &s) != nil || s == nil) {
		return bad()
	}
	if config == nil {
		config = map[string]any{} // the SDK treats an absent row config as an empty object
	}
	paths := map[string]schemaPath{}
	config = validationTree(config, s, "config", "", false, paths)
	data, err := json.Marshal(validatorSchema(s))
	if err != nil {
		return bad()
	}
	v, err := plugin.NewValidator(data)
	if err != nil {
		return bad()
	}
	err = v.Validate(config)
	if err == nil {
		return nil
	}
	problems := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		problems = joined.Unwrap()
	}
	fields := map[string]string{}
	for _, problem := range problems {
		prefix, detail, _ := strings.Cut(problem.Error(), ": ")
		p := paths[prefix]
		if p.deferPattern && strings.HasPrefix(detail, "want ") {
			continue // the resolver, and then the boot validator, see the actual string
		}
		fields[p.path] = "This value does not match the config schema."
	}
	if len(fields) == 0 {
		return nil
	}
	return &def.FieldError{Row: row, Fields: fields}
}

// The SDK returns text, not structured paths. Encode user keys in both trees so
// punctuation in a key cannot confuse its path separator with any error text.
func validatorKey(key string) string { return "k" + hex.EncodeToString([]byte(key)) }

func validatorSchema(s map[string]any) map[string]any {
	out := make(map[string]any, len(s))
	for k, v := range s {
		switch k {
		case def.SecretMark, "title", "description":
			continue // annotations understood by settings, not constraints of the SDK
		case "properties":
			if m, ok := v.(map[string]any); ok {
				props := make(map[string]any, len(m))
				for name, sub := range m {
					props[validatorKey(name)] = sub
					if own, ok := sub.(map[string]any); ok {
						props[validatorKey(name)] = validatorSchema(own)
					}
				}
				v = props
			}
		case "items", "additionalProperties":
			if m, ok := v.(map[string]any); ok {
				v = validatorSchema(m)
			}
		}
		out[k] = v
	}
	return out
}

type schemaPath struct {
	path         string
	deferPattern bool
}

func validationTree(v any, s map[string]any, key, path string, marked bool, paths map[string]schemaPath) any {
	marked = marked || s[def.SecretMark] == true
	p := schemaPath{path: path}
	defer func() { paths[key] = p }()
	_, resolvedAtBoot := v.(launch.Ref)
	if _, secret := def.SecretReference(v); resolvedAtBoot || secret {
		_, pattern := s["pattern"]
		p.deferPattern = pattern && (s["type"] == nil || s["type"] == "string")
		return ""
	}
	childPath := func(k string) string {
		if marked {
			return path // no part of a literal in the marked field appears in a refusal
		}
		if path == "" {
			return k
		}
		return path + "." + k
	}
	switch x := v.(type) {
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		more, _ := s["additionalProperties"].(map[string]any)
		out := make(map[string]any, len(x))
		for k, value := range x {
			sub, _ := props[k].(map[string]any)
			if sub == nil {
				sub = more
			}
			ek := validatorKey(k)
			out[ek] = validationTree(value, sub, key+"."+ek, childPath(k), marked, paths)
		}
		return out
	case []any:
		sub, _ := s["items"].(map[string]any)
		out := make([]any, len(x))
		for i, e := range x {
			n := strconv.Itoa(i)
			out[i] = validationTree(e, sub, key+"."+n, childPath(n), marked, paths)
		}
		return out
	case int:
		return int64(x)
	default:
		return v
	}
}
