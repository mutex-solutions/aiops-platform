package main

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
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

// adapterMarks are the cases of TestAdapter that fail until the adapter writer is written.
var adapterMarks = expectfail.Set{
	"the adapter of a contrib definition":                            "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"the Go of a definition is in sdk/remote/def":                    "the generator gives the proto of a definition no Go package yet (ADR-063 decision 44)",
	"several results":                                                "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"an rpc with no Go method":                                       "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a Go method with no rpc":                                        "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a field type outside the toys' set":                             "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a field that names no parameter":                                "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a parameter outside the toys' set":                              "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a stream":                                                       "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a definition proto that imports anything":                       "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a Register that takes more than a name and the contribution":    "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a definition that is not marked contrib":                        "the adapter writer of the generator is not written (ADR-063 decision 13)",
	"a definition package with no Registry, Key or Label of its own": "the adapter writer of the generator is not written (ADR-063 decision 13)",
}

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
		{name: "a stream", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Service[0].Method[0].ServerStreaming = proto.Bool(true)
		}, want: "the rpc Greeter.Greet is a stream; a contribution method is a unary call"},
		{name: "a definition proto that imports anything", edit: func(f *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, _ *string) {
			f.Dependency = []string{"sdk/def/other/v0/other.proto"}
		}, want: "imports sdk/def/other/v0/other.proto; the proto of a definition imports nothing (ADR-063 decision 44)"},
		{name: "a Register that takes more than a name and the contribution", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "Register(c *kernel.Context, name string, g Greeter) error", "Register(c *kernel.Context, name string, g Greeter, spec string) error", 1)
		}, want: "a Register takes a name and the contribution and nothing more"},
		{name: "a definition that is not marked contrib", edit: func(_ *descriptorpb.FileDescriptorProto, d *plugingen.Definition, _ *string) {
			d.Remote = "callback"
		}, want: `the definition is marked remote "callback"; the generator writes the adapter of a definition marked contrib (ADR-063 decision 13)`},
		{name: "a definition package with no Registry, Key or Label of its own", edit: func(_ *descriptorpb.FileDescriptorProto, _ *plugingen.Definition, src *string) {
			*src = strings.Replace(*src, "func Label(", "func label(", 1)
		}, want: "the definition package declares no interface Registry, no key Key or no func Label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapterMarks.Run(t, tc.name, func(t testing.TB) {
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
		})
	}
	// The wire types, the glue and the adapter of a definition are the package
	// sdk/remote/def/<name>/v<N>, named <name>, and the proto stays beside the definition.
	t.Run("the Go of a definition is in sdk/remote/def", func(t *testing.T) {
		adapterMarks.Run(t, "the Go of a definition is in sdk/remote/def", func(t testing.TB) {
			const proto = "sdk/def/greeters/v0/greeters.proto"
			args, err := protocArgs([]string{"."}, []string{proto}, "p", "o", "s")
			if err != nil || !slices.Contains(args, "--go_opt=M"+proto+"="+mp+"/sdk/remote/def/greeters/v0;greeters") {
				t.Errorf("protocArgs: %v, %q", err, args)
			}
			set, _ := adapterInput(t)
			gen, err := glue(set)
			if _, ok := gen["sdk/remote/def/greeters/v0/zz_greeters.go"]; err != nil || !ok || len(gen) != 1 {
				t.Errorf("the glue of a definition: %v, %v", err, slices.Sorted(maps.Keys(gen)))
			}
		})
	})
}

func stringField(name string, n int32) *descriptorpb.FieldDescriptorProto {
	return &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n),
		Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()}
}
