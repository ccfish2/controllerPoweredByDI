package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/ccfish2/controllerPoweredByDI/agent/nftables"
	"github.com/ccfish2/controllerPoweredByDI/agent/nodeagent"
	"github.com/ccfish2/controllerPoweredByDI/agent/proxy"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	nodeName := os.Getenv("NODE_NAME")
	controllerAddress := os.Getenv("CONTROLLER_ADDRESS")
	nftBinary := os.Getenv("NFT_BINARY")
	dryRun, err := envBool("NFTABLES_DRY_RUN", false)
	if err != nil {
		return err
	}

	agent, err := nodeagent.New(
		nodeName,
		proxy.NewManager(os.Getenv("ENVOY_ADMIN_ADDRESS")),
		nftables.NewManager(nftBinary, nil, dryRun),
	)
	if err != nil {
		return err
	}
	log.Printf("starting node-agent for node %q, controller %q", nodeName, controllerAddress)
	return (&nodeagent.StreamClient{
		Address:  controllerAddress,
		NodeName: nodeName,
		Agent:    agent,
	}).Run(ctx)
}

func envBool(key string, fallback bool) (bool, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("parse %s: %w", key, err)
	}
	return parsed, nil
}
