# Contributing

Use Go 1.27.5 and open-source dependencies. Keep Kubernetes behavior in `internal/controller`, Node-RED transport and JSON handling in `internal/nodered`, and API types in `api/v1alpha1`. Reuse controller-runtime for Kubernetes facilities. Prefer the standard library for HTTP, TLS and JSON. Keep reconciliation idempotent and preserve unknown node fields. Keep credentials, response bodies, and flow data out of errors, status, and logs.

## Verify a change

```sh
gofmt -w api cmd internal
go mod tidy
go test ./...
go test -race ./...
go vet ./...
helm lint deploy/helm/nodered-flow-operator --strict
helm template nodered-flow-operator deploy/helm/nodered-flow-operator --namespace flow-system --include-crds
kubectl kustomize deploy/kustomize
```

After changing API types or validation markers, regenerate the Go DeepCopy implementations and the chart CRDs, then copy those two CRDs to `deploy/kustomize/crds`. Commit both copies and confirm they match. On PowerShell, use `Copy-Item deploy/helm/nodered-flow-operator/crds/*.yaml deploy/kustomize/crds/` for the copy.

```sh
go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0 object crd paths=./api/v1alpha1 output:crd:artifacts:config=deploy/helm/nodered-flow-operator/crds
cp deploy/helm/nodered-flow-operator/crds/*.yaml deploy/kustomize/crds/
diff -r deploy/helm/nodered-flow-operator/crds deploy/kustomize/crds
```

## Smoke test

Use a disposable kind cluster and follow the README example for each install method, using a fresh cluster for the second run. Create an unrelated tab in the Node-RED editor before applying the example. Reach the editor using `kubectl -n flow-system port-forward svc/nodered 1880:1880`.

1. Apply the example and wait for `Synced`. Confirm that both tabs exist.
2. Change the ConfigMap export by updating a node property. Confirm the editor reflects the change. Change the same property in the editor and deploy it. Confirm the operator restores the ConfigMap version after its next drift check.
3. Delete the example flow with its default policy and confirm its tab is still deployed. Create another tab in the editor, export it into a ConfigMap, and create a flow with its exact `adoptTabID` and `retentionPolicy: Delete`. Confirm that the adopted tab retains its ID and receives the ownership marker.
4. Break Service routing with `kubectl -n flow-system patch service nodered -p '{"spec":{"selector":{"smoke-block":"true"}}}'`. Delete the adopted resource with `--wait=false`. Confirm that it remains terminating with its finalizer.
5. Restore routing with `kubectl -n flow-system patch service nodered -p '{"spec":{"selector":{"smoke-block":null}}}'`. Confirm that the adopted tab is removed and the unrelated tab is still deployed. Follow the [uninstall order](docs/deployment.md#uninstall).

## Prepare a release

Use `ghcr.io/simone201/nodered-flow-operator` for the image. Keep the chart application version and Kustomize image tag aligned with the release image tag. Treat changes to the Kubernetes API group as migrations.

Build and scan both platform images with a Linux container runtime and Docker Buildx. Use current vulnerability databases and include unfixed vulnerabilities in the gate. Resolve any finding before release and record the date, scanner versions, and both image digests.

```sh
set -e
IMAGE_REPOSITORY=ghcr.io/simone201/nodered-flow-operator
VERSION=0.1.0
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
(cd cmd/operator && go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -scan module)
for arch in amd64 arm64; do
  docker buildx build --platform "linux/${arch}" --load -t "${IMAGE_REPOSITORY}:${VERSION}-${arch}" .
  trivy image --platform "linux/${arch}" --scanners vuln --exit-code 1 "${IMAGE_REPOSITORY}:${VERSION}-${arch}"
done
helm package deploy/helm/nodered-flow-operator --destination "dist/${VERSION}"
```

After the checks pass, push both scanned images, combine them under the release tag, and push the chart.

```sh
docker push "${IMAGE_REPOSITORY}:${VERSION}-amd64"
docker push "${IMAGE_REPOSITORY}:${VERSION}-arm64"
docker buildx imagetools create --tag "${IMAGE_REPOSITORY}:${VERSION}" "${IMAGE_REPOSITORY}:${VERSION}-amd64" "${IMAGE_REPOSITORY}:${VERSION}-arm64"
docker buildx imagetools inspect "${IMAGE_REPOSITORY}:${VERSION}"
helm push "dist/${VERSION}/nodered-flow-operator-${VERSION}.tgz" oci://ghcr.io/simone201/charts
```

To publish images from a draft GitHub release instead, attach both Docker image archives as `nodered-flow-operator-linux-amd64.tar` and `nodered-flow-operator-linux-arm64.tar`, tagged locally as `nodered-flow-operator:$VERSION`. Attach `SHA256SUMS` with their checksums, then run **Publish release images** with the draft release's numeric ID. Publish the release after the workflow verifies the GHCR index.

Keep the Go directive and builder on the current stable Go patch release. Update and verify pinned image digests together with the scans.
