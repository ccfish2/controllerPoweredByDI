package ingress

import "github.com/ccfish2/controllerPoweredByDI/operator/pkg/model/translation"

// NewSharedIngressTranslator returns a new translator for shared ingress mode.
func NewSharedIngressTranslator(name, namespace, secretsNamespace string, enforceHTTPs bool, useProxyProtocol bool, idleTimeoutSeconds int) translation.Translator {
	return translation.NewTranslator(name, namespace, secretsNamespace, enforceHTTPs, useProxyProtocol, false, idleTimeoutSeconds, true, false, translation.WithoutClusterConnectTimeout())
}
