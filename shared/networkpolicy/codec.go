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
	if config.Revision == "" {
		return nil, fmt.Errorf("revision is required")
	}
	if config.APIVersion == "" {
		config.APIVersion = ProtocolVersion
	} else if config.APIVersion != ProtocolVersion {
		return nil, fmt.Errorf("unsupported config apiVersion %q", config.APIVersion)
	}
	if config.Kind == "" {
		config.Kind = MessageTypeNodePolicyConfig
	} else if config.Kind != MessageTypeNodePolicyConfig {
		return nil, fmt.Errorf("unexpected config kind %q", config.Kind)
	}
	envelope := Message{ProtocolVersion: ProtocolVersion, Type: MessageTypeNodePolicyConfig,
		NodeName: config.NodeName, Revision: config.Revision, Payload: &config}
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
	if in == nil {
		return NodePolicyConfig{}, fmt.Errorf("policy envelope is nil")
	}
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
	if envelope.NodeName == "" || envelope.Revision == "" {
		return NodePolicyConfig{}, fmt.Errorf("nodeName and revision are required")
	}
	if envelope.Payload == nil {
		return NodePolicyConfig{}, fmt.Errorf("policy payload is required")
	}
	config := *envelope.Payload
	if config.NodeName != envelope.NodeName || config.Revision != envelope.Revision {
		return NodePolicyConfig{}, fmt.Errorf("envelope and payload metadata do not match")
	}
	if config.APIVersion != ProtocolVersion || config.Kind != MessageTypeNodePolicyConfig {
		return NodePolicyConfig{}, fmt.Errorf("unexpected policy payload apiVersion/kind %q/%q", config.APIVersion, config.Kind)
	}
	return config, nil
}
