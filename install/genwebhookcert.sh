#!/usr/bin/env bash
# Dev/kind helper: issue the DolphinEnvoyConfig webhook serving cert with mkcert,
# store it as a TLS Secret, and apply the ValidatingWebhookConfiguration with the
# mkcert CA injected as caBundle (replaces the cert-manager inject-ca-from annotation).
#
# NOT for production: mkcert certs are not rotated (valid ~2y) and the CA is a local dev CA.
# Use cert-manager there.
set -euo pipefail

NAMESPACE="${NAMESPACE:-dolphin}"
SERVICE="${SERVICE:-dolphin-operator-webhook}"
SECRET="${SECRET:-dolphin-webhook-tls}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MANIFEST_DIR="${MANIFEST_DIR:-${SCRIPT_DIR}/manifests/webhook}"
OUT_DIR="${OUT_DIR:-${SCRIPT_DIR}/../.webhook-certs}"   # contains the private key: keep it git-ignored

# --- Get mkcert on PATH ---
# Build in a temp dir so the repo checkout is not polluted, and put the binary
# on PATH (a binary in the current directory is NOT found by `command -v`).
if ! command -v mkcert >/dev/null 2>&1; then
  command -v go >/dev/null 2>&1 || { echo "error: 'go' not found in PATH (needed to build mkcert)" >&2; exit 1; }
  BUILD_DIR="$(mktemp -d)"
  trap 'rm -rf "$BUILD_DIR"' EXIT
  git clone --depth 1 https://github.com/FiloSottile/mkcert.git "${BUILD_DIR}/src"
  mkdir -p "${BUILD_DIR}/bin"
  ( cd "${BUILD_DIR}/src" && go build -o "${BUILD_DIR}/bin/mkcert" . )
  if [[ ! -x "${BUILD_DIR}/bin/mkcert" ]]; then
    echo "error: mkcert build failed, binary not found" >&2
    exit 1
  fi
  export PATH="${BUILD_DIR}/bin:${PATH}"
fi
echo "using mkcert: $(command -v mkcert)"

for bin in mkcert kubectl base64 sed; do
  command -v "$bin" >/dev/null 2>&1 || { echo "error: '$bin' not found in PATH" >&2; exit 1; }
done

for f in service.yaml validatingwebhookconfiguration.yaml; do
  [[ -f "${MANIFEST_DIR}/${f}" ]] || { echo "error: missing ${MANIFEST_DIR}/${f}" >&2; exit 1; }
done

mkdir -p "$OUT_DIR"
chmod 700 "$OUT_DIR"

# The API server calls https://<service>.<namespace>.svc, so these must be SANs.
echo ">> issuing certificate for ${SERVICE}.${NAMESPACE}.svc"
mkcert \
  -cert-file "${OUT_DIR}/tls.crt" \
  -key-file  "${OUT_DIR}/tls.key" \
  "${SERVICE}.${NAMESPACE}.svc" \
  "${SERVICE}.${NAMESPACE}.svc.cluster.local" \
  "${SERVICE}.${NAMESPACE}"
chmod 600 "${OUT_DIR}/tls.key"

# The API server only needs the CA in caBundle; no need to run 'mkcert -install'.
CA_FILE="$(mkcert -CAROOT)/rootCA.pem"
CA_BUNDLE="$(base64 < "$CA_FILE" | tr -d '\n')"

echo ">> applying TLS secret ${NAMESPACE}/${SECRET}"
kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n "$NAMESPACE" create secret tls "$SECRET" \
  --cert="${OUT_DIR}/tls.crt" --key="${OUT_DIR}/tls.key" \
  --dry-run=client -o yaml | kubectl apply -f -

echo ">> applying Service"
sed -e "s|__NAMESPACE__|${NAMESPACE}|g" -e "s|__SERVICE__|${SERVICE}|g" \
  "${MANIFEST_DIR}/service.yaml" | kubectl apply -f -

# Applied last so the API server never calls a webhook that has no cert to serve.
if [[ -z "${CA_BUNDLE:-}" ]]; then
  echo "CA_BUNDLE is empty" >&2; exit 1
fi
if ! echo "${CA_BUNDLE}" | base64 -d | openssl x509 -noout >/dev/null 2>&1; then
  echo "CA_BUNDLE is not a valid base64-encoded PEM certificate" >&2; exit 1
fi

echo ">> applying ValidatingWebhookConfiguration"
sed -e "s|__NAMESPACE__|${NAMESPACE}|g" \
    -e "s|__SERVICE__|${SERVICE}|g" \
    -e "s|__CA_BUNDLE__|${CA_BUNDLE}|g" \
  "${MANIFEST_DIR}/validatingwebhookconfiguration.yaml" | kubectl apply -f -

echo
echo "done. verify SANs with:"
echo "  openssl x509 -in ${OUT_DIR}/tls.crt -noout -ext subjectAltName"
echo "then (re)start the operator with --webhook-enabled=true so it mounts ${SECRET}."