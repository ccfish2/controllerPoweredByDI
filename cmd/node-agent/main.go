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

	"github.com/ccfish2/controllerPoweredByDI/agent/ebpf"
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
	backendName := os.Getenv("NODE_AGENT_BACKEND")
	dryRun := false
	if backendName == "nftables" {
		var err error
		dryRun, err = envBool("NFTABLES_DRY_RUN", false)
		if err != nil {
			return err
		}
	}
	backend, backendName, err := selectBackend(backendName, os.Getenv("NFT_BINARY"), dryRun)
	if err != nil {
		return err
	}
	if closer, ok := backend.(interface{ Close() error }); ok {
		defer func() {
			if closeErr := closer.Close(); closeErr != nil {
				log.Printf("close %s backend: %v", backendName, closeErr)
			}
		}()
	}

	agent, err := nodeagent.New(
		nodeName,
		proxy.NewManager(os.Getenv("ENVOY_ADMIN_ADDRESS")),
		backend,
	)
	if err != nil {
		return err
	}
	log.Printf("starting node-agent for node %q, controller %q, backend %q", nodeName, controllerAddress, backendName)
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

// selectBackend applies the single Node Agent backend switch. An empty value
// deliberately selects eBPF; there is no automatic fallback between backends.
func selectBackend(name, nftBinary string, nftDryRun bool) (nodeagent.EnforcementBackend, string, error) {
	if name == "" {
		name = "ebpf"
	}
	switch name {
	case "ebpf":
		return ebpf.NewManager(), name, nil
	case "nftables":
		return nftables.NewManager(nftBinary, nil, nftDryRun), name, nil
	default:
		return nil, name, fmt.Errorf("unsupported NODE_AGENT_BACKEND %q (supported: ebpf, nftables)", name)
	}
}
