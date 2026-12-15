package translation

import (
	"strings"
	"testing"

	envoy_config_cluster "github.com/cilium/proxy/go/envoy/config/cluster/v3"
	envoy_config_listener "github.com/cilium/proxy/go/envoy/config/listener/v3"
	envoy_config_route "github.com/cilium/proxy/go/envoy/config/route/v3"
	envoy_http_connection_manager "github.com/cilium/proxy/go/envoy/extensions/filters/network/http_connection_manager/v3"
	envoy_tcp_proxy "github.com/cilium/proxy/go/envoy/extensions/filters/network/tcp_proxy/v3"
	envoy_upstreams_http "github.com/cilium/proxy/go/envoy/extensions/upstreams/http/v3"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/ccfish2/controllerPoweredByDI/shared/model"
)

func TestGatewayTranslationPreservesHTTPListenerIdentity(t *testing.T) {
	translator := NewTranslator("gateway", "gateway-ns", "secrets", false, false,
		true, 60, true, false, WithPerHTTPListenerResources()).(*defaultTranslator)

	m := &model.Model{HTTP: []model.HTTPListener{
		{Name: "web", Port: 443, Hostname: "api.example.test",
			TLS: []model.TLSSecret{{Name: "shared-cert", Namespace: "gateway-ns"}},
			Routes: []model.HTTPRoute{{Hostnames: []string{"api.example.test"},
				PathMatch: model.StringMatch{Prefix: "/web"},
				Backends: []model.Backend{{Name: "web-backend", Namespace: "gateway-ns",
					Port: &model.BackendPort{Port: 8080}}}}}},
		{Name: "grpc", Port: 50051, Hostname: "api.example.test",
			TLS: []model.TLSSecret{{Name: "shared-cert", Namespace: "gateway-ns"}},
			Routes: []model.HTTPRoute{{Hostnames: []string{"api.example.test"}, IsGRPC: true,
				PathMatch: model.StringMatch{Exact: "/com.example.Grpc/Serve"},
				Backends: []model.Backend{{Name: "grpc-backend", Namespace: "gateway-ns",
					Port: &model.BackendPort{Port: 8080}}}}}},
	}}

	listeners := translator.getListener(m, nil)
	require.Len(t, listeners, 2)
	listenerNames := make([]string, 0, len(listeners))
	for _, resource := range listeners {
		listener := &envoy_config_listener.Listener{}
		require.NoError(t, proto.Unmarshal(resource.GetValue(), listener))
		listenerNames = append(listenerNames, listener.Name)
		require.Len(t, listener.FilterChains, 1)
		hcm := &envoy_http_connection_manager.HttpConnectionManager{}
		require.NoError(t, listener.FilterChains[0].Filters[0].GetTypedConfig().UnmarshalTo(hcm))
		require.Equal(t, listener.Name, hcm.GetRds().GetRouteConfigName())
		require.Equal(t, listener.Name, hcm.GetStatPrefix())
	}
	require.ElementsMatch(t, []string{"listener-443", "listener-50051"}, listenerNames)

	routeResources := translator.getEnvoyHTTPRouteConfiguration(m)
	require.Len(t, routeResources, 3) // empty insecure compatibility config + one per HTTPS listener
	routeNames := make([]string, 0, len(routeResources))
	for _, resource := range routeResources {
		routeConfig := &envoy_config_route.RouteConfiguration{}
		require.NoError(t, proto.Unmarshal(resource.GetValue(), routeConfig))
		routeNames = append(routeNames, routeConfig.Name)
		if routeConfig.Name == "listener-443" {
			require.Len(t, routeConfig.VirtualHosts, 1)
			require.Equal(t, "gateway-ns:web-backend:8080", routeConfig.VirtualHosts[0].Routes[0].GetRoute().GetCluster())
		}
		if routeConfig.Name == "listener-50051" {
			require.Len(t, routeConfig.VirtualHosts, 1)
			require.Equal(t, "gateway-ns:grpc-backend:8080", routeConfig.VirtualHosts[0].Routes[0].GetRoute().GetCluster())
		}
	}
	require.ElementsMatch(t, []string{"listener-insecure", "listener-443", "listener-50051"}, routeNames)

	services := translator.getServices(m)
	require.Len(t, services, 2)
	servicePorts := map[string][]uint16{}
	for _, service := range services {
		servicePorts[service.Listener] = service.Ports
	}
	require.Equal(t, []uint16{443}, servicePorts["listener-443"])
	require.Equal(t, []uint16{50051}, servicePorts["listener-50051"])
}

// gRPC backends must be dialed with HTTP/2 while keeping the cluster idle
// timeout; plain HTTP backends keep following the downstream protocol.
func TestGatewayClustersUseHTTP2ForGRPCBackends(t *testing.T) {
	translator := NewTranslator("gateway", "gateway-ns", "secrets", false, false,
		true, 60, true, false).(*defaultTranslator)

	m := &model.Model{HTTP: []model.HTTPListener{
		{Name: "web", Port: 443,
			Routes: []model.HTTPRoute{{Backends: []model.Backend{{Name: "web-backend", Namespace: "gateway-ns",
				Port: &model.BackendPort{Port: 8080}}}}}},
		{Name: "grpc", Port: 50051,
			Routes: []model.HTTPRoute{{IsGRPC: true, Backends: []model.Backend{{Name: "grpc-backend", Namespace: "gateway-ns",
				Port: &model.BackendPort{Port: 8080}}}}}},
	}}

	clusters := translator.getClusters(m)
	require.Len(t, clusters, 2)
	for _, resource := range clusters {
		cluster := &envoy_config_cluster.Cluster{}
		require.NoError(t, proto.Unmarshal(resource.GetValue(), cluster))
		require.NotNil(t, cluster.ConnectTimeout)

		opts := &envoy_upstreams_http.HttpProtocolOptions{}
		require.NoError(t, cluster.TypedExtensionProtocolOptions[httpProtocolOptionsType].UnmarshalTo(opts))
		require.Equal(t, int64(60), opts.GetCommonHttpProtocolOptions().GetIdleTimeout().GetSeconds())

		switch cluster.Name {
		case "gateway-ns:grpc-backend:8080":
			require.NotNil(t, opts.GetExplicitHttpConfig().GetHttp2ProtocolOptions())
			require.Nil(t, opts.GetUseDownstreamProtocolConfig())
		case "gateway-ns:web-backend:8080":
			require.NotNil(t, opts.GetUseDownstreamProtocolConfig())
			require.Nil(t, opts.GetExplicitHttpConfig())
		default:
			t.Fatalf("unexpected cluster %q", cluster.Name)
		}
	}
}

func TestGatewayTranslationPreservesTLSPassthroughListenerIdentity(t *testing.T) {
	translator := NewTranslator("gateway", "gateway-ns", "secrets", false, false,
		true, 60, true, false, WithPerHTTPListenerResources()).(*defaultTranslator)

	m := &model.Model{TLS: []model.TLSListener{
		{Name: "tls-443", Port: 443, Routes: []model.TLSRoute{{
			Hostnames: []string{"tls.example.test"},
			Backends:  []model.Backend{{Name: "tls-backend", Namespace: "gateway-ns", Port: &model.BackendPort{Port: 8443}}},
		}}},
		{Name: "tls-9443", Port: 9443, Routes: []model.TLSRoute{{
			Hostnames: []string{"tls.example.test"},
			Backends:  []model.Backend{{Name: "tls-backend-2", Namespace: "gateway-ns", Port: &model.BackendPort{Port: 9443}}},
		}}},
	}}

	listeners := translator.getListener(m, nil)
	require.Len(t, listeners, 2)
	listenerNames := make([]string, 0, len(listeners))
	for _, resource := range listeners {
		listener := &envoy_config_listener.Listener{}
		require.NoError(t, proto.Unmarshal(resource.GetValue(), listener))
		listenerNames = append(listenerNames, listener.Name)
		require.Len(t, listener.FilterChains, 1)
		proxy := &envoy_tcp_proxy.TcpProxy{}
		require.NoError(t, listener.FilterChains[0].Filters[0].GetTypedConfig().UnmarshalTo(proxy))
		require.Equal(t, strings.TrimPrefix(listener.Name, "listener-")+":tls.example.test", proxy.GetStatPrefix())
	}
	require.ElementsMatch(t, []string{"listener-443", "listener-9443"}, listenerNames)

	services := translator.getServices(m)
	require.Len(t, services, 2)
	servicePorts := map[string][]uint16{}
	for _, service := range services {
		servicePorts[service.Listener] = service.Ports
	}
	require.Equal(t, []uint16{443}, servicePorts["listener-443"])
	require.Equal(t, []uint16{9443}, servicePorts["listener-9443"])

	routeResources := translator.getEnvoyHTTPRouteConfiguration(m)
	require.Len(t, routeResources, 1)
	routeConfig := &envoy_config_route.RouteConfiguration{}
	require.NoError(t, proto.Unmarshal(routeResources[0].GetValue(), routeConfig))
	require.Equal(t, "listener-insecure", routeConfig.Name)
	require.Empty(t, routeConfig.VirtualHosts)
}
