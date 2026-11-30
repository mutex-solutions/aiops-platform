package remotev0

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// pongs is a server of the session that answers each Ping with a Pong.
type pongs struct{}

func (pongs) Session(s grpc.BidiStreamingServer[KernelFrame, PluginFrame]) error {
	for n := uint64(1); ; n++ {
		f, err := s.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if f.GetPing() != nil {
			if err := s.Send(&PluginFrame{Id: n, Re: f.GetId(), Message: &PluginFrame_Pong{Pong: &Pong{}}}); err != nil {
				return err
			}
		}
	}
}

// The glue of the session that tools/adaptergen writes, zz_remote.go (ADR-041 decision 4;
// ADR-063 decision 13): its service descriptor names the service and the one
// bidirectional stream of remote.proto, and frames go both ways through its client and
// its server over a connection of the transport.
func TestGlue(t *testing.T) {
	expectfail.Run(t, "the messages of aiops.remote.v0 are not declared (ADR-041 decision 8)", func(t testing.TB) {
		d, err := protoregistry.GlobalFiles.FindDescriptorByName("aiops.remote.v0.Remote")
		if err != nil {
			t.Fatal(err)
		}
		svc := d.(protoreflect.ServiceDescriptor)
		sd := Remote_ServiceDesc
		if sd.ServiceName != string(svc.FullName()) || sd.Metadata != svc.ParentFile().Path() || len(sd.Methods) != 0 || len(sd.Streams) != 1 ||
			sd.Streams[0].StreamName != "Session" || !sd.Streams[0].ClientStreams || !sd.Streams[0].ServerStreams ||
			Remote_Session_FullMethodName != "/aiops.remote.v0.Remote/Session" {
			t.Errorf("the service descriptor of the glue: %+v, %s", sd, Remote_Session_FullMethodName)
		}

		lis := bufconn.Listen(1 << 20)
		s := grpc.NewServer()
		RegisterRemoteServer(s, pongs{})
		go s.Serve(lis)
		defer s.Stop()
		cc, err := grpc.NewClient("passthrough:///remote", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
		if err != nil {
			t.Fatal(err)
		}
		defer cc.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		session, err := NewRemoteClient(cc).Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for id := uint64(1); id <= 2; id++ {
			if err := session.Send(&KernelFrame{Id: id, Message: &KernelFrame_Ping{Ping: &Ping{}}}); err != nil {
				t.Fatal(err)
			}
			f, err := session.Recv()
			if err != nil || f.GetId() != id || f.GetRe() != id || f.GetPong() == nil {
				t.Fatalf("the answer to ping %d: %v, %v", id, f, err)
			}
		}
		if err := session.CloseSend(); err != nil {
			t.Fatal(err)
		}
		if f, err := session.Recv(); err != io.EOF {
			t.Errorf("after the kernel's last frame: %v, %v, want the end of the stream", f, err)
		}
	})
}
