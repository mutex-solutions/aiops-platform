package main

import (
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// camel gives a field the Go name that protoc-gen-go gives it, which the adapter names
// for the field and its getter (ADR-063 decision 13): each name is checked against the
// name that the generator library of protoc-gen-go, at the pin of the root module, gives
// it, a letter after a digit starting a new word among them, and a field named as a
// method that protoc-gen-go writes on the message, or as the getter of a field before it,
// taking a _.
func TestCamelIsTheNameOfProtocGenGo(t *testing.T) {
	expectfail.Run(t, "camel leaves out the _ that protoc-gen-go adds to a field named as a method of the message or as the getter of a field before it", func(t testing.TB) {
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
		for _, fd := range gen.Files[0].Messages[0].Fields {
			if got := camel(string(fd.Desc.Name())); got != fd.GoName {
				t.Errorf("camel(%q) = %q, and protoc-gen-go names the field %q", fd.Desc.Name(), got, fd.GoName)
			}
		}
	})
}
