package handshake

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// answer is a server of the call that answers each Hello as a plugin that speaks its
// majors.
type answer struct{}

func (answer) Hello(_ context.Context, in *Hello) (*Hello, error) {
	return &Hello{Majors: in.GetMajors(), Kind: Kind_PLUGIN}, nil
}

// The glue of the call that tools/adaptergen writes, zz_call.go (ADR-041 decision 1;
// ADR-063 decision 13): its service descriptor names the service and the one unary call
// of call.proto, and a Hello sent through its client reaches its server and returns,
// over a connection of the transport.
func TestGlue(t *testing.T) {
	expectfail.Run(t, "no Go is generated from the handshake before the first run of the compiler (ADR-063 decision 45)", func(t testing.TB) {
		d, err := protoregistry.GlobalFiles.FindDescriptorByName("aiops.remote.handshake.Handshake")
		if err != nil {
			t.Fatal(err)
		}
		svc := d.(protoreflect.ServiceDescriptor)
		sd := Handshake_ServiceDesc
		if sd.ServiceName != string(svc.FullName()) || sd.Metadata != svc.ParentFile().Path() || len(sd.Methods) != 1 || sd.Methods[0].MethodName != "Hello" ||
			len(sd.Streams) != 0 || Handshake_Hello_FullMethodName != "/aiops.remote.handshake.Handshake/Hello" {
			t.Errorf("the service descriptor of the glue: %+v, %s", sd, Handshake_Hello_FullMethodName)
		}

		lis := bufconn.Listen(1 << 20)
		s := grpc.NewServer()
		RegisterHandshakeServer(s, answer{})
		go s.Serve(lis)
		defer s.Stop()
		cc, err := grpc.NewClient("passthrough:///handshake", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
		if err != nil {
			t.Fatal(err)
		}
		defer cc.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		got, err := NewHandshakeClient(cc).Hello(ctx, &Hello{Majors: []uint32{0}, Kind: Kind_KERNEL})
		if want := (&Hello{Majors: []uint32{0}, Kind: Kind_PLUGIN}); err != nil || !proto.Equal(got, want) {
			t.Errorf("Hello through the glue: %v, %v, want %v", got, err, want)
		}
	})
}
