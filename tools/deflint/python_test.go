// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

// Lint must reject the same unassignable object names as the generator.
func TestPythonObjectStartingWithDigit(t *testing.T) {
	d := fixture(t, "x", map[string]string{
		"definition.yaml": "key: 1abc\nversion: \"0.1\"\nstability: experimental\n" +
			"class: {provider: open, consumer: open}\nremote: callback\nsuite: 1\nhooks:\n  2x/seen: {stages: [default], access: open, remote: \"yes\"}\n",
		"x.proto": pythonProto("Echo"),
	})
	problems := pythonNames(d)
	for _, bad := range []string{"1ABC", "2X_SEEN"} {
		if !slices.ContainsFunc(problems, func(s string) bool { return strings.Contains(s, bad) && strings.Contains(s, "digit") }) {
			t.Errorf("%s: got %q; want a leading digit refusal", bad, problems)
		}
	}
}

// A class map can contain a key literally named provider. Its value is
// another mapping, not the provider side of a single class. Both lint
// passes must see all keys, including a collision with a message name.
func TestPerKeyClassNamedProvider(t *testing.T) {
	d := fixture(t, "x", map[string]string{
		"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\nclass:\n" +
			"  provider: {provider: open, consumer: open}\n  other: {provider: bound, consumer: open}\nremote: callback\nsuite: 1\n",
		"x.proto": pythonProto("Echo") + "message OTHER {}\n",
	})
	if problems := layout(d); len(problems) != 0 || !slices.Equal(d.keys, []string{"other", "provider"}) {
		t.Errorf("layout: %q, keys %q; want both classes", problems, d.keys)
	}
	if problems := pythonNames(d); !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "the key OTHER") && strings.Contains(p, "the message OTHER")
	}) {
		t.Errorf("Python names: %q; want a collision between OTHER and the key other", problems)
	}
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

// The lint reads the enum Error of a proto as the generator does, and holds its values to the one
// rule (ADR-041 decision 10).
func TestPythonErrorNames(t *testing.T) {
	enum := func(name string) string {
		return pythonProto("Echo") + "\nenum Other { SOMETHING = 1; }\nenum Error { NONE = 0; " + name + " = 1; }\nmessage LostError {}\n"
	}
	for name, want := range map[string]string{"ERROR_KEPT": "", "LOST": "the value LOST of the enum Error", "ERROR_LOST": "LostError"} {
		problems := pythonNames(pythonFixture(t, enum(name)))
		if want == "" && len(problems) > 0 || want != "" && !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("%s: %q, want %q", name, problems, want)
		}
	}
}

// A contrib definition with two registry keys has one base class per key, each named as
// its one service unchanged (ADR-048 decisions 31 and 44; ADR-041 addition of 2026-11-30,
// answer 1), so the lint refuses the collision of the base class name through the same
// pynames.Check as the generator. A callback definition declares no base class and keeps
// its keys.
func TestPythonContribWithSeveralKeysIsRefused(t *testing.T) {
	definition := func(mark string) *definition {
		return fixture(t, "x", map[string]string{
			"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\n" +
				"class:\n  alpha: {provider: open, consumer: open}\n  beta: {provider: open, consumer: open}\nremote: " + mark + "\nsuite: 1\n",
			"x.proto": pythonProto("Echo"),
		})
	}
	contrib := definition("contrib")
	problems := pythonNames(contrib)
	if !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "Echo") && strings.Contains(p, "equal")
	}) {
		t.Errorf("pythonNames of a contrib definition with the keys alpha and beta: %q; want the refusal of the base class Echo twice", problems)
	}
	if problems := pythonNames(definition("callback")); len(problems) > 0 {
		t.Errorf("pythonNames of a callback definition with two keys: %q; want no problem", problems)
	}
}

// A request field with options, and a field inside a oneof, are parameters of the call
// like any other: the lint reads them under the same rule as the generator, which reads
// the compiler's descriptor set (ADR-048 decision 31; G4-D8, G4-D10).
func TestPythonNamesWithOptionsAndOneof(t *testing.T) {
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
}

// A fully qualified request type names its message as the compiler's descriptor set
// does, and the lint reads its fields under the same rule as the generator
// (ADR-048 decision 31; G4-D8, G4-D10).
func TestPythonNamesQualifiedRequestType(t *testing.T) {
	d := pythonFixture(t, "syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\n"+
		"service Echo {\n  rpc Echo(.aiops.def.x.v0.EchoRequest) returns (.aiops.def.x.v0.EchoReply);\n}\n\n"+
		"message EchoRequest {\n  string ctx = 1;\n}\n\n"+
		"message EchoReply {\n  string result = 1;\n}\n")
	problems := pythonProblems(filepath.Join(d.dir, "..", "..", "..", ".."))
	if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "ctx is the call context") }) {
		t.Errorf("the fields of a fully qualified request: %q; want a problem that says %q", problems, "ctx is the call context")
	}
}

// The Python module of a definition serves the one service that its proto declares, as
// the adapter generator requires (ADR-048 decision 31; ADR-041 decision 35). A definition
// for which the generator writes no Python module is no problem of this rule.
func TestPythonNamesRequiresOneService(t *testing.T) {
	two := "syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\n" +
		"service One {\n  rpc Echo(EchoRequest) returns (EchoReply);\n}\n\n" +
		"service Two {\n  rpc Ping(PingRequest) returns (PingReply);\n}\n\n" +
		"message EchoRequest {\n  string msg = 1;\n}\n\nmessage EchoReply {\n  string result = 1;\n}\n\n" +
		"message PingRequest {\n  string msg = 1;\n}\n\nmessage PingReply {\n  string result = 1;\n}\n"
	none := "syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\n" +
		"message EchoRequest {\n  string msg = 1;\n}\n"
	definition := func(remote, hooks, proto string) *definition {
		return fixture(t, "x", map[string]string{
			"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\n" +
				"remote: " + remote + "\n" + hooks + "suite: 1\n",
			"x.proto": proto,
		})
	}
	for _, tc := range []struct {
		name, remote, hooks, proto, want string
	}{
		{"a contrib definition with two services", "contrib", "", two, "declares 2 services"},
		{"a callback definition with no service", "callback", "", none, "declares no service"},
		{"a hook definition with two services", "\"no\"", "hooks:\n  x/y: {stages: [default], access: open, remote: \"yes\"}\n", two, "declares 2 services"},
	} {
		problems := pythonNames(definition(tc.remote, tc.hooks, tc.proto))
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Errorf("%s: %q; want a problem that says %q", tc.name, problems, tc.want)
		}
	}
	if problems := pythonNames(definition("\"no\"", "", two)); len(problems) > 0 {
		t.Errorf("a definition with no Python module: %q; want no problem", problems)
	}
}

// A definition that the generator writes a Python module for needs its proto beside it
// (ADR-048 decision 31; ADR-041 decision 35): the proto names the service of the module.
// The contrib rule reports the missing proto of a contrib definition, so this rule adds
// no second problem for it, and a definition with no Python module stays outside the rule.
func TestPythonNamesRequiresProto(t *testing.T) {
	definition := func(remote, hooks string) *definition {
		return fixture(t, "x", map[string]string{
			"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\n" +
				"remote: " + remote + "\n" + hooks + "suite: 1\n",
		})
	}
	for _, tc := range []struct {
		name, remote, hooks string
	}{
		{"a callback definition", "callback", ""},
		{"a hook definition", "\"no\"", "hooks:\n  x/y: {stages: [default], access: open, remote: \"yes\"}\n"},
	} {
		problems := pythonNames(definition(tc.remote, tc.hooks))
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "no proto beside the definition") }) {
			t.Errorf("%s without a proto: %q; want a problem that says no proto beside the definition", tc.name, problems)
		}
	}
	if problems := pythonNames(definition("contrib", "")); len(problems) > 0 {
		t.Errorf("a contrib definition without a proto: %q; want no problem from pythonNames, which contrib already reports", problems)
	}
	if problems := pythonNames(definition("\"no\"", "")); len(problems) > 0 {
		t.Errorf("a definition with no Python module and no proto: %q; want no problem", problems)
	}
}

// The generated module imports grpc, Definition and Method always, Key when the
// definition declares keys, Hook when it declares remote hooks, and Contribution for a
// contrib definition. A message class or a base class of one of those names shadows the
// import, so the definition lint refuses it through pynames.Check; a name whose import
// the module does not emit is no problem (ADR-048 decision 31; ADR-063 decision 13).
func TestPythonEmittedImportsAreRefused(t *testing.T) {
	protoOf := func(service string, extra ...string) string {
		var b strings.Builder
		b.WriteString("syntax = \"proto3\";\n\npackage aiops.def.x.v0;\n\nservice " + service + " {\n")
		b.WriteString("  rpc Echo(Req) returns (Reply);\n}\n\n")
		for _, name := range append([]string{"Req", "Reply"}, extra...) {
			fmt.Fprintf(&b, "message %s {\n  string msg = 1;\n}\n\n", name)
		}
		return b.String()
	}
	definition := func(yaml, src string) *definition {
		return fixture(t, "x", map[string]string{"definition.yaml": yaml, "x.proto": src})
	}
	contrib := "key: x\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\nremote: contrib\nsuite: 1\n"
	callback := "key: x\nversion: \"0.1\"\nstability: experimental\nclass: {provider: open, consumer: open}\nremote: callback\nsuite: 1\n"
	callbackHook := callback + "hooks:\n  x/seen: {stages: [default], access: open, remote: \"yes\"}\n"
	for _, tc := range []struct {
		name    string
		yaml    string
		service string
		extra   []string
		want    string
	}{
		{"a message named Method", contrib, "Echoer", []string{"Method"}, "Method"},
		{"a message named Definition", contrib, "Echoer", []string{"Definition"}, "Definition"},
		{"a message named grpc", contrib, "Echoer", []string{"grpc"}, "grpc"},
		{"a message named Key beside a key", contrib, "Echoer", []string{"Key"}, "Key"},
		{"a message named Hook beside a remote hook", callbackHook, "Echoer", []string{"Hook"}, "Hook"},
		{"a message named Contribution in a contrib definition", contrib, "Echoer", []string{"Contribution"}, "Contribution"},
		{"a base class named Definition", contrib, "Definition", nil, "Definition"},
		{"a base class named grpc", contrib, "grpc", nil, "grpc"},
	} {
		problems := pythonNames(definition(tc.yaml, protoOf(tc.service, tc.extra...)))
		if !slices.ContainsFunc(problems, func(p string) bool {
			return strings.Contains(p, tc.want) && strings.Contains(p, "import")
		}) {
			t.Errorf("%s: %q; want a problem that names the import %s", tc.name, problems, tc.want)
		}
	}
	// A callback definition imports no Contribution and, with no remote hook, no Hook.
	for _, extra := range [][]string{{"Contribution", "Hook"}, {"Contribution"}} {
		if problems := pythonNames(definition(callback, protoOf("Echoer", extra...))); len(problems) > 0 {
			t.Errorf("a callback definition with the messages %v: %q; want no problem", extra, problems)
		}
	}
}

// The base class of a contrib definition carries the attribute key that names its
// registry key, so a call whose proto name maps to the method key, Key among them,
// shadows that attribute and the lint refuses the definition. A callback definition emits
// no base class and accepts it (ADR-048 decision 31).
func TestPythonContribMethodKeyIsRefused(t *testing.T) {
	definition := func(mark string) *definition {
		return fixture(t, "x", map[string]string{
			"definition.yaml": "key: x\nversion: \"0.1\"\nstability: experimental\n" +
				"class: {provider: open, consumer: open}\nremote: " + mark + "\nsuite: 1\n",
			"x.proto": pythonProto("Key"),
		})
	}
	problems := pythonNames(definition("contrib"))
	if !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "key") && strings.Contains(p, "base class")
	}) {
		t.Errorf("pythonNames of a contrib definition with a call Key: %q; want the refusal of the base class key", problems)
	}
	if problems := pythonNames(definition("callback")); len(problems) > 0 {
		t.Errorf("pythonNames of a callback definition with a call Key: %q; want no problem", problems)
	}
}
