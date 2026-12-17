package nodeagent

import (
	"context"
	"fmt"
	"log"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
)

type StreamClient struct {
	Address      string
	NodeName     string
	Agent        *Agent
	MinReconnect time.Duration
	MaxReconnect time.Duration
}

func (c *StreamClient) Run(ctx context.Context) error {
	if c.Address == "" || c.NodeName == "" || c.Agent == nil {
		return fmt.Errorf("controller address, node name and agent are required")
	}
	min := c.MinReconnect
	if min <= 0 {
		min = time.Second
	}
	max := c.MaxReconnect
	if max <= 0 {
		max = 30 * time.Second
	}
	backoff := min
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.connectOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			log.Printf("node-agent stream disconnected: %v; reconnecting", err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > max {
			backoff = max
		}
	}
}

func (c *StreamClient) connectOnce(ctx context.Context) error {
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(dialCtx, c.Address,
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(sharednp.MaxPolicyMessageBytes), grpc.MaxCallSendMsgSize(sharednp.MaxPolicyMessageBytes)))
	if err != nil {
		return err
	}
	defer conn.Close()
	stream, err := conn.NewStream(ctx, &sharednp.NodeAgentControlServiceDesc.Streams[0], sharednp.NodeAgentControlFullMethodName)
	if err != nil {
		return err
	}
	hello, err := sharednp.NewAgentHello(c.NodeName)
	if err != nil {
		return err
	}
	if err := stream.SendMsg(hello); err != nil {
		return err
	}
	for {
		wire := &structpb.Struct{}
		if err := stream.RecvMsg(wire); err != nil {
			return err
		}
		config, err := sharednp.DecodeConfig(wire)
		if err != nil {
			return err
		}
		applyErr := c.Agent.Apply(ctx, config)
		status, statusErr := sharednp.NewAgentStatus(c.NodeName, config.Revision, applyErr == nil, errorString(applyErr))
		if statusErr != nil {
			return statusErr
		}
		if err := stream.SendMsg(status); err != nil {
			return err
		}
		if applyErr != nil {
			return fmt.Errorf("reconcile revision %s: %w", config.Revision, applyErr)
		}
	}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
