package webhook

import (
	"context"

	dolphinv1 "github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1"
	"github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1/validator"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// +kubebuilder:webhook:path=/validate-dolphin-io-v1-dolphinenvoyconfig,mutating=false,failurePolicy=fail,sideEffects=None,groups=dolphin.io,resources=dolphinenvoyconfigs,verbs=create;update,versions=v1,name=vdolphinenvoyconfig.dolphin.io,admissionReviewVersions=v1

type decValidator struct{}

var _ admission.Validator[*dolphinv1.DolphinEnvoyConfig] = decValidator{}

func (decValidator) ValidateCreate(_ context.Context, dec *dolphinv1.DolphinEnvoyConfig) (admission.Warnings, error) {
	return nil, toInvalid(dec)
}

func (decValidator) ValidateUpdate(_ context.Context, old, dec *dolphinv1.DolphinEnvoyConfig) (admission.Warnings, error) {
	// don't block metadata-only updates (finalizers, ownerRefs) on legacy objects
	if old.DeepEqual(dec) {
		return nil, nil
	}
	return nil, toInvalid(dec)
}

func (decValidator) ValidateDelete(context.Context, *dolphinv1.DolphinEnvoyConfig) (admission.Warnings, error) {
	return nil, nil
}

func toInvalid(dec *dolphinv1.DolphinEnvoyConfig) error {
	errs := validator.ValidateDECSpec(&dec.Spec)
	if len(errs) == 0 {
		return nil
	}
	return apierrors.NewInvalid(
		schema.GroupKind{Group: dolphinv1.SchemeGroupVersion.Group, Kind: dolphinv1.DECKindDefinition},
		dec.Name, errs)
}
