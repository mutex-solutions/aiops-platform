// SPDX-License-Identifier: Apache-2.0

package main

// The Python output of the adapter generator and its half of the parity check (ADR-048
// decision 31; ADR-063 decisions 13, 30 and 45; G4-D7 to G4-D12). The compiler's Python
// message modules are kept byte for byte at the mapped path of python/: the protocol's
// under python/aiops_sdk/_wire, a contrib definition's under python/aiops_sdk/defs and the
// test definition's under python/tests/defs. The generator writes the glue of the protocol
// (zz_glue.py: MAJORS and the handlers of its services, on the public API of grpcio alone)
// and one module per definition and major, which holds its messages, DEFINITION, the
// objects of its keys and of its hooks, the base class of each registry with its methods'
// defaults or the client of a definition marked callback, METHODS and the handler that serves the service. A .proto file that declares no
// message has no Python file: call.proto imports handshake_pb2 by a path that the layout
// does not hold. The names follow tools/internal/pynames, and a name that the rule refuses
// fails the run.

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/tools/internal/pynames"
)

// pythonMessage is the path under the compiler's --python_out directory of the Python
// module of the .proto file f.
func pythonMessage(f string) string { return strings.TrimSuffix(f, ".proto") + "_pb2.py" }

// pythonDefinitionOf returns the directory that the Python files of the definition at
// proto file f are written to, and the name <name>_v<N> of its module, when f is the
// proto of a definition.
func pythonDefinitionOf(f string) (dir, module string, ok bool) {
	seg := strings.Split(path.Dir(f), "/")
	n := len(seg)
	if n < 3 || !major(seg[n-1]) || strings.TrimSuffix(path.Base(f), ".proto") != seg[n-2] {
		return "", "", false
	}
	module = seg[n-2] + "_" + seg[n-1]
	switch strings.Join(seg[:n-2], "/") {
	case "sdk/def":
		return "python/aiops_sdk/defs", module, true
	case "test/dist/def":
		return "python/tests/defs", module, true
	}
	return "", "", false
}

// protocolProto reports whether f is a .proto file of the protocol, whose Python the
// generator writes: one of the files of sdk/remote/handshake, the frozen handshake, and of
// sdk/remote/<major>, the protocol at that major (G4-D7).
func protocolProto(f string) bool {
	seg := strings.Split(path.Dir(f), "/")
	if n := len(seg); n != 3 || seg[0] != "sdk" || seg[1] != "remote" {
		return false
	}
	return seg[2] == "handshake" || major(seg[2])
}

// pythonWire is the path of the Python file of a .proto file of the protocol, under
// python/aiops_sdk/_wire, with the major of a directory that names one in the module's
// name, as remote_v0_pb2.py.
func pythonWire(f string) string {
	seg := strings.Split(path.Dir(f), "/")
	base := strings.TrimSuffix(path.Base(f), ".proto")
	if major(seg[len(seg)-1]) {
		base += "_" + seg[len(seg)-1]
	}
	return "python/aiops_sdk/_wire/" + base + "_pb2.py"
}

// pythonFiles returns the Python files that the generator writes for the descriptor set,
// each by its slash path in root, from compiled, the compiler's Python output by its path
// under the compiler's --python_out directory.
func pythonFiles(root string, set *descriptorpb.FileDescriptorSet, compiled map[string][]byte) (map[string][]byte, error) {
	out := map[string][]byte{}
	from := map[string]string{} // the declaration that each Python file was written for
	keep := func(name string, b []byte, source string) error {
		if prev, ok := from[name]; ok {
			return fmt.Errorf("%s and %s both write %s", prev, source, name)
		}
		from[name], out[name] = source, b
		return nil
	}
	for _, f := range set.File {
		dir, module, ok := pythonDefinitionOf(f.GetName())
		switch {
		case len(f.GetMessageType()) == 0:
			// A file that declares no message has no Python file: the compiler's output for
			// call.proto imports handshake_pb2 by an absolute module name that the layout
			// does not hold (G4-D7).
			continue
		case ok:
			b, err := compiledPython(compiled, f.GetName())
			if err != nil {
				return nil, err
			}
			if err := keep(dir+"/_"+module+"_pb2.py", b, f.GetName()); err != nil {
				return nil, err
			}
		case protocolProto(f.GetName()):
			b, err := compiledPython(compiled, f.GetName())
			if err != nil {
				return nil, err
			}
			if err := keep(pythonWire(f.GetName()), b, f.GetName()); err != nil {
				return nil, err
			}
		}
		// Every other .proto file, which is one of sdk/remote outside the protocol's own
		// directories, has its Go alone: no message module and no glue of it is written.
	}
	glue, err := pythonGlue(root, set)
	if err != nil {
		return nil, err
	}
	if err := keep("python/aiops_sdk/_wire/zz_glue.py", glue, "the glue of the protocol"); err != nil {
		return nil, err
	}
	for _, f := range set.File {
		dir, module, ok := pythonDefinitionOf(f.GetName())
		if !ok {
			continue
		}
		b, err := pythonDefinition(root, f, module)
		if err != nil {
			return nil, err
		}
		if err := keep(dir+"/"+module+".py", b, f.GetName()); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// compiledPython returns the compiler's Python module of the .proto file f.
func compiledPython(compiled map[string][]byte, f string) ([]byte, error) {
	b, ok := compiled[pythonMessage(f)]
	if !ok {
		return nil, fmt.Errorf("%s: the compiler wrote no %s", f, pythonMessage(f))
	}
	return b, nil
}

// pyCall is one call of a service of the protocol, whose behavior serve() gives: the
// name of the call, the parameter of handlers() that the behavior comes in, and whether
// the call is the bidirectional stream of a session.
type pyCall struct {
	name, behavior string
	stream         bool
}

// pyService is one service of the protocol, which zz_glue.py serves.
type pyService struct {
	source, pkg, name string
	calls             []pyCall
}

// pythonGlue writes zz_glue.py of the protocol: MAJORS, from Majors of the root package of
// sdk/remote read by parsing, since no SDK module is imported (G4-D9), and the generic
// handlers of the protocol's services, each call served by the behavior that serve() gives
// for it, as the raw bytes of the transport (G4-D7).
func pythonGlue(root string, set *descriptorpb.FileDescriptorSet) ([]byte, error) {
	majors, err := plugingen.Majors(filepath.Join(root, "sdk", "remote"))
	if err != nil {
		return nil, err
	}
	var services []pyService
	var sources []string
	for _, f := range set.File {
		if !protocolProto(f.GetName()) || len(f.Service) == 0 {
			continue
		}
		sources = append(sources, f.GetName())
		for _, s := range f.Service {
			if len(s.Method) == 0 {
				return nil, fmt.Errorf("%s: the service %s declares no rpc, and the glue supports a service with one at least (ADR-063 decision 13)", f.GetName(), s.GetName())
			}
			service := pyService{source: f.GetName(), pkg: f.GetPackage(), name: s.GetName()}
			for _, m := range s.Method {
				if m.GetClientStreaming() != m.GetServerStreaming() {
					return nil, fmt.Errorf("%s: %s.%s is a %s stream; the Python glue supports a unary call and a bidirectional stream (ADR-041 decision 4)",
						f.GetName(), s.GetName(), m.GetName(), map[bool]string{true: "server", false: "client"}[m.GetServerStreaming()])
				}
				service.calls = append(service.calls, pyCall{name: m.GetName(), behavior: pynames.Method(m.GetName()), stream: m.GetServerStreaming()})
			}
			services = append(services, service)
		}
	}
	slices.SortFunc(services, func(a, b pyService) int {
		if c := strings.Compare(a.source, b.source); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	slices.Sort(sources)
	names := pynames.New("zz_glue")
	for _, s := range services {
		for _, c := range s.calls {
			_ = names.Add("the behavior of the call "+s.name+"."+c.name, c.behavior)
		}
	}
	if err := names.Err(); err != nil {
		return nil, fmt.Errorf("the glue of the protocol: %w", err)
	}
	return pyGlue(majors, services, sources), nil
}

// pyGlue is the source of zz_glue.py.
func pyGlue(majors []int, services []pyService, sources []string) []byte {
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("# Code generated by adaptergen from %s. DO NOT EDIT.", strings.Join(sources, " and "))
	p(`"""The generated glue of the remote protocol (ADR-063 decisions 13 and 30; G4-D7).

MAJORS is the one declaration of the majors of the remote protocol that this SDK speaks:
the generator reads it from Majors of the root package of sdk/remote, by parsing its files,
so that the two cannot drift (ADR-048 decision 37; G4-D9). handlers() returns the generic
handlers of the protocol's services, each call served by the behavior that serve() gives
for it, named as the call: the request reaches a behavior as the bytes that the transport
carried, so that serve() bounds Hello as encoded (ADR-041 decisions 1 and 3). This module
names the public API of grpcio alone (ADR-063 decision 30).
"""`)
	p("from __future__ import annotations\n")
	p("import grpc\n")
	p("#: The protocol majors that this SDK speaks, ascending (ADR-048 decision 37).")
	p("MAJORS = %s\n\n", pyTupleInts(majors))
	var params []string
	for _, s := range services {
		for _, c := range s.calls {
			params = append(params, c.behavior)
		}
	}
	p("def handlers(%s):", strings.Join(params, ", "))
	p(`    """The generic handlers of the protocol's services, one behavior per call."""`)
	p("    return (")
	for _, s := range services {
		p("        grpc.method_handlers_generic_handler(")
		p("            %q,", s.pkg+"."+s.name)
		p("            {")
		for _, c := range s.calls {
			switch {
			case c.stream:
				p("                %q: grpc.stream_stream_rpc_method_handler(", c.name)
				p("                    %s,", c.behavior)
			default:
				p("                %q: grpc.unary_unary_rpc_method_handler(", c.name)
				p("                    %s,", c.behavior)
				p("                    request_deserializer=None,")
				p("                    response_serializer=None,")
			}
			p("                ),")
		}
		p("            },")
		p("        ),")
	}
	p("    )")
	return b.Bytes()
}

// pyMethod is one call of the service of a definition's proto, as its Python module
// serves it.
type pyMethod struct {
	name, method, path string
	request, reply     string
	fields             []string // the fields of the request, in field-number order, of a stream the first alone
	stream             bool     // each reply is answered by a request, whose second field has the answer
}

// pythonDefinition writes the module named module of the definition whose proto is f
// (ADR-048 decision 31; G4-D7 to G4-D12).
func pythonDefinition(root string, f *descriptorpb.FileDescriptorProto, module string) ([]byte, error) {
	d, err := definitionAt(root, f.GetName())
	if err != nil {
		return nil, err
	}
	if f.GetSyntax() != "proto3" {
		return nil, fmt.Errorf("%s: written in %s; the proto of a definition is proto3", f.GetName(), f.GetSyntax())
	}
	if want := map[bool]int{true: 2, false: 1}[d.Remote == plugingen.Both]; len(f.Service) != want {
		return nil, fmt.Errorf("%s: declares %d services; the Python module of a definition serves one, as the adapter of a contrib definition does (ADR-041 decision 35), and calls back the second of one marked both", f.GetName(), len(f.Service))
	}
	msgs := map[string]*descriptorpb.DescriptorProto{}
	for _, m := range f.MessageType {
		msgs[m.GetName()] = m
	}
	s := f.Service[0]
	methods, err := pyMethods(f, s, msgs, d.Contrib())
	if err != nil {
		return nil, err
	}
	var called []pyMethod
	if d.Remote == plugingen.Both {
		if called, err = pyMethods(f, f.Service[1], msgs, false); err != nil {
			return nil, err
		}
	}
	hooks := remoteHooks(d)
	// Remote code reaches no bound view, "<key>.Bound" (ADR-048 decision 39), so it has no object.
	keys := slices.DeleteFunc(sortedKeys(d.Classes), func(k string) bool { return strings.HasSuffix(k, ".Bound") })
	// A Callback names a definition and no key, so of several one answers, that of the definition's name.
	if d.Remote == plugingen.Callback && len(keys) > 1 {
		keys = slices.DeleteFunc(keys, func(k string) bool { return k != d.Name })
	}
	if d.Remote == "no" { // a plugin listens on its hooks through no key
		keys = nil
	}
	switch {
	case d.Contrib() || d.Callback():
	case len(hooks) > 0:
	default:
		return nil, fmt.Errorf("%s: the definition is marked remote %q and owns no hook marked remote; the generator writes the Python module of a definition marked contrib or callback, or of one that owns a hook marked remote (ADR-048 decision 31)", f.GetName(), d.Remote)
	}
	// The names of the module, by the one rule, which the definition lint reads the same
	// way (ADR-048 decision 31; G4-D10).
	errs, err := errorNames(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.GetName(), err)
	}
	decl := pynames.Definition{Module: module, Mark: d.Remote, Service: s.GetName(), Keys: keys, Hooks: hooks, Errors: errs}
	for _, m := range sortedKeys(msgs) {
		decl.Messages = append(decl.Messages, m)
	}
	for _, m := range methods {
		decl.Calls = append(decl.Calls, pynames.Call{Name: m.name, Fields: m.fields})
	}
	for _, m := range called {
		decl.Called = append(decl.Called, pynames.Call{Name: m.name, Fields: m.fields})
	}
	if err := pynames.Check(decl); err != nil {
		return nil, fmt.Errorf("%s: %w", f.GetName(), err)
	}
	return pyModule(d, f, s, msgs, methods, called, keys, hooks, errs), nil
}

// pyMethods are the calls of the service s. With streams one may be a stream in both directions, of
// which the first request has what the call is about in its first field, and each later one has in its
// second field the answer to a reply (ADR-041 decision 35, the addition of 2026-12-24 on a harness).
func pyMethods(f *descriptorpb.FileDescriptorProto, s *descriptorpb.ServiceDescriptorProto, msgs map[string]*descriptorpb.DescriptorProto, streams bool) (methods []pyMethod, err error) {
	for _, m := range s.Method {
		in, err := messageOf(f, msgs, m.GetInputType())
		if err != nil {
			return nil, err
		}
		out, err := messageOf(f, msgs, m.GetOutputType())
		if err != nil {
			return nil, err
		}
		fields, stream := fieldNames(in), m.GetClientStreaming() || m.GetServerStreaming()
		switch {
		case !stream:
		case !streams || !m.GetClientStreaming() || !m.GetServerStreaming():
			return nil, fmt.Errorf("%s: %s.%s is a stream; a callback is a unary call, and a contribution method that or a stream in both directions (ADR-041 decision 4)", f.GetName(), s.GetName(), m.GetName())
		case len(fields) != 2 || len(out.Field) != 1:
			return nil, fmt.Errorf("%s: %s.%s is a stream, whose request has two fields, what the call is about and the answer to a reply, and whose reply has one", f.GetName(), s.GetName(), m.GetName())
		default:
			fields = fields[:1]
		}
		methods = append(methods, pyMethod{name: m.GetName(), method: pynames.Method(m.GetName()),
			path: "/" + f.GetPackage() + "." + s.GetName() + "/" + m.GetName(), request: in.GetName(), reply: out.GetName(), fields: fields, stream: stream})
	}
	return methods, nil
}

// messageOf returns the top-level message that the type name of a call names.
func messageOf(f *descriptorpb.FileDescriptorProto, msgs map[string]*descriptorpb.DescriptorProto, typ string) (*descriptorpb.DescriptorProto, error) {
	name, ok := strings.CutPrefix(typ, "."+f.GetPackage()+".")
	if !ok {
		return nil, fmt.Errorf("%s: a call names %s, a message of another package; the module of a definition re-exports its own messages", f.GetName(), typ)
	}
	m, ok := msgs[name]
	if !ok {
		return nil, fmt.Errorf("%s: a call names %s, which is no top-level message of the file", f.GetName(), typ)
	}
	return m, nil
}

// fieldNames returns the names of the fields of m, in the order of their numbers
// (ADR-041 decision 35, addition of 2026-12-04, under Q29 (a)).
func fieldNames(m *descriptorpb.DescriptorProto) []string {
	fields := slices.Clone(m.Field)
	slices.SortFunc(fields, func(a, b *descriptorpb.FieldDescriptorProto) int { return int(a.GetNumber()) - int(b.GetNumber()) })
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.GetName()
	}
	return names
}

// definitionAt reads the definition.yaml beside the proto file f of a definition.
func definitionAt(root, f string) (plugingen.Definition, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path.Dir(f)), "definition.yaml"))
	if err != nil {
		return plugingen.Definition{}, err
	}
	return plugingen.ParseDefinition(mp+"/"+path.Dir(f), b)
}

// pyModule is the source of the Python module of a definition.
func pyModule(d plugingen.Definition, f *descriptorpb.FileDescriptorProto, s *descriptorpb.ServiceDescriptorProto, msgs map[string]*descriptorpb.DescriptorProto, methods, called []pyMethod, keys, hooks, errs []string) []byte {
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	minor := 0
	if _, rest, ok := strings.Cut(d.Version, "."); ok {
		minor, _ = strconv.Atoi(rest)
	}
	contrib, callback, table, client := d.Contrib(), d.Callback(), "METHODS", s
	if d.Remote == plugingen.Both {
		table, client = "CALLBACKS", f.Service[1]
	} else {
		called = methods
	}
	p("# Code generated by adaptergen from %s. DO NOT EDIT.", f.GetName())
	p(`"""The generated module of the definition %s at major %d (ADR-048 decision 31).

%s
"""`, d.Name, d.Major, pyModuleDoc(d))
	var imports []string
	imports = append(imports, "Definition", "Method")
	if len(keys) > 0 {
		imports = append(imports, "Key")
	}
	if len(hooks) > 0 {
		imports = append(imports, "Hook")
	}
	if contrib {
		imports = append(imports, "Contribution")
	}
	if len(errs) > 0 {
		imports = append(imports, "DefinitionError")
	}
	slices.Sort(imports)
	p("from __future__ import annotations\n")
	p("import grpc\n")
	p("from aiops_sdk._defs import %s", strings.Join(imports, ", "))
	if callback {
		p("from aiops_sdk.context import CallbackEnvelope")
	}
	p("from ._%s_pb2 import %s\n\n", pyVersioned(f.GetName()), strings.Join(sortedKeys(msgs), ", "))
	p("#: The definition of this module, as Identify and the manifest name it.")
	p("DEFINITION = Definition(name=%q, major=%d, minor=%d, mark=%q)\n", d.Name, d.Major, minor, d.Remote)
	if len(keys) > 0 {
		if contrib {
			p("#: The registry key that a contribution of this definition provides.")
		} else {
			p("#: The keys that a plugin calls through the call context.")
		}
		for _, k := range keys {
			p("%s = Key(name=%q, major=%d, attribute=%q)", pynames.Object(k), k, d.Major, pynames.Attribute(k))
		}
		p("")
	}
	if len(hooks) > 0 {
		p("#: The hooks that a plugin listens on, with the stages of each in chain order.")
		for _, h := range hooks {
			p("%s = Hook(name=%q, stages=%s)", pynames.Object(h), h, pyTuple(d.Hooks[h].Stages))
		}
		p("")
	}
	for _, e := range errs {
		p("\nclass %s(DefinitionError):\n    \"\"\"The error %s of the definition, which its callers tell from another.\"\"\"\n\n    name = %[2]q\n", pynames.ErrorClass(e), e)
	}
	if contrib {
		p("\nclass %s(Contribution):", s.GetName())
		p(`    """The base class of the registry %s (ADR-041 decision 31).`, d.Name)
		p("")
		p("    A method takes the call context and then one parameter per request field, in")
		p("    field-number order, and returns the one result, or a tuple in field order; a")
		p("    handler packs the reply.")
		if slices.ContainsFunc(methods, func(m pyMethod) bool { return m.stream }) {
			p("    One that is a stream takes the first field, and is a generator: it yields the")
			p("    result of each reply, and goes on once the kernel has taken that one.")
		}
		p(`    """`)
		p("")
		p("    key = %s", pynames.Object(keys[0]))
		p("")
		p("    def registration_name(self, config):")
		p(`        """The name that a registration of this class takes, its class name by default."""`)
		p("        return type(self).__name__")
		p("")
		p("    def config_updated(self, config):")
		p(`        """The hand-off of the committed config to the live contribution (G4-D50)."""`)
		if msgs["RegisterSpec"] != nil {
			p("")
			p("    def registration_spec(self, config):")
			p(`        """The RegisterSpec that the Register of this class carries, which every class gives."""`)
			p("        raise NotImplementedError")
		}
		for _, m := range methods {
			if slices.ContainsFunc(hooks, func(h string) bool { return hookCall(h) == m.name }) {
				continue // a listener serves it, and no contribution
			}
			p("")
			p("    def %s(%s):", m.method, strings.Join(append([]string{"self", "ctx"}, m.fields...), ", "))
			p(`        """The call %s of the service %s."""`, m.name, s.GetName())
			p("        raise NotImplementedError")
		}
		p("")
	}
	if callback {
		p("\nclass Client(CallbackEnvelope):")
		p(`    """The client of %s, which the call context holds under its key (ADR-041 decision 32).`, d.Name)
		p("")
		p("    A method makes one callback and waits for its answer. It takes the fields of the")
		p("    request in field-number order and returns the one field of the reply, a tuple of")
		p("    several, or nothing. Of a reply of a value and found it returns the value, or None")
		p("    where it is not found.")
		p(`    """`)
		for i, m := range called {
			p("")
			p("    def %s(%s):", m.method, strings.Join(append([]string{"self"}, m.fields...), ", "))
			p(`        """The callback %s of the service %s."""`, m.name, client.GetName())
			p("        return self._unary(%s)", strings.Join(append([]string{fmt.Sprintf("%s[%d]", table, i)}, m.fields...), ", "))
		}
		p("")
	}
	tableOf := func(name string, s *descriptorpb.ServiceDescriptorProto, methods []pyMethod) {
		p("\n#: The table of the calls of the service %s, in the order of its methods.", s.GetName())
		p("%s = (", name)
		for _, m := range methods {
			p("    Method(name=%q, path=%q, request=%s, reply=%s, method=%q, fields=%s),", m.name, m.path, m.request, m.reply, m.method, pyTuple(m.fields))
		}
		p(")")
	}
	tableOf("METHODS", s, methods)
	if client != s {
		tableOf(table, client, called)
	}
	p("\n")
	p("def handler(calls):")
	p(`    """The grpcio handler of the service %s (G4-D7).`, s.GetName())
	p("")
	p("    Each call is served by the helper of aiops_sdk._calls, which the caller passes:")
	p("    the behavior of the call decodes the request, dispatches it, and packs the reply")
	p("    into the message class that METHODS names.")
	p(`    """`)
	p("    return grpc.method_handlers_generic_handler(")
	p("        %q,", f.GetPackage()+"."+s.GetName())
	p("        {")
	for i, m := range methods {
		kind, serve := "unary_unary", "unary"
		if m.stream {
			kind, serve = "stream_stream", "stream"
		}
		p("            %q: grpc.%s_rpc_method_handler(", m.name, kind)
		p("                calls.%s(METHODS[%d]),", serve, i)
		p("                request_deserializer=%s.FromString,", m.request)
		p("                response_serializer=%s.SerializeToString,", m.reply)
		p("            ),")
	}
	p("        },")
	p("    )")
	return b.Bytes()
}

// pyModuleDoc is the docstring of the module of a definition.
func pyModuleDoc(d plugingen.Definition) string {
	switch d.Remote {
	case plugingen.Both:
		return "The definition is marked both: a remote plugin declares a contribution with the base class of its\nregistry, and calls the calls of its second service through the call context, which holds a Client\nunder the key that this module declares."
	case "contrib":
		return "The definition is marked contrib: a remote plugin declares a contribution with the base class\nof its registry, which carries the key that this module declares."
	case "callback":
		return "The definition is marked callback: a plugin calls the calls of its service through the call\ncontext, which holds a Client under each key that this module declares, and listens on the\nhooks that it declares, each at a stage of its own."
	}
	return "The definition is marked remote no and owns a hook marked remote: a plugin listens on the\nhooks that this module declares. A listener takes the call context and then one parameter per\nfield of the request of the call that stands for its hook, and returns the verdict."
}

// pyVersioned is <name>_v<N> for the proto file f of a definition.
func pyVersioned(f string) string {
	seg := strings.Split(path.Dir(f), "/")
	n := len(seg)
	return seg[n-2] + "_" + seg[n-1]
}

// pyTuple is the Python tuple of names.
func pyTuple(names []string) string {
	var b strings.Builder
	b.WriteByte('(')
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", n)
	}
	if len(names) == 1 {
		b.WriteByte(',')
	}
	b.WriteByte(')')
	return b.String()
}

// pyTupleInts is the Python tuple of numbers.
func pyTupleInts(ns []int) string {
	var b strings.Builder
	b.WriteByte('(')
	for i, n := range ns {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d", n)
	}
	if len(ns) == 1 {
		b.WriteByte(',')
	}
	b.WriteByte(')')
	return b.String()
}
