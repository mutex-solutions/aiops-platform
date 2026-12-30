// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// ParseConfig reads values as the launcher does, not as YAML's native Go types.
type ParseConfig func(data []byte, example bool) (any, error)

// Fields says what a change asks of the profile layer.
type Fields struct {
	All, Enabled bool
	Names        []string
}

// Touched includes fields that a whole config would remove, even if it adds none.
func (l *Layer) Touched(q def.RowConfig, back *Back) (Fields, error) {
	if back != nil {
		return back.touched(q.Row, l.items().Content), nil
	}
	names := append(slices.Clone(q.Unset), slices.Collect(maps.Keys(q.Set))...)
	slices.Sort(names)
	return Fields{All: q.Config != "", Names: slices.Compact(names)}, nil
}

// Edit edits the profile's departures; nil means the layer need not be written.
func (l *Layer) Edit(rows []def.RowConfig, on map[string]bool, back *Back, parse ParseConfig, validate func(string, any) error) ([]byte, error) {
	before, err := yaml.Marshal(l.doc)
	if err != nil {
		return nil, fmt.Errorf("%w: the settings layer cannot be written", def.ErrUsage)
	}
	seq := l.items()
	if back != nil {
		for _, it := range back.Items {
			for _, key := range []string{"config", "set"} {
				if n := member(&it.Patch, key); n != nil {
					row := nameOf(&it.Patch)
					values, err := parseNode(row, n, parse)
					if err != nil {
						return nil, err
					}
					if err := validate(row, values); err != nil {
						return nil, err
					}
				}
			}
		}
		back.restore(seq)
	} else {
		for _, q := range rows {
			n, err := readInput(q, parse, validate)
			if err != nil {
				return nil, err
			}
			editConfig(seq, q, n)
			if keep, ok := on[q.Row]; ok {
				editSwitch(seq, q.Row, keep)
			}
		}
	}
	after, err := yaml.Marshal(l.doc)
	if err != nil {
		return nil, fmt.Errorf("%w: the settings layer cannot be written", def.ErrUsage)
	}
	if bytes.Equal(before, after) {
		return nil, nil
	}
	return after, nil
}

func configFault(row, field, message string) error {
	return &def.FieldError{Row: row, Fields: map[string]string{field: message}}
}

func readInput(q def.RowConfig, parse ParseConfig, validate func(string, any) error) (*yaml.Node, error) {
	for _, key := range q.Unset {
		if !utf8.ValidString(key) || strings.Contains(key, "${") {
			return nil, configFault(q.Row, "", "Use text field names without references.")
		}
		if _, set := q.Set[key]; set {
			return nil, configFault(q.Row, key, "A field cannot be both set and unset.")
		}
	}
	if q.Config != "" {
		if len(q.Set) != 0 || len(q.Unset) != 0 {
			return nil, configFault(q.Row, "", "Use either a whole config or field edits.")
		}
		if len(q.Config) > layerLimit {
			return nil, configFault(q.Row, "", "The config is too large.")
		}
		doc, err := document([]byte(q.Config))
		if err != nil || doc.Content[0].Kind != yaml.MappingNode {
			return nil, configFault(q.Row, "", "Give one YAML mapping for the config.")
		}
		values, err := parseInput(q.Row, "", []byte(q.Config), false, parse)
		if err != nil {
			return nil, err
		}
		return doc.Content[0], validate(q.Row, values)
	}
	if len(q.Set) == 0 {
		return nil, nil
	}
	limit := 0
	obj := mapping()
	values := map[string]any{}
	for _, key := range slices.Sorted(maps.Keys(q.Set)) {
		raw := q.Set[key]
		limit += len(key) + len(raw)
		if limit > layerLimit {
			return nil, configFault(q.Row, "", "The config is too large.")
		}
		if !utf8.ValidString(key) || strings.Contains(key, "${") {
			return nil, configFault(q.Row, "", "Use text field names without references.")
		}
		if !utf8.Valid(raw) || !json.Valid(raw) {
			return nil, configFault(q.Row, key, "Give one JSON value for this field.")
		}
		name, _ := json.Marshal(key)
		b := fmt.Appendf(nil, "{%s:%s}", name, raw)
		parsed, err := parseInput(q.Row, key, b, true, parse)
		if err != nil {
			return nil, err
		}
		values[key] = parsed[key]
		setMember(obj, key, valueNode(values[key]))
	}
	return obj, validate(q.Row, values)
}

func parseNode(row string, n *yaml.Node, parse ParseConfig) (any, error) {
	b, err := yaml.Marshal(n)
	if err != nil {
		return nil, configFault(row, "", "The saved config cannot be read.")
	}
	return parseInput(row, "", b, false, parse)
}

func parseInput(row, field string, data []byte, asJSON bool, parse ParseConfig) (map[string]any, error) {
	values, err := parse(data, asJSON)
	if errors.Is(err, launch.ErrNotCarried) {
		return nil, fmt.Errorf("%w: the launcher cannot read settings", def.ErrRefused)
	}
	m, ok := values.(map[string]any)
	if err != nil || !ok {
		if !asJSON && field == "" {
			var location interface{ ConfigLine() int }
			if errors.As(err, &location) {
				field = yamlFieldAt(data, location.ConfigLine())
			}
		}
		return nil, configFault(row, field, "Use plain layer values without anchors, tags or repeated keys; a reference must be the whole value.")
	}
	return m, nil
}

func yamlFieldAt(data []byte, line int) string {
	doc, err := document(data)
	if err != nil || line <= 0 || doc.Content[0].Kind != yaml.MappingNode {
		return ""
	}
	path := ""
	for i, n := range doc.Content[0].Content {
		if n.Line > line {
			break
		}
		if i%2 == 0 {
			path = n.Value
		}
	}
	if strings.Contains(path, "${") {
		return ""
	}
	return path
}

func valueNode(v any) *yaml.Node {
	switch v := v.(type) {
	case string:
		n := textNode(v)
		n.Style = yaml.DoubleQuotedStyle
		return n
	case launch.Ref:
		return valueNode(v.String())
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode}
		for _, child := range v {
			n.Content = append(n.Content, valueNode(child))
		}
		return n
	case map[string]any:
		n := mapping()
		for _, key := range slices.Sorted(maps.Keys(v)) {
			n.Content = append(n.Content, textNode(key), valueNode(v[key]))
		}
		return n
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: s}
	default:
		var n yaml.Node
		_ = n.Encode(v) // only the remaining plain value types from the layer parser
		return &n
	}
}

func editConfig(seq *yaml.Node, q def.RowConfig, value *yaml.Node) {
	last := func(k string) *yaml.Node {
		for i := len(seq.Content) - 1; i >= 0; i-- {
			if it := seq.Content[i]; nameOf(it) == q.Row && member(it, k) != nil {
				return it
			}
		}
		return nil
	}
	whole := last("config")
	if q.Config != "" {
		if whole == nil {
			whole = last("set")
		}
		if whole == nil {
			whole = item(q.Row)
			seq.Content = append(seq.Content, whole)
		}
		for _, it := range seq.Content {
			if nameOf(it) != q.Row {
				continue
			}
			if it == whole && member(it, "config") == nil {
				if i := slot(it, "set"); i >= 0 {
					it.Content[i].Value = "config"
				}
			} else {
				setMember(it, "set", nil)
			}
			if it != whole {
				setMember(it, "config", nil)
			}
		}
		if signature(member(whole, "config")) != signature(value) {
			setMember(whole, "config", value)
		}
	} else if len(q.Unset) != 0 || len(q.Set) != 0 {
		editFields(seq, q, value, whole, last("set"))
	} else {
		return
	}
	prune(seq, q.Row)
}

func editFields(seq *yaml.Node, q def.RowConfig, value, whole, set *yaml.Node) {
	for _, it := range seq.Content {
		if nameOf(it) != q.Row {
			continue
		}
		for _, key := range q.Unset {
			setMember(member(it, "config"), key, nil)
			setMember(member(it, "set"), key, nil)
		}
	}
	if value != nil && whole == nil && set == nil {
		set = item(q.Row)
		setMember(set, "set", mapping())
		seq.Content = append(seq.Content, set)
	}
	for _, key := range keys(value) {
		target := member(set, "set")
		for i := len(seq.Content) - 1; i >= 0; i-- {
			it := seq.Content[i]
			if nameOf(it) != q.Row {
				continue
			}
			if it == whole {
				target = member(it, "config")
				break
			}
			if m := member(it, "set"); member(m, key) != nil {
				if whole == nil {
					target = m
					break
				}
				setMember(m, key, nil)
			}
		}
		if v := member(value, key); signature(member(target, key)) != signature(v) {
			setMember(target, key, v)
		}
	}
	for _, it := range seq.Content {
		if nameOf(it) == q.Row && len(keys(member(it, "set"))) == 0 {
			setMember(it, "set", nil)
		}
	}
}

func editSwitch(seq *yaml.Node, row string, keep bool) {
	var last *yaml.Node
	for _, it := range seq.Content {
		if nameOf(it) == row && member(it, "enabled") != nil {
			last = it
			if !keep {
				setMember(it, "enabled", nil)
			}
		}
	}
	if keep {
		if last == nil {
			last = item(row)
			seq.Content = append(seq.Content, last)
		}
		if n := member(last, "enabled"); n == nil || !strings.EqualFold(n.Value, "true") {
			setMember(last, "enabled", boolNode(true))
		}
	} else {
		prune(seq, row)
	}
}

func prune(seq *yaml.Node, row string) {
	seq.Content = slices.DeleteFunc(seq.Content, func(n *yaml.Node) bool {
		return nameOf(n) == row && len(n.Content) == 2
	})
}
