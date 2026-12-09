# Connect Node-RED instances

## Choose the Admin API endpoint

Set `NodeRedDestination.spec.adminURL` to the base of the Node-RED **Admin API**, including the Admin root configured in `settings.js`. For example, with `httpAdminRoot: '/admin'`, use `https://nodered.example.org/admin`. The operator appends `/flows` and, for password authentication, `/auth/token`. The Admin API must be enabled. You can disable the editor UI separately with `disableEditor`. [Node-RED runtime configuration](https://nodered.org/docs/user-guide/runtime/configuration)

| Runtime location | Example Admin API base |
| --- | --- |
| Service in the operator namespace, for a disposable HTTP demo | `http://nodered:1880` |
| TLS-enabled Service in another namespace, with an Admin root of `/admin` | `https://nodered.automation.svc:8443/admin` |
| External host or HTTPS ingress | `https://nodered.example.org/admin` |

Use an HTTPS endpoint reachable from the operator pod for credentialed access. Node-RED can terminate TLS directly or sit behind an HTTPS reverse proxy. Ensure the proxy forwards the Admin API paths, authorization, and deployment headers and returns the API response directly. Interactive login redirects will fail. Match the hostname in the URL to the TLS certificate. Route each destination to one logical runtime so the reads and writes share the same flow revision.

## Configure authentication and trust

| Mode | Node-RED configuration | Kubernetes Secret keys |
| --- | --- | --- |
| `Password` | Enable credential-based `adminAuth` in `settings.js`. Give the dedicated account permission for scope `*`, which the operator requests during token exchange. | `username`, `password` |
| `Bearer` | Supply an access token that Node-RED recognizes and authorizes for `flows.read` and `flows.write`. | `token` |
| Unauthenticated | Use only for a trusted disposable environment such as the quick start. Omit `spec.auth`. | None |

For password auth, Node-RED stores the bcrypt hash in its account settings. The Kubernetes Secret contains the corresponding login password. Use the existing credential management process to create the Secret. For bearer auth, replace the Secret before the token expires. The operator reads credential changes on reconciliation. [Node-RED security settings](https://nodered.org/docs/user-guide/runtime/securing-node-red) · [Admin API authentication](https://nodered.org/docs/api/admin/oauth)

With an existing credential-based `adminAuth` configuration, add an entry like this to its `users` array in `settings.js`, keeping the existing accounts. Supply the bcrypt hash to the Node-RED process through `FLOW_OPERATOR_PASSWORD_HASH`. Apply settings changes using the runtime's normal restart or rollout procedure.

```js
{
    username: "flow-operator",
    password: process.env.FLOW_OPERATOR_PASSWORD_HASH,
    permissions: "*"
}
```

For example, provision a Secret from files prepared by your credential manager. Their contents must match the credential exactly, including whether there is a trailing newline. For bearer auth, use `--from-file=token=/path/to/token` in place of the two password fields.

```sh
kubectl -n flow-system create secret generic nodered-admin \
  --from-file=username=/path/to/username \
  --from-file=password=/path/to/password
```

If Node-RED uses a private CA, create a ConfigMap with the PEM CA certificates. Use the cluster's existing trust process to maintain the bundle.

```sh
kubectl -n flow-system create configmap nodered-ca --from-file=ca.crt=./node-red-ca.pem
```

Save and apply the following destination. Use the URL for your installation. Omit `caConfigMapRef` when the endpoint certificate chains to system trust. For a token Secret, set `auth.type: Bearer`.

```yaml
apiVersion: nrfo.simone201.github.io/v1alpha1
kind: NodeRedDestination
metadata:
  name: production
  namespace: flow-system
spec:
  adminURL: https://nodered.example.org/admin
  auth:
    type: Password
    secretRef:
      name: nodered-admin
  caConfigMapRef:
    name: nodered-ca
    key: ca.crt
```

Run `kubectl apply -f destination.yaml` and set `spec.destinationRef.name: production` on a flow in the same namespace. The URL is immutable. To move a flow to another endpoint, create a new destination and flow resource and choose what to do with the old tab before deleting its resource.

## Prepare the runtime for managed tabs

- Install the palette packages the flow uses and make any shared subflows, config nodes, and runtime credentials available before applying the flow. Keep application credentials out of exports and source ConfigMaps.
- Persist the Node-RED user directory and protect its credential encryption settings. The official Node-RED container uses `/data` for this directory. The runtime stores flow credentials and any persistent context separately from the exported tab. [Node-RED container storage](https://nodered.org/docs/getting-started/docker#managing-user-data)
- Grant write access to destination resources only to administrators trusted to select endpoints and reference Secrets. Treat write access to a flow resource or its source ConfigMap as permission to deploy code on the destination. Restrict connectivity to the Admin API to expected clients.
- Verify API routing by requesting `GET <adminURL>/auth/login` from the same network path the operator uses. After applying a flow, check its `Synced` condition and exercise it in Node-RED. If the editor was already open, reload it to pick up the latest deployed configuration.

See the [flow troubleshooting table](../README.md#check-sync-and-troubleshoot) for common failure reasons.
