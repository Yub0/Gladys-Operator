# Gladys Kubernetes Operator

Kubernetes runtime for Gladys Assistant external integrations: a namespaced Go
operator reconciling `GladysIntegration` custom resources, and a Helm chart
deploying Gladys, the operator and the CRD together.

## Install

```bash
helm install gladys ./charts/gladys -n gladys --create-namespace
```

The chart deploys:

- one Gladys Pod (`replicas: 1`, `strategy: Recreate`) with its Service,
  persistent volume claim and optional Ingress;
- a two-replica leader-elected operator that reconciles `GladysIntegration`
  resources in the release namespace into Pods and NetworkPolicies. The
  integration JWT Secrets are created and rotated by Gladys; the operator only
  reads them;
- the `GladysIntegration` CRD from `charts/gladys/crds/`;
- a `pre-delete` hook Job that deletes the CRs labelled
  `gladysassistant.com/managed-by=gladys` and waits for their removal. The PVC is
  kept (`helm.sh/resource-policy: keep`).

Set `gladys.ingress.enabled=true` and `gladys.ingress.host=gladys.example.com`
to expose Gladys through an Ingress. Set
`gladys.persistence.existingClaim=my-pvc` to reuse an existing PVC (no PVC is
rendered in that case). Point `integration.networkPolicy.clusterPodCIDRs` and
`integration.networkPolicy.clusterServiceCIDRs` at your cluster's CIDRs so the
egress isolation NetworkPolicies exclude them.

### Host API URL and port constraint

Gladys writes `GLADYS_INTEGRATION_HOST_API_URL` into every CR's
`spec.hostApiUrl`. Its default is
`http://<service-name>.<namespace>.svc.cluster.local:<gladys.serverPort>`, and
the operator opens the integration host-API NetworkPolicy on the Gladys Pod at
the port from that URL — which must be the port the Gladys Pod listens on
(`gladys.serverPort`). For this reason `gladys.service.port` must equal
`gladys.serverPort`: the chart fails to render with an actionable message when
they differ. Set both together (for example `--set gladys.serverPort=1443 --set
gladys.service.port=1443`). `gladys.integrationHostApiUrl` overrides the URL
only; it does not lift the port constraint.

## Requirements and limits (v1)

- **CNI enforcing NetworkPolicy required.** Without it, the isolation
  NetworkPolicies created by the operator have no effect.
- **Single-node storage default.** `gladys.persistence.accessMode` defaults to
  `ReadWriteOnce`. A multi-node cluster requires a `ReadWriteMany`-capable
  storage class and `accessMode: ReadWriteMany`, because Gladys and the
  integration Pods mount the same PVC from different nodes.
- **Gladys is a singleton**: one replica, `Recreate` strategy. Self-update from
  the Gladys UI is disabled; upgrade with `helm upgrade`.
- **Security**: no Docker socket, no privileged containers, no host mounts, no
  host network — neither for Gladys nor for the operator. Gladys runs as uid/gid
  1000 with no `fsGroup` on the shared PVC.
- **v1 integration limits**: main container only (no sub-containers, published
  ports, devices, network discovery, WoL or host network), public registries
  only, dev install by image labels refused (a manifest is required). See
  `docs/specs/external-integrations/capabilities/kubernetes-runtime.md` in the
  Gladys repository.
- **Operator image**: build the manager from `operator/cmd` (for example
  `cd operator && go build -o bin/manager ./cmd/main.go`), package it in a
  container image, publish it and set `operator.image.repository` and
  `operator.image.tag`. Defaults point at `ghcr.io/yub0/gladys-operator`.

## CRD upgrades

Helm does not upgrade CRDs placed in `crds/`. Before `helm upgrade`, apply the
CRD server-side:

```bash
kubectl apply --server-side -f charts/gladys/crds/gladysassistant.com_gladysintegrations.yaml
```

## Development

```bash
cd operator
go test -count=1 ./...
go vet ./...
helm lint ../charts/gladys
helm template gladys ../charts/gladys
```

The chart tests in `operator/test/chart` run `helm template` and `helm lint`,
parse the rendered manifests and assert the deployment, RBAC, hook, operator
wiring and CRD invariants.
