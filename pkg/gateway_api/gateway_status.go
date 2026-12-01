package gateway_api

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func gatewayHasAcceptedListener(gw *gatewayv1.Gateway) bool {
	for _, listener := range gw.Status.Listeners {
		for _, condition := range listener.Conditions {
			if condition.Type == string(gatewayv1.ListenerConditionAccepted) &&
				condition.Status == metav1.ConditionTrue {
				return true
			}
		}
	}
	return false
}

// setGatewayListenersNotValid reports the Gateway-level result when no
// listener is accepted. This is distinct from an infrastructure/programming
// failure: the Gateway configuration itself has no valid listeners.
func setGatewayListenersNotValid(gw *gatewayv1.Gateway) {
	now := metav1.NewTime(time.Now())
	gw.Status.Conditions = merge(gw.Status.Conditions,
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             "ListenersNotValid",
			Message:            "No Accepted Listeners",
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             "ListenersNotValid",
			Message:            "No Accepted Listeners",
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
	)
}

// Message reported when a Gateway carries spec.infrastructure.parametersRef,
// which this controller does not support.
const gatewayInfrastructureParametersRefUnsupportedMsg = "Invalid Gateway parameters: spec.infrastructure.parametersRef is not supported"

func setGatewayUnsupportedAddress(gw *gatewayv1.Gateway) {
	now := metav1.NewTime(time.Now())
	gw.Status.Conditions = merge(gw.Status.Conditions,
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonUnsupportedAddress),
			Message:            "Unsupported Gateway address, address type is not supported",
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonListenersNotReady),
			Message:            "Address is not ready",
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
	)
	gw.Status.Listeners = nil
	gw.Status.Addresses = nil
}

// setGatewayInvalidParameters rejects a Gateway whose parameters cannot be
// honoured: Accepted=False/InvalidParameters, and Programmed=Unknown/Pending
// because nothing is programmed until the Gateway is accepted.
func setGatewayInvalidParameters(gw *gatewayv1.Gateway, msg string) {
	now := metav1.NewTime(time.Now())
	gw.Status.Conditions = merge(gw.Status.Conditions,
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonInvalidParameters),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
		metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionUnknown,
			Reason:             string(gatewayv1.GatewayReasonPending),
			Message:            "Waiting for Accepted condition to be True",
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: now,
		},
	)
}

func setGatewayAccepted(gw *gatewayv1.Gateway, accepted bool, msg string) *gatewayv1.Gateway {
	gw.Status.Conditions = merge(gw.Status.Conditions, gatewayStatusAcceptedCondition(gw, accepted, msg))
	return gw
}

func gatewayStatusAcceptedCondition(gw *gatewayv1.Gateway, accepted bool, msg string) metav1.Condition {
	switch accepted {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayConditionAccepted),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonNoResources),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func gatewayListenerAcceptedCondition(gw *gatewayv1.Gateway, ready bool, msg string) metav1.Condition {
	switch ready {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.ListenerConditionAccepted),
			ObservedGeneration: gw.Generation,
			LastTransitionTime: metav1.NewTime(metav1.Now().Time),
			Message:            msg,
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonPending),
			ObservedGeneration: gw.Generation,
			LastTransitionTime: metav1.NewTime(metav1.Now().Time),
			Message:            msg,
		}
	}

}

func gwStsAcpCondition(gw *gatewayv1.Gateway, accepted bool, msg string) metav1.Condition {
	switch accepted {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayClassReasonAccepted),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonNoResources),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func listenerAcceptedCondition(generation int64, ready bool, reason gatewayv1.ListenerConditionReason, msg string) metav1.Condition {
	switch ready {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionTrue,
			ObservedGeneration: generation,
			LastTransitionTime: metav1.NewTime(time.Now()),
			Reason:             string(reason),
			Message:            msg,
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionFalse,
			Reason:             string(reason),
			Message:            msg,
			ObservedGeneration: generation,
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func listenerProgrammedCondition(generation int64, ready bool, reason gatewayv1.ListenerConditionReason, msg string) metav1.Condition {
	switch ready {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             metav1.ConditionTrue,
			ObservedGeneration: generation,
			LastTransitionTime: metav1.NewTime(time.Now()),
			Reason:             string(reason),
			Message:            msg,
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             metav1.ConditionFalse,
			ObservedGeneration: generation,
			Reason:             string(reason),
			Message:            msg,
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func setListenerSetAccepted(ls *gatewayv1.ListenerSet, accepted bool, msg string, reason gatewayv1.ListenerSetConditionReason) {
	status := metav1.ConditionTrue
	if !accepted {
		status = metav1.ConditionFalse
	}
	ls.Status.Conditions = merge(ls.Status.Conditions, metav1.Condition{
		Type:               string(gatewayv1.ListenerSetConditionAccepted),
		Status:             status,
		Reason:             string(reason),
		Message:            msg,
		ObservedGeneration: ls.GetGeneration(),
		LastTransitionTime: metav1.NewTime(time.Now()),
	})
}

func gwStsReadyCondition(gw *gatewayv1.Gateway, scheduled bool, msg string) metav1.Condition {
	switch scheduled {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionReady),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayReasonReady),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionReady),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonNoResources),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}

	}
}

// setGatewayListenersAddressNotReady keeps every listener's Programmed
// condition pending until the Gateway has a usable Service address. Listener
// validity is reported independently through Accepted and ResolvedRefs.
func setGatewayListenersAddressNotReady(gw *gatewayv1.Gateway) {
	for i := range gw.Status.Listeners {
		listener := &gw.Status.Listeners[i]
		listener.Conditions = merge(listener.Conditions, listenerProgrammedCondition(
			gw.GetGeneration(), false, gatewayv1.ListenerReasonPending, "Address not ready yet",
		))
	}
}

// setGatewayListenersUnresolvedAddressNotReady marks listeners that cannot
// yet be programmed because they are rejected or have unresolved references.
// Valid accepted listeners retain their Programmed condition.
func setGatewayListenersUnresolvedAddressNotReady(gw *gatewayv1.Gateway) {
	for i := range gw.Status.Listeners {
		listener := &gw.Status.Listeners[i]
		accepted, resolved := false, false
		for _, condition := range listener.Conditions {
			switch condition.Type {
			case string(gatewayv1.ListenerConditionAccepted):
				accepted = condition.Status == metav1.ConditionTrue
			case string(gatewayv1.ListenerConditionResolvedRefs):
				resolved = condition.Status == metav1.ConditionTrue
			}
		}
		if accepted && resolved {
			continue
		}
		listener.Conditions = merge(listener.Conditions, listenerProgrammedCondition(
			gw.GetGeneration(), false, gatewayv1.ListenerReasonPending, "Address not ready yet",
		))
	}
}

// setGatewayListenersProgrammed updates accepted listeners whose references
// resolved successfully. Listener programming does not depend on whether the
// Gateway has received an external address. Invalid, conflicted, or unresolved
// listeners retain their existing Programmed condition.
func setGatewayListenersProgrammed(gw *gatewayv1.Gateway, programmed bool, message string) {
	reason := gatewayv1.ListenerReasonPending
	if programmed {
		reason = gatewayv1.ListenerConditionReason(gatewayv1.ListenerConditionProgrammed)
	}

	for i := range gw.Status.Listeners {
		ls := &gw.Status.Listeners[i]
		accepted := false
		for _, condition := range ls.Conditions {
			if condition.Type == string(gatewayv1.ListenerConditionAccepted) &&
				condition.Status == metav1.ConditionTrue {
				accepted = true
				break
			}
		}
		resolvedRefs := false
		for _, condition := range ls.Conditions {
			if condition.Type == string(gatewayv1.ListenerConditionResolvedRefs) &&
				condition.Status == metav1.ConditionTrue {
				resolvedRefs = true
				break
			}
		}
		if !accepted || !resolvedRefs {
			continue
		}

		ls.Conditions = merge(ls.Conditions, listenerProgrammedCondition(
			gw.GetGeneration(), programmed, reason, message,
		))
	}
}

func setGatewayProgrammed(gw *gatewayv1.Gateway, ready bool, msg string) *gatewayv1.Gateway {
	gw.Status.Conditions = merge(gw.Status.Conditions, gwStsProgrmCondition(gw, ready, msg))
	return gw
}

// setGatewayAddressNotAssigned reports a Gateway whose listeners are accepted
// but that has no usable address yet (e.g. the LoadBalancer Service has no
// ingress): Programmed=False/AddressNotAssigned, as the Gateway API defines it.
func setGatewayAddressNotAssigned(gw *gatewayv1.Gateway) *gatewayv1.Gateway {
	gw.Status.Conditions = merge(gw.Status.Conditions, metav1.Condition{
		Type:               string(gatewayv1.GatewayConditionProgrammed),
		Status:             metav1.ConditionFalse,
		Reason:             string(gatewayv1.GatewayReasonAddressNotAssigned),
		Message:            "Gateway waiting for address",
		ObservedGeneration: gw.GetGeneration(),
		LastTransitionTime: metav1.NewTime(time.Now()),
	})
	return gw
}

func gwStsProgrmCondition(gw *gatewayv1.Gateway, ready bool, msg string) metav1.Condition {
	switch ready {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayReasonProgrammed),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.GatewayReasonListenersNotReady),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func gatewayListenerInvalidRouteKinds(gw *gatewayv1.Gateway, msg string) metav1.Condition {
	return metav1.Condition{
		Type:               string(gatewayv1.ListenerConditionResolvedRefs),
		Status:             metav1.ConditionFalse,
		Reason:             string(gatewayv1.ListenerReasonInvalidRouteKinds),
		Message:            msg,
		ObservedGeneration: gw.GetGeneration(),
		LastTransitionTime: metav1.NewTime(time.Now()),
	}
}

func gatewayListenerProgrammedCondition(gw *gatewayv1.Gateway, ready bool, msg string) metav1.Condition {
	switch ready {
	case true:
		return metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.ListenerConditionProgrammed),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	default:
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonPending),
			Message:            msg,
			ObservedGeneration: gw.GetGeneration(),
			LastTransitionTime: metav1.NewTime(time.Now()),
		}
	}
}

func setListenerSetProgrammed(ls *gatewayv1.ListenerSet, programmed bool, msg string, reason gatewayv1.ListenerSetConditionReason) {
	status := metav1.ConditionTrue
	if !programmed {
		status = metav1.ConditionFalse
	}
	ls.Status.Conditions = merge(ls.Status.Conditions, metav1.Condition{
		Type:               string(gatewayv1.ListenerSetConditionProgrammed),
		Status:             status,
		Reason:             string(reason),
		Message:            msg,
		ObservedGeneration: ls.GetGeneration(),
		LastTransitionTime: metav1.NewTime(time.Now()),
	})
}
