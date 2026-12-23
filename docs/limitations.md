# Gladys Kubernetes runtime — v1 limitations

This page lists what the Kubernetes runtime and the Gladys operator deliberately
do not do in v1. The design contract lives in the Gladys repository at
`docs/specs/external-integrations/capabilities/kubernetes-runtime.md`.

## Integrations

- **Main container only.** Manifests declaring `containers` (sub-containers),
  published `ports`, or hardware `devices` are rejected at install with
  `RUNTIME_CAPABILITY_UNSUPPORTED`. There is no private network, port
  publication, device passthrough, or hardware discovery.
- **No network discovery or Wake-on-LAN.** `network_discovery` reports
  `available: false`, and every hardware class is reported as not detected.
- **No host network.** Integration Pods never use `hostNetwork`, and Gladys
  reports `isOnHostNetwork()` as false on Kubernetes.
- **Public registries only.** Image tags are resolved to a digest during
  install/update with the anonymous Registry v2 API. Private registries and
  authenticated pulls are not supported; the image must be pullable by the
  kubelet. Dev install from image labels is refused — a manifest is required.
- **No application image garbage collection.** Gladys does not remove images on
  Kubernetes; image cleanup is left to kubelet/container runtime disk
  management. The operator finalizer only deletes Pods and NetworkPolicies when
  a CR is deleted; the integration Secret is deleted by Gladys
  (`removeContainer` on uninstall) or by superseded-secret cleanup on the next
  boot.
- **Read-only root filesystem and image-provided user.** Integration containers
  get a read-only root filesystem; only `/data` (shared persistent storage) and
  a bounded in-memory `/tmp` (64 MiB) are writable. The operator does not set
  `runAsNonRoot` or `runAsUser` on integration Pods: running as a non-root user
  is the integration image's responsibility (expected `USER node` / uid 1000;
  Gladys chowns `/data` to 1000:1000).
- **Internal Gladys services are Docker-only.** Services that need the Docker
  socket or host integration (for example node-red, matterbridge, zigbee2mqtt,
  embedded MQTT broker, system containers) are unavailable. Host reboot,
  shutdown, time sync and Docker-based Gladys logs are likewise out of scope.

## Networking

- **A CNI that enforces NetworkPolicy is required** (Calico in the kind e2e).
  Without one, the operator's isolation NetworkPolicies have no effect.
- The integration NetworkPolicy denies ingress and allows egress only to
  cluster DNS, the Gladys Pod on the host API port, and unicast
  Internet/LAN destinations outside the configured Pod and Service CIDRs.
  Configure `integration.networkPolicy.clusterPodCIDRs` and
  `clusterServiceCIDRs` to match the cluster.
- **Egress is source-NATed (SNAT).** Outbound connections reach the Internet
  or LAN with the node's source address, not the Pod IP, and no inbound
  connection reaches an integration Pod. LAN broadcast and multicast are
  unavailable, so broadcast-based discovery and Wake-on-LAN cannot work.
- **Host API URL and port must match.** The NetworkPolicy opens the Gladys
  Pod on the port from `spec.hostApiUrl`; `gladys.service.port` must equal
  `gladys.serverPort` (the chart refuses to render otherwise).

## Storage

- Integration `/data` is a `subPath` (`external-integrations/<selector>`) of
  the Gladys PVC mounted at `/var/lib/gladysassistant`. Gladys creates and
  chowns those folders as uid/gid 1000; there is no `fsGroup` on the shared PVC.
- **Single-node default is `ReadWriteOnce`.** A multi-node cluster requires a
  `ReadWriteMany`-capable storage class and
  `gladys.persistence.accessMode=ReadWriteMany`, because Gladys and the
  integration Pods may be scheduled on different nodes.
- **Helm uninstall keeps the PVC** (`helm.sh/resource-policy: keep`). It also
  runs the `pre-delete` hook deleting CRs labelled
  `gladysassistant.com/managed-by=gladys`; the integration Pods and
  NetworkPolicies are removed by the operator finalizer. The hook uses the
  official distroless `registry.k8s.io/kubectl:v1.32.3` image with an explicit
  non-root uid/gid 65532 and invokes `/bin/kubectl` directly (no shell). If a
  cluster cannot pull the default `hooks.kubectlImage`, override it with a
  pullable kubectl image compatible with a non-root, no-shell invocation.

## Lifecycle and recovery

- **Gladys is a singleton.** One replica, `Recreate` strategy, SQLite storage
  and in-memory WebSocket connections; there is no high availability. Self-update
  from the Gladys UI is disabled — upgrade with `helm upgrade`.
- **CRD upgrades are manual.** Helm does not upgrade CRDs under `crds/`; apply
  them server-side before `helm upgrade`:

  ```bash
  kubectl apply --server-side -f charts/gladys/crds/gladysassistant.com_gladysintegrations.yaml
  ```

- **Exited Pods are not recreated by the operator.** The operator creates a
  Pod only while `spec.desiredState=Running` and the run has not already
  recorded `lastExit` for the same `runToken`; the Gladys supervisor increments
  `runToken` for restarts with backoff and enters `ERROR` after repeated
  failures.
- **Deleted Pod recovery.** If a Running integration Pod is deleted manually
  (not exited), the operator recreates it for the same `runToken` and the
  integration authenticates again over WebSocket. A stopped integration is not
  recreated.
- **Backup/restore and missing CRs.** CRs are not part of Gladys' backup. On
  boot, Gladys reconciles its `t_service` rows: a row whose CR disappeared is
  recreated (so the next `startAll` can start it), and CRs whose selector is no
  longer installed are deleted as orphans. The Gladys PVC, which holds SQLite
  and `external-integrations/<selector>`, must be restored for data to survive.
- **API uninstall removes CR, Pod, NetworkPolicies and the `/data` folder** for
  that integration; Gladys `removeContainer` also deletes the integration
  Secret (the operator finalizer itself only deletes Pods and NetworkPolicies).
  The Gladys PVC and the CRD itself remain. Reinstalling starts with a fresh
  `/data` folder.
