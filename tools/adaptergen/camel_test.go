package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// goNames gives the fields of a message the Go names that protoc-gen-go gives them, which
// the adapter names for each field and its getter (ADR-063 decision 13): each name is
// checked against the name that the generator library of protoc-gen-go, at the pin of the
// root module, gives it, a letter after a digit starting a new word among them, and a
// field named as a method that protoc-gen-go writes on the message, or as the getter of a
// field before it, taking a _. The field of a Go name is its snake case, which splits at
// a digit and in a run of upper-case letters where the Go name splits, and so does the Go
// name that protoc-gen-go gives the field (the owner answers of 2026-12-05, answer 2,
// under ADR-041 decision 35).
func TestCamelIsTheNameOfProtocGenGo(t *testing.T) {
	names := []string{"msg", "run_id", "result", "result_1", "result_2", "ipv4addr", "x2y", "s3_bucket", "sha256sum", "a_b_c",
		"reset", "string", "proto_message", "marshal", "unmarshal", "extension_range_array", "extension_map", "descriptor", "x", "get_x",
		"base64_data", "user_id_list", "http_server"}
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
	got, byField := goNames(names), map[string]string{}
	for i, fd := range gen.Files[0].Messages[0].Fields {
		byField[string(fd.Desc.Name())] = fd.GoName
		if got[i] != fd.GoName {
			t.Errorf("the field %q is named %q, and protoc-gen-go names it %q", fd.Desc.Name(), got[i], fd.GoName)
		}
	}
	expectfail.Run(t, "snake puts no _ after a digit or before the last letter of a run of upper-case letters", func(t testing.TB) {
		for _, n := range []struct{ goName, field, protoc string }{
			{"runID", "run_id", "RunId"}, {"base64Data", "base64_data", "Base64Data"}, {"s3Bucket", "s3_bucket", "S3Bucket"},
			{"userIDList", "user_id_list", "UserIdList"}, {"HTTPServer", "http_server", "HttpServer"},
		} {
			if f := snake(n.goName); f != n.field || byField[f] != n.protoc {
				t.Errorf("the Go name %s has the field %q, which protoc-gen-go names %q; want %q, named %q", n.goName, f, byField[f], n.field, n.protoc)
			}
		}
	})
}

// camel gives a message the Go name that protoc-gen-go gives it, from its name relative
// to its package, nested names joined by a dot, and the glue holds the names that it
// writes to it: each name is checked against the generator library of protoc-gen-go, at
// the pin of the root module, a letter after a digit, an underscore and a dot before a
// lower-case letter, and an underscore that starts a name among them.
func TestCamelNamesMessagesAsProtocGenGo(t *testing.T) {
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
}

// The adapter sets and reads each parameter and each result through the field named for
// it, under the Go names that protoc-gen-go gives the fields, which tell apart two fields
// whose names give one Go name in the order in which the message declares them and not
// in the order of their numbers. A request or a reply may declare its fields against
// their numbers, which the generator compares with the Go signature (the owner answers of
// 2026-12-04 on group 1, answer 9, under ADR-041 decision 35), so each Go name that the
// adapter writes is checked against the generator library of protoc-gen-go, at the pin of
// the root module, for fields that give one Go name declared against their numbers.
func TestGoNamesOfFieldsDeclaredAgainstTheirNumbers(t *testing.T) {
	marks := expectfail.Set{"parameters base64Data and userIDList": "the generator wants the fields base64data and user_idlist"}
	for _, tc := range []struct {
		name, sig       string
		params, results []string // the names of the Go signature, in its order
		in, out         []*descriptorpb.FieldDescriptorProto
	}{
		{"parameters a1b and a1_b", "(ctx context.Context, a1b string, a1_b string) (string, error)", []string{"a1b", "a1_b"}, []string{"result"},
			[]*descriptorpb.FieldDescriptorProto{stringField("a1_b", 2), stringField("a1b", 1)}, []*descriptorpb.FieldDescriptorProto{stringField("result", 1)}},
		{"parameters x2 and getX2", "(ctx context.Context, x2 string, getX2 string) (string, error)", []string{"x2", "getX2"}, []string{"result"},
			[]*descriptorpb.FieldDescriptorProto{stringField("get_x2", 2), stringField("x2", 1)}, []*descriptorpb.FieldDescriptorProto{stringField("result", 1)}},
		{"results a1b and a1_b", "(ctx context.Context, who string) (a1b string, a1_b string, err error)", []string{"who"}, []string{"a1b", "a1_b"},
			[]*descriptorpb.FieldDescriptorProto{stringField("who", 1)}, []*descriptorpb.FieldDescriptorProto{stringField("a1_b", 2), stringField("a1b", 1)}},
		// The field of a Go name is its snake case, which splits at a digit and in a run of
		// upper-case letters (the owner answers of 2026-12-05, answer 2).
		{"parameters base64Data and userIDList", "(ctx context.Context, base64Data string, userIDList string) (string, error)", []string{"base64Data", "userIDList"}, []string{"result"},
			[]*descriptorpb.FieldDescriptorProto{stringField("user_id_list", 2), stringField("base64_data", 1)}, []*descriptorpb.FieldDescriptorProto{stringField("result", 1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marks.Run(t, tc.name, func(t testing.TB) {
				set, src := adapterInput(t)
				yaml, err := os.ReadFile(filepath.Join(greeters, "sdk", "def", "greeters", "v0", "definition.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				d, err := plugingen.ParseDefinition(mp+"/sdk/def/greeters/v0", yaml)
				if err != nil {
					t.Fatal(err)
				}
				f := set.File[0]
				f.MessageType[0].Field, f.MessageType[1].Field = tc.in, tc.out
				file, err := parser.ParseFile(token.NewFileSet(), "greeters.go", strings.Replace(src, "(ctx context.Context, who string) (string, error)", tc.sig, 1), parser.SkipObjectResolution)
				if err != nil {
					t.Fatal(err)
				}
				got, err := adapter(f, d, []*ast.File{file})
				if err != nil {
					t.Fatal(err)
				}
				named := proto.Clone(f).(*descriptorpb.FileDescriptorProto)
				named.Options = &descriptorpb.FileOptions{GoPackage: proto.String("example.org/greeters")}
				gen, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{FileToGenerate: []string{f.GetName()}, ProtoFile: []*descriptorpb.FileDescriptorProto{named}})
				if err != nil {
					t.Fatal(err)
				}
				goName := map[string]string{} // by message and field
				for _, m := range gen.Files[0].Messages {
					for _, fd := range m.Fields {
						goName[m.GoIdent.GoName+"."+string(fd.Desc.Name())] = fd.GoName
					}
				}
				var gets, sets, results, reads []string
				for _, p := range tc.params {
					n := goName["GreetRequest."+snake(p)]
					gets, sets = append(gets, "in.Get"+n+"()"), append(sets, n+": "+p)
				}
				for _, r := range tc.results {
					n := goName["GreetReply."+r]
					results, reads = append(results, n+": "+r), append(reads, "reply.Get"+n+"()")
				}
				for _, want := range []string{"Greet(ctx, " + strings.Join(gets, ", ") + ")", "&GreetRequest{" + strings.Join(sets, ", ") + "}",
					"&GreetReply{" + strings.Join(results, ", ") + "}", "return " + strings.Join(reads, ", ") + ", nil"} {
					if !strings.Contains(string(got), want) {
						t.Errorf("the adapter does not hold %q, with the Go names of protoc-gen-go; it reads\n%s", want, got)
					}
				}
			})
		})
	}
}
