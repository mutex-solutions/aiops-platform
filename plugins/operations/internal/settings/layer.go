// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Layer holds the YAML nodes so that editing a departure does not re-create its neighbors.
type Layer struct{ doc *yaml.Node }

const layerLimit = 1 << 20

// OpenLayer reads the profile layer, which may be absent.
func OpenLayer(path string) (*Layer, error) {
	l, _, err := readLayer(path)
	return l, err
}

func readLayer(path string) (*Layer, bool, error) {
	b, err := readBounded(path, layerLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return &Layer{&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.SequenceNode}}}}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	l, err := decodeLayer(b)
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", path, err)
	}
	return l, true, err
}

func readBounded(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if int64(len(b)) > max {
		return nil, errors.New("the settings file is too large")
	}
	return b, err
}

func decodeLayer(b []byte) (*Layer, error) {
	doc, err := document(b)
	if err != nil || doc.Content[0].Kind != yaml.SequenceNode {
		return nil, errors.New("the settings layer must be one YAML sequence")
	}
	return &Layer{doc}, nil
}

func document(b []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc, next yaml.Node
	if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 || dec.Decode(&next) != io.EOF {
		return nil, errors.New("one YAML document is required")
	}
	return &doc, nil
}

// actDir checks the record directory before its files are read, replaced or forgotten.
func actDir(path string) error {
	return plainDirs(filepath.Dir(path), 3)
}

func plainDirs(path string, n int) error {
	if n == 0 {
		return nil
	}
	if err := plainDirs(filepath.Dir(path), n-1); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("a settings record parent is not a directory")
	}
	return nil
}

func (l *Layer) items() *yaml.Node { return l.doc.Content[0] }

func slot(n *yaml.Node, key string) int {
	for i := 0; n != nil && n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func member(n *yaml.Node, key string) *yaml.Node {
	if i := slot(n, key); i >= 0 {
		return n.Content[i+1]
	}
	return nil
}

func nameOf(n *yaml.Node) string {
	if v := member(n, "id"); v != nil {
		return v.Value
	}
	return ""
}

func setMember(n *yaml.Node, key string, value *yaml.Node) {
	if i := slot(n, key); i >= 0 {
		if value == nil {
			n.Content = slices.Delete(n.Content, i, i+2)
		} else {
			old := n.Content[i+1]
			value.HeadComment, value.LineComment, value.FootComment = old.HeadComment, old.LineComment, old.FootComment
			n.Content[i+1] = value
		}
	} else if value != nil {
		n.Content = append(n.Content, textNode(key), value)
	}
}

func textNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func mapping() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }

func item(row string) *yaml.Node {
	n := mapping()
	setMember(n, "id", textNode(row))
	return n
}

func boolNode(on bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(on)}
}

func keys(n *yaml.Node) []string {
	var out []string
	for i := 0; n != nil && n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		out = append(out, n.Content[i].Value)
	}
	return out
}

// signature ignores presentation when checking which saved departures change.
func signature(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		tag, value := n.ShortTag(), n.Value
		switch tag {
		case "!!null":
			value = ""
		case "!!bool":
			value = strings.ToLower(value)
		case "!!int":
			if i, err := strconv.ParseInt(value, 10, 64); err == nil {
				value = strconv.FormatInt(i, 10)
			}
		case "!!float":
			if f, err := strconv.ParseFloat(value, 64); err == nil {
				if f == 0 {
					f = 0
				}
				value = strconv.FormatFloat(f, 'g', -1, 64)
			}
		case "!!timestamp":
			tag = "!!str"
		}
		fmt.Fprintf(&b, "%d:%s:%q[", n.Kind, tag, value)
		if n.Kind == yaml.MappingNode {
			fields := make(map[string]*yaml.Node, len(n.Content)/2)
			for i := 0; i+1 < len(n.Content); i += 2 {
				fields[n.Content[i].Value] = n.Content[i+1]
			}
			for _, k := range slices.Sorted(maps.Keys(fields)) {
				fmt.Fprintf(&b, "%q:", k)
				walk(fields[k])
			}
		} else {
			for _, c := range n.Content {
				walk(c)
			}
		}
		b.WriteByte(']')
	}
	walk(n)
	return b.String()
}
