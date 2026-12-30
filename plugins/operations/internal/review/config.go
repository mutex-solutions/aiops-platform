// SPDX-License-Identifier: Apache-2.0

package review

import (
	"errors"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// HideConfig keeps diagnostics useful without repeating values from the bundle.
func HideConfig(err error, bundle []byte) error {
	if err == nil || len(bundle) == 0 || errors.Is(err, def.ErrUnreachable) {
		return err
	}
	var doc yaml.Node
	if yaml.Unmarshal(bundle, &doc) != nil {
		return Stop(def.StopGate, "The artifact's bundle does not read.")
	}
	const hidden = "The artifact's bundle does not fit this profile."
	withoutValues := func() error {
		var stop *def.Stop
		if errors.As(err, &stop) {
			return Stop(stop.Cause, hidden)
		}
		return errors.New(hidden)
	}
	if strings.Contains(err.Error(), "holds the reference ${") {
		return withoutValues()
	}
	var values []string
	var visit func(*yaml.Node, bool)
	visit = func(n *yaml.Node, config bool) {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				visit(n.Content[i+1], config || n.Content[i].Value == "config")
			}
		case yaml.AliasNode:
			// Boot refuses aliases; its diagnostic must not print their contents.
			if config && n.Alias != nil && n.Alias.Kind == yaml.ScalarNode && n.Alias.Value != "" {
				values = append(values, n.Alias.Value)
			}
		case yaml.ScalarNode:
			if config && n.Value != "" {
				q := strconv.Quote(n.Value)
				values = append(values, n.Value, q[1:len(q)-1], strings.ReplaceAll(n.Value, "'", "''"))
			}
		default:
			for _, c := range n.Content {
				visit(c, config)
			}
		}
	}
	visit(&doc, false)
	for _, value := range values {
		if strings.Contains(err.Error(), value) {
			// Preserve the typed refusal but not the underlying diagnostic with the value.
			return withoutValues()
		}
	}
	return err
}
