package ingestion

import (
	"testing"

	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/gateway_api/helpers"
	"github.com/ccfish2/controllerPoweredByDI/shared/model"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

var basiccHTTP = Input{
	GatewayClass: gatewayv1.GatewayClass{},
	Gateway: gatewayv1.Gateway{
		ObjectMeta: v1.ObjectMeta{
			Name:      "my-gateway",
			Namespace: "",
		},
		Spec: gatewayv1.GatewaySpec{
			Listeners: []gatewayv1.Listener{
				{
					Name: "prod-gw-web",

					Port:     gatewayv1.PortNumber(80),
					Protocol: gatewayv1.HTTPProtocolType,
				},
			},
			Infrastructure: &gatewayv1.GatewayInfrastructure{Labels: map[gatewayv1.LabelKey]gatewayv1.LabelValue{},
				Annotations: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{}},
		},
	},
	HTTPRoutes: []gatewayv1.HTTPRoute{
		{
			ObjectMeta: v1.ObjectMeta{
				Name:      "http-app-1",
				Namespace: "",
			},
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: gatewayv1.CommonRouteSpec{
					ParentRefs: []gatewayv1.ParentReference{
						{Name: "my-gw"},
					},
				},
				Rules: []gatewayv1.HTTPRouteRule{
					{
						Matches: []gatewayv1.HTTPRouteMatch{
							{
								Path: &gatewayv1.HTTPPathMatch{
									Type:  model.AddressOf[gatewayv1.PathMatchType]("PrefixMatch"),
									Value: model.AddressOf("/var"),
								},
							},
						},
					},
				},
			},
		},
	},
	Services: []corev1.Service{
		{
			ObjectMeta: v1.ObjectMeta{
				Name:      "my-servce",
				Namespace: "same",
			},
		},
	},
}

func TestToHTTPRoutesWithoutFilters(t *testing.T) {
	port := gatewayv1.PortNumber(3000)
	listener := gatewayv1.Listener{Name: "http", Port: 80, Protocol: gatewayv1.HTTPProtocolType}
	routes := []gatewayv1.HTTPRoute{{
		ObjectMeta: v1.ObjectMeta{Name: "backend", Namespace: "dolphin"},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{Name: "my-gateway"}}},
			Hostnames:       []gatewayv1.Hostname{"www.example.com"},
			Rules: []gatewayv1.HTTPRouteRule{{
				BackendRefs: []gatewayv1.HTTPBackendRef{{
					BackendRef: gatewayv1.BackendRef{
						BackendObjectReference: gatewayv1.BackendObjectReference{Name: "backend", Port: &port},
					},
				}},
				Matches: []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{Type: model.AddressOf(gatewayv1.PathMatchPathPrefix), Value: model.AddressOf("/")}}},
			}},
		},
	}}
	services := []corev1.Service{{ObjectMeta: v1.ObjectMeta{Name: "backend", Namespace: "dolphin"}}}

	httpRoutes := toHTTPRoutes(listener, routes, services, nil, nil, nil)
	require.Len(t, httpRoutes, 1)
	require.Equal(t, []string{"www.example.com"}, httpRoutes[0].Hostnames)
	require.Len(t, httpRoutes[0].Backends, 1)
	require.Equal(t, "backend", httpRoutes[0].Backends[0].Name)
	require.Equal(t, "3000", httpRoutes[0].Backends[0].Port.GetPort())
}

func TestToHTTPRoutesAllowsCrossNamespaceBackendWithReferenceGrant(t *testing.T) {
	port := gatewayv1.PortNumber(3000)
	backendNamespace := gatewayv1.Namespace("backend")
	listener := gatewayv1.Listener{Name: "http", Port: 80, Protocol: gatewayv1.HTTPProtocolType}
	routes := []gatewayv1.HTTPRoute{{
		ObjectMeta: v1.ObjectMeta{Name: "route", Namespace: "route"},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{Name: "my-gateway"}}},
			Hostnames:       []gatewayv1.Hostname{"www.example.com"},
			Rules: []gatewayv1.HTTPRouteRule{{
				BackendRefs: []gatewayv1.HTTPBackendRef{{
					BackendRef: gatewayv1.BackendRef{
						BackendObjectReference: gatewayv1.BackendObjectReference{
							Name:      "backend",
							Namespace: &backendNamespace,
							Port:      &port,
						},
					},
				}},
				Matches: []gatewayv1.HTTPRouteMatch{{
					Path: &gatewayv1.HTTPPathMatch{
						Type:  model.AddressOf(gatewayv1.PathMatchPathPrefix),
						Value: model.AddressOf("/"),
					},
				}},
			}},
		},
	}}
	services := []corev1.Service{{
		ObjectMeta: v1.ObjectMeta{Name: "backend", Namespace: "backend"},
	}}
	grants := []gatewayv1.ReferenceGrant{{
		ObjectMeta: v1.ObjectMeta{Name: "backend", Namespace: "backend"},
		Spec: gatewayv1.ReferenceGrantSpec{
			From: []gatewayv1.ReferenceGrantFrom{{
				Group:     gatewayv1.GroupName,
				Kind:      "HTTPRoute",
				Namespace: "route",
			}},
			To: []gatewayv1.ReferenceGrantTo{{
				Group: "",
				Kind:  "Service",
			}},
		},
	}}

	httpRoutes := toHTTPRoutes(listener, routes, services, nil, grants, nil)

	require.Len(t, httpRoutes, 1)
	require.Len(t, httpRoutes[0].Backends, 1)
	require.Nil(t, httpRoutes[0].DirectResponse)
	require.Equal(t, "backend", httpRoutes[0].Backends[0].Namespace)
}

func TestBackendWithTLSPolicyUsesSectionPolicyAndRejectsInvalidPolicy(t *testing.T) {
	port := gatewayv1.PortNumber(8443)
	ref := gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{
		Name: "backend",
		Port: &port,
	}}
	services := []corev1.Service{{
		ObjectMeta: v1.ObjectMeta{Name: "backend", Namespace: "default"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{
			Name: "secure", Port: 8443,
		}}},
	}}
	key := types.NamespacedName{Namespace: "default", Name: "backend"}
	policy := &gatewayv1.BackendTLSPolicy{
		Spec: gatewayv1.BackendTLSPolicySpec{
			Validation: gatewayv1.BackendTLSPolicyValidation{
				CACertificateRefs: []gatewayv1.LocalObjectReference{{Kind: "ConfigMap", Name: "ca"}},
				Hostname:          "backend.example.test",
			},
		},
	}

	backend, allowed := backendWithTLSPolicy(ref, "default", services, helpers.BackendTLSPolicyServiceMap{
		key: {
			Valid: map[gatewayv1.SectionName]*gatewayv1.BackendTLSPolicy{"secure": policy},
		},
	})
	require.True(t, allowed)
	require.NotNil(t, backend.TLS)
	require.Equal(t, "backend.example.test", backend.TLS.SNI)
	require.Equal(t, "ca", backend.TLS.ValidationSecret)

	_, allowed = backendWithTLSPolicy(ref, "default", services, helpers.BackendTLSPolicyServiceMap{
		key: {
			Invalid: map[gatewayv1.SectionName]*gatewayv1.BackendTLSPolicy{"secure": policy},
		},
	})
	require.False(t, allowed)
}
