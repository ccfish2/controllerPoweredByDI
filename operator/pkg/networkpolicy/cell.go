package networkpolicy

import (
	"fmt"
	"net"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/ccfish2/infra/pkg/logging"
	"github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	"google.golang.org/grpc"
	ctrl "sigs.k8s.io/controller-runtime"
)

var networkPolicyLogger = logging.DefaultLogger.WithField("component", "networkpolicy")

type Config struct {
	Enabled     bool   `mapstructure:"enable-network-policy-controller"`
	GRPCAddress string `mapstructure:"network-policy-agent-listen-address"`
}

func (c Config) Flags(flags *pflag.FlagSet) {
	flags.Bool("enable-network-policy-controller", c.Enabled, "Enable the centralized NetworkPolicy controller")
	flags.String("network-policy-agent-listen-address", c.GRPCAddress, "Address for node-agent gRPC streams")
}

type params struct {
	cell.In
	Lifecycle cell.Lifecycle
	Manager   ctrl.Manager
	Publisher NodeConfigPublisher
	Hub       *StreamHub
	Config    Config
}

var Cell = cell.Module(
	"network-policy",
	"Compiles Kubernetes NetworkPolicy resources into per-node desired state",
	cell.Config(Config{Enabled: true, GRPCAddress: ":50051"}),
	cell.Provide(NewStreamHub),
	cell.Provide(func(hub *StreamHub) NodeConfigPublisher { return hub }),
	cell.Invoke(register),
)

func register(p params) error {
	logger := networkPolicyLogger.WithFields(logrus.Fields{
		"enabled":     p.Config.Enabled,
		"grpcAddress": p.Config.GRPCAddress,
	})
	logger.Info("NetworkPolicy controller registration started")
	if !p.Config.Enabled {
		logger.WithField("reason", "enable-network-policy-controller=false").Info("NetworkPolicy controller disabled")
		return nil
	}
	setupStarted := time.Now()
	logger.WithFields(logrus.Fields{
		"primaryResource": "networkpolicies.networking.k8s.io",
		"apiVersion":      "networking.k8s.io/v1",
	}).Info("NetworkPolicy SetupWithManager call started")
	if err := (&Reconciler{Client: p.Manager.GetClient(), Publisher: p.Publisher}).SetupWithManager(p.Manager); err != nil {
		logger.WithError(err).WithField("duration", time.Since(setupStarted)).Error("NetworkPolicy SetupWithManager call failed")
		return fmt.Errorf("register NetworkPolicy controller: %w", err)
	}
	logger.WithFields(logrus.Fields{
		"duration": time.Since(setupStarted),
		"outcome":  "success",
	}).Info("NetworkPolicy SetupWithManager call returned")
	server := grpc.NewServer(grpc.MaxRecvMsgSize(sharednp.MaxPolicyMessageBytes), grpc.MaxSendMsgSize(sharednp.MaxPolicyMessageBytes))
	sharedServer := &ControlServer{Hub: p.Hub}
	// RegisterService is intentionally called through the shared descriptor.
	// It is the only transport boundary used by node-agent clients.
	registerControlServer(server, sharedServer)
	p.Lifecycle.Append(cell.Hook{
		OnStart: func(cell.HookContext) error {
			listener, err := net.Listen("tcp", p.Config.GRPCAddress)
			if err != nil {
				logger.WithError(err).Error("NetworkPolicy agent gRPC listener failed")
				return err
			}
			go func() {
				if err := server.Serve(listener); err != nil {
					networkPolicyLogger.WithError(err).Error("NetworkPolicy agent gRPC server stopped")
				}
			}()
			networkPolicyLogger.WithField("address", p.Config.GRPCAddress).Info("NetworkPolicy agent gRPC server started")
			return nil
		},
		OnStop: func(cell.HookContext) error {
			server.Stop()
			return nil
		},
	})
	logger.Info("NetworkPolicy controller registration completed")
	return nil
}
