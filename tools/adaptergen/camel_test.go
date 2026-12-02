package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// goNames gives the fields of a message the Go names that protoc-gen-go gives them, which
// the adapter names for each field and its getter (ADR-063 decision 13): each name is
// checked against the name that the generator library of protoc-gen-go, at the pin of the
// root module, gives it, a letter after a digit starting a new word among them, and a
// field named as a method that protoc-gen-go writes on the message, or as the getter of a
// field before it, taking a _.
func TestCamelIsTheNameOfProtocGenGo(t *testing.T) {
	names := []string{"msg", "run_id", "result", "result_1", "result_2", "ipv4addr", "x2y", "s3_bucket", "sha256sum", "a_b_c",
		"reset", "string", "proto_message", "marshal", "unmarshal", "extension_range_array", "extension_map", "descriptor", "x", "get_x"}
	msg := &descriptorpb.DescriptorProto{Name: proto.String("M")}
	for i, n := range names {
		msg.Field = append(msg.Field, &descriptorpb.FieldDescriptorProto{Name: proto.String(n), Number: proto.Int32(int32(i + 1)),
			Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()})
	}
	f := &descriptorpb.FileDescriptorProto{Name: proto.String("x.proto"), Package: proto.String("x"), Syntax: proto.String("proto3"),
		Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.org/x")}, MessageType: []*descriptorpb.DescriptorProto{msg}}
	gen, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{FileToGenerate: []string{"x.proto"}, ProtoFile: []*descriptorpb.FileDescriptorProto{f}})
	if err != nil {
		t.Fatal(err)
	}
	got := goNames(names)
	for i, fd := range gen.Files[0].Messages[0].Fields {
		if got[i] != fd.GoName {
			t.Errorf("the field %q is named %q, and protoc-gen-go names it %q", fd.Desc.Name(), got[i], fd.GoName)
		}
	}
}

// camel gives a message the Go name that protoc-gen-go gives it, from its name relative
// to its package, nested names joined by a dot, and the glue holds the names that it
// writes to it: each name is checked against the generator library of protoc-gen-go, at
// the pin of the root module, a letter after a digit, an underscore and a dot before a
// lower-case letter, and an underscore that starts a name among them.
func TestCamelNamesMessagesAsProtocGenGo(t *testing.T) {
	expectfail.Run(t, "camel reads a dot as any other character, where protoc-gen-go drops it before a lower-case letter and writes an underscore for it otherwise", func(t testing.TB) {
		nested := []*descriptorpb.DescriptorProto{{Name: proto.String("part")}, {Name: proto.String("_Part")}, {Name: proto.String("Part")}, {Name: proto.String("x2y")}}
		f := &descriptorpb.FileDescriptorProto{Name: proto.String("x.proto"), Package: proto.String("x"), Syntax: proto.String("proto3"),
			Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.org/x")}, MessageType: []*descriptorpb.DescriptorProto{
				{Name: proto.String("Req2x")}, {Name: proto.String("Get_req")}, {Name: proto.String("_Req")}, {Name: proto.String("Res"), NestedType: nested}}}
		gen, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{FileToGenerate: []string{"x.proto"}, ProtoFile: []*descriptorpb.FileDescriptorProto{f}})
		if err != nil {
			t.Fatal(err)
		}
		var check func(ms []*protogen.Message)
		check = func(ms []*protogen.Message) {
			for _, m := range ms {
				if name := strings.TrimPrefix(string(m.Desc.FullName()), "x."); camel(name) != m.GoIdent.GoName {
					t.Errorf("the message %q is named %q, and protoc-gen-go names it %q", name, camel(name), m.GoIdent.GoName)
				}
				check(m.Messages)
			}
		}
		check(gen.Files[0].Messages)
	})
}
