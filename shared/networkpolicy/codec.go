package networkpolicy

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// EncodeConfig converts the versioned envelope to a protobuf Struct suitable
// for a gRPC stream. This avoids committing generated code before the schema review.
func EncodeConfig(config NodePolicyConfig) (*structpb.Struct, error) {
	if config.NodeName == "" {
		return nil, fmt.Errorf("nodeName is required")
	}
	if config.APIVersion == "" {
		config.APIVersion = ProtocolVersion
	}
	if config.Kind == "" {
		config.Kind = MessageTypeNodePolicyConfig
	}
	envelope := Message{ProtocolVersion: ProtocolVersion, Type: MessageTypeNodePolicyConfig,
		NodeName: config.NodeName, Revision: config.Revision, Payload: config}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("marshal policy envelope: %w", err)
	}
	out := &structpb.Struct{}
	if err := protojson.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("encode policy envelope as protobuf Struct: %w", err)
	}
	return out, nil
}

func DecodeConfig(in *structpb.Struct) (NodePolicyConfig, error) {
	var envelope Message
	data, err := protojson.Marshal(in)
	if err != nil {
		return NodePolicyConfig{}, fmt.Errorf("marshal protobuf envelope: %w", err)
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return NodePolicyConfig{}, fmt.Errorf("decode policy envelope: %w", err)
	}
	if envelope.ProtocolVersion != ProtocolVersion {
		return NodePolicyConfig{}, fmt.Errorf("unsupported protocol version %q", envelope.ProtocolVersion)
	}
	if envelope.Type != MessageTypeNodePolicyConfig {
		return NodePolicyConfig{}, fmt.Errorf("unexpected message type %q", envelope.Type)
	}
	payload, err := json.Marshal(envelope.Payload)
	if err != nil {
		return NodePolicyConfig{}, fmt.Errorf("marshal policy payload: %w", err)
	}
	var config NodePolicyConfig
	if err := json.Unmarshal(payload, &config); err != nil {
		return NodePolicyConfig{}, fmt.Errorf("decode policy config: %w", err)
	}
	if config.NodeName != envelope.NodeName || config.Revision != envelope.Revision {
		return NodePolicyConfig{}, fmt.Errorf("envelope and payload metadata do not match")
	}
	return config, nil
}
