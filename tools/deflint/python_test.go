package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// pythonProto is the proto of a definition whose service X makes the calls, each of them
// unary, with a request that holds one string and a reply that holds one result.
func pythonProto(calls ...string) string {
	var b strings.Builder
	b.WriteString("syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\nservice X {\n")
	for _, c := range calls {
		fmt.Fprintf(&b, "  rpc %s(%sRequest) returns (%sReply);\n", c, c, c)
	}
	b.WriteString("}\n")
	for _, c := range calls {
		fmt.Fprintf(&b, "\nmessage %sRequest {\n  string msg = 1;\n}\n\nmessage %sReply {\n  string result = 1;\n}\n", c, c)
	}
	return b.String()
}

// pythonFixture writes the definition sdk/def/x/v0, marked contrib, with the proto src.
func pythonFixture(t testing.TB, src string) *definition {
	return fixture(t, "x", map[string]string{
		"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\nremote: contrib\nsuite: 1\n",
		"x.proto":         src,
	})
}

// The Python name rule of the definition lint (ADR-048 decision 31; ADR-063 decision 13;
// G4-D10): a definition whose Python names break the rule fails, and so does the adapter
// generator that writes the module. The definitions of the repository pass; a definition
// with an rpc that a keyword of Python names, with two rpcs whose names are equal, and
// with an rpc named as a reserved method of the base class each fail.
func TestPythonNames(t *testing.T) {
	expectfail.Run(t, "lane G4: deflint refuses no Python name", func(t testing.TB) {
		root := filepath.Join("..", "..")
		for _, d := range []*definition{
			{name: "echoers", major: 0, dir: filepath.Join(root, "sdk", "def", "echoers", "v0"), rel: "sdk/def/echoers/v0"},
			{name: "stampers", major: 0, dir: filepath.Join(root, "sdk", "def", "stampers", "v0"), rel: "sdk/def/stampers/v0"},
			{name: "probe", major: 0, dir: filepath.Join(root, "test", "dist", "def", "probe", "v0"), rel: "test/dist/def/probe/v0"},
		} {
			if problems := pythonNames(d); len(problems) > 0 {
				t.Errorf("%s: %q", d.rel, problems)
			}
		}
		for _, tc := range []struct {
			name string
			call []string
			want string
		}{
			{"an rpc that a keyword of Python names", []string{"Import"}, "import"},
			{"two rpcs whose names are equal", []string{"RunOnce", "Run_once"}, "run_once"},
			{"an rpc named as a reserved method", []string{"ConfigUpdated"}, "config_updated"},
		} {
			problems := pythonNames(pythonFixture(t, pythonProto(tc.call...)))
			if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tc.want) }) {
				t.Errorf("%s: %q; want a problem that says %q", tc.name, problems, tc.want)
			}
		}
	})
}
