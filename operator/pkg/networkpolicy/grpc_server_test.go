package networkpolicy

import (
	"context"
	"net"
	"testing"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestNodeAgentBidirectionalStreamReceivesLatestSnapshot(t *testing.T) {
	hub := NewStreamHub()
	server := grpc.NewServer()
	sharednp.RegisterNodeAgentControlServer(server, &ControlServer{Hub: hub})
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	require.NoError(t, err)
	defer conn.Close()

	stream, err := conn.NewStream(ctx, &sharednp.NodeAgentControlServiceDesc.Streams[0], sharednp.NodeAgentControlFullMethodName)
	require.NoError(t, err)
	hello, err := sharednp.NewAgentHello("worker-a")
	require.NoError(t, err)
	require.NoError(t, stream.SendMsg(hello))

	config := sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "rev-1"}
	require.NoError(t, hub.Publish(ctx, config))
	wire := &structpb.Struct{}
	require.NoError(t, stream.RecvMsg(wire))
	decoded, err := sharednp.DecodeConfig(wire)
	require.NoError(t, err)
	require.Equal(t, config.NodeName, decoded.NodeName)
	require.Equal(t, config.Revision, decoded.Revision)

	status, err := sharednp.NewAgentStatus("worker-a", "rev-1", true, "applied")
	require.NoError(t, err)
	require.NoError(t, stream.SendMsg(status))
}
