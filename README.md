# Node-RED Flow Operator

Sync a Node-RED editor tab from a Kubernetes ConfigMap. Each `NodeRedFlow` targets a named `NodeRedDestination` in the operator's namespace. The destination can be a Kubernetes Service or any reachable Node-RED Admin API endpoint. Tabs are retained by default when their Kubernetes resources are deleted.

## Install

The operator supports Linux amd64 and arm64. For a local kind cluster, build for the architecture of the cluster nodes, or load the matching `dist/0.2.0/nodered-flow-operator-linux-<arch>.tar` archive with `docker load -i`. For a mixed-architecture cluster, use a registry-hosted image index with both platforms. See the [release instructions](CONTRIBUTING.md#prepare-a-release).

```sh
docker build -t nodered-flow-operator:0.2.0 .
kind load docker-image nodered-flow-operator:0.2.0
kubectl create namespace flow-system
```

### Helm 4

```sh
helm upgrade --install nodered-flow-operator ./deploy/helm/nodered-flow-operator --namespace flow-system --set image.repository=nodered-flow-operator --set image.tag=0.2.0 --wait
```

Set `image.repository` to your registry path for a registry-backed install. Set `image.digest` to pin the deployed image. For a CRD schema upgrade, apply the new chart's `crds/` directory before `helm upgrade`. Helm installs CRDs on first install and leaves installed CRDs in place on upgrade and uninstall.

### Kustomize

Create a local overlay next to the repository's `deploy/` directory. Put the following in `local-install/kustomization.yaml`.

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: flow-system
resources:
  - ../deploy/kustomize
images:
  - name: ghcr.io/simone201/nodered-flow-operator
    newName: nodered-flow-operator
    newTag: 0.2.0
```

```sh
kubectl apply -k local-install
kubectl -n flow-system rollout status deployment/nodered-flow-operator
```

Update the overlay's image reference and apply it again to upgrade.

## Deploy a tab

The [example](examples/flow.yaml) adds an inject node and a debug node to a new tab. It assumes an unauthenticated Node-RED Service called `nodered` in `flow-system`. To try it in a disposable cluster, create the example Service and Deployment first.

```sh
kubectl -n flow-system create deployment nodered --image=nodered/node-red:5.0.10
kubectl -n flow-system expose deployment nodered --port=1880
kubectl -n flow-system rollout status deployment/nodered
kubectl -n flow-system apply -f examples/flow.yaml
kubectl -n flow-system wait --for=condition=Synced nrf/hello --timeout=90s
```

Export one tab from the editor, including the tab object and its nodes as a JSON array. Tab-scoped config nodes and groups belong in the same export. Set a config node's scope to the tab before exporting it. Provision shared config nodes, subflows, node packages, and node credentials separately on the destination. Remove shared definitions, embedded credentials and the reserved `NODERED_FLOW_OPERATOR_UID` tab environment variable from any re-export.

```sh
kubectl -n flow-system create configmap hello-flow --from-file=flow.json=./flow.json --dry-run=client -o yaml | kubectl -n flow-system apply -f -
```

The operator preserves node IDs and assigns a stable new tab ID. Each exported node ID must be unique on the destination. To take ownership of an existing tab, first back it up, then set `spec.adoptTabID` on a new `NodeRedFlow` to the exact tab ID in both the export and the destination. Adoption replaces that tab's configuration and makes it eligible for deletion. Check other tabs for dependencies on its nodes before adopting or deleting it.

## Resource fields

### `NodeRedDestination`

| Field | Behavior |
| --- | --- |
| `spec.adminURL` | Immutable base URL, including any Node-RED Admin API root such as `https://nodered.example.org/admin` |
| `spec.auth.type` | `Bearer` or `Password`. Omit `auth` for an unauthenticated endpoint |
| `spec.auth.secretRef.name` | Same-namespace Secret. Use `token` for bearer auth or `username` and `password` for Node-RED credential login |
| `spec.caConfigMapRef` | Optional same-namespace ConfigMap reference with `name` and optional `key`. The default key is `ca.crt`. PEM certificates extend system trust |

Use HTTPS for bearer tokens, password login, and private CA trust. The Node-RED identity needs `flows.read` and `flows.write`. For password login, enable Node-RED's credential-based `adminAuth` and use an account authorized for the requested `*` scope. Credential inputs are reread during reconciliation. Use one logical Node-RED runtime per URL so that reads and writes share the same revision history.

Restrict destination writes to trusted namespace administrators. The operator uses the destination URL to make network requests and can read referenced Secrets in its namespace. Grant flow and source ConfigMap write access to users allowed to deploy code to the referenced runtime.

### `NodeRedFlow`

| Field | Behavior |
| --- | --- |
| `spec.destinationRef.name` | Immutable reference to the destination |
| `spec.configMapRef.name` | Same-namespace ConfigMap with the tab export |
| `spec.configMapRef.key` | Optional key in `data` or `binaryData`. Defaults to `flow.json` |
| `spec.label` | Optional editor label. Uses the export label or Kubernetes resource name when omitted |
| `spec.description` | Optional override for the tab's `info` field |
| `spec.disabled` | Optional override for the tab's disabled state |
| `spec.adoptTabID` | Immutable, explicit takeover of an existing tab by ID |
| `spec.retentionPolicy` | `Retain` (default) leaves the tab and its nodes in Node-RED. `Delete` removes the owned tab and scoped nodes when the resource is deleted |

## Operations

Watch `kubectl -n flow-system get nrf` or use `kubectl -n flow-system describe nrf hello` for the latest `Synced` condition and failure reason. `Synced` reports that the Admin API accepted or already contains the desired configuration. Runtime node health is visible in Node-RED. Flow, destination and source ConfigMap changes trigger sync, and drift is checked about once per minute.

Set the policy before deleting a flow. For example, opt in to remote cleanup for the example flow with this patch.

```sh
kubectl -n flow-system patch noderedflow hello --type=merge -p '{"spec":{"retentionPolicy":"Delete"}}'
```

`Retain` finishes Kubernetes deletion without calling Node-RED. A retained tab keeps its ownership marker. To adopt it again, wait for the original resource to be deleted, remove the marker from the tab's environment in Node-RED, deploy that change, and use `adoptTabID` on a new resource.

With `Delete`, keep the operator, destination and credentials available until cleanup finishes. Delete flows before removing destinations, uninstalling the operator, or deleting the namespace.

```sh
kubectl -n flow-system delete noderedflows --all --timeout=120s
kubectl -n flow-system delete nodereddestinations --all --timeout=120s
```

Then run `helm uninstall nodered-flow-operator -n flow-system` or `kubectl delete -k local-install`, depending on the install method. The latter also deletes the cluster-wide CRDs. If other namespaces use the CRDs, delete only the workload and namespaced RBAC in this namespace. When using Helm, remove the CRDs separately only after all installations and their resources have been removed.

For a stuck `Delete` operation, restore connectivity or credentials and check the tab's `NODERED_FLOW_OPERATOR_UID` environment variable against the Kubernetes resource UID. To abandon pending remote cleanup, patch `spec.retentionPolicy` to `Retain`. A Node-RED deployment already in flight may still complete.

### Upgrading from the 0.1.0 preview

The API group is now `nodered-flow-operator.simone201.github.io`, using the maintainer's GitHub Pages namespace. Kubernetes resources remain namespaced. The API group is an identifier and needs no DNS record or running website.

The previous `flows.example.org` API is a separate API. If you used that preview, back up the flow and destination manifests and export the deployed tabs. Stop the old operator before deleting any old flow resources, since it always attempted remote cleanup. To retain those tabs, remove only the old operator's finalizers from the old resources before deleting them, then install the new version. Recreate manifests with the new API group and omit server-assigned metadata and status. Follow the retained-tab adoption steps above to preserve tab IDs and avoid duplicate node IDs.

See [CONTRIBUTING.md](CONTRIBUTING.md) for regeneration, smoke tests, and release checks.
