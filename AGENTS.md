# Editing this repository

- Read the resource field descriptions and cleanup behavior in `README.md` before modifying the API or reconciler.
- Prefer the smallest implementation that satisfies the behavior. Use existing controller-runtime and Go standard library facilities before adding dependencies.
- Keep Node-RED writes revision-checked. Preserve unrelated objects. Write ownership and deletion state safely across retries, timeouts, and process restarts.
- Keep credentials and raw flow payloads out of logs, errors, and status. Retain the namespace boundary for watches and references.
- Generate DeepCopy and CRD files from Go types using `CONTRIBUTING.md`. Keep Helm and Kustomize CRDs, permissions, and workload security aligned.
- Run Go tests and vet for code changes. Run Helm lint and render both deployment formats for manifest changes.
