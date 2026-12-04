package main

import (
	"bytes"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// greeters is the root of the tree of the definition of the tests, sdk/def/greeters/v0.
var greeters = filepath.Join("testdata", "def")

// adapterInput reads the descriptor set of the proto of the definition greeters and the
// Go source of its package.
func adapterInput(t testing.TB) (*descriptorpb.FileDescriptorSet, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(greeters, "greeters.textproto"))
	if err != nil {
		t.Fatal(err)
	}
	var set descriptorpb.FileDescriptorSet
	if err := prototext.Unmarshal(b, &set); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "greeters.go"))
	if err != nil {
		t.Fatal(err)
	}
	return &set, string(src)
}

// The adapter of a definition marked contrib (ADR-063 decisions 13 and 44; ADR-041
// decision 35, addition of 2026-11-30, answers 1 and 11), from the proto, the
// definition.yaml beside it and the Go interfaces of the definition package. Its Go is the
// package sdk/remote/def/<name>/v<N>, named <name>, beside the wire types and the glue.
// The plugin half provides the registry key in a plugin process: Register crosses as a
// Register of the session with the ledger label of the definition, a dispatch method
// makes no call and returns remote.ErrNotOffered, Inventory lists the names that the
// activation holds, and the service serves each call on the registration that it names.
// The kernel half is the contribution interface over the call path of the kernel side,
// plain Go turned into the messages and back. The generator supports what the toy
// registries use and nothing more (08-profiles-roadmap-adrs.md:680) and refuses the rest.
func TestAdapter(t *testing.T) {
	golden := filepath.Join(greeters, "zz_adapter.go.golden")
	for _, tc := range []struct {
		name string
		edit func(f *descriptorpb.FileDescriptorProto, d *plugingen.Definition, src *string)
		want string // a part of the error, or "" for no error
		has  []string
	}{
		{name: "the adapter of a contrib definition"},
		{name: "several results", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (string, string, error)", 1)
			r := f.MessageType[1]
			r.Field = []*descriptorpb.FieldDescriptorProto{stringField("result_1", 1), stringField("result_2", 2)}
		}, has: []string{"result_1, result_2, err := t.(def.Greeter).Greet(ctx, in.GetWho())", "&GreetReply{Result_1: result_1, Result_2: result_2}",
			`return "", "", err`, "return reply.GetResult_1(), reply.GetResult_2(), nil"}},
		// A method may return an error alone, as the Run of commands and the Create of
		// loader do; the handler declares a result under the name of its field, so that
		// name is not one that the adapter writes.
		{name: "a method that returns only an error", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) error", 1)
			f.MessageType[1].Field = nil
		}, has: []string{"err = t.(def.Greeter).Greet(ctx, in.GetWho())", "reply := &GreetReply{}", "return err\n\t}\n\treturn nil\n}"}},
		{name: "a result whose field is a name that the adapter writes", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (In string, err error)", 1)
			f.MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("in", 1)}
		}, want: "the method Greet names a result In, whose field in is a name that the adapter writes"},
		// The handler declares each result under the name of its field, so that name is no
		// keyword of Go, as the field of a result Type, Range or Map would be.
		{name: "a result whose field is a keyword of Go", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (Type string, err error)", 1)
			f.MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("type", 1)}
		}, want: "the method Greet names a result Type, whose field type is a keyword of Go"},
		// The kernel half calls new and returns nil, so a parameter of either name would
		// shadow the builtin.
		{name: "a parameter named new", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, new string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("new", 1)}
		}, want: "the method Greet names a parameter new, a name that the adapter writes"},
		{name: "a parameter named nil", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, nil string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("nil", 1)}
		}, want: "the method Greet names a parameter nil, a name that the adapter writes"},
		// The kernel half passes each parameter on as a value, and the handler declares each
		// result and sets it in the reply, so neither may be the blank identifier.
		{name: "a parameter named _", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, _ string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("_", 1)}
		}, want: "the method Greet names a parameter _, which the kernel half passes on as a value"},
		{name: "a result named _", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (_ string, err error)", 1)
			f.MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("_", 1)}
		}, want: "the method Greet names a result _, which the handler declares and sets in the reply"},
		// The kernel half is a type named as the service with a lower-case first letter,
		// beside the names that the adapter declares and imports and those that the file of
		// protoc-gen-go imports, and its body writes the request, the reply and the full
		// name of the method, which a parameter of that name would shadow.
		{name: "a service named as a type of the adapter", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Server")
		}, want: "the service Server names the kernel half server, a name that the package of the adapter declares or imports"},
		{name: "a service named as an import of the adapter", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Context")
		}, want: "the service Context names the kernel half context, a name that the package of the adapter declares or imports"},
		{name: "a service named as an import of the messages", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Sync")
		}, want: "the service Sync names the kernel half sync, a name that the package of the adapter declares or imports"},
		// The kernel half is a package-level type, which shadows a predeclared name of Go
		// that the adapter, the glue or the file of protoc-gen-go uses, as new, string and
		// error are, and which init cannot be.
		{name: "a service named as a builtin function", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "New")
		}, want: "the service New names the kernel half new, which is predeclared in Go or is init"},
		{name: "a service named as a predeclared type", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "String")
		}, want: "the service String names the kernel half string, which is predeclared in Go or is init"},
		{name: "a service named init", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Init")
		}, want: "the service Init names the kernel half init, which is predeclared in Go or is init"},
		// The constructor of the kernel half, New<Service>(call remote.Invoker, effect
		// uint64), returns the type of the kernel half, so a parameter of either name would
		// hide the type in its body.
		{name: "a service named Call", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Call")
		}, want: "the service Call names the kernel half call, which is a parameter of NewCall, its constructor, whose body names the type"},
		{name: "a service named Effect", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "Effect")
		}, want: "the service Effect names the kernel half effect, which is a parameter of NewEffect, its constructor, whose body names the type"},
		// protoc-gen-go declares, beside the messages, names of the file of the proto at the
		// package level, file_<path>_proto_ followed by rawDesc, msgTypes, init and the like,
		// <path> the path of the proto with each '/' and '.' as '_', so the kernel half may
		// start as none of them.
		{name: "a service named as the init of the file of protoc-gen-go", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "File_sdk_def_greeters_v0_greeters_proto_init")
		}, want: "the service File_sdk_def_greeters_v0_greeters_proto_init names the kernel half file_sdk_def_greeters_v0_greeters_proto_init, which starts as the file-level names file_sdk_def_greeters_v0_greeters_proto_ that protoc-gen-go declares for its proto"},
		{name: "a service named as the raw descriptor of the file of protoc-gen-go", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			rename(f, src, "File_sdk_def_greeters_v0_greeters_proto_rawDesc")
		}, want: "the service File_sdk_def_greeters_v0_greeters_proto_rawDesc names the kernel half file_sdk_def_greeters_v0_greeters_proto_rawDesc, which starts as the file-level names file_sdk_def_greeters_v0_greeters_proto_ that protoc-gen-go declares for its proto"},
		// The kernel half has a constructor, New<Service>, beside the messages <Method>Request
		// and <Method>Reply that protoc-gen-go declares, so a service and an rpc whose names
		// give one of them would declare that name twice.
		{name: "a constructor named as the request of an rpc", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			renameRPC(f, src, "ThingRequest", "NewThing")
		}, want: "the service ThingRequest names the constructor of the kernel half NewThingRequest, which is the name of a message of its proto"},
		{name: "a constructor named as the reply of an rpc", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			renameRPC(f, src, "ThingReply", "NewThing")
		}, want: "the service ThingReply names the constructor of the kernel half NewThingReply, which is the name of a message of its proto"},
		{name: "a parameter named as the request of its method", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, GreetRequest string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("greet_request", 1)}
		}, want: "the method Greet names a parameter GreetRequest, a name that the adapter writes"},
		{name: "a parameter named as the reply of its method", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, GreetReply string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("greet_reply", 1)}
		}, want: "the method Greet names a parameter GreetReply, a name that the adapter writes"},
		{name: "a parameter named as the full name of its method", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, Greeter_Greet_FullMethodName string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("greeter_greet_full_method_name", 1)}
		}, want: "the method Greet names a parameter Greeter_Greet_FullMethodName, a name that the adapter writes"},
		// protoc-gen-go adds _ to the Go name of a field, and so of its getter, while it is
		// a method that it writes on the message, as Descriptor and Reset are, or the name
		// or the getter of a field before it (protogen, makeNameUnique).
		{name: "a field whose Go name protoc-gen-go suffixes", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, descriptor string) (reset string, err error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("descriptor", 1)}
			f.MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("reset", 1)}
		}, has: []string{"reset, err := t.(def.Greeter).Greet(ctx, in.GetDescriptor_())", "&GreetReply{Reset_: reset}",
			"&GreetRequest{Descriptor_: descriptor}", "return reply.GetReset_(), nil"}},
		{name: "a field named as the getter of a field before", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, x2 string, getX2 string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("x2", 1), stringField("get_x2", 2)}
		}, has: []string{"t.(def.Greeter).Greet(ctx, in.GetX2(), in.GetGetX2_())", "&GreetRequest{X2: x2, GetX2_: getX2}"}},
		// protoc-gen-go adds no _ to a field whose Go name is ProtoReflect, a method of every
		// message, so the message that it writes does not compile.
		{name: "a field named as the method ProtoReflect", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, protoReflect string) (string, error)", 1)
			f.MessageType[0].Field = []*descriptorpb.FieldDescriptorProto{stringField("proto_reflect", 1)}
		}, want: "the method Greet gives a message the field proto_reflect, whose Go name ProtoReflect protoc-gen-go also gives a method of the message"},
		{name: "an rpc with no Go method", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Service[0].Method = append(f.Service[0].Method, &descriptorpb.MethodDescriptorProto{Name: proto.String("Wave"),
				InputType: proto.String(".aiops.def.greeters.v0.GreetRequest"), OutputType: proto.String(".aiops.def.greeters.v0.GreetReply")})
		}, want: "the rpc Greeter.Wave has no method Wave in the interface Greeter"},
		{name: "a Go method with no rpc", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "type Greeter interface {\n", "type Greeter interface {\n\tWave(ctx context.Context, who string) (string, error)\n", 1)
		}, want: "the method Wave of the interface Greeter has no rpc in the service"},
		{name: "a field type outside the toys' set", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType[0].Field[0].Type = descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()
		}, want: "GreetRequest: the field who is not a string, the one field type of the toys' set"},
		{name: "a field that names no parameter", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType[0].Field[0].Name = proto.String("whom")
		}, want: `GreetRequest: the fields are ["whom"], and the Go method gives ["who"]`},
		{name: "a parameter outside the toys' set", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who int) (string, error)", 1)
		}, want: "the method Greet takes a parameter outside the toys' set, a named string"},
		// The parameters are read by name, so a context that shares its group with another
		// name is a second context, refused as it is when written on its own.
		{name: "a second context in the group of the first", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx, parent context.Context, who string) (string, error)", 1)
		}, want: "the method Greet takes a parameter outside the toys' set, a named string"},
		{name: "a stream", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Service[0].Method[0].ServerStreaming = proto.Bool(true)
		}, want: "the rpc Greeter.Greet is a stream; a contribution method is a unary call"},
		{name: "a definition proto that imports anything", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Dependency = []string{"sdk/def/other/v0/other.proto"}
		}, want: "imports sdk/def/other/v0/other.proto; the proto of a definition imports nothing (ADR-063 decision 44)"},
		{name: "a Register that takes more than a name and the contribution", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Register(c *kernel.Context, name string, g Greeter) error", "Register(c *kernel.Context, name string, g Greeter, spec string) error", 1)
		}, want: "a Register takes a name and the contribution and nothing more"},
		// The registry of the adapter is a type of another package, which cannot implement
		// an interface that has an unexported method.
		{name: "an unexported method of the Registry", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "\tInventory() []string\n", "\tseal() error\n\tInventory() []string\n", 1)
		}, want: "the method seal of the interface Registry is not exported, so the registry of the adapter, in another package, cannot implement it"},
		// The plugin half answers a dispatch method with the zero value of each result before
		// remote.ErrNotOffered, which the toys' set has for a string alone.
		{name: "a dispatch method that returns a context", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "\tInventory() []string\n", "\tScope(name string) (context.Context, error)\n\tInventory() []string\n", 1)
		}, want: "Registry.Scope returns a type outside the toys' set for a result of a dispatch method, string and error"},
		{name: "a definition that is not marked contrib", edit: func(_ *descriptorpb.FileDescriptorProto, d *plugingen.Definition, _ *string) {
			d.Remote = "callback"
		}, want: `the definition is marked remote "callback"; the generator writes the adapter of a definition marked contrib (ADR-063 decision 13)`},
		{name: "a definition package with no Registry, Key or Label of its own", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "func Label(", "func label(", 1)
		}, want: "the definition package declares no interface Registry, no key Key or no func Label"},
		// The plugin half calls def.Label with the name of a registration and provides
		// def.Key with the registry, so each has that shape, which the Label of commands,
		// of a path, does not have.
		{name: "a Label of two names", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, `func Label(name string) string { return "greeters:" + name }`, `func Label(kind, name string) string { return kind + ":" + name }`, 1)
		}, want: "the func Label is not func Label(string) string, which the adapter calls with the name of a registration"},
		{name: "a Label of a path", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, `func Label(name string) string { return "greeters:" + name }`, `func Label(path []string) string { return "greeters:" + path[0] }`, 1)
		}, want: "the func Label is not func Label(string) string, which the adapter calls with the name of a registration"},
		{name: "a Key of another value type", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "kernel.NewKey[Registry]", "kernel.NewKey[Greeter]", 1)
		}, want: "the key Key is not a var of kernel.NewKey[Registry], which the adapter provides with the registry"},
		{name: "a message that is no request or reply of an rpc", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType = append(f.MessageType, &descriptorpb.DescriptorProto{Name: proto.String("Spare"), Field: []*descriptorpb.FieldDescriptorProto{stringField("x", 7)}})
		}, want: "declares the message Spare, which is no <Method>Request or <Method>Reply of an rpc, outside the toys' set"},
		{name: "a nested message", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType[0].NestedType = []*descriptorpb.DescriptorProto{{Name: proto.String("Inner"), Field: []*descriptorpb.FieldDescriptorProto{stringField("y", 9)}}}
		}, want: "the message GreetRequest declares a nested message or enum, outside the toys' set"},
		{name: "an enum", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.EnumType = []*descriptorpb.EnumDescriptorProto{{Name: proto.String("Mood"), Value: []*descriptorpb.EnumValueDescriptorProto{{Name: proto.String("MOOD_UNSPECIFIED"), Number: proto.Int32(0)}}}}
		}, want: "declares the enum Mood, outside the toys' set"},
		{name: "a field in a oneof", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType[0].OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("pick")}}
			f.MessageType[0].Field[0].OneofIndex = proto.Int32(0)
		}, want: "GreetRequest: the field who is in a oneof or optional, outside the toys' set"},
		{name: "an optional field", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.MessageType[0].OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("_who")}}
			f.MessageType[0].Field[0].OneofIndex, f.MessageType[0].Field[0].Proto3Optional = proto.Int32(0), proto.Bool(true)
		}, want: "GreetRequest: the field who is in a oneof or optional, outside the toys' set"},
		// The package is aiops.def.<name>.v<N>, from the path, a namespace of the
		// definition's own that names its service on the wire, and the file is proto3, whose
		// string fields have no presence (ADR-041 decision 35, addition of 2026-11-30,
		// answer 1).
		{name: "a package that is not the one of its path", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Package = proto.String("aiops.remote.v0")
			m := f.Service[0].Method[0]
			m.InputType, m.OutputType = proto.String(".aiops.remote.v0.GreetRequest"), proto.String(".aiops.remote.v0.GreetReply")
		}, want: "declares the package aiops.remote.v0, where its path gives aiops.def.greeters.v0"},
		{name: "a proto2 file", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Syntax = nil
		}, want: "is written in proto2; the proto of a definition is proto3, the toys' set"},
		{name: "an editions file", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Syntax, f.Edition = proto.String("editions"), descriptorpb.Edition_EDITION_2023.Enum()
		}, want: "is written in editions; the proto of a definition is proto3, the toys' set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set, src := adapterInput(t)
			f := set.File[0]
			yaml, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "definition.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			d, err := plugingen.ParseDefinition(mp+"/sdk/def/greeters/v0", yaml)
			if err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				tc.edit(f, &d, &src)
			}
			file, err := parser.ParseFile(token.NewFileSet(), "greeters.go", src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			got, err := adapter(f, d, []*ast.File{file})
			switch {
			case tc.want != "":
				if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "sdk/def/greeters/v0/greeters.proto: ") {
					t.Errorf("err %v, want %q", err, tc.want)
				}
				return
			case err != nil:
				t.Fatal(err)
			case tc.has != nil:
				for _, s := range tc.has {
					if !bytes.Contains(got, []byte(s)) {
						t.Errorf("the adapter holds no %q:\n%s", s, got)
					}
				}
				return
			}
			// The generator reads the definition beside the proto, from the root it is given.
			if read, files, err := definitionOf(greeters, f); err != nil || !reflect.DeepEqual(read, d) || len(files) != 1 {
				t.Errorf("the definition beside %s: %+v, %d files, %v; want %+v and one file", f.GetName(), read, len(files), err, d)
			}
			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("the adapter (%v) reads\n%s\nwant\n%s", err, got, want)
			}
			gen, err := parser.ParseFile(token.NewFileSet(), golden, want, parser.ParseComments)
			if formatted, ferr := format.Source(want); err != nil || ferr != nil || !bytes.Equal(formatted, want) || !ast.IsGenerated(gen) || gen.Name.Name != "greeters" {
				t.Errorf("the golden does not parse, is not formatted, does not say it is generated or is not the package greeters: %v, %v", err, ferr)
			}
		})
	}
	// The wire types, the glue and the adapter of a definition are the package
	// sdk/remote/def/<name>/v<N>, named <name>, and the proto stays beside the definition.
	t.Run("the Go of a definition is in sdk/remote/def", func(t *testing.T) {
		const proto = "sdk/def/greeters/v0/greeters.proto"
		args, err := protocArgs([]string{"."}, []string{proto}, "p", "o", "s")
		if err != nil || !slices.Contains(args, "--go_opt=M"+proto+"="+mp+"/sdk/remote/def/greeters/v0;greeters") {
			t.Errorf("protocArgs: %v, %q", err, args)
		}
		set, _ := adapterInput(t)
		gen, err := glue(set)
		if _, ok := gen["sdk/remote/def/greeters/v0/zz_greeters_glue.go"]; err != nil || !ok || len(gen) != 1 {
			t.Errorf("the glue of a definition: %v, %v", err, slices.Sorted(maps.Keys(gen)))
		}
	})
}

// The files that the generator writes for a definition, the glue and the adapter, are
// built on every platform and outside the tests, and no two share a name, whatever the
// name of the definition within the grammar [a-z][a-z0-9]* of plugingen that is no
// keyword of Go, which goPackage refuses (TestProtocArgs). Go reads the
// last part of a file name after an underscore that is a GOOS or a GOARCH as a
// constraint and a name that ends in _test.go as a test, and windows, linux, test and
// adapter are names of that grammar.
func TestDefinitionFiles(t *testing.T) {
	for _, name := range []string{"windows", "linux", "test", "adapter"} {
		t.Run(name, func(t *testing.T) {
			set, src := adapterInput(t)
			f, pkg := set.File[0], "aiops.def."+name+".v0"
			f.Name, f.Package = proto.String("sdk/def/"+name+"/v0/"+name+".proto"), proto.String(pkg)
			for _, m := range f.Service[0].Method {
				m.InputType = proto.String(strings.Replace(m.GetInputType(), "aiops.def.greeters.v0", pkg, 1))
				m.OutputType = proto.String(strings.Replace(m.GetOutputType(), "aiops.def.greeters.v0", pkg, 1))
			}
			yaml, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "definition.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			d, err := plugingen.ParseDefinition(mp+"/sdk/def/greeters/v0", yaml)
			if err != nil {
				t.Fatal(err)
			}
			d.Name = name
			file, err := parser.ParseFile(token.NewFileSet(), "greeters.go", src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			gen, err := glue(set)
			if err != nil {
				t.Fatal(err)
			}
			b, err := adapter(f, d, []*ast.File{file})
			if err != nil {
				t.Fatal(err)
			}
			dir := "sdk/remote/def/" + name + "/v0"
			if _, ok := gen[dir+"/zz_adapter.go"]; ok {
				t.Errorf("the glue is %s/zz_adapter.go, the file of the adapter", dir)
			}
			gen[dir+"/zz_adapter.go"] = b
			for p, src := range gen {
				for _, platform := range [][2]string{{"linux", "amd64"}, {"darwin", "arm64"}} {
					ctx := build.Context{GOOS: platform[0], GOARCH: platform[1], Compiler: "gc",
						OpenFile: func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }}
					if ok, err := ctx.MatchFile(path.Dir(p), path.Base(p)); !ok || err != nil || strings.HasSuffix(p, "_test.go") {
						t.Errorf("%s is not built for %s/%s outside the tests: %v", p, platform[0], platform[1], err)
					}
				}
			}
		})
	}
}

// The generator checks the adapter against the Go files of the definition package that
// the go tool builds, and reads the repository root as a path. A file whose name starts
// with _ or ., which the go tool ignores, or one that a constraint leaves out, as a draft,
// may declare the contribution interface otherwise, and the adapter is checked against
// the one that Go builds; a root whose path holds [ is the directory of that name. Every
// build of the repository has the tags of plugingen.BuildFlags, grpcnotrace (ADR-020
// decision 27), so a file under that tag is read, and one that it leaves out is not.
func TestDefinitionOf(t *testing.T) {
	const draft = "package greeters\n\nimport \"context\"\n\n// Greeter is a draft.\ntype Greeter interface {\n\tGreet(ctx context.Context, who, lang string) (string, error)\n}\n"
	for _, tc := range []struct {
		name, root, head string // head precedes the source of greeters.go
		extra            map[string]string
	}{
		{"a root whose path holds a character of a glob pattern", "r[1]", "", nil},
		{"a file that the go tool ignores", "r", "", map[string]string{"_draft.go": draft}},
		{"a file that a constraint leaves out", "r", "", map[string]string{"a.go": "//go:build ignore\n\n" + draft}},
		{"a file under the tag of every build", "r", "//go:build grpcnotrace\n\n", nil},
		{"a file that the tag of every build leaves out", "r", "", map[string]string{"a.go": "//go:build !grpcnotrace\n\n" + draft}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), tc.root)
			dir := filepath.Join(root, "sdk", "def", "greeters", "v0")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for n, head := range map[string]string{"definition.yaml": "", "greeters.go": tc.head} {
				b, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", n))
				if err == nil {
					err = os.WriteFile(filepath.Join(dir, n), append([]byte(head), b...), 0o644)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			for n, src := range tc.extra {
				if err := os.WriteFile(filepath.Join(dir, n), []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			set, _ := adapterInput(t)
			d, files, err := definitionOf(root, set.File[0])
			if err != nil {
				t.Fatal(err)
			}
			got, err := adapter(set.File[0], d, files)
			want, rerr := os.ReadFile(filepath.Join(greeters, "zz_adapter.go.golden"))
			if err != nil || rerr != nil || !bytes.Equal(got, want) || len(files) != 1 {
				t.Errorf("the adapter from %d files: %v, %v; it reads\n%s", len(files), err, rerr, got)
			}
		})
	}
}

// Each message of a definition's proto numbers its fields from 1 in the order of the Go
// signature, <Method>Request in the order of the parameters after the context and
// <Method>Reply in the order of the results before the error, and the generator refuses
// a proto whose numbers differ (ADR-041 decision 35, addition of 2026-12-01, Q29 (a)).
// The numbers that follow that order are the cases of TestAdapter.
func TestFieldNumbers(t *testing.T) {
	twoResults := func(f *descriptorpb.FileDescriptorProto, src *string, first, second int32) {
		*src = strings.Replace(*src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (string, string, error)", 1)
		f.MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("result_1", first), stringField("result_2", second)}
	}
	for _, tc := range []struct {
		name string
		edit func(f *descriptorpb.FileDescriptorProto, src *string)
		want string
	}{
		{"a parameter's field that is not number 1", func(f *descriptorpb.FileDescriptorProto, _ *string) {
			f.MessageType[0].Field[0].Number = proto.Int32(2)
		}, "GreetRequest: the field who is number 2, and the order of the Go signature gives it 1"},
		{"results numbered against their order", func(f *descriptorpb.FileDescriptorProto, src *string) { twoResults(f, src, 2, 1) },
			"GreetReply: the field result_1 is number 2, and the order of the Go signature gives it 1"},
		{"results numbered with a gap", func(f *descriptorpb.FileDescriptorProto, src *string) { twoResults(f, src, 1, 3) },
			"GreetReply: the field result_2 is number 3, and the order of the Go signature gives it 2"},
	} {
		set, src := adapterInput(t)
		yaml, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		d, err := plugingen.ParseDefinition(mp+"/sdk/def/greeters/v0", yaml)
		if err != nil {
			t.Fatal(err)
		}
		tc.edit(set.File[0], &src)
		file, err := parser.ParseFile(token.NewFileSet(), "greeters.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := adapter(set.File[0], d, []*ast.File{file}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.want)
		}
	}
}

// The generator compares the fields of a message with the Go signature by their numbers
// and not by the order in which the proto declares them: sorted by number, the fields are
// the names of the Go signature, in its order, numbered 1 to n, so a proto that declares
// a field before one with a lower number passes (the owner answers of 2026-12-04 on group
// 1, answer 9, under ADR-041 decision 35).
func TestFieldNumbersNotInTheOrderOfDeclaration(t *testing.T) {
	expectfail.Run(t, "the generator compares the fields in the order in which the proto declares them", func(t testing.TB) {
		set, src := adapterInput(t)
		yaml, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		d, err := plugingen.ParseDefinition(mp+"/sdk/def/greeters/v0", yaml)
		if err != nil {
			t.Fatal(err)
		}
		src = strings.Replace(src, "Greet(ctx context.Context, who string) (string, error)", "Greet(ctx context.Context, who string) (string, string, error)", 1)
		set.File[0].MessageType[1].Field = []*descriptorpb.FieldDescriptorProto{stringField("result_2", 2), stringField("result_1", 1)}
		file, err := parser.ParseFile(token.NewFileSet(), "greeters.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := adapter(set.File[0], d, []*ast.File{file}); err != nil {
			t.Errorf("a reply that declares result_2, number 2, before result_1, number 1: %v, want the adapter", err)
		}
	})
}

// rename names the service of f and the contribution interface of src svc.
func rename(f *descriptorpb.FileDescriptorProto, src *string, svc string) {
	f.Service[0].Name = proto.String(svc)
	*src = strings.ReplaceAll(*src, "Greeter", svc)
}

// renameRPC names the service of f and the contribution interface of src svc, and the rpc
// Greet, its messages and its method rpc.
func renameRPC(f *descriptorpb.FileDescriptorProto, src *string, svc, rpc string) {
	rename(f, src, svc)
	*src = strings.Replace(*src, "Greet(ctx context.Context, who string)", rpc+"(ctx context.Context, who string)", 1)
	f.MessageType[0].Name, f.MessageType[1].Name = proto.String(rpc+"Request"), proto.String(rpc+"Reply")
	m := f.Service[0].Method[0]
	m.Name, m.InputType, m.OutputType = proto.String(rpc), proto.String(".aiops.def.greeters.v0."+rpc+"Request"), proto.String(".aiops.def.greeters.v0."+rpc+"Reply")
}

func stringField(name string, n int32) *descriptorpb.FieldDescriptorProto {
	return &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n),
		Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()}
}
