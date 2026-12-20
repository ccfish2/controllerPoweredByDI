package networkpolicy

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/spf13/pflag"
	"google.golang.org/grpc"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
)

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

var networkPolicyLoggerFactory = func() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})).With("component", "networkpolicy")
}

func register(p params) error {
	logger := networkPolicyLoggerFactory().With(
		"enabled", p.Config.Enabled,
		"grpcAddress", p.Config.GRPCAddress,
	)

	// Use one slog instance across controller, publisher, and gRPC stream logs.
	if p.Hub != nil {
		networkPolicyStreamLogger = logger
	}

	logger.Info("NetworkPolicy controller registration started")

	if !p.Config.Enabled {
		logger.Info("NetworkPolicy controller disabled", "reason", "enable-network-policy-controller=false")
		return nil
	}

	setupStarted := time.Now()
	logger.Info("NetworkPolicy SetupWithManager call started",
		"primaryResource", "networkpolicies.networking.k8s.io",
		"apiVersion", "networking.k8s.io/v1",
	)

	reconciler := &Reconciler{
		Client:    p.Manager.GetClient(),
		Publisher: p.Publisher,
		Logger:    logger,
	}
	if err := reconciler.SetupWithManager(p.Manager); err != nil {
		logger.Error("NetworkPolicy SetupWithManager call failed",
			"error", err,
			"duration", time.Since(setupStarted),
		)
		return fmt.Errorf("register NetworkPolicy controller: %w", err)
	}

	logger.Info("NetworkPolicy SetupWithManager call returned",
		"duration", time.Since(setupStarted),
		"outcome", "success",
	)

	// Attach a diagnostic handler to the manager-owned NetworkPolicy informer.
	// This observes cache events without changing reconciliation behavior.
	if err := instrumentNetworkPolicyInformer(p.Manager, logger); err != nil {
		logger.Error("NetworkPolicy informer instrumentation failed", "error", err)
		return fmt.Errorf("instrument NetworkPolicy informer: %w", err)
	}

	server := grpc.NewServer(
		grpc.MaxRecvMsgSize(sharednp.MaxPolicyMessageBytes),
		grpc.MaxSendMsgSize(sharednp.MaxPolicyMessageBytes),
	)

	sharedServer := &ControlServer{Hub: p.Hub}

	// RegisterService is intentionally called through the shared descriptor.
	// It is the only transport boundary used by node-agent clients.
	registerControlServer(server, sharedServer)

	p.Lifecycle.Append(cell.Hook{
		OnStart: func(cell.HookContext) error {
			listener, err := net.Listen("tcp", p.Config.GRPCAddress)
			if err != nil {
				logger.Error("NetworkPolicy agent gRPC listener failed", "error", err)
				return err
			}

			go func() {
				if err := server.Serve(listener); err != nil {
					logger.Error("NetworkPolicy agent gRPC server stopped", "error", err)
				}
			}()

			logger.Info("NetworkPolicy agent gRPC server started", "address", p.Config.GRPCAddress)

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

// instrumentNetworkPolicyInformer attaches a diagnostic event handler to the
// manager-owned NetworkPolicy informer. It observes cache delivery only; it
// does not enqueue reconciliation requests or alter controller behavior.
func instrumentNetworkPolicyInformer(
	mgr ctrl.Manager,
	logger *slog.Logger,
) error {
	informer, err := mgr.GetCache().GetInformer(
		context.Background(),
		&networkingv1.NetworkPolicy{},
	)
	if err != nil {
		return fmt.Errorf("get NetworkPolicy informer: %w", err)
	}

	logger.Info("NetworkPolicy informer diagnostic handler registered")

	logEvent := func(eventType string, obj interface{}) {
		key, keyErr := cache.DeletionHandlingMetaNamespaceKeyFunc(obj)
		if keyErr != nil {
			key = fmt.Sprintf("%T", obj)
		}

		attrs := []any{
			"event", eventType,
			"object", key,
			"cacheSynced", informer.HasSynced(),
		}
		if object, ok := obj.(interface {
			GetNamespace() string
			GetName() string
		}); ok {
			attrs = append(attrs, "namespace", object.GetNamespace(), "name", object.GetName())
		}
		logger.Info("NetworkPolicy shared-cache delivered event", attrs...)
	}

	_, err = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			logEvent("add", obj)
		},
		UpdateFunc: func(_, newObj interface{}) {
			logEvent("update", newObj)
		},
		DeleteFunc: func(obj interface{}) {
			logEvent("delete", obj)
		},
	})
	if err != nil {
		return fmt.Errorf(
			"add NetworkPolicy informer event handler: %w",
			err,
		)
	}

	return nil
}
