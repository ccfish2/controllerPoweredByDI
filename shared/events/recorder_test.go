package events

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestRouteAcceptedRecordsTransitionsOnly(t *testing.T) {
	fake := record.NewFakeRecorder(4)
	recorder := New(fake)
	route := &gatewayv1.HTTPRoute{}
	parent := gatewayv1.RouteParentStatus{
		ParentRef: gatewayv1.ParentReference{Name: gatewayv1.ObjectName("example-gateway")},
		Conditions: []metav1.Condition{{
			Type:    string(gatewayv1.RouteConditionAccepted),
			Status:  metav1.ConditionFalse,
			Message: "not allowed",
		}},
	}
	accepted := gatewayv1.RouteParentStatus{
		ParentRef: parent.ParentRef,
		Conditions: []metav1.Condition{{
			Type:    string(gatewayv1.RouteConditionAccepted),
			Status:  metav1.ConditionTrue,
			Message: "route accepted",
		}},
	}

	recorder.RouteAccepted(route, []gatewayv1.RouteParentStatus{parent}, []gatewayv1.RouteParentStatus{accepted})
	if got := <-fake.Events; !strings.Contains(got, "Normal Accepted") {
		t.Fatalf("expected Normal Accepted event, got %q", got)
	}

	// Reconciliation with the same condition must not produce another event.
	recorder.RouteAccepted(route, []gatewayv1.RouteParentStatus{accepted}, []gatewayv1.RouteParentStatus{accepted})
	select {
	case got := <-fake.Events:
		t.Fatalf("unexpected duplicate event: %q", got)
	default:
	}

	denied := gatewayv1.RouteParentStatus{
		ParentRef: accepted.ParentRef,
		Conditions: []metav1.Condition{{
			Type:    string(gatewayv1.RouteConditionAccepted),
			Status:  metav1.ConditionFalse,
			Message: "route denied",
		}},
	}
	recorder.RouteAccepted(route, []gatewayv1.RouteParentStatus{accepted}, []gatewayv1.RouteParentStatus{denied})
	if got := <-fake.Events; !strings.Contains(got, "Warning Denied") {
		t.Fatalf("expected Warning Denied event, got %q", got)
	}
}

func TestGatewayConditionsRecordAcceptedAndProgrammed(t *testing.T) {
	fake := record.NewFakeRecorder(4)
	recorder := New(fake)
	obj := &gatewayv1.Gateway{}
	newConditions := []metav1.Condition{
		{Type: "Accepted", Status: metav1.ConditionTrue, Message: "gateway accepted"},
		{Type: "Programmed", Status: metav1.ConditionTrue, Message: "gateway programmed"},
	}
	recorder.GatewayConditions(obj, nil, newConditions)

	first := <-fake.Events
	second := <-fake.Events
	if !strings.Contains(first, "Normal Accepted") && !strings.Contains(second, "Normal Accepted") {
		t.Fatalf("expected Accepted event, got %q and %q", first, second)
	}
	if !strings.Contains(first, "Normal Programmed") && !strings.Contains(second, "Normal Programmed") {
		t.Fatalf("expected Programmed event, got %q and %q", first, second)
	}
}
