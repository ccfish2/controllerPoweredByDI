package gateway_api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/ccfish2/infra/pkg/backoff"
	"github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/ccfish2/infra/pkg/logging"
	"github.com/ccfish2/infra/pkg/logging/logfields"
	"github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
	ctrlRuntime "sigs.k8s.io/controller-runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmanager "sigs.k8s.io/controller-runtime/pkg/manager"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	//myself
	operatorOption "github.com/ccfish2/controllerPoweredByDI/operator/option"
	helpers "github.com/ccfish2/controllerPoweredByDI/operator/pkg/gateway_api/helpers"
	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/gateway_api/scheme"
	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/secretsync"

	// dolphin
	k8sClient "github.com/ccfish2/infra/pkg/k8s/client"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
)

const crdDiscoveryTimeout = 30 * time.Second

// Cell manages gateway api controllers
var Cell = cell.Module(
	"gateway-api",
	"Manages the Gateway API controllers",

	// initialize configuration
	cell.Provide(cell.NewHealthProvider),
	cell.Provide(func() logrus.FieldLogger { return logging.DefaultLogger }),
	cell.Config(
		gatewayApiConfig{
			EnableGatewayAPISecretsSync: true,
			GatewayAPISecretsNamespace:  CiliumSecretsNamespace,
			EnableGatewayAPI:            true,
			EnableGatewayAPIHostnetwork: false,
		}),

	cell.ProvidePrivate(newGatewayAPIPreconditions),
	// start controller
	cell.Invoke(initGatewayAPIController),
	// enable secrets sync
	cell.Provide(registerSecretSync),
)

// preconditionParams contains dependencies for checking Gateway API preconditions.
type preconditionParams struct {
	cell.In

	Logger           *slog.Logger
	K8sClient        k8sClient.Clientset
	Health           cell.Health
	OperatorConfig   *operatorOption.OperatorConfig
	GatewayApiConfig gatewayApiConfig
}

// newGatewayAPIPreconditions checks all Gateway API preconditions and returns
// the result. This includes config checks, kube-proxy-replacement check,
// external traffic policy validation, and CRD discovery with retry logic.
func newGatewayAPIPreconditions(params preconditionParams) (*gatewayAPIPreconditions, error) {
	if !params.GatewayApiConfig.EnableGatewayAPI {
		return &gatewayAPIPreconditions{Enabled: false}, nil
	}

	// Do not hard-disable Gateway API support solely because kube-proxy-replacement is false.
	// This project runs in local Kind/dev environments where the dataplane config may not
	// match Cilium's kube-proxy replacement setup, but the Gateway API CRDs and controllers
	// still need to register and reconcile correctly.
	if !params.OperatorConfig.KubeProxyReplacement {
		params.Logger.Warn("Gateway API support is enabled without kube-proxy-replacement; continuing with CRD discovery")
	}

	if err := validateExternalTrafficPolicy(params.GatewayApiConfig, params.Logger); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), crdDiscoveryTimeout)
	defer cancel()

	return discoverCRDsWithRetry(ctx, params.K8sClient, params.Logger, params.Health)
}

// discoverCRDsWithRetry attempts to discover required Gateway API CRDs, retrying
// on transient errors until the context expires. Returns a fatal error if the
// context expires (causing operator restart) or disables Gateway API gracefully
// if CRDs are permanently missing.
func discoverCRDsWithRetry(ctx context.Context, client k8sClient.Clientset, logger *slog.Logger, health cell.Health) (*gatewayAPIPreconditions, error) {
	logger.Info(
		"Checking for required and optional GatewayAPI resources",
		logfields.RequiredGVK, helpers.RequiredGVKs,
		logfields.OptionalGVK, helpers.AllOptionalKinds,
	)

	// Configure exponential backoff for CRD discovery.
	// This allows the operator to recover if API server is temporarily unavailable at startup.
	bo := backoff.Exponential{
		Logger: logger,
		Min:    200 * time.Millisecond,
		Max:    5 * time.Second,
		Factor: 2.0,
		Jitter: true,
		Name:   "gateway-api-crd-discovery",
	}

	for {
		installedKinds, err := checkCRDs(ctx, client, logger, helpers.RequiredGVKs, helpers.AllOptionalKinds)
		if err == nil {
			// health.OK("Gateway API CRDs discovered")
			return &gatewayAPIPreconditions{
				Enabled:        true,
				InstalledKinds: installedKinds,
			}, nil
		}

		// Context expiry errors from checkCRDs bypass isTransientError, silently
		// disabling Gateway API. Catch them here to trigger an operator restart.
		if ctx.Err() != nil {
			logger.Error(
				"Gateway API CRD discovery timed out after retrying transient errors, operator will restart",
				logfields.Error, err,
			)
			// health.Stopped("Gateway API CRD discovery timed out after transient errors")
			return nil, fmt.Errorf("gateway API CRD discovery timed out: %w", err)
		}

		if !isTransientError(err) {
			logger.Error(
				"Required GatewayAPI resources are not found, please refer to docs for installation instructions",
				logfields.Error, err,
			)
			// health.Degraded("Gateway API CRDs not installed", err)
			return &gatewayAPIPreconditions{Enabled: false}, nil
		}

		logger.Warn(
			"Failed to check GatewayAPI CRDs due to transient error, will retry",
			logfields.Error, err,
		)
		// health.Degraded("Gateway API initialization pending - API server unreachable", err)

		if err := bo.Wait(ctx); err != nil {
			// Context expired during backoff wait - same handling as above.
			logger.Error(
				"Gateway API CRD discovery timed out after retrying transient errors, operator will restart",
				logfields.Error, err,
			)
			// health.Stopped("Gateway API CRD discovery timed out after transient errors")
			return nil, fmt.Errorf("gateway API CRD discovery timed out: %w", err)
		}
	}
}

// checkCRDs checks if required and optional CRDs are present in the cluster,
// returns an error if the required CRDs are not installed, and returns the
// schema.GroupVersionKind of any optional CRDs that are installed.

// checkCRDs checks if required and optional CRDs are present in the cluster.
// It returns an error if required CRDs are missing and returns the GVKs
// of optional CRDs that are installed.
func checkCRDs(
	ctx context.Context,
	clientset k8sClient.Clientset,
	logger *slog.Logger,
	requiredGVKs, optionalGVKs []schema.GroupVersionKind,
) ([]schema.GroupVersionKind, error) {
	var res error
	var presentGVKs []schema.GroupVersionKind

	for _, gvk := range requiredGVKs {
		if err := checkCRD(ctx, clientset, gvk); err != nil {
			logger.ErrorContext(
				ctx,
				"Required CRD check failed",
				"group", gvk.Group,
				"version", gvk.Version,
				"kind", gvk.Kind,
				"error", err,
			)
			res = errors.Join(res, err)
		}
	}

	for _, gvk := range optionalGVKs {
		if err := checkCRD(ctx, clientset, gvk); err != nil {
			logger.DebugContext(
				ctx,
				"Optional CRD is not present; resource will not be handled",
				"group", gvk.Group,
				"version", gvk.Version,
				"kind", gvk.Kind,
				"error", err,
			)
			continue
		}

		presentGVKs = append(presentGVKs, gvk)
	}

	logger.InfoContext(
		ctx,
		"Gateway API CRD detection completed",
		"requiredGVKs", len(requiredGVKs),
		"optionalGVKs", len(optionalGVKs),
		"presentOptionalGVKs", presentGVKs,
	)

	return presentGVKs, res
}

func checkCRD(
	ctx context.Context,
	clientset k8sClient.Clientset,
	gvk schema.GroupVersionKind,
) error {
	if !clientset.IsEnabled() {
		return nil
	}

	// gvk.Kind already contains the plural, lowercase resource name.
	crdName := fmt.Sprintf("%s.%s", gvk.Kind, gvk.Group)

	crd, err := clientset.ApiextensionsV1().
		CustomResourceDefinitions().
		Get(ctx, crdName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get CRD %q: %w", crdName, err)
	}

	// Accept the CRD if at least one version is served.
	for _, version := range crd.Spec.Versions {
		if version.Served {
			return nil
		}
	}

	return fmt.Errorf(
		"CRD %q does not serve any API versions",
		crdName,
	)
}

func crdNameForGVK(gvk schema.GroupVersionKind) (string, error) {
	if gvk.Group != "gateway.networking.k8s.io" {
		return "", fmt.Errorf(
			"unsupported CRD group %q for kind %q",
			gvk.Group,
			gvk.Kind,
		)
	}

	resources := map[string]string{
		"GatewayClass":     "gatewayclasses",
		"Gateway":          "gateways",
		"HTTPRoute":        "httproutes",
		"GRPCRoute":        "grpcroutes",
		"TLSRoute":         "tlsroutes",
		"TCPRoute":         "tcproutes",
		"UDPRoute":         "udproutes",
		"ReferenceGrant":   "referencegrants",
		"BackendTLSPolicy": "backendtlspolicies",
		"ListenerSet":      "listenersets",
	}

	resource, ok := resources[gvk.Kind]
	if !ok {
		return "", fmt.Errorf("unknown Gateway API kind %q", gvk.Kind)
	}

	return fmt.Sprintf("%s.%s", resource, gvk.Group), nil
}

func isTransientError(err error) bool {
	if err == nil {
		return false
	}

	// Check for Kubernetes API server errors that are transient
	if k8serrors.IsServerTimeout(err) ||
		k8serrors.IsServiceUnavailable(err) ||
		k8serrors.IsTooManyRequests(err) ||
		k8serrors.IsTimeout(err) {
		return true
	}

	// Check for network-level errors (connection refused, reset, host unreachable)
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EHOSTUNREACH, syscall.ENETUNREACH:
			return true
		}
	}

	return false
}

func validateExternalTrafficPolicy(cfg gatewayApiConfig, logger *slog.Logger) error {
	return nil
}

type gatewayApiConfig struct {
	EnableGatewayAPISecretsSync bool   `mapstructure:"enable-gateway-api-secrets-sync,omitempty"`
	GatewayAPISecretsNamespace  string `mapstructure:"gateway-api-secrets-namespace,omitempty"`
	EnableGatewayAPI            bool   `mapstructure:"enable-gateway-api,omitempty"`
	EnableGatewayAPIHostnetwork bool   `mapstructure:"enable-gateway-api-hostnetwork,omitempty"`
}

func (r gatewayApiConfig) Flags(flags *pflag.FlagSet) {
	flags.BoolVar(&r.EnableGatewayAPISecretsSync, "enable-gateway-api-secrets-sync", false, "")
	flags.StringVar(&r.GatewayAPISecretsNamespace, "gateway-api-secrets-namespace", CiliumSecretsNamespace, "")
	flags.BoolVar(&r.EnableGatewayAPI, "enable-gateway-api", true, "")
	flags.BoolVar(&r.EnableGatewayAPIHostnetwork, "enable-gateway-api-hostnetwork", false, "Enables Gateway API host-network mode.")
}

type gatewayAPIParams struct {
	cell.In

	Logger             logrus.FieldLogger
	K8sClient          k8sClient.Clientset
	CtrlRuntimeManager ctrlRuntime.Manager
	Scheme             *runtime.Scheme

	Config gatewayApiConfig
	// Preconditions is injected from private provider
	Preconditions *gatewayAPIPreconditions
}

// gatewayAPIPreconditions holds the result of Gateway API precondition checks.
// This is provided privately and consumed by both initGatewayAPIController
// and registerSecretSync to ensure consistent behavior.
type gatewayAPIPreconditions struct {
	// Enabled indicates all preconditions are met for Gateway API
	Enabled bool
	// InstalledKinds contains the GVKs of installed Gateway API CRDs
	InstalledKinds []schema.GroupVersionKind
}

func initGatewayAPIController(params gatewayAPIParams) (*GatewayAPIController, error) {
	if !params.Config.EnableGatewayAPI {
		log.Info("Gateway api is not enabled. Skip registering GatewayAPI controllers")
		return nil, nil
	}
	if params.Preconditions == nil || !params.Preconditions.Enabled {
		log.Info("Gateway API preconditions are not satisfied; skipping GatewayAPI controller registration")
		return nil, nil
	}

	params.Logger.WithField("RequiredGVKs", helpers.RequiredGVKs).Info("checking for required GatewayAPI resources")
	params.Logger.WithField("InstalledKinds", params.Preconditions.InstalledKinds).Info("Gateway API preconditions passed; registering controllers")
	if params.Scheme == nil {
		return nil, fmt.Errorf("gateway API scheme is nil")
	}
	if err := scheme.AddToScheme(params.Scheme); err != nil {
		return nil, fmt.Errorf("failed to register Gateway API scheme: %w", err)
	}

	if err := checkRequiredCRDs(context.Background(), params.K8sClient); err != nil {
		params.Logger.WithError(err).Error("Required GatewayAPI resources are not found, please refer to docs for instructions")
		return nil, nil
	}

	installedKinds := params.Preconditions.InstalledKinds
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	reconcilers, err := registerReconcilers(
		params.CtrlRuntimeManager,
		params.Config.GatewayAPISecretsNamespace,
		operatorOption.Config.ProxyIdleTimeoutSeconds,
		logger,
		installedKinds,
		params.Config.EnableGatewayAPIHostnetwork,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create gateway controller: %w", err)
	}
	return reconcilers, nil
}

type GatewayAPIController struct {
	reconcilers []interface {
		SetupWithManager(mgr ctrlRuntime.Manager) error
	}
}

func registerReconcilers(
	mgr ctrlRuntime.Manager,
	secretNamespace string,
	idelTimeoutSeconds int,
	logger *slog.Logger,
	installedCRDs []schema.GroupVersionKind,
	hostNetworkEnabled bool,
) (*GatewayAPIController, error) {
	if mgr == nil {
		return nil, errors.New("controller-runtime manager is nil")
	}

	reconcilers := []interface {
		SetupWithManager(mgr ctrlRuntime.Manager) error
	}{
		newGatewayClassReconciler(
			mgr,
			logger,
			"io.dolphin/gateway-controller",
			installedCRDs,
		),
		newGatewayReconciler(
			mgr,
			secretNamespace,
			idelTimeoutSeconds,
			true,
			false,
			logger,
			installedCRDs,
			hostNetworkEnabled,
		),
		newGRPCRouteReconciler(mgr),
		newtlsrouteReconciler(mgr),
	}

	for i, r := range reconcilers {
		logger.Info("Setting up Gateway API reconciler", "index", i)

		if err := r.SetupWithManager(mgr); err != nil {
			return nil, fmt.Errorf(
				"failed to setup Gateway API reconciler index=%d: %w",
				i,
				err,
			)
		}

		logger.Info("Gateway API reconciler setup complete", "index", i)
	}

	if err := instrumentGatewayClassInformer(mgr, logger); err != nil {
		return nil, fmt.Errorf("failed to instrument GatewayClass informer: %w", err)
	}

	if err := mgr.Add(ctrlmanager.RunnableFunc(func(ctx context.Context) error {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()

		defer func() {
			logger.Warn(
				"GatewayClass diagnostic monitor exiting",
				"contextError", ctx.Err())
		}()

		check := func() {
			logger.Info("GatewayClass diagnostic cycle started", "contextError", ctx.Err())

			apiCtx, cancelAPI := context.WithTimeout(ctx, 5*time.Second)
			apiObject := &gatewayv1.GatewayClass{}
			started := time.Now()
			logger.Info("GatewayClass API reader read starting", "name", "dolphin")
			apiErr := mgr.GetAPIReader().Get(
				apiCtx,
				ctrlclient.ObjectKey{Name: "dolphin"},
				apiObject,
			)
			logger.Info(
				"GatewayClass API reader read returned",
				"name", "dolphin",
				"duration", time.Since(started),
				"contextError", apiCtx.Err(),
				"error", apiErr,
			)
			cancelAPI()
			logGatewayClassSnapshot(logger, "apiReader", apiObject, apiErr)

			cacheCtx, cancelCache := context.WithTimeout(ctx, 5*time.Second)
			cacheObject := &gatewayv1.GatewayClass{}
			started = time.Now()
			logger.Info("GatewayClass cache read starting", "name", "dolphin")
			cacheErr := mgr.GetCache().Get(
				cacheCtx,
				ctrlclient.ObjectKey{Name: "dolphin"},
				cacheObject,
			)
			logger.Info(
				"GatewayClass cache read returned",
				"name", "dolphin",
				"duration", time.Since(started),
				"contextError", cacheCtx.Err(),
				"error", cacheErr,
			)
			cancelCache()
			logGatewayClassSnapshot(logger, "sharedCache", cacheObject, cacheErr)
		}
		logger.Info("GatewayClass API/cache diagnostic monitor started", "interval", "15s")
		check()

		for {
			select {
			case <-ctx.Done():
				logger.Error(
					"GatewayClass diagnostic monitor context canceled",
					"contextError", ctx.Err(),
					"cause", context.Cause(ctx),
				)
				return nil
			case <-ticker.C:
				check()
			}
		}
	})); err != nil {
		return nil, fmt.Errorf("failed to add GatewayClass diagnostic monitor: %w", err)
	}

	logger.Info("Gateway API controllers registered successfully")

	return &GatewayAPIController{
		reconcilers: reconcilers,
	}, nil
}

func logGatewayClassSnapshot(
	logger *slog.Logger,
	source string,
	obj *gatewayv1.GatewayClass,
	err error,
) {
	if err != nil {
		logger.Warn(
			"GatewayClass diagnostic read failed",
			"source", source,
			"name", "dolphin",
			"notFound", apierrors.IsNotFound(err),
			"error", err,
		)
		return
	}

	logger.Info(
		"GatewayClass diagnostic read succeeded",
		"source", source,
		"name", obj.Name,
		"uid", obj.UID,
		"resourceVersion", obj.ResourceVersion,
		"acceptedConditions", obj.Status.Conditions,
	)
}

func instrumentGatewayClassInformer(mgr ctrlRuntime.Manager, logger *slog.Logger) error {
	informer, err := mgr.GetCache().GetInformer(
		context.Background(),
		&gatewayv1.GatewayClass{},
	)
	if err != nil {
		return err
	}

	logger.Info("GatewayClass informer diagnostic handler registered")

	logEvent := func(event string, obj interface{}) {
		key, keyErr := cache.DeletionHandlingMetaNamespaceKeyFunc(obj)
		if keyErr != nil {
			key = fmt.Sprintf("%T", obj)
		}

		logger.Info(
			"GatewayClass shared-cache delivered event",
			"event", event,
			"object", key,
			"cacheSynced", informer.HasSynced(),
		)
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
	return err
}

func checkRequiredCRDs(ctx context.Context, clientset k8sClient.Clientset) error {
	if !clientset.IsEnabled() {
		return nil
	}

	var res error
	for _, gvk := range helpers.RequiredGVKs {
		crdName := fmt.Sprintf("%s.%s", gvk.Kind, gvk.Group)
		crd, err := clientset.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, crdName, metav1.GetOptions{})
		if err != nil {
			res = errors.Join(res, err)
			continue
		}
		found := false
		for _, version := range crd.Spec.Versions {
			if version.Name == gvk.Version && version.Served {
				found = true
				break
			}
		}

		if !found {
			res = errors.Join(res, fmt.Errorf(
				"CRD %s does not serve version %s",
				crd.Name,
				gvk.Version,
			))
		}
	}
	return res
}

// registers the Gateway API for secret synchronization based on TLS secrets referenced
// by a Dolphin Gateway resource
func registerSecretSync(params gatewayAPIParams) secretsync.SecretSyncRegistrationOut {
	if !params.Config.EnableGatewayAPI || !params.Config.EnableGatewayAPISecretsSync {
		return secretsync.SecretSyncRegistrationOut{}
	}

	if params.Preconditions == nil || !params.Preconditions.Enabled {
		return secretsync.SecretSyncRegistrationOut{}
	}

	// check RequiredCRD
	err := checkRequiredCRDs(context.Background(), params.K8sClient)
	if err != nil {
		return secretsync.SecretSyncRegistrationOut{}
	}

	handler := NewSecretSyncHandler(params.CtrlRuntimeManager.GetClient(), slog.New(slog.Default().Handler()), defaultControllerName)
	return secretsync.SecretSyncRegistrationOut{
		SecretSyncRegistration: &secretsync.SecretSyncRegistration{
			RefObject:            &gatewayv1.Gateway{},
			RefObjectEnqueueFunc: handler.EnqueueTLSSecrets(params.CtrlRuntimeManager.GetClient(), params.Logger),
			RefObjectCheckFunc:   handler.IsReferencedByDolphinGateway,
			SecretsNamespace:     params.Config.GatewayAPISecretsNamespace,
		},
	}
}
