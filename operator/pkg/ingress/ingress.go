package ingress

import (
	"context"
	"log/slog"
	"time"

	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/ingress/annotations"
	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/model/translation"
	ingressTranslation "github.com/ccfish2/controllerPoweredByDI/operator/pkg/model/translation/ingress"
	"github.com/ccfish2/controllerPoweredByDI/shared/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"

	// dolphin
	dolphinv1 "github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1"
)

const (
	dolphinIngressPrefix    = "dolphin-ingress"
	dolphinIngressClassName = "dolphin"
)

type ingressReconciler struct {
	logger        *slog.Logger
	client        client.Client
	eventRecorder *events.Recorder

	maxRetries              int
	enforcedHTTPS           bool
	useProxyProtocol        bool
	secretsNamespace        string
	lbAnnotationPrefixes    []string
	sharedLBServiceName     string
	dolphinNamespace        string
	defaultLoadbalancerMode string
	defaultSecretNamespace  string
	defaultSecretName       string
	idleTimeoutSeconds      int
	defaultRequestTimeout   time.Duration

	hostNetworkEnabled    bool
	hostNetworkSharedPort uint32

	sharedTranslator    translation.Translator
	dedicatedTranslator translation.Translator
}

func newIngressReconciler(
	logger *slog.Logger,
	c client.Client,
	dolphinNamespace string,
	enforceHTTPS bool,
	useProxyProtocol bool,
	secretsNamespace string,
	lbAnnotationPrefixes []string,
	sharedLBServiceName string,
	defaultLoadbalancerMode string,
	defaultSecretNamespace string,
	defaultSecretName string,
	proxyIdleTimeoutSeconds int,
) *ingressReconciler {
	// The cilium-envoy data plane does not accept PROXY protocol, so the
	// envoy.filters.listener.proxy_protocol listener filter must never end up in
	// the generated DolphinEnvoyConfig / CiliumEnvoyConfig, whatever the caller
	// or the (deprecated) --enable-ingress-proxy-protocol flag asks for.
	if useProxyProtocol {
		logger.Warn("PROXY protocol for Ingress listeners is not supported with the cilium-envoy data plane, ignoring enable-ingress-proxy-protocol=true")
		useProxyProtocol = false
	}

	return &ingressReconciler{
		logger: logger,
		client: c,

		sharedTranslator:    ingressTranslation.NewSharedIngressTranslator(sharedLBServiceName, dolphinNamespace, secretsNamespace, enforceHTTPS, useProxyProtocol, proxyIdleTimeoutSeconds),
		dedicatedTranslator: ingressTranslation.NewDedicatedIngressTranslator(secretsNamespace, enforceHTTPS, useProxyProtocol, proxyIdleTimeoutSeconds),

		maxRetries:              10,
		enforcedHTTPS:           enforceHTTPS,
		useProxyProtocol:        useProxyProtocol,
		secretsNamespace:        secretsNamespace,
		lbAnnotationPrefixes:    lbAnnotationPrefixes,
		sharedLBServiceName:     sharedLBServiceName,
		defaultLoadbalancerMode: defaultLoadbalancerMode,
		defaultSecretNamespace:  defaultSecretNamespace,
		defaultSecretName:       defaultSecretName,
		idleTimeoutSeconds:      proxyIdleTimeoutSeconds,
		dolphinNamespace:        dolphinNamespace,
	}
}

func (r *ingressReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.logger.Info("Dolphin Ingress class name configured", "ingressClassName", dolphinIngressClassName)
	watchKinds := []string{
		networkingv1.SchemeGroupVersion.WithKind("Ingress").String(),
		corev1.SchemeGroupVersion.WithKind("Service").String(),
		corev1.SchemeGroupVersion.WithKind("Endpoints").String(),
		dolphinv1.SchemeGroupVersion.WithKind("DolphinEnvoyConfig").String(),
		ciliumEnvoyConfigGVK.String(),
		networkingv1.SchemeGroupVersion.WithKind("IngressClass").String(),
	}
	r.logger.Info("Registering ingress controller watch sources",
		"controller", "ingress",
		"watchKinds", watchKinds,
		"ciliumEnvoyConfigSource", ciliumEnvoyConfigGVK.String(),
	)
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&networkingv1.Ingress{}, r.forDolphinManagedIngress()).
		// (LoadBalancer) Service resource with OwnerReference to the Ingress with dedicated loadbalancing mode
		Owns(&corev1.Service{}).
		// Endpoints resource with OwnerReference to the Ingress with dedicated loadbalancing mode
		Owns(&corev1.Endpoints{}).
		// DolphinEnvoyConfig resource with OwnerReference to the Ingress with dedicated loadbalancing mode
		Owns(&dolphinv1.DolphinEnvoyConfig{}).
		// CiliumEnvoyConfig (converted from the DolphinEnvoyConfig) with OwnerReference to the Ingress
		// with dedicated loadbalancing mode. This is what dataplane cilium-envoy consumes.
		Owns(newCiliumEnvoyConfig("", "")).
		// Watching shared loadbalancer Service and reconcile all shared dolphin Ingresses.
		// It's necessary to reconcile all shared dolphin Ingresses as they all have to potentially update their LoadBalancer status.
		Watches(&corev1.Service{}, r.enqueSharedDolphinIngress(), r.forSharedLBService()).
		// Watching shared DolphinEnvoyConfig and reconcile a non-existing pseudo dolphin Ingress.
		Watches(&dolphinv1.DolphinEnvoyConfig{}, r.enqPsedoIngress(), r.forShaedDolphinEnvoyConfig()).
		// Same for the shared CiliumEnvoyConfig, so that manual edits/deletes are reverted.
		Watches(newCiliumEnvoyConfig("", ""), r.enqPsedoIngress(), r.forShaedDolphinEnvoyConfig()).
		// Watching Dolphin IngressClass for changes being the default Ingress controller
		Watches(&networkingv1.IngressClass{}, r.enqueueIngressesWithoutExplicitClass(), r.forDolphinIngressClass(), withDefaultIngressClassAnnotation()).
		Complete(r); err != nil {
		r.logger.Error("Ingress controller watch source registration failed",
			"controller", "ingress",
			"watchKinds", watchKinds,
			"ciliumEnvoyConfigSource", ciliumEnvoyConfigGVK.String(),
			"registration", "failed",
			"error", err,
		)
		return err
	}

	r.logger.Info("Ingress controller watch sources registered",
		"controller", "ingress",
		"watchKinds", watchKinds,
		"ciliumEnvoyConfigSource", ciliumEnvoyConfigGVK.String(),
		"cecWatchRoles", []string{"owned", "shared"},
		"registration", "success",
	)
	return nil
}

func (r *ingressReconciler) isEffectiveLoadbalancerModeDedicated(ingress *networkingv1.Ingress) bool {
	value := annotations.GetAnnotationIngressLoadbalancerMode(ingress)
	switch value {
	case annotations.LoadbalancerModeDedicated:
		return true
	case annotations.LoadbalancerModeShared:
		return false
	default:
		return r.defaultLoadbalancerMode == annotations.LoadbalancerModeDedicated
	}
}

func (r *ingressReconciler) enqueSharedDolphinIngress() handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		// use the client list ingress
		var ingresslist networkingv1.IngressList
		if err := r.client.List(ctx, &ingresslist); err != nil {
			r.logger.With("err", err).Warn("Failed to list Ingresses")
			return []reconcile.Request{}
		}

		res := []reconcile.Request{}
		for _, in := range ingresslist.Items {
			if !isdolphinManagedIngress(ctx, r.client, r.logger, in) {
				continue
			}
			// skip ingress with dedicated loadbalancer mode
			if r.isEffectiveLoadbalancerModeDedicated(&in) {
				continue
			}
			res = append(res, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: in.Namespace,
					Name:      in.Name,
				},
			})
		}
		return res
	})
}

func (r *ingressReconciler) enqueueIngressesWithoutExplicitClass() handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		inglist := &networkingv1.IngressList{}
		if err := r.client.List(ctx, inglist); err != nil {
			return nil
		}

		res := []reconcile.Request{}
		for _, in := range inglist.Items {
			if in.Spec.IngressClassName != nil {
				continue
			}
			res = append(res, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: in.Namespace,
					Name:      in.Name,
				}})
		}
		return res
	})
}

func (r *ingressReconciler) forSharedLBService() builder.WatchesOption {
	return builder.WithPredicates(&matchesInstancePredicate{namespace: r.dolphinNamespace, name: r.sharedLBServiceName})
}

func (r *ingressReconciler) forShaedDolphinEnvoyConfig() builder.WatchesOption {
	return builder.WithPredicates(&matchesInstancePredicate{namespace: r.dolphinNamespace, name: r.sharedLBServiceName})
}

func (r *ingressReconciler) forDolphinIngressClass() builder.WatchesOption {
	return builder.WithPredicates(&matchesInstancePredicate{namespace: "", name: dolphinIngressClassName})
}

func withDefaultIngressClassAnnotation() builder.WatchesOption {
	return builder.WithPredicates(&defaultIngressClassPredicate{})
}

func (r *ingressReconciler) forDolphinManagedIngress() builder.ForOption {
	return builder.WithPredicates(&matchesDolphinRelevantIngressPredicate{client: r.client, logger: r.logger})
}

var _ predicate.Predicate = &matchesInstancePredicate{}

type matchesInstancePredicate struct {
	namespace string
	name      string
}

// Create implements predicate.TypedPredicate.
func (r *matchesInstancePredicate) Create(event event.CreateEvent) bool {
	return event.Object.GetNamespace() == r.namespace && event.Object.GetName() == r.name
}

func (r *matchesInstancePredicate) Update(event event.UpdateEvent) bool {
	return event.ObjectNew.GetNamespace() == r.namespace && event.ObjectNew.GetName() == r.name
}

func (r *matchesInstancePredicate) Delete(event event.DeleteEvent) bool {
	return event.Object.GetNamespace() == r.namespace && event.Object.GetName() == r.name
}

func (r *matchesInstancePredicate) Generic(event event.GenericEvent) bool {
	return event.Object.GetNamespace() == r.namespace && event.Object.GetName() == r.name
}

var _ predicate.Predicate = &defaultIngressClassPredicate{}

type defaultIngressClassPredicate struct {
	namespace string
	name      string
}

// Create implements predicate.TypedPredicate.
func (r *defaultIngressClassPredicate) Create(event event.CreateEvent) bool {
	return r.isIngressClassMarkedAsDefault(event.Object)
}

func (r *defaultIngressClassPredicate) Update(event event.UpdateEvent) bool {
	oldIngressClassDefault := r.isIngressClassMarkedAsDefault(event.ObjectOld)
	newIngressClassDefault := r.isIngressClassMarkedAsDefault(event.ObjectNew)

	return (oldIngressClassDefault || newIngressClassDefault) &&
		// Only in case of a change
		oldIngressClassDefault != newIngressClassDefault
}

func (r *defaultIngressClassPredicate) Delete(event event.DeleteEvent) bool {
	return r.isIngressClassMarkedAsDefault(event.Object)
}

func (r *defaultIngressClassPredicate) Generic(event event.GenericEvent) bool {
	return r.isIngressClassMarkedAsDefault(event.Object)
}

func (r *defaultIngressClassPredicate) isIngressClassMarkedAsDefault(o client.Object) bool {
	ingressClass, ok := o.(*networkingv1.IngressClass)
	if !ok {
		return false
	}

	isDefault, err := isIngressClassMarkedAsDefault(*ingressClass)
	if err != nil {
		return false
	}

	return isDefault
}

func (r *ingressReconciler) enqPsedoIngress() handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		return []reconcile.Request{
			{
				NamespacedName: types.NamespacedName{
					Namespace: r.dolphinNamespace,
					Name:      "pseudo-ingress",
				},
			},
		}
	})
}

var _ predicate.Predicate = &matchesDolphinRelevantIngressPredicate{}

type matchesDolphinRelevantIngressPredicate struct {
	client client.Client
	logger *slog.Logger
}

func (r *matchesDolphinRelevantIngressPredicate) Create(event event.CreateEvent) bool {
	return r.isDolphinManagedIngress(event.Object)
}

func (r *matchesDolphinRelevantIngressPredicate) Update(event event.UpdateEvent) bool {
	return r.isDolphinManagedIngress(event.ObjectOld) || r.isDolphinManagedIngress(event.ObjectNew)
}

func (r *matchesDolphinRelevantIngressPredicate) Delete(event event.DeleteEvent) bool {
	return r.isDolphinManagedIngress(event.Object)
}

func (r *matchesDolphinRelevantIngressPredicate) Generic(event event.GenericEvent) bool {
	return r.isDolphinManagedIngress(event.Object)
}

func (r *matchesDolphinRelevantIngressPredicate) isDolphinManagedIngress(o client.Object) bool {
	ingress, ok := o.(*networkingv1.Ingress)
	if !ok {
		r.logger.Warn("Object is not an Ingress")
		return false
	}

	result := isdolphinManagedIngress(context.Background(), r.client, r.logger, *ingress)
	r.logger.Info("Evaluated ingress for Dolphin management",
		"name", ingress.Name,
		"namespace", ingress.Namespace,
		"ingressClassName", ingress.Spec.IngressClassName,
		"matches", result)
	return result
}
