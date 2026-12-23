# Gladys Kubernetes Operator

[![CI](https://github.com/Yub0/Gladys-Operator/actions/workflows/ci.yaml/badge.svg)](https://github.com/Yub0/Gladys-Operator/actions/workflows/ci.yaml)
[![E2E](https://github.com/Yub0/Gladys-Operator/actions/workflows/e2e.yaml/badge.svg)](https://github.com/Yub0/Gladys-Operator/actions/workflows/e2e.yaml)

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

The complete v1 limitations — integration capabilities, NetworkPolicy/egress
SNAT behaviour, storage and lifecycle recovery — are in
[`docs/limitations.md`](docs/limitations.md). Key points:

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
  only, dev install by image labels refused (a manifest is required). Egress
  reaches Internet/LAN through node SNAT; broadcast/multicast is unavailable.
  See [`docs/specs/external-integrations/capabilities/kubernetes-runtime.md`](https://github.com/GladysAssistant/Gladys/blob/master/docs/specs/external-integrations/capabilities/kubernetes-runtime.md)
  in the Gladys repository.
- **Operator image**: build it with `operator/Dockerfile` (multi-stage Go build,
  static distroless non-root image on uid `65532`):

  ```bash
  docker build -t ghcr.io/yub0/gladys-operator:0.1.0 -f operator/Dockerfile operator
  ```

  Or build the manager binary directly with
  `cd operator && go build -o bin/manager ./cmd/main.go`. Publish the image and
  set `operator.image.repository` and `operator.image.tag`. Defaults point at
  `ghcr.io/yub0/gladys-operator`.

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
wiring and CRD invariants. CI runs the same checks (plus `golangci-lint`,
`gofmt`, and kubeconform validation of the rendered chart) in
`.github/workflows/ci.yaml`.

## End-to-end tests

`test/e2e/run.sh` drives the full kind lifecycle with Calico (NetworkPolicy
enforcement), a local `registry:2` for the fixture image, the Helm chart, and
the Gladys REST/WebSocket API:

1. installs the chart, signs up and logs in on the Gladys API;
2. installs the fixture integration from
   `test/e2e/fixtures/integration/` pinned by digest and checks the CR, Pod,
   NetworkPolicies, labels, logs and `RUNNING` status;
3. stops and starts it, deletes the Pod to check recovery and `/data`
   persistence, deletes the CR and restarts Gladys to check boot
   reconciliation, uninstalls through the API, and runs `helm uninstall` to
   check the pre-delete hook and kept PVC.

Required tools: `docker`, `kind`, `kubectl`, `helm`, `python3`, `curl` and a
Gladys checkout in `GLADYS_SRC` (copied to a temp build context to build the
Gladys image from its `docker/Dockerfile.buildx`, leaving the checkout
untouched). Override `KIND_CLUSTER_NAME`, `NAMESPACE`, `RELEASE`,
`GLADYS_REPO`/`GLADYS_TAG`, `OPERATOR_REPO`/`OPERATOR_TAG`,
`FIXTURE_REPO`/`FIXTURE_TAG`, `SERVER_PORT`, `BUILD_IMAGES`, `E2E_LOG_DIR` or
`KEEP_CLUSTER=1` as needed (`FIXTURE_IMAGE` also accepts a pinned
`repo@sha256:...` with `BUILD_IMAGES=false`). The e2e uses the chart's shipped
`hooks.kubectlImage` default. The same script runs in
`.github/workflows/e2e.yaml` on pull requests touching `operator/`, `charts/`,
`test/` or the workflow, and on `workflow_dispatch`.
