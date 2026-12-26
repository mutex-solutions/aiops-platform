// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
)

// maxTitle and maxHead bound the title and the front matter of a runbook, in bytes.
const (
	maxTitle = 120
	maxHead  = 4 << 10
)

// parse reads what a runbook says of itself: the match of its front matter, and its first heading, or
// name where it has none. A front matter may hold keys of other programs. With an error the runbook has
// its title and no match.
func parse(data []byte, name string) (content.Runbook, error) {
	head, body := split(data)
	b := content.Runbook{Title: oneLine(name, maxTitle)}
	for line := range strings.Lines(string(body)) {
		if t, ok := strings.CutPrefix(line, "# "); ok && strings.TrimSpace(t) != "" {
			b.Title = oneLine(t, maxTitle)
			break
		}
	}
	var says struct {
		Match map[string]values `yaml:"match"`
	}
	if len(head) > maxHead {
		return b, fmt.Errorf("it is longer than %d bytes", maxHead)
	}
	if err := yaml.Unmarshal(head, &says); err != nil {
		return b, err
	}
	for label, v := range says.Match {
		if len(v) == 0 {
			return content.Runbook{Title: b.Title}, fmt.Errorf("match names no value for %s", label)
		}
		if b.Match == nil {
			b.Match = map[string][]string{}
		}
		b.Match[label] = v
	}
	return b, nil
}

// split returns the front matter between two lines "---" at the very start, and the rest.
func split(data []byte) (head, body []byte) {
	text := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(text, []byte("---\n"))
	if !ok {
		return nil, text
	}
	head, body, ok = bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return nil, text
	}
	return head, body
}

// values is one value or a list of them.
type values []string

func (v *values) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*v = values{n.Value}
		return nil
	}
	var list []string
	err := n.Decode(&list)
	*v = slices.DeleteFunc(list, func(s string) bool { return s == "" })
	return err
}

// oneLine is s on one line of most bytes at most.
func oneLine(s string, most int) string {
	if s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "\uFFFD")), " "); len(s) > most {
		s = strings.ToValidUTF8(s[:most], "")
	}
	return s
}
