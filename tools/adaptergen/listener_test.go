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

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// doors is the Go source of the definition of the tests that owns two hooks marked remote, one of
// them raw, whose payloads have every type that a field may have.
const doors = `package doors

type Ask struct {
	Digest [32]byte
	Kind, Who string
	Refs []entity.Ref
	At time.Time
}

type Peek struct{ Text string }

type Word string

var (
	Opens = gate.New[Ask]("doors/opens", Key, []Word{Yes, No}, "first", "last")
	OnPeek = gate.New[Peek]("doors/pre-peek", Key, []Word{Yes, No})
)
`

const (
	str     = descriptorpb.FieldDescriptorProto_TYPE_STRING
	bytes32 = descriptorpb.FieldDescriptorProto_TYPE_BYTES
	int64s  = descriptorpb.FieldDescriptorProto_TYPE_INT64
)

func message(name string, fields ...*descriptorpb.FieldDescriptorProto) *descriptorpb.DescriptorProto {
	for i, f := range fields {
		f.Number = proto.Int32(int32(i + 1))
	}
	return &descriptorpb.DescriptorProto{Name: proto.String(name), Field: fields}
}

func wireField(name string, typ descriptorpb.FieldDescriptorProto_Type, list ...bool) *descriptorpb.FieldDescriptorProto {
	label := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	if len(list) > 0 {
		label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	}
	return &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Type: typ.Enum(), Label: label.Enum()}
}

func rpcOf(name string) *descriptorpb.MethodDescriptorProto {
	return &descriptorpb.MethodDescriptorProto{Name: proto.String(name), InputType: proto.String(".aiops.def.doors.v0." + name + "Request"), OutputType: proto.String(".aiops.def.doors.v0." + name + "Reply")}
}

// doorsInput is the proto of doors, its definition and its source, which a case edits.
func doorsInput(t testing.TB, source string) (*descriptorpb.FileDescriptorProto, plugingen.Definition, []*ast.File) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "doors.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	f := &descriptorpb.FileDescriptorProto{Name: proto.String("sdk/def/doors/v0/doors.proto"), Package: proto.String("aiops.def.doors.v0"), Syntax: proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			message("OpensRequest", wireField("digest", bytes32), wireField("kind", str), wireField("who", str), wireField("refs", str, true), wireField("at_unix_nanos", int64s)),
			message("OpensReply", wireField("verdict", str)),
			message("PrePeekRequest", wireField("text", str)),
			message("PrePeekReply", wireField("verdict", str)),
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Doors"), Method: []*descriptorpb.MethodDescriptorProto{rpcOf("Opens"), rpcOf("PrePeek")}}}}
	return f, plugingen.Definition{Name: "doors", Path: mp + "/sdk/def/doors/v0", Version: "0.2", Remote: "no", Hooks: map[string]plugingen.Hook{
		"doors/opens": {Remote: "yes"}, "doors/pre-peek": {Remote: "raw"}, "doors/shut": {Remote: "no"}}}, []*ast.File{file}
}

// Both halves of the listeners of a definition that owns hooks marked remote (ADR-041 decision 14;
// ADR-066 decision 7): every text of a hook marked yes passes the scrub before it crosses, and
// nothing of one marked raw does. They stand beside the glue in one Go package.
func TestListenerGolden(t *testing.T) {
	f, d, files := doorsInput(t, doors)
	got, err := listener(f, d, files)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "zz_listener.go.golden")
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
		t.Errorf("the listeners differ from %s:\n%s", golden, got)
	}
	peek := string(got[bytes.Index(got, []byte(`case "doors/pre-peek":`)):])
	if opens := strings.TrimSuffix(string(got), peek); !strings.Contains(opens, "[]*string{&in.Kind, &in.Who}") || !strings.Contains(opens, "&in.Refs[i]") ||
		strings.Count(opens, "pii.ScrubAll(") != 1 || strings.Contains(peek, "ScrubAll(") {
		t.Errorf("the scrub is not on every text of the hook marked yes and on none of the one marked raw:\n%s", got)
	}
	gen, err := glue(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{f}})
	if err != nil {
		t.Fatal(err)
	}
	gen["sdk/remote/def/doors/v0/zz_listener.go"] = got
	if err := once(gen); err != nil {
		t.Error(err)
	}
	// A definition marked contrib has its adapter and its server in zz_adapter.go.
	d.Remote = "contrib"
	if got, err = listener(f, d, files); err != nil || strings.Contains(string(got), "const Definition") || strings.Contains(string(got), "type server") || !strings.Contains(string(got), "func (adapter) Hooks()") {
		t.Errorf("the listeners of a definition marked contrib: %v\n%s", err, got)
	}
}

// A field that crosses is one of the payload, in its order and its form, and a field of the payload
// that no field of the wire has refuses the run, so nothing new crosses unseen.
func TestListenerRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		source [2]string
		edit   func(f *descriptorpb.FileDescriptorProto, d *plugingen.Definition)
		want   string
	}{
		"no gate":             {[2]string{`"doors/opens"`, `"doors/open"`}, nil, "declares no gate"},
		"a new field":         {[2]string{"At time.Time", "At time.Time\n\tBody string"}, nil, "OpensRequest has 5 fields"},
		"a type of its own":   {[2]string{"At time.Time", "At time.Duration"}, nil, "the type time.Duration"},
		"an embedded type":    {[2]string{"At time.Time", "time.Time"}, nil, "a field of the type time.Time"},
		"a payload elsewhere": {[2]string{"gate.New[Ask]", "gate.New[other.Ask]"}, nil, "a struct of its own"},
		"no rpc": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method = f.Service[0].Method[1:]
		}, want: "no rpc Opens for the hook doors/opens"},
		"a stream": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.Service[0].Method[0].ServerStreaming = proto.Bool(true)
		}, want: "no unary call"},
		"another name": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.MessageType[0].Field[1].Name = proto.String("sort")
		}, want: "no field kind"},
		"another number": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.MessageType[0].Field[1].Number, f.MessageType[0].Field[2].Number = proto.Int32(3), proto.Int32(2)
		}, want: "the field kind of OpensRequest is not number 2"},
		"another type": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.MessageType[0].Field[0].Type = str.Enum()
		}, want: "the field digest of OpensRequest"},
		"no list": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.MessageType[0].Field[3].Label = descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
		}, want: "the field refs of OpensRequest"},
		"another reply": {edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition) {
			f.MessageType[1].Field[0].Name = proto.String("answer")
		}, want: "OpensReply has no field verdict"},
		"a callback": {edit: func(_ *descriptorpb.FileDescriptorProto, d *plugingen.Definition) { d.Remote = "callback" }, want: "writes no listener"},
	} {
		source := doors
		if c.source[0] != "" {
			source = strings.Replace(doors, c.source[0], c.source[1], 1)
		}
		f, d, files := doorsInput(t, source)
		if c.edit != nil {
			c.edit(f, &d)
		}
		if _, err := listener(f, d, files); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
