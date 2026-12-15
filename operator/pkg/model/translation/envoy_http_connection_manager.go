package translation

import (
	envoy_config_core "github.com/cilium/proxy/go/envoy/config/core/v3"
	httpCorsv3 "github.com/cilium/proxy/go/envoy/extensions/filters/http/cors/v3"
	grpcStatsv3 "github.com/cilium/proxy/go/envoy/extensions/filters/http/grpc_stats/v3"
	grpcWebv3 "github.com/cilium/proxy/go/envoy/extensions/filters/http/grpc_web/v3"
	httpRouterv3 "github.com/cilium/proxy/go/envoy/extensions/filters/http/router/v3"
	httpConnectionManagerv3 "github.com/cilium/proxy/go/envoy/extensions/filters/network/http_connection_manager/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	operatorOption "github.com/ccfish2/controllerPoweredByDI/operator/option"
	"github.com/ccfish2/controllerPoweredByDI/shared/envoy"
	dolphinv1 "github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1"
)

type HttpConnectionManagerMutator func(*httpConnectionManagerv3.HttpConnectionManager) *httpConnectionManagerv3.HttpConnectionManager

// NewHTTPConnectionManager returns a new HTTP connection manager filter with the given name and route.
// Mutation functions can be passed to modify the filter based on the caller's needs.
func NewHTTPConnectionManager(name, routeName string, mutationFunc ...HttpConnectionManagerMutator) (dolphinv1.XDSResource, error) {
	connectionManager := &httpConnectionManagerv3.HttpConnectionManager{
		StatPrefix: name,
		RouteSpecifier: &httpConnectionManagerv3.HttpConnectionManager_Rds{
			Rds: &httpConnectionManagerv3.Rds{RouteConfigName: routeName},
		},
		UseRemoteAddress: &wrapperspb.BoolValue{Value: true},
		SkipXffAppend:    false,
		HttpFilters: []*httpConnectionManagerv3.HttpFilter{
			{
				Name: "envoy.filters.http.grpc_web",
				ConfigType: &httpConnectionManagerv3.HttpFilter_TypedConfig{
					TypedConfig: toAny(&grpcWebv3.GrpcWeb{}),
				},
			},
			{
				Name: "envoy.filters.http.grpc_stats",
				ConfigType: &httpConnectionManagerv3.HttpFilter_TypedConfig{
					TypedConfig: toAny(&grpcStatsv3.FilterConfig{
						EmitFilterState:     true,
						EnableUpstreamStats: true,
					}),
				},
			},
			{
				Name: "envoy.filters.http.router",
				ConfigType: &httpConnectionManagerv3.HttpFilter_TypedConfig{
					TypedConfig: toAny(&httpRouterv3.Router{}),
				},
			},
		},
		UpgradeConfigs: []*httpConnectionManagerv3.HttpConnectionManager_UpgradeConfig{
			{UpgradeType: "websocket"},
		},
		CommonHttpProtocolOptions: &envoy_config_core.HttpProtocolOptions{
			MaxStreamDuration: &durationpb.Duration{
				Seconds: 0,
			},
		},
		StreamIdleTimeout: &durationpb.Duration{Seconds: 300},
	}

	// Apply mutation functions for customizing the connection manager.
	for _, fn := range mutationFunc {
		connectionManager = fn(connectionManager)
	}

	connectionManagerBytes, err := proto.Marshal(connectionManager)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}

	return dolphinv1.XDSResource{
		Any: &anypb.Any{
			TypeUrl: envoy.HttpConnectionManagerTypeURL,
			Value:   connectionManagerBytes,
		},
	}, nil
}

func WithCORSFilter() HttpConnectionManagerMutator {
	return func(connectionManager *httpConnectionManagerv3.HttpConnectionManager) *httpConnectionManagerv3.HttpConnectionManager {
		for _, filter := range connectionManager.HttpFilters {
			if filter.Name == "envoy.filters.http.cors" {
				return connectionManager
			}
		}
		cors := &httpConnectionManagerv3.HttpFilter{
			Name: "envoy.filters.http.cors",
			ConfigType: &httpConnectionManagerv3.HttpFilter_TypedConfig{
				TypedConfig: toAny(&httpCorsv3.Cors{}),
			},
		}
		index := len(connectionManager.HttpFilters)
		for i, filter := range connectionManager.HttpFilters {
			if filter.Name == "envoy.filters.http.router" {
				index = i
				break
			}
		}
		connectionManager.HttpFilters = append(connectionManager.HttpFilters, &httpConnectionManagerv3.HttpFilter{})
		copy(connectionManager.HttpFilters[index+1:], connectionManager.HttpFilters[index:len(connectionManager.HttpFilters)-1])
		connectionManager.HttpFilters[index] = cors
		return connectionManager
	}
}

func WithXffNumTrustedHops() func(*httpConnectionManagerv3.HttpConnectionManager) *httpConnectionManagerv3.HttpConnectionManager {
	return func(connectionManager *httpConnectionManagerv3.HttpConnectionManager) *httpConnectionManagerv3.HttpConnectionManager {
		connectionManager.XffNumTrustedHops = operatorOption.Config.IngressProxyXffNumTrustedHops
		return connectionManager
	}
}

func WithInternalAddressConfig(enableIpv4, enableIpv6 bool) HttpConnectionManagerMutator {
	return func(hcm *httpConnectionManagerv3.HttpConnectionManager) *httpConnectionManagerv3.HttpConnectionManager {
		hcm.InternalAddressConfig = &httpConnectionManagerv3.HttpConnectionManager_InternalAddressConfig{
			UnixSockets: false,
			CidrRanges:  envoy.GetInternalListenerCIDRs(enableIpv4, enableIpv6),
		}
		return hcm
	}
}
