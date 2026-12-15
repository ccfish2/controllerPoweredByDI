package translation

import (
	"cmp"
	"fmt"
	goslices "slices"

	envoy_config_core_v3 "github.com/cilium/proxy/go/envoy/config/core/v3"
	envoy_config_listener "github.com/cilium/proxy/go/envoy/config/listener/v3"
	envoy_extensions_listener_proxy_protocol_v3 "github.com/cilium/proxy/go/envoy/extensions/filters/listener/proxy_protocol/v3"
	envoy_extensions_listener_tls_inspector_v3 "github.com/cilium/proxy/go/envoy/extensions/filters/listener/tls_inspector/v3"
	envoy_extensions_filters_network_tcp_v3 "github.com/cilium/proxy/go/envoy/extensions/filters/network/tcp_proxy/v3"
	envoy_extensions_transport_sockets_tls_v3 "github.com/cilium/proxy/go/envoy/extensions/transport_sockets/tls/v3"
	"golang.org/x/exp/maps"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/ccfish2/controllerPoweredByDI/shared/envoy"
	"github.com/ccfish2/controllerPoweredByDI/shared/model"
	dolphinv1 "github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1"
	"github.com/ccfish2/infra/pkg/slices"
)

const (
	defaultTCPKeepAlive                       = 1 // enabled
	defaultTCPKeepAliveIdleTimeInSeconds      = 10
	defaultTCPKeepAliveProbeIntervalInSeconds = 5
	defaultTCPKeepAliveMaxFailures            = 10
)

const (
	httpConnectionManagerType = "envoy.filters.network.http_connection_manager"
	tcpProxyType              = "envoy.filters.network.tcp_proxy"
	tlsInspectorType          = "envoy.filters.listener.tls_inspector"
	proxyProtocolType         = "envoy.filters.listener.proxy_protocol"
	tlsTransportSocketType    = "envoy.transport_sockets.tls"

	rawBufferTransportProtocol = "raw_buffer"
	tlsTransportProtocol       = "tls"
)

// grpcALPN is the ALPN list advertised on TLS filter chains that serve gRPC.
// gRPC requires HTTP/2 to be negotiated via ALPN (grpc-go >= 1.67 enforces it).
// Plain HTTPS listeners pass nil and advertise no ALPN.
var grpcALPN = []string{"h2", "http/1.1"}

type ListenerMutator func(*envoy_config_listener.Listener) *envoy_config_listener.Listener

func WithProxyProtocol() ListenerMutator {
	return func(listener *envoy_config_listener.Listener) *envoy_config_listener.Listener {
		proxyListener := &envoy_config_listener.ListenerFilter{
			Name: proxyProtocolType,
			ConfigType: &envoy_config_listener.ListenerFilter_TypedConfig{
				TypedConfig: toAny(&envoy_extensions_listener_proxy_protocol_v3.ProxyProtocol{}),
			},
		}
		listener.ListenerFilters = append([]*envoy_config_listener.ListenerFilter{proxyListener}, listener.ListenerFilters...)
		return listener
	}
}

func WithSocketOption(tcpKeepAlive, tcpKeepIdleInSeconds, tcpKeepAliveProbeIntervalInSeconds, tcpKeepAliveMaxFailures int64) ListenerMutator {
	return func(listener *envoy_config_listener.Listener) *envoy_config_listener.Listener {
		listener.SocketOptions = []*envoy_config_core_v3.SocketOption{
			{
				Description: "Enable TCP keep-alive (default to enabled)",
				Level:       1, // SOL_SOCKET
				Name:        9, // SO_KEEPALIVE
				Value: &envoy_config_core_v3.SocketOption_IntValue{
					IntValue: tcpKeepAlive,
				},
				State: envoy_config_core_v3.SocketOption_STATE_PREBIND,
			},
			{
				Description: "TCP keep-alive idle time (in seconds) (defaults to 10s)",
				Level:       6, // IPPROTO_TCP
				Name:        4, // TCP_KEEPIDLE
				Value: &envoy_config_core_v3.SocketOption_IntValue{
					IntValue: tcpKeepIdleInSeconds,
				},
				State: envoy_config_core_v3.SocketOption_STATE_PREBIND,
			},
			{
				Description: "TCP keep-alive probe intervals (in seconds) (defaults to 5s)",
				Level:       6, // IPPROTO_TCP
				Name:        5, // TCP_KEEPINTVL
				Value: &envoy_config_core_v3.SocketOption_IntValue{
					IntValue: tcpKeepAliveProbeIntervalInSeconds,
				},
				State: envoy_config_core_v3.SocketOption_STATE_PREBIND,
			},
			{
				Description: "TCP keep-alive probe max failures.",
				Level:       6, // IPPROTO_TCP
				Name:        6, // TCP_KEEPCNT
				Value: &envoy_config_core_v3.SocketOption_IntValue{
					IntValue: tcpKeepAliveMaxFailures,
				},
				State: envoy_config_core_v3.SocketOption_STATE_PREBIND,
			},
		}
		return listener
	}
}

// NewHTTPListenerWithDefaults same as NewListener but with default mutators applied.
func NewHTTPListenerWithDefaults(name string, dolphinSecretNamespace string, tls map[model.TLSSecret][]string, alpn []string, enableCORS bool, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	fns := append(mutatorFunc,
		WithSocketOption(
			defaultTCPKeepAlive,
			defaultTCPKeepAliveIdleTimeInSeconds,
			defaultTCPKeepAliveProbeIntervalInSeconds,
			defaultTCPKeepAliveMaxFailures),
	)
	return NewHTTPListener(name, dolphinSecretNamespace, tls, alpn, enableCORS, fns...)
}

// NewHTTPListener creates a new Envoy listener with the given name.
// The listener will have both secure and insecure filters.
// Secret Discovery Service (SDS) is used to fetch the TLS certificates.
// alpn is the ALPN list for the TLS filter chains (grpcALPN for gRPC, nil otherwise).
func NewHTTPListener(name string, dolphinSecretNamespace string, tls map[model.TLSSecret][]string, alpn []string, enableCORS bool, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	var filterChains []*envoy_config_listener.FilterChain

	insecureHttpConnectionManagerName := fmt.Sprintf("%s-insecure", name)
	hcmMutators := []HttpConnectionManagerMutator{WithXffNumTrustedHops()}
	if enableCORS {
		hcmMutators = append(hcmMutators, WithCORSFilter())
	}
	insecureHttpConnectionManager, err := NewHTTPConnectionManager(insecureHttpConnectionManagerName, insecureHttpConnectionManagerName, hcmMutators...)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}

	filterChains = append(filterChains, &envoy_config_listener.FilterChain{
		FilterChainMatch: &envoy_config_listener.FilterChainMatch{TransportProtocol: rawBufferTransportProtocol},
		Filters: []*envoy_config_listener.Filter{
			{
				Name: httpConnectionManagerType,
				ConfigType: &envoy_config_listener.Filter_TypedConfig{
					TypedConfig: insecureHttpConnectionManager.Any,
				},
			},
		},
	})

	orderedSecrets := maps.Keys(tls)
	goslices.SortStableFunc(orderedSecrets, func(a, b model.TLSSecret) int { return cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name) })

	for _, secret := range orderedSecrets {
		hostNames := tls[secret]
		secureHttpConnectionManagerName := fmt.Sprintf("%s-secure", name)
		secureHttpConnectionManager, err := NewHTTPConnectionManager(
			secureHttpConnectionManagerName,
			secureHttpConnectionManagerName,
			hcmMutators...)
		if err != nil {
			return dolphinv1.XDSResource{}, err
		}

		transportSocket, err := newTransportSocket(dolphinSecretNamespace, []model.TLSSecret{secret}, alpn)
		if err != nil {
			return dolphinv1.XDSResource{}, err
		}

		filterChains = append(filterChains, &envoy_config_listener.FilterChain{
			FilterChainMatch: toFilterChainMatch(hostNames),
			Filters: []*envoy_config_listener.Filter{
				{
					Name: httpConnectionManagerType,
					ConfigType: &envoy_config_listener.Filter_TypedConfig{
						TypedConfig: secureHttpConnectionManager.Any,
					},
				},
			},
			TransportSocket: transportSocket,
		})
	}

	listener := &envoy_config_listener.Listener{
		Name:         name,
		FilterChains: filterChains,
		ListenerFilters: []*envoy_config_listener.ListenerFilter{
			{
				Name: tlsInspectorType,
				ConfigType: &envoy_config_listener.ListenerFilter_TypedConfig{
					TypedConfig: toAny(&envoy_extensions_listener_tls_inspector_v3.TlsInspector{}),
				},
			},
		},
	}

	for _, fn := range mutatorFunc {
		listener = fn(listener)
	}

	listenerBytes, err := proto.Marshal(listener)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}
	return dolphinv1.XDSResource{
		Any: &anypb.Any{
			TypeUrl: envoy.ListenerTypeURL,
			Value:   listenerBytes,
		},
	}, nil
}

// NewGatewayHTTPListenerWithDefaults builds one Gateway API listener. Its
// HTTP connection manager references the route configuration belonging to
// that listener, rather than the shared Ingress "secure" route config.
func NewGatewayHTTPListenerWithDefaults(name, routeConfigName, dolphinSecretNamespace string,
	tls map[model.TLSSecret][]string, isTLS bool, alpn []string, ipv4Enabled, ipv6Enabled, enableCORS bool, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	fns := append(mutatorFunc, WithSocketOption(defaultTCPKeepAlive,
		defaultTCPKeepAliveIdleTimeInSeconds, defaultTCPKeepAliveProbeIntervalInSeconds,
		defaultTCPKeepAliveMaxFailures))
	var chains []*envoy_config_listener.FilterChain
	hcmMutators := []HttpConnectionManagerMutator{WithXffNumTrustedHops(), WithInternalAddressConfig(ipv4Enabled, ipv6Enabled)}
	if enableCORS {
		hcmMutators = append(hcmMutators, WithCORSFilter())
	}
	if !isTLS {
		hcm, err := NewHTTPConnectionManager(name, routeConfigName, hcmMutators...)
		if err != nil {
			return dolphinv1.XDSResource{}, err
		}
		chains = append(chains, &envoy_config_listener.FilterChain{
			FilterChainMatch: &envoy_config_listener.FilterChainMatch{TransportProtocol: rawBufferTransportProtocol},
			Filters: []*envoy_config_listener.Filter{{Name: httpConnectionManagerType,
				ConfigType: &envoy_config_listener.Filter_TypedConfig{TypedConfig: hcm.Any}}},
		})
	} else {
		secrets := maps.Keys(tls)
		goslices.SortStableFunc(secrets, func(a, b model.TLSSecret) int {
			return cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
		})
		for _, secret := range secrets {
			hcm, err := NewHTTPConnectionManager(name, routeConfigName,
				hcmMutators...)
			if err != nil {
				return dolphinv1.XDSResource{}, err
			}
			socket, err := newTransportSocket(dolphinSecretNamespace, []model.TLSSecret{secret}, alpn)
			if err != nil {
				return dolphinv1.XDSResource{}, err
			}
			chains = append(chains, &envoy_config_listener.FilterChain{
				FilterChainMatch: toFilterChainMatch(tls[secret]),
				Filters: []*envoy_config_listener.Filter{{Name: httpConnectionManagerType,
					ConfigType: &envoy_config_listener.Filter_TypedConfig{TypedConfig: hcm.Any}}},
				TransportSocket: socket,
			})
		}
	}

	listener := &envoy_config_listener.Listener{
		Name: name, FilterChains: chains,
		ListenerFilters: []*envoy_config_listener.ListenerFilter{{Name: tlsInspectorType,
			ConfigType: &envoy_config_listener.ListenerFilter_TypedConfig{TypedConfig: toAny(&envoy_extensions_listener_tls_inspector_v3.TlsInspector{})}}},
	}
	for _, fn := range fns {
		listener = fn(listener)
	}
	data, err := proto.Marshal(listener)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}
	return dolphinv1.XDSResource{Any: &anypb.Any{TypeUrl: envoy.ListenerTypeURL, Value: data}}, nil
}

// NewSNIListenerWithDefaults same as NewSNIListener but with default mutators applied.
func NewSNIListenerWithDefaults(name string, backendsForHost map[string][]string, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	fns := append(mutatorFunc,
		WithSocketOption(
			defaultTCPKeepAlive,
			defaultTCPKeepAliveIdleTimeInSeconds,
			defaultTCPKeepAliveProbeIntervalInSeconds,
			defaultTCPKeepAliveMaxFailures),
	)
	return NewSNIListener(name, backendsForHost, fns...)
}

// NewSNIListener creates a new Envoy listener with the given name.
// The listener will be configured to use SNI to determine thhe backend
func NewSNIListener(name string, backendsForHost map[string][]string, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	var filterChains []*envoy_config_listener.FilterChain

	orderedBackends := maps.Keys(backendsForHost)
	goslices.Sort(orderedBackends)

	for _, backend := range orderedBackends {
		hostNames := backendsForHost[backend]
		filterChains = append(filterChains, &envoy_config_listener.FilterChain{
			FilterChainMatch: toFilterChainMatch(hostNames),
			Filters: []*envoy_config_listener.Filter{
				{
					Name: tcpProxyType,
					ConfigType: &envoy_config_listener.Filter_TypedConfig{
						TypedConfig: toAny(&envoy_extensions_filters_network_tcp_v3.TcpProxy{
							StatPrefix:       "tcp",
							ClusterSpecifier: &envoy_extensions_filters_network_tcp_v3.TcpProxy_Cluster{Cluster: backend},
						}),
					},
				},
			},
		})
	}

	listener := &envoy_config_listener.Listener{
		Name:         name,
		FilterChains: filterChains,
		ListenerFilters: []*envoy_config_listener.ListenerFilter{
			{
				Name: tlsInspectorType,
				ConfigType: &envoy_config_listener.ListenerFilter_TypedConfig{
					TypedConfig: toAny(&envoy_extensions_listener_tls_inspector_v3.TlsInspector{}),
				},
			},
		},
	}

	for _, fn := range mutatorFunc {
		listener = fn(listener)
	}

	listenerBytes, err := proto.Marshal(listener)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}
	return dolphinv1.XDSResource{
		Any: &anypb.Any{
			TypeUrl: envoy.ListenerTypeURL,
			Value:   listenerBytes,
		},
	}, nil
}

// newTransportSocket builds the downstream TLS transport socket.
// alpn is the list of ALPN protocols to advertise: pass grpcALPN for listeners
// that serve gRPC, and nil for plain HTTPS (no ALPN is advertised).
func newTransportSocket(dolphinSecretNamespace string, tls []model.TLSSecret, alpn []string) (*envoy_config_core_v3.TransportSocket, error) {
	names := make([]string, 0, len(tls))
	for _, t := range tls {
		names = append(names, fmt.Sprintf("%s/%s", dolphinSecretNamespace, t.Name))
	}
	// sorted and unique, so the generated CEC is stable across reconciles
	names = slices.SortedUnique(names)

	tlsSdsConfig := make([]*envoy_extensions_transport_sockets_tls_v3.SdsSecretConfig, 0, len(names))
	for _, n := range names {
		tlsSdsConfig = append(tlsSdsConfig, &envoy_extensions_transport_sockets_tls_v3.SdsSecretConfig{
			Name: n,
		})
	}

	downStreamContext := envoy_extensions_transport_sockets_tls_v3.DownstreamTlsContext{
		CommonTlsContext: &envoy_extensions_transport_sockets_tls_v3.CommonTlsContext{
			AlpnProtocols:                  alpn,
			TlsCertificateSdsSecretConfigs: tlsSdsConfig,
		},
	}

	downstreamBytes, err := proto.Marshal(&downStreamContext)
	if err != nil {
		return nil, err
	}

	return &envoy_config_core_v3.TransportSocket{
		Name: tlsTransportSocketType,
		ConfigType: &envoy_config_core_v3.TransportSocket_TypedConfig{
			TypedConfig: &anypb.Any{
				TypeUrl: envoy.DownstreamTlsContextURL,
				Value:   downstreamBytes,
			},
		},
	}, nil
}

func toFilterChainMatch(hostNames []string) *envoy_config_listener.FilterChainMatch {
	res := &envoy_config_listener.FilterChainMatch{
		TransportProtocol: tlsTransportProtocol,
	}
	// ServerNames must be sorted and unique, however, envoy don't support "*" as a server name
	serverNames := slices.SortedUnique(hostNames)
	if len(serverNames) > 1 || (len(serverNames) == 1 && serverNames[0] != "*") {
		res.ServerNames = serverNames
	}
	return res
}

// newListenerWithDefaults same as newListener but with default mutators applied.
// alpn is forwarded to the HTTPS filter chains (grpcALPN for gRPC, nil otherwise).
func newListenerWithDefaults(name string, dolphinSecretNamespace string, includeHTTPFilterchain bool,
	tlsSecretsToHostnames map[model.TLSSecret][]string,
	ptBackendsToHostnames map[string]tlsPassthroughBackend,
	enableIpv4 bool, enableIpv6 bool,
	alpn []string, enableCORS bool,
	mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	fns := append(mutatorFunc,
		WithSocketOption(
			defaultTCPKeepAlive,
			defaultTCPKeepAliveIdleTimeInSeconds,
			defaultTCPKeepAliveProbeIntervalInSeconds,
			defaultTCPKeepAliveMaxFailures),
	)

	return newListener(name, dolphinSecretNamespace, includeHTTPFilterchain, tlsSecretsToHostnames, ptBackendsToHostnames, enableIpv4, enableIpv6, alpn, enableCORS, fns...)
}

func newListener(name string, dolphinSecretNamespace string, includeHTTPFilterchain bool,
	tlsSecretsToHostnames map[model.TLSSecret][]string,
	tlsPassthroughBackendsMap map[string]tlsPassthroughBackend,
	enableIpv4 bool, enableIpv6 bool,
	alpn []string, enableCORS bool,
	mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	filterChains := []*envoy_config_listener.FilterChain{}

	if includeHTTPFilterchain {
		httpFilterChain, err := httpFilterChain(name, enableIpv4, enableIpv6, enableCORS)
		if err != nil {
			return dolphinv1.XDSResource{}, err
		}
		filterChains = append(filterChains, httpFilterChain)
	}

	httpsFilterChains, err := httpsFilterChains(name, dolphinSecretNamespace, tlsSecretsToHostnames, enableIpv4, enableIpv6, alpn, enableCORS)
	if err != nil {
		return dolphinv1.XDSResource{}, fmt.Errorf("failed to create https filterchains: %w", err)
	}
	filterChains = append(filterChains, httpsFilterChains...)

	tlsPassthroughFilterChains, err := tlsPassthroughFilterChains(tlsPassthroughBackendsMap)
	if err != nil {
		return dolphinv1.XDSResource{}, fmt.Errorf("failed to create tls passthrough filterchains: %w", err)
	}
	filterChains = append(filterChains, tlsPassthroughFilterChains...)

	listener := &envoy_config_listener.Listener{
		Name:         name,
		FilterChains: filterChains,
		ListenerFilters: []*envoy_config_listener.ListenerFilter{
			{
				Name: tlsInspectorType,
				ConfigType: &envoy_config_listener.ListenerFilter_TypedConfig{
					TypedConfig: toAny(&envoy_extensions_listener_tls_inspector_v3.TlsInspector{}),
				},
			},
		},
	}

	for _, fn := range mutatorFunc {
		listener = fn(listener)
	}

	listenerBytes, err := proto.Marshal(listener)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}
	return dolphinv1.XDSResource{
		Any: &anypb.Any{
			TypeUrl: envoy.ListenerTypeURL,
			Value:   listenerBytes,
		},
	}, nil
}

func httpFilterChain(name string, enableIpv4 bool, enableIpv6, enableCORS bool) (*envoy_config_listener.FilterChain, error) {
	insecureHttpConnectionManagerName := fmt.Sprintf("%s-insecure", name)
	mutators := []HttpConnectionManagerMutator{WithXffNumTrustedHops(), WithInternalAddressConfig(enableIpv4, enableIpv6)}
	if enableCORS {
		mutators = append(mutators, WithCORSFilter())
	}
	insecureHttpConnectionManager, err := NewHTTPConnectionManager(insecureHttpConnectionManagerName, insecureHttpConnectionManagerName, mutators...)
	if err != nil {
		return nil, err
	}

	return &envoy_config_listener.FilterChain{
		FilterChainMatch: &envoy_config_listener.FilterChainMatch{TransportProtocol: rawBufferTransportProtocol},
		Filters: []*envoy_config_listener.Filter{
			{
				Name: httpConnectionManagerType,
				ConfigType: &envoy_config_listener.Filter_TypedConfig{
					TypedConfig: insecureHttpConnectionManager.Any,
				},
			},
		},
	}, nil
}

func httpsFilterChains(name string, dolphinSecretNamespace string, tlsSecretsToHostnames map[model.TLSSecret][]string,
	enableIpv4 bool, enableIpv6 bool, alpn []string, enableCORS bool) ([]*envoy_config_listener.FilterChain, error) {
	if len(tlsSecretsToHostnames) == 0 {
		return nil, nil
	}

	var filterChains []*envoy_config_listener.FilterChain

	orderedSecrets := maps.Keys(tlsSecretsToHostnames)
	goslices.SortStableFunc(orderedSecrets, func(a, b model.TLSSecret) int { return cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name) })

	for _, secret := range orderedSecrets {
		hostNames := tlsSecretsToHostnames[secret]

		secureHttpConnectionManagerName := fmt.Sprintf("%s-secure", name)
		mutators := []HttpConnectionManagerMutator{WithInternalAddressConfig(enableIpv4, enableIpv6)}
		if enableCORS {
			mutators = append(mutators, WithCORSFilter())
		}
		secureHttpConnectionManager, err := NewHTTPConnectionManager(secureHttpConnectionManagerName, secureHttpConnectionManagerName, mutators...)
		if err != nil {
			return nil, err
		}

		transportSocket, err := newTransportSocket(dolphinSecretNamespace, []model.TLSSecret{secret}, alpn)
		if err != nil {
			return nil, err
		}

		filterChains = append(filterChains, &envoy_config_listener.FilterChain{
			FilterChainMatch: toFilterChainMatch(hostNames),
			Filters: []*envoy_config_listener.Filter{
				{
					Name: httpConnectionManagerType,
					ConfigType: &envoy_config_listener.Filter_TypedConfig{
						TypedConfig: secureHttpConnectionManager.Any,
					},
				},
			},
			TransportSocket: transportSocket,
		})
	}

	return filterChains, nil
}

func tlsPassthroughFilterChains(ptBackendsToHostnames map[string]tlsPassthroughBackend) ([]*envoy_config_listener.FilterChain, error) {
	if len(ptBackendsToHostnames) == 0 {
		return nil, nil
	}

	var filterChains []*envoy_config_listener.FilterChain

	orderedBackends := maps.Keys(ptBackendsToHostnames)
	goslices.Sort(orderedBackends)

	for _, backend := range orderedBackends {
		hostNames := ptBackendsToHostnames[backend].Hostnames
		statPrefix := ptBackendsToHostnames[backend].StatPrefix
		if statPrefix == "" {
			statPrefix = backend
		}
		filterChains = append(filterChains, &envoy_config_listener.FilterChain{
			FilterChainMatch: toFilterChainMatch(hostNames),
			Filters: []*envoy_config_listener.Filter{
				{
					Name: tcpProxyType,
					ConfigType: &envoy_config_listener.Filter_TypedConfig{
						TypedConfig: toAny(&envoy_extensions_filters_network_tcp_v3.TcpProxy{
							StatPrefix:       statPrefix,
							ClusterSpecifier: &envoy_extensions_filters_network_tcp_v3.TcpProxy_Cluster{Cluster: backend},
						}),
					},
				},
			},
		})
	}

	return filterChains, nil
}

// NewTCPListenerWithDefaults creates a TCP proxy listener with the standard socket options.
func NewTCPListenerWithDefaults(name string, port uint32, cluster string, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	fns := append(mutatorFunc,
		WithSocketOption(
			defaultTCPKeepAlive,
			defaultTCPKeepAliveIdleTimeInSeconds,
			defaultTCPKeepAliveProbeIntervalInSeconds,
			defaultTCPKeepAliveMaxFailures),
	)
	return NewTCPListener(name, port, cluster, fns...)
}

// NewTCPListener creates a raw TCP proxy listener.
func NewTCPListener(name string, port uint32, cluster string, mutatorFunc ...ListenerMutator) (dolphinv1.XDSResource, error) {
	listener := &envoy_config_listener.Listener{
		Name: name,
		Address: &envoy_config_core_v3.Address{
			Address: &envoy_config_core_v3.Address_SocketAddress{
				SocketAddress: &envoy_config_core_v3.SocketAddress{
					Address:       "0.0.0.0",
					PortSpecifier: &envoy_config_core_v3.SocketAddress_PortValue{PortValue: uint32(port)},
				},
			},
		},
		FilterChains: []*envoy_config_listener.FilterChain{{
			Filters: []*envoy_config_listener.Filter{{
				Name: tcpProxyType,
				ConfigType: &envoy_config_listener.Filter_TypedConfig{
					TypedConfig: toAny(&envoy_extensions_filters_network_tcp_v3.TcpProxy{
						StatPrefix:       "tcp",
						ClusterSpecifier: &envoy_extensions_filters_network_tcp_v3.TcpProxy_Cluster{Cluster: cluster},
					}),
				},
			}},
		}},
	}

	for _, fn := range mutatorFunc {
		listener = fn(listener)
	}

	listenerBytes, err := proto.Marshal(listener)
	if err != nil {
		return dolphinv1.XDSResource{}, err
	}
	return dolphinv1.XDSResource{
		Any: &anypb.Any{TypeUrl: envoy.ListenerTypeURL, Value: listenerBytes},
	}, nil
}

type tlsPassthroughBackend struct {
	Hostnames  []string
	StatPrefix string
}
