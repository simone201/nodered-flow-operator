# Node-RED Flow Operator

Sync a Node-RED editor tab from a Kubernetes ConfigMap. Each `NodeRedFlow` targets a named `NodeRedDestination` in the operator's namespace. The destination can be a Kubernetes Service or any reachable Node-RED Admin API endpoint. Tabs are retained by default when their Kubernetes resources are deleted.

## Start here

- [Install, upgrade, roll back, or uninstall](docs/deployment.md)
- [Connect an existing Node-RED instance](docs/node-red.md)
- [Manage flows and troubleshoot](#manage-flows)

## Quick start on kind

Run these commands from the repository root with Docker, kind, kubectl, and Helm 4. The example uses an unauthenticated Node-RED Service that stays inside a disposable cluster.

```sh
kind create cluster --name nodered-demo
docker build -t nodered-flow-operator:0.1.0 .
kind load docker-image nodered-flow-operator:0.1.0 --name nodered-demo
helm upgrade --install nodered-flow-operator ./deploy/helm/nodered-flow-operator \
  --namespace flow-system --create-namespace \
  --set image.repository=nodered-flow-operator --set image.tag=0.1.0 --wait
kubectl -n flow-system create deployment nodered --image=nodered/node-red:5.0.10
kubectl -n flow-system expose deployment nodered --port=1880
kubectl -n flow-system rollout status deployment/nodered
kubectl -n flow-system apply -f examples/flow.yaml
kubectl -n flow-system wait --for=condition=Synced nrf/hello --timeout=120s
kubectl -n flow-system port-forward svc/nodered 1880:1880
```

Open `http://localhost:1880`, select **Hello from Kubernetes**, open the Debug sidebar, and click the **Say hello** inject button. The sidebar should display `Hello`. Stop port forwarding with Ctrl+C. When you are finished with this disposable cluster, run `kind delete cluster --name nodered-demo`.

## Manage flows

The [example manifest](examples/flow.yaml) contains a ConfigMap with a single-tab editor export, a `NodeRedDestination` named `demo`, and a `NodeRedFlow` named `hello` that connects the two. The operator reads all three from its own namespace. To deploy to multiple Node-RED instances, give each endpoint its own destination and create one flow resource per tab and destination. Resources may share a source ConfigMap across separate instances.

### Create or update a flow

In the Node-RED editor, open the tab and choose **Export → Current flow**. The JSON array must contain one object with `"type": "tab"` and the tab-scoped objects associated with it. Include tab-scoped config nodes and groups. Set a config node's scope to the tab before exporting it. Provision shared config nodes, subflows, node packages, and node credentials separately on the destination. Remove shared definitions, embedded credentials, and the reserved `NODERED_FLOW_OPERATOR_UID` tab environment variable from any re-export. [Node-RED export guide](https://nodered.org/docs/user-guide/editor/workspace/import-export)

Save the array as `flow.json` and create or update the source ConfigMap. Keep the file and custom resource manifests in version control for repeatable deployments.

```sh
kubectl -n flow-system create configmap hello-flow \
  --from-file=flow.json=./flow.json --dry-run=client -o yaml |
  kubectl -n flow-system apply -f -
```

Once the source ConfigMap and destination exist, apply a resource like this one. Changes to the referenced key trigger reconciliation. The operator periodically restores any drift in the managed tab, so make lasting changes in the source export or CR. If using the quick-start example, update its embedded ConfigMap as well before applying the example again.

```yaml
apiVersion: nrfo.simone201.github.io/v1alpha1
kind: NodeRedFlow
metadata:
  name: hello
  namespace: flow-system
spec:
  destinationRef:
    name: demo
  configMapRef:
    name: hello-flow
    key: flow.json
  label: Hello from Kubernetes
  retentionPolicy: Retain
```

### Adopt an existing tab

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

## Check sync and troubleshoot

```sh
kubectl -n flow-system get nrf
kubectl -n flow-system describe nrf hello
kubectl -n flow-system logs deployment/nodered-flow-operator --tail=100
```

`Synced=True` means the Admin API accepted the desired configuration or already had it. Check the Node-RED editor, Debug sidebar, and runtime logs to verify nodes are actually running. Drift and credential rotation are checked about once per minute.

| What you see | Check |
| --- | --- |
| Kubernetes reports an unknown kind | Check the current context and the CRD installation. Run `kubectl api-resources --api-group=nrfo.simone201.github.io`. |
| `SourceUnavailable` or `InvalidExport` | Check the ConfigMap name, key, and namespace. Verify the export contains exactly one tab and its scoped objects. |
| `DestinationUnavailable` or `RemoteReadFailed` | Check the destination reference, Service DNS, Admin API path, TLS certificate chain, and Secret keys. An HTTP redirect can indicate a wrong path or an interactive login proxy. |
| HTTP 401 or 403 | Check the credentials and permissions. Password mode must be able to obtain a token with scope `*`. |
| `OwnershipConflict` | Check for a duplicate node ID outside the tab, an incorrect adoption ID, or a tab with a different ownership marker. Keep the marker while its flow resource is active. |
| `Synced=True` with missing or stopped nodes | Check the destination's palette packages, shared configuration, node credentials, and runtime mode. |

## Delete or retain a tab

Set the policy before deleting a flow. For example, opt in to remote cleanup for the example flow with this patch.

```sh
kubectl -n flow-system patch noderedflow hello --type=merge -p '{"spec":{"retentionPolicy":"Delete"}}'
```

`Retain` finishes Kubernetes deletion without calling Node-RED. A retained tab keeps its ownership marker. To adopt it again, wait for the original resource to be deleted, remove the marker from the tab's environment in Node-RED, deploy that change, and use `adoptTabID` on a new resource.

With `Delete`, keep the operator, destination, and credentials available until cleanup finishes. See the [uninstall order](docs/deployment.md#uninstall) before removing a destination or operator installation.

For a stuck `Delete` operation, restore connectivity or credentials and check the tab's `NODERED_FLOW_OPERATOR_UID` environment variable against the Kubernetes resource UID. To abandon pending remote cleanup, patch `spec.retentionPolicy` to `Retain`. A Node-RED deployment already in flight may still complete.

See [CONTRIBUTING.md](CONTRIBUTING.md) for regeneration, smoke tests, and release checks.
