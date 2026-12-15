# Shared components

Packages in this directory are reusable building blocks with no dependency on the
operator application: the core proxy/resource model (`model`), Envoy helpers, event
utilities, and logging. Operator-specific Kubernetes resource ingestion and translation
remain under `operator/pkg/model` because they depend on operator controllers and APIs.
