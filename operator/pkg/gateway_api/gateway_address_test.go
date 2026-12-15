package gateway_api

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_limitGatewayStatusAddresses(t *testing.T) {
	addresses := make([]gatewayv1.GatewayStatusAddress, 17)
	for i := range addresses {
		addresses[i] = gatewayv1.GatewayStatusAddress{
			Type:  GatewayAddressTypePtr(gatewayv1.IPAddressType),
			Value: fmt.Sprintf("172.18.0.%d", i+3),
		}
	}

	addresses = sortAndLimitGatewayStatusAddresses(addresses)

	require.Len(t, addresses, maxGatewayStatusAddresses)
	require.Equal(t, "172.18.0.3", addresses[0].Value)
	require.Equal(t, "172.18.0.18", addresses[len(addresses)-1].Value)
}

func Test_loadBalancerAddresses(t *testing.T) {
	tests := []struct {
		name      string
		ingresses []corev1.LoadBalancerIngress
		want      []gatewayv1.GatewayStatusAddress
		wantErr   string
	}{
		{
			name:    "no ingress yet",
			wantErr: "load balancer status is not ready",
		},
		{
			name:      "empty ingress entry is not an address",
			ingresses: []corev1.LoadBalancerIngress{{}},
			wantErr:   "load balancer status has no usable address",
		},
		{
			name:      "malformed IP is not an address",
			ingresses: []corev1.LoadBalancerIngress{{IP: "300.1.1.1"}},
			wantErr:   "load balancer status has no usable address",
		},
		{
			name:      "valid IPv4",
			ingresses: []corev1.LoadBalancerIngress{{IP: "10.1.2.3"}},
			want: []gatewayv1.GatewayStatusAddress{
				{Type: GatewayAddressTypePtr(gatewayv1.IPAddressType), Value: "10.1.2.3"},
			},
		},
		{
			name:      "hostname only",
			ingresses: []corev1.LoadBalancerIngress{{Hostname: "lb.example.com"}},
			want: []gatewayv1.GatewayStatusAddress{
				{Type: GatewayAddressTypePtr(gatewayv1.HostnameAddressType), Value: "lb.example.com"},
			},
		},
		{
			name: "valid entry next to an unusable one",
			ingresses: []corev1.LoadBalancerIngress{
				{IP: "not-an-ip"},
				{IP: "2001:db8::1"},
			},
			want: []gatewayv1.GatewayStatusAddress{
				{Type: GatewayAddressTypePtr(gatewayv1.IPAddressType), Value: "2001:db8::1"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadBalancerAddresses(tt.ingresses)
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				assert.Empty(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_gatewayServicePortsChanged(t *testing.T) {
	base := &corev1.Service{
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeLoadBalancer,
			Ports: []corev1.ServicePort{{
				Name: "http", Port: 80, Protocol: corev1.ProtocolTCP,
				TargetPort: intstr.FromInt32(8080),
			}},
		},
	}

	tests := []struct {
		name   string
		mutate func(*corev1.Service)
		want   bool
	}{
		{name: "same listener port", want: false},
		{name: "allocated NodePort does not count", mutate: func(s *corev1.Service) { s.Spec.Ports[0].NodePort = 30080 }, want: false},
		{name: "listener port changed", mutate: func(s *corev1.Service) { s.Spec.Ports[0].Port = 8080 }, want: true},
		{name: "listener port removed", mutate: func(s *corev1.Service) { s.Spec.Ports = nil }, want: true},
		{name: "service type changed", mutate: func(s *corev1.Service) { s.Spec.Type = corev1.ServiceTypeNodePort }, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := base.DeepCopy()
			if tt.mutate != nil {
				tt.mutate(desired)
			}
			assert.Equal(t, tt.want, gatewayServicePortsChanged(base, desired))
		})
	}
}
