# Changelog

## 0.1.0

First release of the Node-RED Flow Operator.

- Sync one Node-RED editor tab per `NodeRedFlow` from a ConfigMap through the `nrfo.simone201.github.io/v1alpha1` API.
- Connect to Node-RED through a `NodeRedDestination` with Secret-backed password or bearer authentication and optional private CA trust.
- Adopt existing tabs by ID and correct drift while preserving unrelated Node-RED objects. Tab retention defaults to `Retain`, with explicit `Delete` support.
- Deploy with Helm 4 or Kustomize. Linux amd64 and arm64 images share the registry tag `ghcr.io/simone201/nodered-flow-operator:0.1.0`.

The release includes the Helm chart, Kustomize bundle, both image archives for offline loading, and SHA-256 checksums. Registry access follows the repository and package permissions.
