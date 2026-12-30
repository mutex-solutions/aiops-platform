// SPDX-License-Identifier: Apache-2.0

package manager

import (
	"strings"
	"testing"
)

func TestTheRegistryConfigNamesOneAuthorityPerRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []any
		want string
	}{
		{"valid", []any{map[string]any{"host": "registry.example:5443", "credentials": "/run/pulls/config.json"}, map[string]any{"host": "[::1]"}}, ""},
		{"duplicate", []any{map[string]any{"host": "Registry.example:443"}, map[string]any{"host": "registry.example"}}, "named twice"},
		{"wildcard", []any{map[string]any{"host": "*.example"}}, "host"},
		{"bad port", []any{map[string]any{"host": "registry.example:65536"}}, "between 1 and 65535"},
		{"not IPv6", []any{map[string]any{"host": "[::1::2]"}}, "IPv6"},
		{"relative", []any{map[string]any{"host": "registry.example", "credentials": "pulls/config.json"}}, "credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New().Decode(map[string]any{"registries": tc.rows})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("decode: %v; want %q", err, tc.want)
			}
		})
	}
}
