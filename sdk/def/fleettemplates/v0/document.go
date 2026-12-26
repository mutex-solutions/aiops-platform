// SPDX-License-Identifier: Apache-2.0

package fleettemplates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Document is a features document (04-c3-agent-fleet-gateway.md section 2.4).
type Document struct {
	APIVersion string             `json:"apiVersion"` // aiops/v1
	Kind       string             `json:"kind"`       // AgentFeatures
	Metadata   Metadata           `json:"metadata"`
	Features   map[string]Feature `json:"features"`
}

// Metadata selects the agents of a document.
type Metadata struct {
	Name     string   `json:"name"`
	Matchers []string `json:"matchers"` // over the attributes of an agent; none for all of them
	Priority int      `json:"priority"` // the higher wins, per feature key
}

// Feature is the block of one feature key: enabled, optIn where the template has it, and its
// fields. A value is a bool, a string, an int64, a float64, a []any or a map[string]any.
type Feature map[string]any

// The fields of a block that are the dispatcher's.
const (
	Enabled = "enabled"
	OptIn   = "optIn"
)

// MaxDocument is the size of the largest document that is read.
const MaxDocument = 64 << 10

var (
	templateName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	featureKey   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,62}$`)
	documentName = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$`)
	matcher      = regexp.MustCompile("^\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s{}!=~,\\\\\"'`]+)\\s*(=~|!~|!=|=)\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s{}!=~,\\\\\"'`]+)\\s*$")

	// reserved are the attribute names that no feature key may take.
	reserved = []string{"service", "team", "env"}
)

// ParseDocument reads doc as far as no template says more: JSON with the fields of Document
// only, its version and kind, a name, matchers in the syntax of the alert routes, and feature
// keys that are words and none of service, team and env.
func ParseDocument(doc []byte) (Document, error) {
	refuse := func(format string, a ...any) (Document, error) {
		return Document{}, fmt.Errorf("%w: %w", ErrDocument, fmt.Errorf(format, a...))
	}
	if len(doc) > MaxDocument || !utf8.Valid(doc) {
		return refuse("it is no UTF-8 text of at most %d bytes", MaxDocument)
	}
	var d Document
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return refuse("%w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return refuse("text follows the document")
	}
	if d.APIVersion != "aiops/v1" || d.Kind != "AgentFeatures" {
		return refuse("apiVersion %q and kind %q are not aiops/v1 and AgentFeatures", d.APIVersion, d.Kind)
	}
	if !documentName.MatchString(d.Metadata.Name) {
		return refuse("metadata.name %q is no name", d.Metadata.Name)
	}
	for _, m := range d.Metadata.Matchers {
		if err := checkMatcher(m); err != nil {
			return refuse("metadata.matchers %q: %w", m, err)
		}
	}
	d.Metadata.Matchers = append([]string{}, d.Metadata.Matchers...)
	features := map[string]Feature{}
	for _, key := range slices.Sorted(maps.Keys(d.Features)) {
		if !featureKey.MatchString(key) || slices.Contains(reserved, key) {
			return refuse("features.%s is no feature key", key)
		}
		block, err := tree(map[string]any(d.Features[key]))
		if err != nil {
			return refuse("features.%s: %w", key, err)
		}
		features[key] = Feature(block.(map[string]any))
	}
	d.Features = features
	return d, nil
}

// tree returns v with each json.Number as an int64, or else a float64.
func tree(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, errors.New("null is no value")
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, nil
		}
		return x.Float64()
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			var err error
			if out[i], err = tree(e); err != nil {
				return nil, err
			}
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			var err error
			if out[k], err = tree(e); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
		}
		return out, nil
	}
	return v, nil
}

// checkMatcher checks one matcher: a name, one of = != =~ !~, and a value, each bare or quoted.
func checkMatcher(m string) error {
	p := matcher.FindStringSubmatch(m)
	if p == nil {
		return errors.New("it is no matcher")
	}
	for _, i := range []int{1, 3} {
		if p[i][0] == '"' {
			s, err := strconv.Unquote(p[i])
			if err != nil {
				return err
			}
			p[i] = s
		}
	}
	if p[1] == "" {
		return errors.New("it names no attribute")
	}
	if p[2] == "=~" || p[2] == "!~" {
		_, err := regexp.Compile("^(?:" + p[3] + ")$")
		return err
	}
	return nil
}

// Check refuses, with ErrTemplate, a Spec that breaks the rules of its fields.
func (s Spec) Check() error {
	refuse := func(why string) error { return fmt.Errorf("%w: %q: %s", ErrTemplate, s.Name, why) }
	fields, err := s.fields()
	signals := []Signal{Metrics, Logs, OTLP, Profiles}
	receivers := slices.Clone(s.Receivers)
	slices.Sort(receivers)
	switch {
	case !templateName.MatchString(s.Name):
		return refuse("the name is no words in lower case joined by \"-\"")
	case s.Feature != "" && !featureKey.MatchString(s.Feature) || slices.Contains(reserved, s.Feature):
		return refuse("the feature key is no word, or a reserved name")
	case s.Feature == "" && (s.Fields != nil || s.OptIn || s.Default):
		return refuse("a template with no feature key has fields, an opt-in or a default")
	case s.Feature != "" && s.Name == SelfMonitoring:
		return refuse("no document switches it")
	case !s.Floor.Valid():
		return refuse("the floor is no tier")
	case s.OptIn && s.Floor == TierC:
		return refuse("no tier is below the floor")
	case s.Digest == "":
		return refuse("no digest")
	case err != nil:
		return refuse(err.Error())
	case fields[Enabled] != nil || fields[OptIn] != nil:
		return refuse("enabled and optIn are the dispatcher's")
	case len(slices.Compact(receivers)) != len(s.Receivers) || slices.ContainsFunc(receivers, func(r Signal) bool { return !slices.Contains(signals, r) }):
		return refuse("the receivers are not signals, each named once")
	}
	return nil
}

// fields returns the properties of s.Fields.
func (s Spec) fields() (map[string]map[string]any, error) {
	if s.Fields == nil {
		return nil, nil
	}
	schema := struct {
		Type       string                    `json:"type"`
		Properties map[string]map[string]any `json:"properties"`
		More       *bool                     `json:"additionalProperties"`
	}{}
	dec := json.NewDecoder(bytes.NewReader(s.Fields))
	dec.UseNumber()
	if err := dec.Decode(&schema); err != nil || schema.Type != "object" || schema.More == nil || *schema.More {
		return nil, fmt.Errorf("its fields are not the schema of an object with no additional properties: %v", err)
	}
	return schema.Properties, nil
}

// Fill returns block with the defaults of s for what it leaves out. It refuses a field that s
// does not have, and enabled and optIn that are no bool. The types of the other fields are for
// the validator of the dispatcher.
func (s Spec) Fill(block Feature) (Feature, error) {
	fields, err := s.fields()
	if err != nil {
		return nil, err
	}
	out := Feature{Enabled: s.Default}
	if s.OptIn {
		out[OptIn] = false
	}
	for name, schema := range fields {
		if v, ok := schema["default"]; ok {
			if out[name], err = tree(v); err != nil {
				return nil, fmt.Errorf("the default of %s: %w", name, err)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(block)) {
		v := block[name]
		if _, isBool := v.(bool); isBool || name != Enabled && name != OptIn {
			_, own := out[name]
			if own || fields[name] != nil {
				out[name] = v
				continue
			}
			return nil, fmt.Errorf("%s: unknown field", name)
		}
		return nil, fmt.Errorf("%s is not true or false", name)
	}
	return out, nil
}

// On reports whether a template of s runs on tier with block, which Fill returned, or with no
// block for a template that has no feature key.
func (s Spec) On(block Feature, tier Tier) bool {
	if s.Feature != "" && block[Enabled] != true {
		return false
	}
	return tier <= s.Floor || s.OptIn && block[OptIn] == true && tier[0] == s.Floor[0]+1
}
