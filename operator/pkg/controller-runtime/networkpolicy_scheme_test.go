package controllerruntime

import (
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
)

func TestNewSchemeRegistersNetworkPolicy(t *testing.T) {
	scheme, err := NewScheme()
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := scheme.ObjectKinds(&networkingv1.NetworkPolicy{}); err != nil {
		t.Fatalf("NetworkPolicy is not registered in controller scheme: %v", err)
	}
}
