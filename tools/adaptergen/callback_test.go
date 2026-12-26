// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// notes is the proto of the definition of the tests that is marked callback, and what the
// generator reads of its definition.yaml.
func notes(t testing.TB) (*descriptorpb.FileDescriptorSet, plugingen.Definition) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "callback.textproto"))
	if err != nil {
		t.Fatal(err)
	}
	set := new(descriptorpb.FileDescriptorSet)
	if err := prototext.Unmarshal(b, set); err != nil {
		t.Fatal(err)
	}
	return set, plugingen.Definition{Name: "notes", Version: "0.3", Remote: "callback"}
}

// The callbacks of a definition marked callback (ADR-041 decision 13; ADR-064 decision 39):
// a typed client over the session of an activation and the wire form that the proxy serves,
// each method under the name of its rpc, and nothing that names the Go interface of the
// definition. They stand beside the glue in one Go package.
func TestCallbackGolden(t *testing.T) {
	set, d := notes(t)
	got, err := callback(set.File[0], d)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "zz_callback.go.golden")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the callbacks differ from %s:\n%s", golden, got)
	}
	gen, err := glue(set)
	if err != nil {
		t.Fatal(err)
	}
	gen["sdk/remote/def/notes/v0/zz_callback.go"] = got
	if err := once(gen); err != nil {
		t.Error(err)
	}
}

func TestCallbackRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(f *descriptorpb.FileDescriptorProto, d *plugingen.Definition)
		want string
	}{
		{"a definition marked contrib", func(_ *descriptorpb.FileDescriptorProto, d *plugingen.Definition) { d.Remote = "contrib" },
			`the definition is marked remote "contrib", not callback`},
		{"proto2", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) { f.Syntax = nil }, "is not written in proto3"},
		{"a proto of another namespace", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Package = proto.String("aiops.test.notes.v0")
		},
			"declares the package aiops.test.notes.v0, where its path gives aiops.def.notes.v0"},
		{"a proto of another major", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Package = proto.String("aiops.def.notes.v1")
		}, "declares the package aiops.def.notes.v1, where its path gives aiops.def.notes.v0"},
		{"an import", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) { f.Dependency = []string{"x.proto"} }, "imports x.proto"},
		{"no service", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) { f.Service = nil }, "declares 0 services"},
		{"two services", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service = append(f.Service, f.Service[0])
		}, "declares 2 services"},
		{"a server stream", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method[0].ServerStreaming = proto.Bool(true)
		}, "the rpc Notes.Read is a stream"},
		{"a client stream", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method[1].ClientStreaming = proto.Bool(true)
		}, "the rpc Notes.Write is a stream"},
		{"a request of another rpc", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method[1].InputType = f.Service[0].Method[0].InputType
		}, "the rpc Notes.Write takes .aiops.def.notes.v0.ReadRequest and returns .aiops.def.notes.v0.WriteReply, not WriteRequest and WriteReply"},
		{"a reply of another rpc", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method[0].OutputType = f.Service[0].Method[1].OutputType
		}, "the rpc Notes.Read takes .aiops.def.notes.v0.ReadRequest and returns .aiops.def.notes.v0.WriteReply, not ReadRequest and ReadReply"},
		{"an rpc named as the field of the client", func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			m := f.Service[0].Method[0]
			m.Name, m.InputType, m.OutputType = proto.String("S"), proto.String(".aiops.def.notes.v0.SRequest"), proto.String(".aiops.def.notes.v0.SReply")
		}, "the rpc Notes.S has the name of the field of Client"},
	} {
		set, d := notes(t)
		tc.edit(set.File[0], &d)
		if out, err := callback(set.File[0], d); err == nil || out != nil || !strings.HasPrefix(err.Error(), "sdk/def/notes/v0/notes.proto: ") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

// Where the adapter of a contrib definition is written by hand, the generator writes what every
// adapter has: the lines up to the registry are those of a generated adapter, whatever the
// messages of the proto hold.
func TestNamed(t *testing.T) {
	set, d := notes(t)
	if out, err := named(set.File[0], d); err == nil || out != nil || !strings.Contains(err.Error(), `the definition is marked remote "callback", not contrib`) {
		t.Errorf("a definition marked callback: %v", err)
	}
	d.Remote = "contrib"
	out, err := named(set.File[0], d)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := parser.ParseFile(token.NewFileSet(), "zz_adapter.go", out, parser.ParseComments); err != nil || !ast.IsGenerated(f) || f.Name.Name != "notes" {
		t.Fatalf("the file does not parse, does not say it is generated or is not of the package: %v\n%s", err, out)
	}
	for _, want := range []string{"const Definition = \"notes@0.3\"\n", "var Adapter remote.Adapter = adapter{}\n", "RegisterNotesServer(r, server{target})\n",
		"type registry struct{ s remote.Session }\n", "type server struct {\n\ttarget func(context.Context, string) (any, error)\n}\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the file has no %q:\n%s", want, out)
		}
	}
	for _, by := range []string{") Register(", ") Inventory(", "func New"} {
		if strings.Contains(string(out), by) {
			t.Errorf("the file has %q, which adapter.go writes:\n%s", by, out)
		}
	}
}

// A definition marked both has a service for its contribution and then one for its callbacks: the
// adapter names the first and has the const Definition, and the callbacks are those of the second
// (ADR-048 decision 16).
func TestADefinitionOfBothMarks(t *testing.T) {
	set, d := notes(t)
	d.Remote = plugingen.Both
	if _, err := callback(set.File[0], d); err == nil || !strings.Contains(err.Error(), "declares 1 services") {
		t.Errorf("both marks with one service: %v", err)
	}
	pad := proto.CloneOf(set.File[0].Service[0])
	pad.Name = proto.String("Pad")
	set.File[0].Service = append([]*descriptorpb.ServiceDescriptorProto{pad}, set.File[0].Service...)
	calls, err := callback(set.File[0], d)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(calls); strings.Contains(s, "const Definition") || !strings.Contains(s, "func Callbacks(srv NotesServer)") {
		t.Errorf("the callbacks are not those of the second service, or name the definition again:\n%s", s)
	}
	out, err := named(set.File[0], d)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out); !strings.Contains(s, "const Definition = \"notes@0.3\"") || !strings.Contains(s, "RegisterPadServer(r, server{target})") {
		t.Errorf("the adapter does not serve the first service:\n%s", s)
	}
}
