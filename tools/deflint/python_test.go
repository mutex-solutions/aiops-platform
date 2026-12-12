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
	b.WriteString("syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\nservice Echo {\n")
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
// generator that writes the module. The definitions of the repository pass, the test
// definition probe among them; a definition with an rpc that a keyword of Python names,
// with two rpcs whose names are equal, and with an rpc named as a reserved method of the
// base class each fail, under the directory of the definition.
func TestPythonNames(t *testing.T) {
	if problems := pythonProblems(filepath.Join("..", "..")); len(problems) > 0 {
		t.Errorf("the definitions of the repository: %q", problems)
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
		d := pythonFixture(t, pythonProto(tc.call...))
		problems := pythonProblems(filepath.Join(d.dir, "..", "..", "..", ".."))
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Errorf("%s: %q; want a problem that says %q", tc.name, problems, tc.want)
		}
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, d.rel+": ") }) {
			t.Errorf("%s: %q; want a problem of %s", tc.name, problems, d.rel)
		}
	}
}

// A request field with options, and a field inside a oneof, are parameters of the call
// like any other: the lint reads them under the same rule as the generator, which reads
// the compiler's descriptor set (ADR-048 decision 31; G4-D8, G4-D10).
func TestPythonNamesWithOptionsAndOneof(t *testing.T) {
	expectfail.Run(t, "the lint skips a request field with options and a field of a oneof", func(t testing.TB) {
		d := pythonFixture(t, "syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\n"+
			"service Echo {\n  rpc Echo(EchoRequest) returns (EchoReply);\n}\n\n"+
			"message EchoRequest {\n  string ctx = 1 [deprecated = true];\n"+
			"  oneof kind {\n    string self = 2;\n  }\n}\n\n"+
			"message EchoReply {\n  string result = 1;\n}\n")
		problems := pythonProblems(filepath.Join(d.dir, "..", "..", "..", ".."))
		for _, want := range []string{"ctx is the call context", "self is the receiver"} {
			if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
				t.Errorf("the fields of the request: %q; want a problem that says %q", problems, want)
			}
		}
	})
}
