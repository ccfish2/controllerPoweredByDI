package networkpolicy

import (
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	NodeAgentControlFullMethodName = "/dolphin.networkpolicy.v1.NodeAgentControl/Connect"
	MessageTypeAgentHello          = "AgentHello"
	MessageTypeAgentStatus         = "AgentStatus"
	MaxPolicyMessageBytes          = 32 * 1024 * 1024
)

type NodeAgentControlServer interface {
	Connect(grpc.ServerStream) error
}

// NodeAgentControlServiceDesc describes the bidirectional streaming RPC without
// generated code. Replace this with generated protobuf stubs once the wire schema
// is frozen; callers depend only on the RPC contract.
var NodeAgentControlServiceDesc = grpc.ServiceDesc{
	ServiceName: "dolphin.networkpolicy.v1.NodeAgentControl",
	HandlerType: (*NodeAgentControlServer)(nil),
	Streams: []grpc.StreamDesc{{
		StreamName: "Connect",
		Handler: func(server any, stream grpc.ServerStream) error {
			return server.(NodeAgentControlServer).Connect(stream)
		},
		ServerStreams: true,
		ClientStreams: true,
	}},
}

func RegisterNodeAgentControlServer(registrar grpc.ServiceRegistrar, server NodeAgentControlServer) {
	registrar.RegisterService(&NodeAgentControlServiceDesc, server)
}

func NewAgentHello(nodeName string) (*structpb.Struct, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("nodeName is required")
	}
	return structpb.NewStruct(map[string]any{
		"protocolVersion": ProtocolVersion,
		"type":            MessageTypeAgentHello,
		"nodeName":        nodeName,
	})
}

func ParseAgentHello(message *structpb.Struct) (string, error) {
	if message == nil {
		return "", fmt.Errorf("hello message is nil")
	}
	fields := message.AsMap()
	if fields["protocolVersion"] != ProtocolVersion {
		return "", fmt.Errorf("unsupported agent protocol version %v", fields["protocolVersion"])
	}
	if fields["type"] != MessageTypeAgentHello {
		return "", fmt.Errorf("expected %s message", MessageTypeAgentHello)
	}
	nodeName, _ := fields["nodeName"].(string)
	if nodeName == "" {
		return "", fmt.Errorf("nodeName is required")
	}
	return nodeName, nil
}

func NewAgentStatus(nodeName, revision string, applied bool, message string) (*structpb.Struct, error) {
	if nodeName == "" {
		return nil, fmt.Errorf("nodeName is required")
	}
	if revision == "" {
		return nil, fmt.Errorf("revision is required")
	}
	return structpb.NewStruct(map[string]any{
		"protocolVersion": ProtocolVersion,
		"type":            MessageTypeAgentStatus,
		"nodeName":        nodeName,
		"revision":        revision,
		"applied":         applied,
		"message":         message,
	})
}

func ParseAgentStatus(message *structpb.Struct) (AgentStatusMessage, error) {
	if message == nil {
		return AgentStatusMessage{}, fmt.Errorf("status message is nil")
	}
	fields := message.AsMap()
	if fields["protocolVersion"] != ProtocolVersion {
		return AgentStatusMessage{}, fmt.Errorf("unsupported agent protocol version %v", fields["protocolVersion"])
	}
	if fields["type"] != MessageTypeAgentStatus {
		return AgentStatusMessage{}, fmt.Errorf("expected %s message", MessageTypeAgentStatus)
	}
	nodeName, ok := fields["nodeName"].(string)
	if !ok || nodeName == "" {
		return AgentStatusMessage{}, fmt.Errorf("nodeName is required")
	}
	revision, ok := fields["revision"].(string)
	if !ok || revision == "" {
		return AgentStatusMessage{}, fmt.Errorf("revision is required")
	}
	applied, ok := fields["applied"].(bool)
	if !ok {
		return AgentStatusMessage{}, fmt.Errorf("applied must be a boolean")
	}
	statusMessage, ok := fields["message"].(string)
	if !ok {
		return AgentStatusMessage{}, fmt.Errorf("message must be a string")
	}
	return AgentStatusMessage{
		NodeName: nodeName,
		Revision: revision,
		Applied:  applied,
		Message:  statusMessage,
	}, nil
}
