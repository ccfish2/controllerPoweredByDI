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
	logOutput := captureConfiguredNetworkPolicyLogger(t)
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
	require.Eventually(t, func() bool {
		got, ok := hub.StatusForNode("worker-a")
		return ok && got.Applied && got.InSync && got.AppliedRevision == "rev-1"
	}, time.Second, 10*time.Millisecond)

	require.Contains(t, logOutput.String(), "NetworkPolicy stream hub publish started")
	require.Contains(t, logOutput.String(), "NetworkPolicy stream hub publish returned")
	require.Contains(t, logOutput.String(), "NetworkPolicy stream send started")
	require.Contains(t, logOutput.String(), "NetworkPolicy stream send completed")
	require.Contains(t, logOutput.String(), "node agent reported policy reconciliation status")
}

func TestStreamHubTracksLatestAcknowledgement(t *testing.T) {
	hub := NewStreamHub()
	ctx := context.Background()

	require.NoError(t, hub.Publish(ctx, sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "rev-1"}))
	require.True(t, hub.recordStatus(sharednp.AgentStatusMessage{
		NodeName: "worker-a", Revision: "rev-1", Applied: true,
	}))
	status, ok := hub.StatusForNode("worker-a")
	require.True(t, ok)
	require.True(t, status.HasAcknowledgement)
	require.True(t, status.InSync)

	require.NoError(t, hub.Publish(ctx, sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "rev-2"}))
	status, ok = hub.StatusForNode("worker-a")
	require.True(t, ok)
	require.Equal(t, "rev-2", status.DesiredRevision)
	require.Equal(t, "rev-1", status.AppliedRevision)
	require.False(t, status.InSync)

	require.False(t, hub.recordStatus(sharednp.AgentStatusMessage{
		NodeName: "worker-a", Revision: "rev-1", Applied: false, Message: "stale failure",
	}))
	require.True(t, hub.recordStatus(sharednp.AgentStatusMessage{
		NodeName: "worker-a", Revision: "rev-2", Applied: false, Message: "nftables failed",
	}))
	status, ok = hub.StatusForNode("worker-a")
	require.True(t, ok)
	require.False(t, status.Applied)
	require.False(t, status.InSync)
	require.Equal(t, "nftables failed", status.Message)

	require.True(t, hub.recordStatus(sharednp.AgentStatusMessage{
		NodeName: "worker-a", Revision: "rev-2", Applied: true,
	}))
	status, ok = hub.StatusForNode("worker-a")
	require.True(t, ok)
	require.True(t, status.InSync)
	require.Equal(t, "rev-2", status.AppliedRevision)
}
