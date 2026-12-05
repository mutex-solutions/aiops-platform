// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"errors"
	"fmt"
	"strings"
)

// volatile reports whether manifest, the bytes of a plugin.yaml, marks a path of its
// configSchema volatile, and so whether the plugin has a hand-off (the addition of
// 2026-11-30 under ADR-041 decision 35, answer 4; ADR-041 decision 31). It reads the form
// that plugingen writes, with no YAML module: one top-level line configSchema, either
// "configSchema: {}" or followed by a block mapping whose each mark is a line
// "x-aiops-volatile: true" of its own. Anything else that names the mark, and a
// manifest with no such line or with two, it cannot read.
func volatile(manifest []byte) (bool, error) {
	var schemas int
	var in, marked bool
	for i, line := range strings.Split(string(manifest), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if top := line[0] != ' '; top {
			in = false
			if rest, ok := strings.CutPrefix(line, "configSchema:"); ok {
				schemas++
				switch rest = strings.TrimSpace(rest); rest {
				case "":
					in = true
				case "{}":
				default:
					return false, fmt.Errorf("line %d: configSchema in a form that the reader does not read", i+1)
				}
				continue
			}
		}
		if strings.Contains(line, "x-aiops-volatile") {
			if !in || trimmed != "x-aiops-volatile: true" {
				return false, fmt.Errorf("line %d: a volatile mark in a form that the reader does not read", i+1)
			}
			marked = true
		}
	}
	if schemas != 1 {
		return false, errors.New("no configSchema, or more than one")
	}
	return marked, nil
}
