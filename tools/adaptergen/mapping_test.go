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

// mail is the source of a definition whose adapter is written by hand, with a field of each form.
const mail = `package mail

import (
	"context"
	"errors"
	"time"
)

var ErrTooLong, ErrLost = errors.New("too long"), errors.New("lost")

type Class string

type Letter struct {
	From, Text string
	Class      Class
	Kind       entity.Kind
	Pages      int
	Read       bool
	Body       []byte
	At         time.Time
	Wait       time.Duration
	Copies     []string
	About      []entity.Ref
	Labels     map[string]string
	Stamp      Stamp
	Cover      *Stamp
	Stamps     Stamps
}

type Stamps []Stamp

type Stamp struct{ Value string }

type Postman interface {
	Carry(ctx context.Context, l *Letter) (*Stamp, error)
}

type Registry interface {
	Register(c *kernel.Context, name string, p Postman) error
	Find(ctx context.Context, by *Stamp, most int) ([]Letter, *time.Time, error)
	Inventory() []Registration
}
`

// byHand is the adapter that somebody writes beside it, which calls three of the mappings.
const byHand = `package mail

func (r registry) Register(c *kernel.Context, name string, p def.Postman) error { return nil }

func use() { _, _, _ = wireLetter, readLetter, wireStamp }
`

func mailInput(t testing.TB, source, hand string) (*descriptorpb.FileDescriptorProto, plugingen.Definition, []*ast.File, string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "mail.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	by := filepath.Join(t.TempDir(), "adapter.go")
	if err := os.WriteFile(by, []byte(hand), 0o600); err != nil {
		t.Fatal(err)
	}
	const (
		text, whole, flag = descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT64, descriptorpb.FieldDescriptorProto_TYPE_BOOL
		raw, msg          = descriptorpb.FieldDescriptorProto_TYPE_BYTES, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	)
	return &descriptorpb.FileDescriptorProto{Name: proto.String("sdk/def/mail/v0/mail.proto"), Package: proto.String("aiops.def.mail.v0"), Syntax: proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{Name: proto.String("Error"), Value: []*descriptorpb.EnumValueDescriptorProto{
			{Name: proto.String("ERROR_UNSPECIFIED"), Number: proto.Int32(0)}, {Name: proto.String("ERROR_TOO_LONG"), Number: proto.Int32(1)}, {Name: proto.String("ERROR_LOST"), Number: proto.Int32(2)}}}},
		MessageType: []*descriptorpb.DescriptorProto{
			message("Letter", wireField("from_", text), wireField("text", text), wireField("class_", text), wireField("kind", text), wireField("pages", whole), wireField("read", flag),
				wireField("body", raw), wireField("at", text), wireField("wait_nanos", whole), wireField("copies", text, true), wireField("about", text, true),
				wireField("labels", msg, true), wireField("stamp", msg), wireField("cover", msg), wireField("stamps", msg, true)),
			message("Stamp", wireField("value", text)),
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Postman")}}}, plugingen.Definition{Name: "mail", Path: mp + "/sdk/def/mail/v0", Version: "0.1", Remote: "contrib"}, []*ast.File{file}, by
}

// Each message that is a Go type crosses field by field in both ways, where the adapter by hand
// calls for it; the errors cross by the names of the enum Error; and what a plugin is not offered
// answers so (ADR-041 decisions 10 and 35, the addition of 2026-12-24 on signals).
func TestMessagesGolden(t *testing.T) {
	f, d, files, by := mailInput(t, mail, byHand)
	got, err := messages(f, d, files, by, nil)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "zz_messages.go.golden")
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
		t.Errorf("the messages differ from %s:\n%s", golden, got)
	}
}

// An adapter by hand that has every method, for a proto with no error, needs no such file.
func TestNoMessages(t *testing.T) {
	f, d, files, by := mailInput(t, mail, strings.Replace(byHand, "func use() { _, _, _ = wireLetter, readLetter, wireStamp }",
		"func (r registry) Find() {}\nfunc (r registry) Inventory() {}\nfunc wireLetter() {}\nfunc use() { wireLetter() }", 1))
	f.EnumType = nil
	if b, err := messages(f, d, files, by, nil); b != nil || err != nil {
		t.Errorf("a file for nothing: %v\n%s", err, b)
	}
}

// A field that the Go type gains, loses or changes fails the run until the proto says the same, and
// so does an error with no var of the definition.
func TestMessagesRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		old, now string
		edit     func(f *descriptorpb.FileDescriptorProto)
		want     string
	}{
		"a new field":       {old: "Stamps     Stamps", now: "Stamps     Stamps\n\tMore string", want: "Letter has 15 fields, and the Go type gives it"},
		"another order":     {old: "From, Text string", now: "Text, From string", want: "the field text of Letter is not number 1"},
		"another type":      {old: "Pages      int", now: "Pages      string", want: "the field pages of Letter is not number 5"},
		"a type of no form": {old: "Pages      int", now: "Pages      float64", want: "the type Letter has a field of the type float64, which no message has"},
		"no such type":      {old: "type Letter struct", now: "type Lettre struct", want: "the message Letter is mapped, and the definition package declares no struct of that name"},
		"no such error":     {old: "ErrTooLong", now: "ErrLong", want: "the enum Error names too_long, and the definition package declares no ErrTooLong"},
		"an error of another form": {edit: func(f *descriptorpb.FileDescriptorProto) { f.EnumType[0].Value[1].Name = proto.String("TOO_LONG") },
			want: "the value TOO_LONG of the enum Error is not ERROR_ and a name in upper case"},
		"a method with no error": {old: "Find(ctx context.Context, by *Stamp, most int) ([]Letter, *time.Time, error)", now: "Find() []Letter",
			want: "the method Find of the interface Registry returns no error"},
	} {
		f, d, files, by := mailInput(t, strings.Replace(mail, tc.old, tc.now, 1), byHand)
		if tc.edit != nil {
			tc.edit(f)
		}
		if b, err := messages(f, d, files, by, nil); b != nil || err == nil || !strings.HasPrefix(err.Error(), "sdk/def/mail/v0/mail.proto: ") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// call is the source of a definition whose contribution has a stream, whose types hold those of another
// definition, and which has views that no message carries.
const call = `package call

import (
	"context"
	"encoding/json"

	parcels "github.com/mutex-solutions/aiops-platform/sdk/def/parcels/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var ErrLost = errors.New("lost")

type Size = parcels.Size

type Order struct {
	parcels.Caps
	Sizes  []Size
	Note   json.RawMessage
	Weight *float64
	Parcel *parcels.Parcel
	Shelf  Shelf
	Heard  []kernel.Audience
}

type Shelf interface{ Take(ctx context.Context) error }

type Move struct{ Size Size }

type Porter interface {
	Carry(ctx context.Context, o *Order, out Sink) error
}
`

const parcels = `package parcels

type Size string

type Caps struct {
	Most  int64
	Wait  time.Duration
}

type Parcel struct {
	Size  Size
	Inner []Parcel
}
`

// A stream of a contribution has both ends, and a message may stand for a type of another definition,
// or hold what one embeds. A field of an interface of the definition, or of a type of the kernel, stays
// in its process (ADR-041 decision 35, the addition of 2026-12-24 on a remote harness).
func TestAStreamAndTheTypesOfAnotherDefinition(t *testing.T) {
	const (
		text, whole = descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT64
		num, msg    = descriptorpb.FieldDescriptorProto_TYPE_DOUBLE, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	)
	parse := func(name, src string) []*ast.File {
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return []*ast.File{f}
	}
	of := func(f *descriptorpb.FieldDescriptorProto, typ string) *descriptorpb.FieldDescriptorProto {
		f.TypeName = proto.String(".aiops.def.call.v0." + typ)
		return f
	}
	build := func() *descriptorpb.FileDescriptorProto {
		weight := wireField("weight", num)
		weight.OneofIndex, weight.Proto3Optional = proto.Int32(0), proto.Bool(true)
		return &descriptorpb.FileDescriptorProto{Name: proto.String("sdk/def/call/v0/call.proto"), Package: proto.String("aiops.def.call.v0"), Syntax: proto.String("proto3"),
			EnumType: []*descriptorpb.EnumDescriptorProto{{Name: proto.String("Error"), Value: []*descriptorpb.EnumValueDescriptorProto{{Name: proto.String("ERROR_LOST"), Number: proto.Int32(1)}}}},
			MessageType: []*descriptorpb.DescriptorProto{
				message("CarryRequest", of(wireField("order", msg), "Order"), of(wireField("done", msg), "Done")),
				message("CarryReply", of(wireField("move", msg), "Move")),
				message("Done", wireField("failed", text), wireField("text", text)),
				message("Order", wireField("most", whole), wireField("wait_nanos", whole), wireField("sizes", text, true), wireField("note", text), weight, wireField("parcel", msg)),
				message("Parcel", wireField("size", text), wireField("inner", msg, true)),
				message("Move", wireField("size", text)),
			},
			Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Porter"), Method: []*descriptorpb.MethodDescriptorProto{{Name: proto.String("Carry"),
				InputType: proto.String(".aiops.def.call.v0.CarryRequest"), OutputType: proto.String(".aiops.def.call.v0.CarryReply"), ClientStreaming: proto.Bool(true), ServerStreaming: proto.Bool(true)}}}}}
	}
	d := plugingen.Definition{Name: "call", Path: mp + "/sdk/def/call/v0", Version: "0.1", Remote: plugingen.Both}
	by := filepath.Join(t.TempDir(), "adapter.go")
	if err := os.WriteFile(by, []byte("package call\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(at string) ([]*ast.File, error) {
		if at != mp+"/sdk/def/parcels/v0" {
			t.Errorf("the generator reads %s", at)
		}
		return parse("parcels.go", parcels), nil
	}
	got, err := messages(build(), d, parse("call.go", call), by, load)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "zz_stream.go.golden")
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
		t.Errorf("the messages differ from %s:\n%s", golden, got)
	}
	for name, tc := range map[string]struct {
		edit func(*descriptorpb.FileDescriptorProto)
		want string
	}{
		"a stream in one direction":     {func(f *descriptorpb.FileDescriptorProto) { f.Service[0].Method[0].ClientStreaming = nil }, "the rpc Porter.Carry is no stream in both directions"},
		"a request with no answer":      {func(f *descriptorpb.FileDescriptorProto) { f.MessageType[0].Field = f.MessageType[0].Field[:1] }, "the rpc Porter.Carry is no stream in both directions"},
		"an answer of another form":     {func(f *descriptorpb.FileDescriptorProto) { f.MessageType[2].Field[0].Name = proto.String("why") }, "Done has no field failed"},
		"a number that is always there": {func(f *descriptorpb.FileDescriptorProto) { f.MessageType[3].Field[4].OneofIndex = nil }, "the field weight of Order is not number 5"},
	} {
		f := build()
		tc.edit(f)
		if b, err := messages(f, d, parse("call.go", call), by, load); b != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
