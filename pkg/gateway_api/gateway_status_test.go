package gateway_api

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/assert"
	meatav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func Test_gatewayStatusScheduledCondition(t *testing.T) {
	type args struct {
		gw        *gatewayv1.Gateway
		scheduled bool
		msg       string
	}
	tests := []struct {
		name string
		args args
		want meatav1.Condition
	}{
		{
			name: "schedule",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: true,
				msg:       "gateway scheduled",
			},
			want: meatav1.Condition{
				Type:               "Accepted",
				Status:             "True",
				ObservedGeneration: 100,
				Reason:             "Accepted",
				Message:            "gateway scheduled",
			},
		},
		{
			name: "non-schedule",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: false,
				msg:       "gateway not scheduled",
			},
			want: meatav1.Condition{
				Type:               "Accepted",
				Status:             "False",
				ObservedGeneration: 100,
				Reason:             "NoResources",
				Message:            "gateway not scheduled",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gwStsAcpCondition(tt.args.gw, tt.args.scheduled, tt.args.msg)
			assert.True(t, cmp.Equal(tt.want, got, cmpopts.IgnoreFields(meatav1.Condition{}, "LastTransitionTime")))
		})
	}
}

func Test_gatewayStatusReadyCondition(t *testing.T) {
	type args struct {
		gw        *gatewayv1.Gateway
		scheduled bool
		msg       string
	}
	tests := []struct {
		name string
		args args
		want meatav1.Condition
	}{
		{
			name: "Ready",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: true,
				msg:       "Listener Ready",
			},
			want: meatav1.Condition{
				Type:               "Ready",
				Status:             "True",
				ObservedGeneration: 100,
				Reason:             "Ready",
				Message:            "Listener Ready",
			},
		},
		{
			name: "Un Ready",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: false,
				msg:       "Listener Unready",
			},
			want: meatav1.Condition{
				Type:               "Ready",
				Status:             "False",
				ObservedGeneration: 100,
				Reason:             "NoResources",
				Message:            "Listener Unready",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gwStsReadyCondition(tt.args.gw, tt.args.scheduled, tt.args.msg)
			assert.True(t, cmp.Equal(tt.want, got, cmpopts.IgnoreFields(meatav1.Condition{}, "LastTransitionTime")))
		})
	}
}

func Test_gatewayListenerProgrammedConditino(t *testing.T) {
	type args struct {
		gw        *gatewayv1.Gateway
		scheduled bool
		msg       string
	}
	tests := []struct {
		name string
		args args
		want meatav1.Condition
	}{
		{
			name: "Ready",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: true,
				msg:       "Programmed",
			},
			want: meatav1.Condition{
				Type:               "Programmed",
				Status:             "True",
				ObservedGeneration: 100,
				Reason:             "Programmed",
				Message:            "Programmed",
			},
		},
		{
			name: "Un Ready",
			args: args{
				gw: &gatewayv1.Gateway{
					ObjectMeta: meatav1.ObjectMeta{
						Generation: 100,
					},
				},
				scheduled: false,
				msg:       "Listener Unready",
			},
			want: meatav1.Condition{
				Type:               "Programmed",
				Status:             "False",
				ObservedGeneration: 100,
				Reason:             "ListenersNotReady",
				Message:            "Listener Unready",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gwStsProgrmCondition(tt.args.gw, tt.args.scheduled, tt.args.msg)
			assert.True(t, cmp.Equal(tt.want, got, cmpopts.IgnoreFields(meatav1.Condition{}, "LastTransitionTime")))
		})
	}
}

func Test_setGatewayAddressNotAssigned(t *testing.T) {
	gw := &gatewayv1.Gateway{ObjectMeta: meatav1.ObjectMeta{Generation: 7}}
	setGatewayAddressNotAssigned(gw)

	want := meatav1.Condition{
		Type:               "Programmed",
		Status:             "False",
		ObservedGeneration: 7,
		Reason:             "AddressNotAssigned",
		Message:            "Gateway waiting for address",
	}
	if assert.Len(t, gw.Status.Conditions, 1) {
		assert.True(t, cmp.Equal(want, gw.Status.Conditions[0], cmpopts.IgnoreFields(meatav1.Condition{}, "LastTransitionTime")))
	}
}

func Test_setGatewayUnsupportedAddress(t *testing.T) {
	gw := &gatewayv1.Gateway{
		ObjectMeta: meatav1.ObjectMeta{Generation: 3},
		Status: gatewayv1.GatewayStatus{
			Addresses: []gatewayv1.GatewayStatusAddress{{Value: "192.0.2.1"}},
			Listeners: []gatewayv1.ListenerStatus{{Name: "http"}},
		},
	}

	setGatewayUnsupportedAddress(gw)

	assert.Len(t, gw.Status.Conditions, 2)
	assert.Equal(t, meatav1.ConditionFalse, gw.Status.Conditions[0].Status)
	assert.Equal(t, string(gatewayv1.GatewayReasonUnsupportedAddress), gw.Status.Conditions[0].Reason)
	assert.EqualValues(t, 3, gw.Status.Conditions[0].ObservedGeneration)
	assert.Empty(t, gw.Status.Listeners)
	assert.Empty(t, gw.Status.Addresses)
}

func Test_hasUnsupportedGatewayAddress(t *testing.T) {
	custom := gatewayv1.AddressType("example.com/static")
	ip := gatewayv1.IPAddressType
	hostname := gatewayv1.HostnameAddressType

	assert.False(t, hasUnsupportedGatewayAddress(nil))
	assert.False(t, hasUnsupportedGatewayAddress([]gatewayv1.GatewaySpecAddress{{Value: "192.0.2.1"}}))
	assert.False(t, hasUnsupportedGatewayAddress([]gatewayv1.GatewaySpecAddress{{Type: &ip, Value: "192.0.2.1"}}))
	assert.False(t, hasUnsupportedGatewayAddress([]gatewayv1.GatewaySpecAddress{{Type: &hostname, Value: "lb.example.test"}}))
	assert.True(t, hasUnsupportedGatewayAddress([]gatewayv1.GatewaySpecAddress{{Type: &custom, Value: "static"}}))
}

func Test_setGatewayListenersProgrammedRequiresAcceptedAndResolvedRefs(t *testing.T) {
	gw := &gatewayv1.Gateway{ObjectMeta: meatav1.ObjectMeta{Generation: 3}}
	gw.Status.Listeners = []gatewayv1.ListenerStatus{
		{
			Name: "valid",
			Conditions: []meatav1.Condition{
				{Type: string(gatewayv1.ListenerConditionAccepted), Status: meatav1.ConditionTrue},
				{Type: string(gatewayv1.ListenerConditionResolvedRefs), Status: meatav1.ConditionTrue},
				{Type: string(gatewayv1.ListenerConditionProgrammed), Status: meatav1.ConditionFalse, Reason: string(gatewayv1.ListenerReasonPending)},
			},
		},
		{
			Name: "unresolved",
			Conditions: []meatav1.Condition{
				{Type: string(gatewayv1.ListenerConditionAccepted), Status: meatav1.ConditionTrue},
				{Type: string(gatewayv1.ListenerConditionResolvedRefs), Status: meatav1.ConditionFalse},
				{Type: string(gatewayv1.ListenerConditionProgrammed), Status: meatav1.ConditionFalse, Reason: string(gatewayv1.ListenerReasonPending)},
			},
		},
	}

	setGatewayListenersProgrammed(gw, true, "Listener Programmed")

	for _, listener := range gw.Status.Listeners {
		var programmed *meatav1.Condition
		for i := range listener.Conditions {
			if listener.Conditions[i].Type == string(gatewayv1.ListenerConditionProgrammed) {
				programmed = &listener.Conditions[i]
				break
			}
		}
		if assert.NotNil(t, programmed, listener.Name) {
			if listener.Name == "valid" {
				assert.Equal(t, meatav1.ConditionTrue, programmed.Status)
				assert.Equal(t, "Listener Programmed", programmed.Message)
			} else {
				assert.Equal(t, meatav1.ConditionFalse, programmed.Status)
				assert.Equal(t, string(gatewayv1.ListenerReasonPending), programmed.Reason)
			}
		}
	}
}
