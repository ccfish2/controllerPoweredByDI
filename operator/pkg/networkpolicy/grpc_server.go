package networkpolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
)

// StreamHub retains the newest full snapshot per node and fans it out to the
// currently connected agent. A reconnect therefore receives current desired
// state rather than depending on replaying every intermediate update.
var networkPolicyStreamLogger = slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
	Level: slog.LevelInfo,
})).With("component", "networkpolicy")

type StreamHub struct {
	mu              sync.RWMutex
	clients         map[string]chan *structpb.Struct
	latest          map[string]*structpb.Struct
	latestRevisions map[string]string
	statuses        map[string]sharednp.AgentStatusMessage
}

func NewStreamHub() *StreamHub {
	return &StreamHub{
		clients:         map[string]chan *structpb.Struct{},
		latest:          map[string]*structpb.Struct{},
		latestRevisions: map[string]string{},
		statuses:        map[string]sharednp.AgentStatusMessage{},
	}
}

func (h *StreamHub) Publish(ctx context.Context, config sharednp.NodePolicyConfig) error {
	publishStarted := time.Now()
	logger := networkPolicyStreamLogger.With(
		"node", config.NodeName,
		"revision", config.Revision,
		"policy_count", len(config.Policies),
	)
	logger.Info("NetworkPolicy stream hub publish started")

	wire, err := sharednp.EncodeConfig(config)
	if err != nil {
		logger.Error("NetworkPolicy stream hub publish failed", "error", err, "phase", "encode_config", "duration", time.Since(publishStarted))
		return err
	}

	h.mu.Lock()
	h.latest[config.NodeName] = wire
	h.latestRevisions[config.NodeName] = config.Revision
	queue := h.clients[config.NodeName]
	connected := queue != nil
	queueLengthBefore := 0
	queueLengthAfter := 0
	replacedStaleSnapshot := false
	if connected {
		queueLengthBefore = len(queue)
		// Full snapshots are replaceable: if the queue is full, discard the
		// stale snapshot and enqueue the newest revision.
		select {
		case queue <- wire:
		default:
			select {
			case <-queue:
				replacedStaleSnapshot = true
			default:
			}
			select {
			case queue <- wire:
			default:
			}
		}
		queueLengthAfter = len(queue)
	}
	h.mu.Unlock()

	fields := []any{
		"connected", connected,
		"queue_length_before", queueLengthBefore,
		"queue_length_after", queueLengthAfter,
		"replaced_stale_snapshot", replacedStaleSnapshot,
		"duration", time.Since(publishStarted),
	}
	if err := ctx.Err(); err != nil {
		logger.Error("NetworkPolicy stream hub publish returned context error", append([]any{"error", err}, fields...)...)
		return err
	}
	logger.Info("NetworkPolicy stream hub publish returned", fields...)
	return nil
}

// NodeAgentStatus describes the desired revision and the latest agent ACK.
type NodeAgentStatus struct {
	NodeName           string
	DesiredRevision    string
	AppliedRevision    string
	HasAcknowledgement bool
	Applied            bool
	InSync             bool
	Connected          bool
	Message            string
}

// StatusForNode returns in-memory status for a connected or known node.
func (h *StreamHub) StatusForNode(nodeName string) (NodeAgentStatus, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	status, ok := h.statuses[nodeName]
	desiredRevision, hasDesired := h.latestRevisions[nodeName]
	connected := h.clients[nodeName] != nil
	if !ok && !hasDesired && !connected {
		return NodeAgentStatus{}, false
	}
	return NodeAgentStatus{
		NodeName:           nodeName,
		DesiredRevision:    desiredRevision,
		AppliedRevision:    status.Revision,
		HasAcknowledgement: ok,
		Applied:            status.Applied,
		InSync:             ok && status.Applied && status.Revision == desiredRevision,
		Connected:          connected,
		Message:            status.Message,
	}, true
}

func (h *StreamHub) recordStatus(status sharednp.AgentStatusMessage) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.latestRevisions[status.NodeName] != status.Revision {
		return false
	}
	h.statuses[status.NodeName] = status
	return true
}

func (h *StreamHub) register(node string) (<-chan *structpb.Struct, func()) {
	queue := make(chan *structpb.Struct, 1)
	h.mu.Lock()
	if previous := h.clients[node]; previous != nil {
		close(previous) // a newer stream supersedes an older connection for this node
	}
	h.clients[node] = queue
	if latest := h.latest[node]; latest != nil {
		queue <- latest
	}
	h.mu.Unlock()
	return queue, func() {
		h.mu.Lock()
		if h.clients[node] == queue {
			delete(h.clients, node)
		}
		h.mu.Unlock()
	}
}

type ControlServer struct{ Hub *StreamHub }

func (s *ControlServer) Connect(stream grpc.ServerStream) (connectErr error) {
	streamStarted := time.Now()
	nodeName := ""
	logger := networkPolicyStreamLogger
	defer func() {
		fields := []any{"node", nodeName, "duration", time.Since(streamStarted)}
		if connectErr != nil {
			entry := logger.With("error", connectErr).With(fields...)
			if errors.Is(connectErr, context.Canceled) || errors.Is(connectErr, context.DeadlineExceeded) {
				entry.Info("NetworkPolicy agent stream ended")
			} else {
				entry.Warn("NetworkPolicy agent stream ended with error")
			}
			return
		}
		logger.Info("NetworkPolicy agent stream ended", fields...)
	}()

	if s.Hub == nil {
		return fmt.Errorf("stream hub is required")
	}
	hello := &structpb.Struct{}
	if err := stream.RecvMsg(hello); err != nil {
		return fmt.Errorf("receive agent hello: %w", err)
	}
	nodeName, err := sharednp.ParseAgentHello(hello)
	if err != nil {
		return err
	}
	queue, unregister := s.Hub.register(nodeName)
	defer unregister()
	logger.Info("NetworkPolicy agent stream connected", "node", nodeName)

	incoming := make(chan error, 1)
	go func() {
		for {
			message := &structpb.Struct{}
			err := stream.RecvMsg(message)
			if err != nil {
				incoming <- err
				return
			}
			status, err := sharednp.ParseAgentStatus(message)
			if err != nil {
				incoming <- fmt.Errorf("invalid status from node %s: %w", nodeName, err)
				return
			}
			if status.NodeName != nodeName {
				incoming <- fmt.Errorf("status node %q does not match connected node %q", status.NodeName, nodeName)
				return
			}
			if !s.Hub.recordStatus(status) {
				networkPolicyStreamLogger.Debug("ignoring stale node agent policy status",
					"node", status.NodeName, "revision", status.Revision)
				continue
			}
			networkPolicyStreamLogger.Info("node agent reported policy reconciliation status",
				"node", status.NodeName, "revision", status.Revision,
				"applied", status.Applied, "message", status.Message)
		}
	}()

	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case err := <-incoming:
			if err == io.EOF {
				return nil
			}
			return err
		case message, ok := <-queue:
			if !ok {
				return nil
			}
			revision, policyCount := networkPolicyWireMetadata(message)
			sendLogger := logger.With(
				"node", nodeName,
				"revision", revision,
				"policy_count", policyCount,
			)
			sendStarted := time.Now()
			sendLogger.Info("NetworkPolicy stream send started")
			if err := stream.SendMsg(message); err != nil {
				sendLogger.Error("NetworkPolicy stream send failed", "error", err, "duration", time.Since(sendStarted))
				return fmt.Errorf("send node policy config to %s: %w", nodeName, err)
			}
			sendLogger.Info("NetworkPolicy stream send completed", "duration", time.Since(sendStarted))
		}
	}
}

func networkPolicyWireMetadata(message *structpb.Struct) (revision string, policyCount int) {
	if message == nil {
		return "", 0
	}
	revision = message.GetFields()["revision"].GetStringValue()
	payload := message.GetFields()["payload"].GetStructValue()
	if payload == nil {
		return revision, 0
	}
	policies := payload.GetFields()["policies"].GetListValue()
	if policies != nil {
		policyCount = len(policies.GetValues())
	}
	return revision, policyCount
}
