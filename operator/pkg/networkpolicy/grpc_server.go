package networkpolicy

import (
	"context"
	"fmt"
	"io"
	"sync"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
)

// StreamHub retains the newest full snapshot per node and fans it out to the
// currently connected agent. A reconnect therefore receives current desired
// state rather than depending on replaying every intermediate update.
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
	wire, err := sharednp.EncodeConfig(config)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.latest[config.NodeName] = wire
	h.latestRevisions[config.NodeName] = config.Revision
	if queue := h.clients[config.NodeName]; queue != nil {
		// Full snapshots are replaceable: if the queue is full, discard the
		// stale snapshot and enqueue the newest revision.
		select {
		case queue <- wire:
		default:
			select {
			case <-queue:
			default:
			}
			select {
			case queue <- wire:
			default:
			}
		}
	}
	return ctx.Err()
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

func (s *ControlServer) Connect(stream grpc.ServerStream) error {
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
				logrus.WithFields(logrus.Fields{
					"node": status.NodeName, "revision": status.Revision,
				}).Debug("ignoring stale node agent policy status")
				continue
			}
			logrus.WithFields(logrus.Fields{
				"node": status.NodeName, "revision": status.Revision,
				"applied": status.Applied, "message": status.Message,
			}).Info("node agent reported policy reconciliation status")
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
			if err := stream.SendMsg(message); err != nil {
				return fmt.Errorf("send node policy config to %s: %w", nodeName, err)
			}
		}
	}
}
