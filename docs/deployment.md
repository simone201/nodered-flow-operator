# Install and operate the controller

## Prerequisites

- Access to a Kubernetes cluster and permission to install cluster-wide CRDs. Check the target with `kubectl config current-context`.
- Helm 4 or kubectl with Kustomize. Run the commands from the root of the source checkout for the release you intend to deploy.
- A Linux amd64 or arm64 operator image that the cluster can pull. Use a multi-platform image index for mixed-architecture clusters. An installation built locally for kind can use the image loaded into that cluster. [Release build instructions](../CONTRIBUTING.md#prepare-a-release)
- An existing Node-RED instance with an Admin API reachable from the operator pod. [Node-RED integration](node-red.md)

The examples use the `flow-system` namespace. Each controller watches only its own namespace. Put its destinations, flows, ConfigMaps, and credential Secrets there. The Node-RED runtime itself can live in another namespace or outside the cluster. Run one controller installation per managed namespace. The CRDs are shared across the cluster.

## Install with Helm 4

Choose the image before installing. The example uses the project's registry name and assumes version `0.1.0` is available there. For a locally loaded kind image, set the repository to `nodered-flow-operator`. For your own registry, set it to the path you pushed.

```yaml
# operator-values.yaml
image:
  repository: ghcr.io/simone201/nodered-flow-operator
  tag: "0.1.0"
  pullPolicy: IfNotPresent
```

Set `image.digest` to an image digest for an immutable reference. For mixed architectures, use the digest of the image index. The digest takes precedence over the tag. Ensure the cluster can authenticate to a private registry before installing.

```sh
helm upgrade --install nodered-flow-operator ./deploy/helm/nodered-flow-operator \
  --namespace flow-system --create-namespace --values operator-values.yaml \
  --wait --timeout 5m
```

If you have a packaged chart, pass its local `.tgz` path in place of the chart directory. Helm installs missing CRDs on first install. For clusters where a separate administrator manages CRDs, have them apply the chart's `crds/` directory, then install the chart with `--skip-crds`. [Helm CRD lifecycle](https://helm.sh/docs/chart_best_practices/custom_resource_definitions/)

## Install with Kustomize

Create `local-install/kustomization.yaml` next to `deploy/` in the repository. Set the image name and tag to your chosen image. The example uses a kind-loaded image.

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: flow-system
resources:
  - ../deploy/kustomize
images:
  - name: ghcr.io/simone201/nodered-flow-operator
    newName: nodered-flow-operator
    newTag: "0.1.0"
```

```sh
kubectl create namespace flow-system
kubectl kustomize local-install
kubectl apply -k local-install
```

Create the namespace only if it does not exist. The supplied base includes the cluster-wide CRDs.

## Verify the install

```sh
kubectl wait --for=condition=Established --timeout=90s \
  crd/noderedflows.nrfo.simone201.github.io \
  crd/nodereddestinations.nrfo.simone201.github.io
kubectl -n flow-system rollout status deployment/nodered-flow-operator --timeout=120s
```

Then [connect a destination](node-red.md) and apply a [flow](../README.md#manage-flows). The readiness probe covers the operator process. Verify a flow's `Synced` condition to confirm communication with Node-RED.

## Upgrade and roll back

1. Read the target release notes. Save your current chart values or overlay, flow and destination manifests, and Node-RED backups. Retain the previous image and install manifests.
2. With Helm, apply the new chart's CRDs first if the schemas changed. Helm upgrades the workload and leaves CRD schemas alone. From the target release checkout, update the image tag or digest in `operator-values.yaml` and run the install command again.

   ```sh
   kubectl apply -f deploy/helm/nodered-flow-operator/crds/
   ```

3. With Kustomize, point the overlay at the new release base and update the image. Preview with `kubectl diff -k local-install`, then run `kubectl apply -k local-install`.
4. Repeat the installation checks and inspect representative flows. Compare each condition's `observedGeneration` with `metadata.generation` after editing a flow spec.

For a workload rollback, first confirm the prior controller can read the installed CRDs and existing resources. Use `helm history nodered-flow-operator -n flow-system` and `helm rollback nodered-flow-operator REVISION -n flow-system --wait`, or reapply the previous Kustomize overlay. Helm rollback leaves CRDs and deployed Node-RED tabs in place. If schema compatibility is uncertain, consult the release's migration instructions before changing CRDs or custom resources.

### Migrate from an earlier API group

Version 0.1.0 uses `nrfo.simone201.github.io`. Kubernetes treats resources from `nodered-flow-operator.simone201.github.io` and the earlier `flows.example.org` preview as separate APIs. The new group needs no DNS record.

1. Back up the custom resource manifests and export the Node-RED tabs you want to keep. Use group-qualified resource names, such as `noderedflows.nodered-flow-operator.simone201.github.io`, if both groups are installed.
2. With the controller for `nodered-flow-operator.simone201.github.io` still running, set `spec.retentionPolicy: Retain` on each old flow you want to keep, then delete the old flow resources and wait for deletion to finish before deleting their destinations. For the `flows.example.org` preview, stop its controller first because that build always attempted remote cleanup. To retain preview tabs, remove its `flows.example.org/remote-tab` and `flows.example.org/bound-flows` finalizers from the applicable preview resources before deleting them.
3. Install or upgrade to 0.1.0 with its image and CRDs. Recreate manifests with `apiVersion: nrfo.simone201.github.io/v1alpha1` and omit server-assigned metadata and status. For retained tabs, remove the old Node-RED ownership marker after the old resource is gone, then follow the [adoption instructions](../README.md#adopt-an-existing-tab). Remove the old CRDs only after every namespace has finished migrating.

## Uninstall

1. Review the [retention policy](../README.md#delete-or-retain-a-tab) on each flow. With `Delete`, keep the operator, destination, credentials, and network available while cleanup runs.
2. Delete the flows selected for removal and wait for deletion to finish. Then delete the destinations they referenced. Keep shared source ConfigMaps and Secrets until the applications that use them have finished.
3. With Helm, run `helm uninstall nodered-flow-operator -n flow-system`. For the Kustomize example, remove the namespaced workload and RBAC while keeping the shared CRDs.

   ```sh
   kubectl -n flow-system delete deployment,serviceaccount,role,rolebinding nodered-flow-operator
   ```

4. Remove the CRDs only when all installations and custom resources across the cluster have been removed. Deleting a CRD also deletes its custom resources across namespaces. Keep the CRDs when another namespace still uses them.
