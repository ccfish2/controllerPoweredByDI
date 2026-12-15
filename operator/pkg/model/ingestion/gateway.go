package ingestion

import (
	"fmt"
	"strings"
	"time"

	"github.com/ccfish2/controllerPoweredByDI/shared/model"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"
	mcsapiv1beta1 "sigs.k8s.io/mcs-api/pkg/apis/v1beta1"

	// myself
	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/gateway_api/helpers"
	"github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v2alpha1"
)

type ListenerWithContext struct {
	gatewayv1.Listener

	Source           model.FullyQualifiedResource
	SourceGeneration int64

	// AllowedNamespaces is the set of namespaces allowed for Route attachment
	AllowedNamespaces map[string]struct{}
}

func toHTTPHeaders(headers []gatewayv1.HTTPHeader) []model.Header {
	res := make([]model.Header, 0, len(headers))
	for _, header := range headers {
		res = append(res, model.Header{
			Name:  string(header.Name),
			Value: header.Value,
		})
	}
	return res
}

const (
	allHosts = "*"
)

// Input is the input for GatewayAPI.
type Input struct {
	GatewayClass       gatewayv1.GatewayClass
	GatewayClassConfig *v2alpha1.DolphinGatewayClassConfig

	Gateway            gatewayv1.Gateway
	Listeners          []ListenerWithContext
	HTTPRoutes         []gatewayv1.HTTPRoute
	TLSRoutes          []gatewayv1.TLSRoute
	GRPCRoutes         []gatewayv1.GRPCRoute
	TCPRoutes          []gatewayv1.TCPRoute
	UDPRoutes          []gatewayv1.UDPRoute
	ReferenceGrants    []gatewayv1.ReferenceGrant
	Namespaces         []corev1.Namespace
	Services           []corev1.Service
	ServiceImports     []mcsapiv1beta1.ServiceImport
	BackendTLSPolicies helpers.BackendTLSPolicyServiceMap
}

// translate gateway resources into a model
func GatewayAPI(input Input) ([]model.HTTPListener, []model.TLSListener, []model.TCPListener, []model.UDPListener) {
	var resHTTP []model.HTTPListener
	var resTLS []model.TLSListener
	var resTCP []model.TCPListener
	var resUDP []model.UDPListener

	var labels, annotations map[string]string
	if input.Gateway.Spec.Infrastructure != nil {
		labels = toMapString(input.Gateway.Spec.Infrastructure.Labels)
		annotations = toMapString(input.Gateway.Spec.Infrastructure.Annotations)
	}

	var infra *model.Infrastructure
	if labels != nil || annotations != nil {
		infra = &model.Infrastructure{
			Labels:      labels,
			Annotations: annotations,
		}
	}

	source := model.FullyQualifiedResource{
		Name:      input.Gateway.GetName(),
		Namespace: input.Gateway.GetNamespace(),
		Group:     input.Gateway.GroupVersionKind().Group,
		Version:   input.Gateway.GroupVersionKind().Version,
		Kind:      input.Gateway.GroupVersionKind().Kind,
		UID:       string(input.Gateway.GetUID()),
	}

	for _, listenerContext := range input.Listeners {
		l := listenerContext.Listener
		listenerSource := source
		if listenerContext.Source.Name != "" {
			listenerSource = listenerContext.Source
		}

		if l.Protocol == gatewayv1.UDPProtocolType {
			resUDP = append(resUDP, model.UDPListener{
				Name:           string(l.Name),
				Sources:        []model.FullyQualifiedResource{listenerSource},
				Port:           uint32(l.Port),
				Routes:         toUDPRoutes(l, input.UDPRoutes, input.Services, input.ReferenceGrants),
				Infrastructure: infra,
			})
			continue
		}
		if l.Protocol == gatewayv1.TCPProtocolType {
			resTCP = append(resTCP, model.TCPListener{
				Name:           string(l.Name),
				Sources:        []model.FullyQualifiedResource{listenerSource},
				Port:           uint32(l.Port),
				Routes:         toTCPRoutes(l, input.TCPRoutes, input.Services, input.ReferenceGrants),
				Infrastructure: infra,
			})
			continue
		}

		if l.Protocol == gatewayv1.TLSProtocolType {
			resTLS = append(resTLS, model.TLSListener{
				Name:           string(l.Name),
				Sources:        []model.FullyQualifiedResource{listenerSource},
				Port:           uint32(l.Port),
				Hostname:       toHostname(l.Hostname),
				Routes:         toTLSRoutes(l, input.TLSRoutes, input.Services, input.ReferenceGrants),
				Infrastructure: infra,
			})
			continue
		}

		if l.Protocol != gatewayv1.HTTPProtocolType &&
			l.Protocol != gatewayv1.HTTPSProtocolType {
			continue
		}

		listenerHTTPRoutes := make([]gatewayv1.HTTPRoute, 0, len(input.HTTPRoutes))

		for _, route := range input.HTTPRoutes {
			if listenerContext.AllowedNamespaces != nil {
				if _, allowed := listenerContext.AllowedNamespaces[route.Namespace]; !allowed {
					continue
				}
			}

			listenerHTTPRoutes = append(listenerHTTPRoutes, route)
		}
		httpRoutes := toHTTPRoutes(l, listenerHTTPRoutes, input.Services, input.ServiceImports, input.ReferenceGrants, input.BackendTLSPolicies, listenerSource)
		httpRoutes = append(httpRoutes,
			toGRPCRoutes(l, input.GRPCRoutes, input.Services, input.ReferenceGrants)...)

		resHTTP = append(resHTTP, model.HTTPListener{
			Name:           string(l.Name),
			Sources:        []model.FullyQualifiedResource{listenerSource},
			Port:           uint32(l.Port),
			Hostname:       toHostname(l.Hostname),
			TLS:            toTLS(l.TLS, input.ReferenceGrants, input.Gateway.GetNamespace()),
			Routes:         httpRoutes,
			Infrastructure: infra,
		})
	}

	if input.Listeners == nil {
		for _, l := range input.Gateway.Spec.Listeners {
			if l.Protocol == gatewayv1.UDPProtocolType {
				resUDP = append(resUDP, model.UDPListener{
					Name:           string(l.Name),
					Sources:        []model.FullyQualifiedResource{source},
					Port:           uint32(l.Port),
					Routes:         toUDPRoutes(l, input.UDPRoutes, input.Services, input.ReferenceGrants),
					Infrastructure: infra,
				})
				continue
			}
			if l.Protocol == gatewayv1.TCPProtocolType {
				resTCP = append(resTCP, model.TCPListener{
					Name:           string(l.Name),
					Sources:        []model.FullyQualifiedResource{source},
					Port:           uint32(l.Port),
					Routes:         toTCPRoutes(l, input.TCPRoutes, input.Services, input.ReferenceGrants),
					Infrastructure: infra,
				})
				continue
			}

			if l.Protocol == gatewayv1.TLSProtocolType {
				resTLS = append(resTLS, model.TLSListener{
					Name:           string(l.Name),
					Sources:        []model.FullyQualifiedResource{source},
					Port:           uint32(l.Port),
					Hostname:       toHostname(l.Hostname),
					Routes:         toTLSRoutes(l, input.TLSRoutes, input.Services, input.ReferenceGrants),
					Infrastructure: infra,
				})
				continue
			}

			if l.Protocol != gatewayv1.HTTPProtocolType &&
				l.Protocol != gatewayv1.HTTPSProtocolType {
				continue
			}

			httpRoutes := toHTTPRoutes(l, input.HTTPRoutes, input.Services, input.ServiceImports, input.ReferenceGrants, input.BackendTLSPolicies, source)
			httpRoutes = append(httpRoutes,
				toGRPCRoutes(l, input.GRPCRoutes, input.Services, input.ReferenceGrants)...)

			resHTTP = append(resHTTP, model.HTTPListener{
				Name:           string(l.Name),
				Sources:        []model.FullyQualifiedResource{source},
				Port:           uint32(l.Port),
				Hostname:       toHostname(l.Hostname),
				TLS:            toTLS(l.TLS, input.ReferenceGrants, input.Gateway.GetNamespace()),
				Routes:         httpRoutes,
				Infrastructure: infra,
			})

		}
	}

	return resHTTP, resTLS, resTCP, resUDP
}

func toUDPRoutes(
	listener gatewayv1.Listener,
	input []gatewayv1.UDPRoute,
	services []corev1.Service,
	grants []gatewayv1.ReferenceGrant,
) []model.UDPRoute {
	var routes []model.UDPRoute

	for _, route := range input {
		attachedToListener := false
		for _, parent := range route.Spec.ParentRefs {
			if parent.SectionName == nil || string(*parent.SectionName) == string(listener.Name) {
				attachedToListener = true
				break
			}
		}
		if !attachedToListener {
			continue
		}

		for _, rule := range route.Spec.Rules {
			backends := make([]model.Backend, 0, len(rule.BackendRefs))
			for _, backendRef := range rule.BackendRefs {
				if backendRef.Kind != nil && *backendRef.Kind != "Service" {
					continue
				}
				if backendRef.Group != nil && *backendRef.Group != corev1.GroupName {
					continue
				}
				if backendRef.Port == nil {
					continue
				}
				if !helpers.IsBackendReferenceAllowed(
					route.GetNamespace(),
					backendRef.BackendObjectReference,
					gatewayv1beta1.SchemeGroupVersion.WithKind("UDPRoute"),
					grants,
				) {
					continue
				}

				namespace := helpers.NamespaceDerefOr(backendRef.Namespace, route.GetNamespace())
				if !serviceExists(string(backendRef.Name), namespace, services) {
					continue
				}

				backends = append(backends, backendToModelBackend(backendRef, route.GetNamespace()))
			}

			routes = append(routes, model.UDPRoute{Backends: backends})
		}
	}

	return routes
}

func toTCPRoutes(
	listener gatewayv1.Listener,
	input []gatewayv1.TCPRoute,
	services []corev1.Service,
	grants []gatewayv1.ReferenceGrant,
) []model.TCPRoute {
	var routes []model.TCPRoute

	for _, route := range input {
		attachedToListener := false
		for _, parent := range route.Spec.ParentRefs {
			if parent.SectionName == nil || string(*parent.SectionName) == string(listener.Name) {
				attachedToListener = true
				break
			}
		}
		if !attachedToListener {
			continue
		}

		for _, rule := range route.Spec.Rules {
			backends := make([]model.Backend, 0, len(rule.BackendRefs))
			for _, backendRef := range rule.BackendRefs {
				if backendRef.Kind != nil && *backendRef.Kind != "Service" {
					continue
				}
				if backendRef.Group != nil && *backendRef.Group != corev1.GroupName {
					continue
				}
				if backendRef.Port == nil {
					continue
				}
				if !helpers.IsBackendReferenceAllowed(
					route.GetNamespace(),
					backendRef.BackendObjectReference,
					gatewayv1beta1.SchemeGroupVersion.WithKind("TCPRoute"),
					grants,
				) {
					continue
				}

				namespace := helpers.NamespaceDerefOr(backendRef.Namespace, route.GetNamespace())
				if !serviceExists(string(backendRef.Name), namespace, services) {
					continue
				}

				backends = append(backends, backendToModelBackend(backendRef, route.GetNamespace()))
			}

			routes = append(routes, model.TCPRoute{Backends: backends})
		}
	}

	return routes
}

// automation
func toGRPCRoutes(listener gatewayv1beta1.Listener, input []gatewayv1.GRPCRoute, services []corev1.Service, grants []gatewayv1.ReferenceGrant) []model.HTTPRoute {
	var grpcRoutes []model.HTTPRoute
	for _, r := range input {

		isListener := false

		for _, refs := range r.Spec.ParentRefs {
			if refs.SectionName == nil || string(*refs.SectionName) == string(listener.Name) {
				isListener = true
			}
		}
		if !isListener {
			continue
		}
		matchedHosts := model.ComputeHosts(toStringSlice(r.Spec.Hostnames), (*string)(listener.Hostname))
		if len(matchedHosts) == 0 {
			continue
		}

		if len(matchedHosts) == 1 && matchedHosts[0] == allHosts {
			matchedHosts = nil
		}

		for ruleIndex, rule := range r.Spec.Rules {
			routeSource := fmt.Sprintf("%s/%s", r.Namespace, r.Name)
			bes := make([]model.Backend, 0, len(rule.BackendRefs))

			for _, be := range rule.BackendRefs {
				if !helpers.IsBackendReferenceAllowed(r.GetNamespace(), be.BackendRef.BackendObjectReference, gatewayv1beta1.SchemeGroupVersion.WithKind("GRPCRoute"), grants) {
					continue
				}
				if be.Kind != nil && (*be.Kind) != "Service" || be.Group != nil && (*be.Group) != corev1.GroupName {
					continue
				}
				if be.Port == nil {
					continue
				}
				if !serviceExists(string(be.Name), helpers.NamespaceDerefOr(be.Namespace, r.Namespace), services) {
					continue
				}
				bes = append(bes, backendToModelBackend(be.BackendRef, r.Namespace))
			}

			var dr *model.DirectResponse
			if len(bes) == 0 {
				dr = &model.DirectResponse{
					StatusCode: 500,
				}
			}

			var requestHeaderFilter *model.HttpHeaderFilter
			var responseHeaderFilter *model.HttpHeaderFilter
			var requestMirrors []*model.HttpRequestMirror
			var requestRedirectFilter *model.HTTPRequestRedirectFilter
			var rewriteFilter *model.HTTPURLRewriteFilter

			for _, f := range rule.Filters {
				switch f.Type {
				case gatewayv1.GRPCRouteFilterRequestHeaderModifier:
					requestHeaderFilter = &model.HttpHeaderFilter{
						HeadersToAdd:    toHTTPHeaders(f.RequestHeaderModifier.Add),
						HeadersToSet:    toHTTPHeaders(f.RequestHeaderModifier.Set),
						HeadersToRemove: f.RequestHeaderModifier.Remove,
					}
				case gatewayv1.GRPCRouteFilterResponseHeaderModifier:
					responseHeaderFilter = &model.HttpHeaderFilter{
						HeadersToAdd:    toHTTPHeaders(f.ResponseHeaderModifier.Add),
						HeadersToSet:    toHTTPHeaders(f.ResponseHeaderModifier.Set),
						HeadersToRemove: f.ResponseHeaderModifier.Remove,
					}
				case gatewayv1.GRPCRouteFilterRequestMirror:
					requestMirrors = append(requestMirrors, toHTTPRequestMirror(f.RequestMirror, r.Namespace))
				}
			}

			if len(rule.Matches) == 0 {
				grpcRoutes = append(grpcRoutes, model.HTTPRoute{
					Name:                   r.Name,
					Source:                 routeSource,
					SourceRule:             ruleIndex,
					IsGRPC:                 true,
					Hostnames:              matchedHosts,
					Backends:               bes,
					DirectResponse:         dr,
					RequestHeaderFilter:    requestHeaderFilter,
					ResponseHeaderModifier: responseHeaderFilter,
					RequestMirrors:         requestMirrors,
					RequestRedirect:        requestRedirectFilter,
					Rewrite:                rewriteFilter,
				})
			}

			for _, match := range rule.Matches {
				grpcRoutes = append(grpcRoutes, model.HTTPRoute{
					Name:                   r.Name,
					Source:                 routeSource,
					SourceRule:             ruleIndex,
					PathMatch:              toGRPCPathMatch(match),
					HeadersMatch:           toGRPCHeaderMatch(match),
					IsGRPC:                 true,
					Hostnames:              matchedHosts,
					Backends:               bes,
					DirectResponse:         dr,
					RequestHeaderFilter:    requestHeaderFilter,
					ResponseHeaderModifier: responseHeaderFilter,
					RequestMirrors:         requestMirrors,
					RequestRedirect:        requestRedirectFilter,
					Rewrite:                rewriteFilter,
				})
			}
		}

	}
	return grpcRoutes
}

func backendToModelBackend(be gatewayv1.BackendRef, defaultNamespace string) model.Backend {
	res := backendRefToModelBackend(be.BackendObjectReference, defaultNamespace)
	res.Weight = be.Weight
	return res
}

func toGRPCHeaderMatch(match gatewayv1.GRPCRouteMatch) []model.KeyValueMatch {
	if len(match.Headers) == 0 {
		return nil
	}
	res := make([]model.KeyValueMatch, 0, len(match.Headers))
	for _, h := range match.Headers {
		t := gatewayv1.GRPCHeaderMatchExact
		if h.Type != nil {
			t = *h.Type
		}
		switch t {
		case gatewayv1.GRPCHeaderMatchExact:
			res = append(res, model.KeyValueMatch{
				Key: string(h.Name),
				Match: model.StringMatch{
					Exact: h.Value,
				},
			})
		case gatewayv1.GRPCHeaderMatchRegularExpression:
			res = append(res, model.KeyValueMatch{
				Key: string(h.Name),
				Match: model.StringMatch{
					Regex: h.Value,
				},
			})
		}
	}
	return res
}

func backendRefToModelBackend(be gatewayv1.BackendObjectReference, defaultNamespace string) model.Backend {
	ns := helpers.NamespaceDerefOr(be.Namespace, defaultNamespace)

	var modelport *model.BackendPort
	if be.Port != nil {
		modelport = &model.BackendPort{
			Port: uint32(*be.Port),
		}
	}
	return model.Backend{
		Name:      string(be.Name),
		Namespace: ns,
		Port:      modelport,
	}
}

func toHTTPRequestMirror(mirror *gatewayv1.HTTPRequestMirrorFilter, ns string) *model.HttpRequestMirror {
	percent := mirror.Percent
	if mirror.Fraction != nil {
		denominator := int32(100)
		if mirror.Fraction.Denominator != nil {
			denominator = *mirror.Fraction.Denominator
		}
		converted := int32(int64(mirror.Fraction.Numerator) * 100 / int64(denominator))
		percent = &converted
	}
	return &model.HttpRequestMirror{
		Backend: model.AddressOf(backendRefToModelBackend(mirror.BackendRef, ns)),
		Percent: percent,
	}
}

func toGRPCPathMatch(match gatewayv1.GRPCRouteMatch) model.StringMatch {
	if match.Method == nil || match.Method.Service == nil {
		return model.StringMatch{}
	}

	var t *gatewayv1.GRPCMethodMatchType
	if match.Method.Type != nil {
		t = match.Method.Type
	}

	var path string
	if match.Method.Service != nil {
		path = path + "/" + *match.Method.Service
	}
	if match.Method.Method != nil {
		path = path + "/" + *match.Method.Method
	}

	switch *t {
	case gatewayv1.GRPCMethodMatchExact:
		return model.StringMatch{
			Exact: path,
		}
	case gatewayv1.GRPCMethodMatchRegularExpression:
		return model.StringMatch{
			Regex: path,
		}
	}
	return model.StringMatch{}
}

func toHeaderMatch(match gatewayv1.HTTPRouteMatch) []model.KeyValueMatch {
	if len(match.Headers) == 0 {
		return []model.KeyValueMatch{}
	}
	res := make([]model.KeyValueMatch, 0, len(match.Headers))
	for _, h := range match.Headers {
		var t *gatewayv1.HeaderMatchType
		if h.Type != nil {
			t = h.Type
		}
		switch *t {
		case gatewayv1.HeaderMatchExact:
			res = append(res, model.KeyValueMatch{
				Key: string(h.Name),
				Match: model.StringMatch{
					Exact: h.Value},
			})
		case gatewayv1.HeaderMatchRegularExpression:
			res = append(res, model.KeyValueMatch{
				Key: string(h.Name),
				Match: model.StringMatch{
					Regex: h.Value,
				},
			})
		}
	}
	return res
}

func serviceExists(svcName, svcNamespace string, services []corev1.Service) bool {
	for _, svc := range services {
		if svc.Name == svcName && svc.Namespace == svcNamespace {
			return true
		}
	}
	return false
}

func toTLSRoutes(listener gatewayv1beta1.Listener, input []gatewayv1.TLSRoute, services []corev1.Service, grants []gatewayv1.ReferenceGrant) []model.TLSRoute {
	var tlsRoutes []model.TLSRoute
	for _, r := range input {

		isListener := false

		for _, refs := range r.Spec.ParentRefs {
			if refs.SectionName == nil || string(*refs.SectionName) == string(listener.Name) {
				isListener = true
			}
		}

		if !isListener {
			continue
		}

		matchedHosts := model.ComputeHosts(toStringSlice(r.Spec.Hostnames), (*string)(listener.Hostname))
		if len(matchedHosts) == 0 {
			continue
		}

		if len(matchedHosts) == 1 && matchedHosts[0] == allHosts {
			matchedHosts = nil
		}

		for _, rule := range r.Spec.Rules {
			bes := make([]model.Backend, 0, len(rule.BackendRefs))

			for _, be := range rule.BackendRefs {
				if !helpers.IsBackendReferenceAllowed(r.GetNamespace(), be.BackendObjectReference, gatewayv1beta1.SchemeGroupVersion.WithKind("TLSRoute"), grants) {
					continue
				}
				if be.Kind != nil && (*be.Kind) != "Service" || be.Group != nil && (*be.Group) != corev1.GroupName {
					continue
				}
				if be.Port == nil {
					continue
				}
				if !serviceExists(string(be.Name), helpers.NamespaceDerefOr(be.Namespace, r.Namespace), services) {
					continue
				}
				bes = append(bes, backendToModelBackend(be, r.Namespace))
			}

			for _, r := range input {

				isListener := false

				for _, refs := range r.Spec.ParentRefs {
					if refs.SectionName == nil || string(*refs.SectionName) == string(listener.Name) {
						isListener = true
					}
				}
				if !isListener {
					continue
				}
				matchedHosts := model.ComputeHosts(toStringSlice(r.Spec.Hostnames), (*string)(listener.Hostname))
				if len(matchedHosts) == 0 {
					continue
				}

				if len(matchedHosts) == 1 && matchedHosts[0] == allHosts {
					matchedHosts = nil
				}

				for _, rule := range r.Spec.Rules {
					bes := make([]model.Backend, 0, len(rule.BackendRefs))

					for _, be := range rule.BackendRefs {
						if !helpers.IsBackendReferenceAllowed(r.GetNamespace(), be.BackendObjectReference, gatewayv1beta1.SchemeGroupVersion.WithKind("TLSRoute"), grants) {
							continue
						}
						if be.Kind != nil && (*be.Kind) != "Service" || be.Group != nil && (*be.Group) != corev1.GroupName {
							continue
						}
						if be.Port == nil {
							continue
						}
						if !serviceExists(string(be.Name), helpers.NamespaceDerefOr(be.Namespace, r.Namespace), services) {
							continue
						}
						bes = append(bes, backendToModelBackend(be, r.Namespace))
					}

					tlsRoutes = append(tlsRoutes, model.TLSRoute{
						Hostnames: matchedHosts,
						Backends:  bes,
					})

				}
			}
		}
	}
	return tlsRoutes
}

func toHTTPRoutes(listener gatewayv1.Listener, input []gatewayv1.HTTPRoute, services []corev1.Service, serviceImports []mcsapiv1beta1.ServiceImport, grants []gatewayv1.ReferenceGrant, backendTLSPolicies helpers.BackendTLSPolicyServiceMap, listenerSource ...model.FullyQualifiedResource) []model.HTTPRoute {
	var httpRoutes []model.HTTPRoute

	for _, r := range input {
		isListener := false
		for _, ref := range r.Spec.ParentRefs {
			if ref.SectionName != nil && string(*ref.SectionName) != string(listener.Name) {
				continue
			}
			if ref.Port != nil && *ref.Port != listener.Port {
				continue
			}
			if len(listenerSource) == 0 || listenerSource[0].Kind == "Gateway" {
				isListener = helpers.IsGateway(ref) || (ref.Kind == nil && ref.Group == nil)
			} else if helpers.IsListenerSet(ref) {
				isListener = helpers.NamespaceDerefOr(ref.Namespace, r.Namespace) == listenerSource[0].Namespace && string(ref.Name) == listenerSource[0].Name
			}
			if isListener {
				break
			}
		}
		if !isListener {
			continue
		}
		matchedHosts := model.ComputeHosts(toStringSlice(r.Spec.Hostnames), (*string)(listener.Hostname))
		if len(matchedHosts) == 0 {
			continue
		}

		if len(matchedHosts) == 1 && matchedHosts[0] == allHosts {
			matchedHosts = nil
		}

		for ruleIndex, rule := range r.Spec.Rules {
			routeSource := fmt.Sprintf("%s/%s", r.Namespace, r.Name)
			var bakendHttpFilter []*model.BackendHttpFilter
			bes := make([]model.Backend, 0, len(rule.BackendRefs))
			timeout := toHTTPRouteTimeout(rule.Timeouts)

			for _, be := range rule.BackendRefs {
				if !helpers.IsBackendReferenceAllowed(r.GetNamespace(), be.BackendRef.BackendObjectReference, gatewayv1beta1.SchemeGroupVersion.WithKind("HTTPRoute"), grants) {
					continue
				}
				backendName := string(be.Name)
				backendRef := be.BackendRef
				if helpers.IsServiceImport(be.BackendObjectReference) {
					resolvedName, ok := resolveServiceImportName(be.BackendObjectReference, r.Namespace, serviceImports)
					if !ok {
						continue
					}
					backendName = resolvedName
					backendRef.Name = gatewayv1.ObjectName(resolvedName)
					backendRef.Kind = nil
					backendRef.Group = nil
				} else if be.Kind != nil && (*be.Kind) != "Service" || be.Group != nil && (*be.Group) != corev1.GroupName {
					continue
				}
				if be.BackendRef.Port == nil {
					continue
				}
				if serviceExists(backendName, helpers.NamespaceDerefOr(be.Namespace, r.Namespace), services) {
					backend, allowed := backendWithTLSPolicy(backendRef, r.Namespace, services, backendTLSPolicies)
					if !allowed {
						continue
					}
					bes = append(bes, backend)
					for _, f := range be.Filters {
						switch f.Type {
						case gatewayv1.HTTPRouteFilterRequestHeaderModifier:
							bakendHttpFilter = append(bakendHttpFilter, &model.BackendHttpFilter{
								Name: fmt.Sprintf("%s:%s:%d", helpers.NamespaceDerefOr(be.Namespace, r.Namespace), be.Name, uint32(*be.Port)),
								RequestHeaderFilter: &model.HttpHeaderFilter{
									HeadersToAdd:    toHTTPHeaders(f.RequestHeaderModifier.Add),
									HeadersToSet:    toHTTPHeaders(f.RequestHeaderModifier.Set),
									HeadersToRemove: f.RequestHeaderModifier.Remove,
								},
							})
						case gatewayv1.HTTPRouteFilterResponseHeaderModifier:
							bakendHttpFilter = append(bakendHttpFilter, &model.BackendHttpFilter{
								Name: fmt.Sprintf("%s:%s:%d", helpers.NamespaceDerefOr(be.Namespace, r.Namespace), be.Name, uint32(*be.Port)),
								ResponseHeaderModifier: &model.HttpHeaderFilter{
									HeadersToAdd:    toHTTPHeaders(f.ResponseHeaderModifier.Add),
									HeadersToSet:    toHTTPHeaders(f.ResponseHeaderModifier.Set),
									HeadersToRemove: f.ResponseHeaderModifier.Remove,
								},
							})
						}
					}
				}

			}

			var dr *model.DirectResponse
			if len(bes) == 0 {
				dr = &model.DirectResponse{
					StatusCode: 500,
				}
			}

			var requestHeaderFilter *model.HttpHeaderFilter
			var responseHeaderFilter *model.HttpHeaderFilter
			var requestMirrors []*model.HttpRequestMirror
			var requestRedirectFilter *model.HTTPRequestRedirectFilter
			var rewriteFilter *model.HTTPURLRewriteFilter
			var cors *model.HTTPCORSFilter

			for _, f := range rule.Filters {
				switch f.Type {
				case gatewayv1.HTTPRouteFilterCORS:
					allowCredentials := false
					if f.CORS.AllowCredentials != nil {
						allowCredentials = *f.CORS.AllowCredentials
					}
					maxAge := int32(5)
					if f.CORS.MaxAge != 0 {
						maxAge = f.CORS.MaxAge
					}
					cors = &model.HTTPCORSFilter{
						AllowOrigins:     toStringSlice(f.CORS.AllowOrigins),
						AllowCredentials: allowCredentials,
						AllowMethods:     toStringSlice(f.CORS.AllowMethods),
						AllowHeaders:     toStringSlice(f.CORS.AllowHeaders),
						ExposeHeaders:    toStringSlice(f.CORS.ExposeHeaders),
						MaxAge:           maxAge,
					}
				case gatewayv1.HTTPRouteFilterRequestHeaderModifier:
					requestHeaderFilter = &model.HttpHeaderFilter{
						HeadersToAdd:    toHTTPHeaders(f.RequestHeaderModifier.Add),
						HeadersToSet:    toHTTPHeaders(f.RequestHeaderModifier.Set),
						HeadersToRemove: f.RequestHeaderModifier.Remove,
					}
				case gatewayv1.HTTPRouteFilterResponseHeaderModifier:
					responseHeaderFilter = &model.HttpHeaderFilter{
						HeadersToAdd:    toHTTPHeaders(f.ResponseHeaderModifier.Add),
						HeadersToSet:    toHTTPHeaders(f.ResponseHeaderModifier.Set),
						HeadersToRemove: f.ResponseHeaderModifier.Remove,
					}
				case gatewayv1.HTTPRouteFilterRequestRedirect:
					requestRedirectFilter = toHTTPRequestRedirectFilter(listener, f.RequestRedirect)
				case gatewayv1.HTTPRouteFilterURLRewrite:
					rewriteFilter = toHTTPRewriteFilter(f.URLRewrite)
				case gatewayv1.HTTPRouteFilterRequestMirror:
					requestMirrors = append(requestMirrors, toHTTPRequestMirror(f.RequestMirror, r.Namespace))
				}
			}

			if len(rule.Matches) == 0 {
				httpRoutes = append(httpRoutes, model.HTTPRoute{
					Name:                   r.Name,
					Source:                 routeSource,
					SourceRule:             ruleIndex,
					Hostnames:              matchedHosts,
					Backends:               bes,
					BackendHttpFilters:     bakendHttpFilter,
					DirectResponse:         dr,
					RequestHeaderFilter:    requestHeaderFilter,
					ResponseHeaderModifier: responseHeaderFilter,
					RequestMirrors:         requestMirrors,
					RequestRedirect:        requestRedirectFilter,
					Rewrite:                rewriteFilter,
					CORS:                   cors,
					Timeout:                timeout,
				})
			}

			for _, match := range rule.Matches {
				httpRoutes = append(httpRoutes, model.HTTPRoute{
					Name:                   r.Name,
					Source:                 routeSource,
					SourceRule:             ruleIndex,
					PathMatch:              toPathMatch(match),
					HeadersMatch:           toHeaderMatch(match),
					QueryParamsMatch:       toQueryMatch(match),
					Method:                 toHTTPMethod(match.Method),
					Hostnames:              matchedHosts,
					Backends:               bes,
					BackendHttpFilters:     bakendHttpFilter,
					DirectResponse:         dr,
					RequestHeaderFilter:    requestHeaderFilter,
					ResponseHeaderModifier: responseHeaderFilter,
					RequestMirrors:         requestMirrors,
					RequestRedirect:        requestRedirectFilter,
					Rewrite:                rewriteFilter,
					CORS:                   cors,
					Timeout:                timeout,
				})
			}
		}
	}
	return httpRoutes
}

func backendWithTLSPolicy(
	ref gatewayv1.BackendRef,
	defaultNamespace string,
	services []corev1.Service,
	policies helpers.BackendTLSPolicyServiceMap,
) (model.Backend, bool) {
	backend := backendToModelBackend(ref, defaultNamespace)
	sectionName := gatewayv1.SectionName("")
	for _, service := range services {
		if service.Namespace != backend.Namespace || service.Name != backend.Name || ref.Port == nil {
			continue
		}

		for _, port := range service.Spec.Ports {
			if port.Port == int32(*ref.Port) {
				sectionName = gatewayv1.SectionName(port.Name)
				if port.AppProtocol != nil {
					backend.AppProtocol = *port.AppProtocol
				}
				break
			}
		}
	}

	collection, exists := policies[types.NamespacedName{Namespace: backend.Namespace, Name: backend.Name}]
	if !exists {
		return backend, true
	}

	selectPolicy := func(section gatewayv1.SectionName) *gatewayv1.BackendTLSPolicy {
		if policy, ok := collection.Valid[section]; ok {
			return policy
		}
		return nil
	}
	policy := selectPolicy(sectionName)
	if _, invalid := collection.Invalid[sectionName]; invalid && policy == nil {
		return backend, false
	}
	if policy == nil && sectionName != "" {
		policy = selectPolicy("")
		if _, invalid := collection.Invalid[""]; invalid && policy == nil {
			return backend, false
		}
	}
	if policy == nil {
		return backend, true
	}
	validation := policy.Spec.Validation
	if len(validation.CACertificateRefs) == 0 {
		return backend, true
	}
	backend.TLS = &model.BackendTLS{
		SNI:              string(validation.Hostname),
		ValidationSecret: string(validation.CACertificateRefs[0].Name),
	}
	return backend, true
}

func resolveServiceImportName(ref gatewayv1.BackendObjectReference, defaultNamespace string, serviceImports []mcsapiv1beta1.ServiceImport) (string, bool) {
	namespace := helpers.NamespaceDerefOr(ref.Namespace, defaultNamespace)
	for i := range serviceImports {
		serviceImport := &serviceImports[i]
		if serviceImport.Namespace != namespace || serviceImport.Name != string(ref.Name) {
			continue
		}
		name, err := helpers.GetServiceName(serviceImport)
		return name, err == nil
	}
	return "", false
}

func toTLS(tls *gatewayv1.ListenerTLSConfig, grants []gatewayv1.ReferenceGrant, defaultNamespace string) []model.TLSSecret {
	if tls == nil {
		return nil
	}

	res := make([]model.TLSSecret, 0, len(tls.CertificateRefs))
	for _, cert := range tls.CertificateRefs {
		if !helpers.IsSecretReferenceAllowed(defaultNamespace, cert, gatewayv1.SchemeGroupVersion.WithKind("Gateway"), grants) {
			// not allowed to be referred to, skipping
			continue
		}
		res = append(res, model.TLSSecret{
			Name:      string(cert.Name),
			Namespace: helpers.NamespaceDerefOr(cert.Namespace, defaultNamespace),
		})
	}
	return res
}

func toHostname(hostname *gatewayv1.Hostname) string {
	if hostname != nil {
		return (string)(*hostname)
	}
	return allHosts
}

func toMapString[K, V ~string](in map[K]V) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[string(k)] = string(v)
	}
	return out
}

func toStringSlice[T ~string](s []T) []string {
	res := make([]string, 0, len(s))
	for _, h := range s {
		res = append(res, string(h))
	}
	return res
}

func toHTTPMethod(method *gatewayv1.HTTPMethod) *string {
	if method == nil {
		return nil
	}
	return model.AddressOf(string(*method))
}

func toHTTPRouteTimeout(timeouts *gatewayv1.HTTPRouteTimeouts) model.Timeout {
	var result model.Timeout
	if timeouts == nil {
		return result
	}
	if timeouts.Request != nil {
		if parsed, err := time.ParseDuration(string(*timeouts.Request)); err == nil {
			result.Request = model.AddressOf(parsed)
		}
	}
	if timeouts.BackendRequest != nil {
		if parsed, err := time.ParseDuration(string(*timeouts.BackendRequest)); err == nil {
			result.Backend = model.AddressOf(parsed)
		}
	}
	return result
}

func toPathMatch(match gatewayv1.HTTPRouteMatch) model.StringMatch {
	if match.Path == nil {
		return model.StringMatch{}
	}
	switch *match.Path.Type {
	case gatewayv1.PathMatchExact:
		return model.StringMatch{
			Exact: *match.Path.Value,
		}
	case gatewayv1.PathMatchPathPrefix:
		return model.StringMatch{
			Prefix: *match.Path.Value,
		}
	case gatewayv1.PathMatchRegularExpression:
		return model.StringMatch{
			Regex: *match.Path.Value,
		}
	}
	return model.StringMatch{}
}

// detailed translation
func toHTTPRequestRedirectFilter(listener gatewayv1beta1.Listener, redirect *gatewayv1.HTTPRequestRedirectFilter) *model.HTTPRequestRedirectFilter {
	if redirect == nil {
		return nil
	}
	var pathModifier *model.StringMatch
	if redirect.Path != nil {
		pathModifier = &model.StringMatch{}
		switch redirect.Path.Type {
		case gatewayv1.FullPathHTTPPathModifier:
			pathModifier.Exact = *redirect.Path.ReplaceFullPath
		case gatewayv1.PrefixMatchHTTPPathModifier:
			pathModifier.Prefix = *redirect.Path.ReplacePrefixMatch
		}
	}

	var rediretPort *int32
	if redirect.Port == nil {
		if redirect.Scheme == nil {
			rediretPort = model.AddressOf(int32(listener.Port))
		}
	} else {
		rediretPort = (*int32)(redirect.Port)
	}

	return &model.HTTPRequestRedirectFilter{
		Scheme:     redirect.Scheme,
		Hostname:   (*string)(redirect.Hostname),
		Path:       pathModifier,
		Port:       rediretPort,
		StatusCode: redirect.StatusCode,
	}
}

func toHTTPRewriteFilter(rewrite *gatewayv1.HTTPURLRewriteFilter) *model.HTTPURLRewriteFilter {
	if rewrite == nil {
		return nil
	}
	var pathFilter *model.StringMatch
	if rewrite.Path != nil {
		switch rewrite.Path.Type {
		case gatewayv1.FullPathHTTPPathModifier:
			pathFilter = &model.StringMatch{
				Exact: *rewrite.Path.ReplaceFullPath,
			}
		case gatewayv1.PrefixMatchHTTPPathModifier:
			pathFilter = &model.StringMatch{
				Prefix: strings.TrimSuffix(*rewrite.Path.ReplacePrefixMatch, "/"),
			}
		}
	}
	return &model.HTTPURLRewriteFilter{
		HostName: (*string)(rewrite.Hostname),
		Path:     pathFilter,
	}
}

func toQueryMatch(match gatewayv1.HTTPRouteMatch) []model.KeyValueMatch {
	if len(match.QueryParams) == 0 {
		return []model.KeyValueMatch{}
	}
	var res []model.KeyValueMatch
	for _, query := range match.QueryParams {
		t := gatewayv1.QueryParamMatchExact
		if query.Type != nil {
			t = *query.Type
		}

		switch t {
		case gatewayv1.QueryParamMatchExact:
			res = append(res, model.KeyValueMatch{
				Key: string(query.Name),
				Match: model.StringMatch{
					Exact: query.Value,
				},
			})

		case gatewayv1.QueryParamMatchRegularExpression:
			res = append(res, model.KeyValueMatch{
				Key: string(query.Name),
				Match: model.StringMatch{
					Regex: query.Value,
				},
			})
		}
	}
	return res
}
