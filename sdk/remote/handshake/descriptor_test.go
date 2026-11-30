package handshake

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The generated Go of the handshake (ADR-063 decision 6; ADR-041 decision 1), read through
// the registry that the generated files fill from init, under the file names that the one
// root of tools/proto-roots.txt gives them: Hello with its three fields, Kind with its
// three values, and the unary call Handshake.Hello of call.proto, whose request and answer
// are Hello. A Hello that a peer writes from the descriptor alone, as the other SDKs do,
// reads back as the generated message and writes the same bytes.
func TestGeneratedHandshake(t *testing.T) {
	expectfail.Run(t, "no Go is generated from the handshake before the first run of the compiler (ADR-063 decision 45)", func(t testing.TB) {
		hf, err := protoregistry.GlobalFiles.FindFileByPath("sdk/remote/handshake/handshake.proto")
		if err != nil {
			t.Fatal(err)
		}
		if hf.Package() != "aiops.remote.handshake" || hf.Imports().Len() != 0 || hf.Services().Len() != 0 {
			t.Errorf("handshake.proto: package %s, %d imports, %d services", hf.Package(), hf.Imports().Len(), hf.Services().Len())
		}
		hello := hf.Messages().ByName("Hello")
		if hello == nil {
			t.Fatal("handshake.proto declares no Hello")
		}
		for _, f := range []struct {
			name, kind string
			number     protoreflect.FieldNumber
			list, mp   bool
		}{{"majors", "uint32", 1, true, false}, {"kind", "enum", 2, false, false}, {"diagnostics", "message", 3, false, true}} {
			fd := hello.Fields().ByName(protoreflect.Name(f.name))
			if fd == nil || fd.Number() != f.number || fd.Kind().String() != f.kind || fd.IsList() != f.list || fd.IsMap() != f.mp {
				t.Errorf("Hello.%s: %v, want number %d, kind %s", f.name, fd, f.number, f.kind)
			}
		}
		if hello.Fields().Len() != 3 {
			t.Errorf("Hello has %d fields", hello.Fields().Len())
		}
		if d := hello.Fields().ByName("kind"); d != nil && d.Enum().FullName() != "aiops.remote.handshake.Kind" {
			t.Errorf("Hello.kind is a %s", d.Enum().FullName())
		}
		if d := hello.Fields().ByName("diagnostics"); d != nil && d.IsMap() && (d.MapKey().Kind() != protoreflect.StringKind || d.MapValue().Kind() != protoreflect.StringKind) {
			t.Errorf("Hello.diagnostics maps %s to %s", d.MapKey().Kind(), d.MapValue().Kind())
		}
		kind := hf.Enums().ByName("Kind")
		if kind == nil || kind.Values().Len() != 3 {
			t.Fatalf("Kind: %v", kind)
		}
		for name, n := range map[protoreflect.Name]protoreflect.EnumNumber{"KIND_UNSPECIFIED": 0, "KERNEL": 1, "PLUGIN": 2} {
			if v := kind.Values().ByName(name); v == nil || v.Number() != n {
				t.Errorf("Kind.%s: %v, want %d", name, v, n)
			}
		}

		cf, err := protoregistry.GlobalFiles.FindFileByPath("sdk/remote/handshake/call.proto")
		if err != nil {
			t.Fatal(err)
		}
		if cf.Package() != "aiops.remote.handshake" || cf.Imports().Len() != 1 || cf.Imports().Get(0).Path() != "sdk/remote/handshake/handshake.proto" ||
			cf.Messages().Len() != 0 || cf.Services().Len() != 1 {
			t.Errorf("call.proto: package %s, %d imports, %d messages, %d services", cf.Package(), cf.Imports().Len(), cf.Messages().Len(), cf.Services().Len())
		}
		svc := cf.Services().ByName("Handshake")
		if svc == nil || svc.FullName() != "aiops.remote.handshake.Handshake" || svc.Methods().Len() != 1 {
			t.Fatalf("call.proto: the service Handshake: %v", svc)
		}
		m := svc.Methods().ByName("Hello")
		if m == nil || m.Input() != hello || m.Output() != hello || m.IsStreamingClient() || m.IsStreamingServer() {
			t.Errorf("Handshake.Hello: %v, want a unary call from Hello to Hello", m)
		}

		dyn := dynamicpb.NewMessage(hello)
		majors := dyn.Mutable(hello.Fields().ByName("majors")).List()
		majors.Append(protoreflect.ValueOfUint32(0))
		majors.Append(protoreflect.ValueOfUint32(7))
		dyn.Set(hello.Fields().ByName("kind"), protoreflect.ValueOfEnum(2))
		diag := dyn.Mutable(hello.Fields().ByName("diagnostics")).Map()
		diag.Set(protoreflect.ValueOfString("sdk").MapKey(), protoreflect.ValueOfString("a module"))
		wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(dyn)
		if err != nil {
			t.Fatal(err)
		}
		mt, err := protoregistry.GlobalTypes.FindMessageByName("aiops.remote.handshake.Hello")
		if err != nil {
			t.Fatal(err)
		}
		gen := mt.New().Interface()
		if _, ok := gen.(*dynamicpb.Message); ok {
			t.Fatal("the registry holds no generated Hello")
		}
		if err := proto.Unmarshal(wire, gen); err != nil {
			t.Fatal(err)
		}
		again, err := proto.MarshalOptions{Deterministic: true}.Marshal(gen)
		if err != nil || !bytes.Equal(again, wire) {
			t.Errorf("a Hello read as the generated message writes %x (%v), want %x", again, err, wire)
		}
	})
}
