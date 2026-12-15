package routechecker

import (
	"context"
	"fmt"
	"reflect"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/ccfish2/controllerPoweredByDI/operator/pkg/gateway_api/helpers"
	"github.com/sirupsen/logrus"
)

// TCPRouteInput is used to implement the Input interface for TCPRoute.
type TCPRouteInput struct {
	Ctx            context.Context
	Logger         *logrus.Entry
	Client         client.Client
	Grants         *gatewayv1.ReferenceGrantList
	TCPRoute       *gatewayv1.TCPRoute
	ControllerName string

	gateways map[gatewayv1.ParentReference]ListenerOwner
}

func (t *TCPRouteInput) SetParentCondition(ref gatewayv1.ParentReference, condition metav1.Condition) {
	condition.LastTransitionTime = metav1.NewTime(time.Now())
	condition.ObservedGeneration = t.TCPRoute.GetGeneration()

	t.mergeStatusConditions(ref, []metav1.Condition{
		condition,
	})
}

func (t *TCPRouteInput) mergeStatusConditions(parentRef gatewayv1.ParentReference, updates []metav1.Condition) {
	index := -1
	for i, parent := range t.TCPRoute.Status.RouteStatus.Parents {
		if reflect.DeepEqual(parent.ParentRef, parentRef) {
			index = i
			break
		}
	}
	if index != -1 {
		t.TCPRoute.Status.RouteStatus.Parents[index].Conditions = helpers.MergeConditions(t.TCPRoute.Status.RouteStatus.Parents[index].Conditions, updates...)
		return
	}
	t.TCPRoute.Status.RouteStatus.Parents = append(t.TCPRoute.Status.RouteStatus.Parents, gatewayv1.RouteParentStatus{
		ParentRef:      parentRef,
		ControllerName: gatewayv1.GatewayController(t.ControllerName),
		Conditions:     updates,
	})
}

func (t *TCPRouteInput) GetGrants() []gatewayv1.ReferenceGrant {
	return t.Grants.Items
}

func (t *TCPRouteInput) GetNamespace() string {
	return t.TCPRoute.GetNamespace()
}

func (t *TCPRouteInput) GetGVK() schema.GroupVersionKind {
	return helpers.GatewayV1GVK("TCPRoute")
}

func (t *TCPRouteInput) GetRules() []GenericRule {
	var rules []GenericRule
	for _, rule := range t.TCPRoute.Spec.Rules {
		rules = append(rules, &TCPRouteRule{rule})
	}
	return rules
}

func (t *TCPRouteInput) GetClient() client.Client {
	return t.Client
}

func (t *TCPRouteInput) GetContext() context.Context {
	return t.Ctx
}

// TCPRouteRule is used to implement the GenericRule interface for TCPRoute.
type TCPRouteRule struct {
	Rule gatewayv1.TCPRouteRule
}

func (t *TCPRouteRule) GetBackendRefs() []gatewayv1.BackendRef {
	return t.Rule.BackendRefs
}

func (t *TCPRouteInput) GetHostnames() []gatewayv1.Hostname {
	return nil
}

func (t *TCPRouteInput) GetParentGammaService(parent gatewayv1.ParentReference) (*corev1.Service, error) {
	return nil, fmt.Errorf("GAMMA support is not implemented in this reconciler")
}

func (t *TCPRouteInput) GetListenerOwner(parent gatewayv1.ParentReference) (ListenerOwner, error) {
	if t.gateways == nil {
		t.gateways = make(map[gatewayv1.ParentReference]ListenerOwner)
	}
	if owner, exists := t.gateways[parent]; exists {
		return owner, nil
	}
	owner, err := ResolveListenerOwner(t.Ctx, t.Client, parent, t.GetNamespace())
	if err != nil {
		return nil, err
	}
	t.gateways[parent] = owner
	return owner, nil
}

func (t *TCPRouteInput) SetAllParentCondition(condition metav1.Condition) {
	condition.LastTransitionTime = metav1.NewTime(time.Now())
	condition.ObservedGeneration = t.TCPRoute.GetGeneration()
	for _, parent := range t.TCPRoute.Spec.ParentRefs {
		t.mergeStatusConditions(parent, []metav1.Condition{condition})
	}
}

func (t *TCPRouteInput) Log() *logrus.Entry {
	return t.Logger
}

func (t *TCPRouteInput) GetValidProtocols() []gatewayv1.ProtocolType {
	return []gatewayv1.ProtocolType{gatewayv1.TCPProtocolType}
}

func (t *TCPRouteInput) GetGateway(parent gatewayv1.ParentReference) (*gatewayv1.Gateway, error) {
	owner, err := t.GetListenerOwner(parent)
	if err != nil {
		return nil, err
	}
	gatewayOwner, ok := owner.(*GatewayListenerOwner)
	if !ok {
		return nil, fmt.Errorf("parent %q is not a Gateway", parent.Name)
	}
	return gatewayOwner.Gateway, nil
}
