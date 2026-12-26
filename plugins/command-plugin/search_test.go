// SPDX-License-Identifier: Apache-2.0

package commandplugin_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Search answers found, beside err.
func (s *stub) Search(ctx context.Context, r operations.SearchRequest) ([]operations.Found, error) {
	return s.found, s.record(ctx, r)
}

// plugin search passes the query, the home and --index, and prints each plugin that an index lists,
// as no terminal runs it, before the error of an index that does not verify; with nothing found it
// says so on stderr alone.
func TestSearchPrintsWhatIsListed(t *testing.T) {
	s := &stub{found: []operations.Found{
		{Index: "project", ID: "acme/connector-x", Title: "Acme connector for X\x1b[2K", Description: "Reads X.", Version: "0.2.0", Spec: "oci://registry.example/acme/x@sha256:ab", License: "Apache-2.0",
			Systems: []string{"x", "y"}, Level: "replay", Release: "0.1.0", Status: "gate-passed"},
		{Index: "site", ID: "acme/logs", Title: "Logs", RenamedTo: "acme/connector-x"}}}
	rec := world(t, s)
	want := "acme/connector-x@0.2.0: \"Acme connector for X\\x1b[2K\" (index project)\n  description: Reads X.\n  systems: x, y\n  license: Apache-2.0\n" +
		"  conformance level: replay\n  checked against: 0.1.0 gate-passed\n  spec: oci://registry.example/acme/x@sha256:ab\n" +
		"acme/logs: Logs (index site)\n  renamed to: acme/connector-x\n"
	if code, out, errOut := dispatch(t, rec, "plugin", "search", "connector", "--index", "project"); code != 0 || out != want || errOut != "" {
		t.Errorf("plugin search: exit %d, stdout %q, stderr %q; want stdout %q", code, out, errOut, want)
	}
	q, _ := s.last().(operations.SearchRequest)
	if q.Env == nil || q.Home != "/site" || q.Query != "connector" || q.Index != "project" {
		t.Errorf("request %+v", q)
	}
	s.err = fmt.Errorf("%w: the signature of site does not verify", operations.ErrRefused)
	if code, out, errOut := dispatch(t, rec, "plugin", "search"); code != 1 || out != want || !strings.Contains(errOut, "the signature of site") {
		t.Errorf("an index that does not verify: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	s.found, s.err = nil, nil
	if code, out, errOut := dispatch(t, rec, "plugin", "search", "none"); code != 0 || out != "" || errOut != "no index lists a plugin that matches\n" {
		t.Errorf("nothing found: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	s.err = fmt.Errorf("%w: trust.yaml names no index", operations.ErrUsage)
	if code, _, _ := dispatch(t, rec, "plugin", "search"); code != 2 {
		t.Errorf("no index: exit %d, want 2", code)
	}
}

// install, inspect and verify take <id>@<version> as written, and <id> with --index alone: any other
// spec is a reference or a path. plugin gate takes no spec of an index.
func TestSpecsOfAnIndex(t *testing.T) {
	s := &stub{v: operations.Verified{Passed: true}}
	rec := world(t, s)
	for _, c := range []struct{ argv, spec, index string }{
		{"acme/x@0.1.0", "acme/x@0.1.0", ""},
		{"acme/x@0.1.0 --index project", "acme/x@0.1.0", "project"},
		{"acme/x --index project", "acme/x", "project"},
		{"acme/x", "/work/acme/x", ""},
		{"./acme/x@0.1.0", "/work/acme/x@0.1.0", ""},
		{"oci://registry.example/acme/x@sha256:ab", "oci://registry.example/acme/x@sha256:ab", ""},
	} {
		for _, cmd := range []string{"install", "inspect", "verify"} {
			argv := append([]string{"plugin", cmd}, strings.Fields(c.argv)...)
			if code, _, errOut := dispatch(t, rec, argv...); code != 0 {
				t.Errorf("%q: exit %d, %q", argv, code, errOut)
			}
			var spec, index, home string
			switch r := s.last().(type) {
			case operations.InstallRequest:
				spec, index, home = r.Spec, r.Index, r.Home
			case operations.SpecRequest:
				spec, index, home = r.Spec, r.Index, r.Home
			}
			if spec != c.spec || index != c.index || home != "/site" {
				t.Errorf("%q: spec %q, index %q, home %q; want %q and %q", argv, spec, index, home, c.spec, c.index)
			}
		}
	}
	s.err = errors.New("no layout")
	_, _, _ = dispatch(t, rec, "plugin", "gate", "acme/x@0.1.0", "--against", "dist.yaml")
	if r, ok := s.last().(operations.GateRequest); !ok || r.Spec != "/work/acme/x@0.1.0" {
		t.Errorf("plugin gate: %+v; want the path of a layout", s.last())
	}
}
