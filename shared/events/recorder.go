package events

import (
	"fmt"
	"reflect"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// Recorder wraps the controller-runtime EventRecorder shared by controllers.
// A nil recorder is intentionally tolerated so unit tests that construct
// reconcilers without a manager remain usable.
type Recorder struct{ recorder record.EventRecorder }

func New(recorder record.EventRecorder) *Recorder { return &Recorder{recorder: recorder} }

func (r *Recorder) Normal(obj runtime.Object, reason, message string) {
	if r != nil && r.recorder != nil && obj != nil {
		r.recorder.Event(obj, corev1.EventTypeNormal, reason, message)
	}
}

func (r *Recorder) Warning(obj runtime.Object, reason, message string) {
	if r != nil && r.recorder != nil && obj != nil {
		r.recorder.Event(obj, corev1.EventTypeWarning, reason, message)
	}
}

func condition(conditions []metav1.Condition, conditionType string) *metav1.Condition {
	for i := range conditions {
		if conditions[i].Type == conditionType {
			return &conditions[i]
		}
	}
	return nil
}

// GatewayConditions emits events only when Accepted or Programmed changes
// state. It must be called only after the status update has succeeded.
func (r *Recorder) GatewayConditions(obj runtime.Object, oldConditions, newConditions []metav1.Condition) {
	r.conditionTransition(obj, oldConditions, newConditions, "Accepted", "Accepted", "", false)
	r.conditionTransition(obj, oldConditions, newConditions, "Programmed", "Programmed", "", false)
}

func (r *Recorder) conditionTransition(obj runtime.Object, oldConditions, newConditions []metav1.Condition, conditionType, trueReason, falseReason string, emitFalse bool) {
	oldCondition := condition(oldConditions, conditionType)
	newCondition := condition(newConditions, conditionType)
	if newCondition == nil {
		return
	}
	if oldCondition != nil && oldCondition.Status == newCondition.Status {
		return
	}

	switch newCondition.Status {
	case metav1.ConditionTrue:
		r.Normal(obj, trueReason, newCondition.Message)
	case metav1.ConditionFalse:
		if emitFalse {
			message := newCondition.Message
			if message == "" {
				message = fmt.Sprintf("%s condition is False", conditionType)
			}
			r.Warning(obj, falseReason, message)
		}
	}
}

// RouteAccepted emits Accepted/Denied when a Route's Accepted condition
// changes for any parent. Parent references are matched so reordering parent
// status entries does not create duplicate or incorrect events.
func (r *Recorder) RouteAccepted(obj runtime.Object, oldParents, newParents []gatewayv1.RouteParentStatus) {
	for i := range newParents {
		newCondition := condition(newParents[i].Conditions, string(gatewayv1.RouteConditionAccepted))
		if newCondition == nil {
			continue
		}
		var oldCondition *metav1.Condition
		for j := range oldParents {
			if reflect.DeepEqual(oldParents[j].ParentRef, newParents[i].ParentRef) {
				oldCondition = condition(oldParents[j].Conditions, string(gatewayv1.RouteConditionAccepted))
				break
			}
		}
		if oldCondition != nil && oldCondition.Status == newCondition.Status {
			continue
		}

		parent := string(newParents[i].ParentRef.Name)
		message := newCondition.Message
		if message == "" {
			message = "Route Accepted condition changed"
		}
		if parent != "" {
			message = fmt.Sprintf("parent %s: %s", parent, message)
		}
		switch newCondition.Status {
		case metav1.ConditionTrue:
			r.Normal(obj, "Accepted", message)
		case metav1.ConditionFalse:
			r.Warning(obj, "Denied", message)
		}
	}
}
