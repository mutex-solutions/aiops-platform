// SPDX-License-Identifier: Apache-2.0

// Package profile edits the two files of a profile in a home, each as its operator wrote it: the bundle list of
// profile.yaml, and the departures of a row in the profile layer (ADR-047 decision 10; ADR-061 decision 17).
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrRefused, fmt.Sprintf(format, a...))
}

// ReadLock returns the entries of plugins.lock, with none for an absent file.
func ReadLock(home, p string) ([]def.Locked, error) {
	var lock struct{ Artifacts []def.Locked }
	file := filepath.Join(home, "profiles", p, "plugins.lock")
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		err = yaml.Unmarshal(b, &lock)
	}
	if err != nil {
		err = fmt.Errorf("%s: %w", file, err)
	}
	return lock.Artifacts, err
}

// Bundles returns the profile file b with its bundle list edited.
func Bundles(b []byte, edit func([]string) ([]string, error)) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, refused("profile.yaml is not a mapping: %v", err)
	}
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != "bundles" {
			continue
		}
		var list []string
		if err := m.Content[i+1].Decode(&list); err != nil {
			return nil, refused("bundles of profile.yaml: %v", err)
		}
		list, err := edit(list)
		if err == nil {
			err = m.Content[i+1].Encode(list)
		}
		m.Content[i+1].Style = yaml.FlowStyle
		if err != nil {
			return nil, err
		}
		return yaml.Marshal(&doc)
	}
	return nil, refused("profile.yaml lists no bundles")
}

// With returns the profile file b of p with a bundle of the release at the end of its list.
func With(b []byte, p, bundle string) ([]byte, error) {
	return Bundles(b, func(list []string) ([]string, error) {
		if slices.Contains(list, bundle) {
			return nil, refused("%s lists %s already: \"aiopsctl plugin enable\" turns a row of it on", p, bundle)
		}
		return append(list, bundle), nil
	})
}

// Without returns the profile file b of p without the bundle id, that of an artifact or one of the release.
func Without(b []byte, p, id string) ([]byte, error) {
	return Bundles(b, func(list []string) ([]string, error) {
		if i := slices.Index(list, id); i >= 0 {
			return slices.Delete(list, i, i+1), nil
		}
		return nil, refused("%s does not install %s", p, id)
	})
}

// Switch sets the switches of ids in p, dropping ones for which the bundle layers suffice.
func Switch(p string, on bool, forget map[string]bool, ids ...string) ([]byte, error) {
	doc, err := items(p)
	if err != nil {
		return nil, err
	}
	seq := doc.Content[0]
	changed, _ := forgetItems(seq, func(id string) bool { return forget[id] })
	if !changed && len(ids) == 0 && len(forget) != 0 {
		return nil, nil
	}
	for _, id := range ids {
		value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(on)}
		if i := slices.IndexFunc(seq.Content, func(it *yaml.Node) bool {
			return field(it, "enabled") != nil && field(it, "id") != nil && field(it, "id").Value == id
		}); i >= 0 {
			*field(seq.Content[i], "enabled") = *value
			continue
		}
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "id"}, {Kind: yaml.ScalarNode, Value: id}, {Kind: yaml.ScalarNode, Value: "enabled"}, value}})
	}
	return yaml.Marshal(doc)
}

// Forget drops matching switches and returns each remaining matching item as JSON (ADR-047 decision 10).
func Forget(p string, match func(id string) bool) ([]byte, []string, error) {
	doc, err := items(p)
	if err != nil {
		return nil, nil, err
	}
	changed, kept := forgetItems(doc.Content[0], match)
	if !changed {
		return nil, kept, nil
	}
	b, err := yaml.Marshal(doc)
	return b, kept, err
}

func forgetItems(seq *yaml.Node, match func(string) bool) (bool, []string) {
	changed, kept := false, []string(nil)
	seq.Content = slices.DeleteFunc(seq.Content, func(it *yaml.Node) bool {
		if id := field(it, "id"); id == nil || !match(id.Value) {
			return false
		}
		for i := 0; i+1 < len(it.Content); i += 2 {
			if it.Content[i].Value == "enabled" {
				it.Content, changed = slices.Delete(it.Content, i, i+2), true
				break
			}
		}
		if len(it.Content) == 2 {
			changed = true
			return true
		}
		var m map[string]any
		_ = it.Decode(&m)
		y, _ := json.Marshal(m)
		kept = append(kept, string(y))
		return false
	})
	return changed, kept
}

// items reads the profile layer at p as a list of items, an empty one where it is
// absent.
func items(p string) (*yaml.Node, error) {
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, refused("%s: %v", p, err)
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.SequenceNode}}}
	}
	if doc.Content[0].Kind != yaml.SequenceNode {
		return nil, refused("%s is not a list of items", p)
	}
	return &doc, nil
}

// field returns the value of key in the mapping n, nil for none.
func field(n *yaml.Node, key string) *yaml.Node {
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
