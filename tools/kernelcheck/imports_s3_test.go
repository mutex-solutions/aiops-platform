// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The import rules of S3, over whole package graphs, since a package reaches PostgreSQL
// through one that it imports: boot and loader link no package of sql or durable and no pgx,
// and a remote process and its host link no pgx (ADR-064 decisions 3, 22 and 43). The row
// durable links all three, so a pattern that matches nothing would show there.
func TestImportsOfS3(t *testing.T) {
	const sqlDef, durableDef, pgx = mp + "/sdk/def/sql", mp + "/sdk/def/durable", "github.com/jackc/pgx"
	for _, tc := range []struct {
		module string
		pkgs   []string
		held   string // a package that the graph has to hold
		barred []string
		linked bool
	}{
		{".", []string{"./boot/...", "./loader/..."}, mp + "/loader", []string{sqlDef, durableDef, pgx}, false},
		{"sdk/remote", []string{"./..."}, mp + "/sdk/remote/kernelside", []string{pgx}, false},
		{"sdk/remotehost", []string{"./..."}, mp + "/sdk/remotehost", []string{pgx}, false},
		{".", []string{"./plugins/durable"}, mp + "/plugins/durable", []string{sqlDef, durableDef, pgx}, true},
	} {
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"list", "-deps"}, tc.pkgs...)...)
		cmd.Dir = filepath.Join("..", "..", filepath.FromSlash(tc.module))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list in %s: %v", tc.module, err)
		}
		deps := strings.Fields(string(out))
		if !slices.Contains(deps, tc.held) {
			t.Errorf("the graph of %s in %s lacks %s", tc.pkgs, tc.module, tc.held)
		}
		for _, barred := range tc.barred {
			i := slices.IndexFunc(deps, func(p string) bool { return p == barred || strings.HasPrefix(p, barred+"/") })
			if (i >= 0) != tc.linked {
				t.Errorf("%s in %s: a package of %s linked is %t, want %t", tc.pkgs, tc.module, barred, i >= 0, tc.linked)
			}
		}
	}
}
