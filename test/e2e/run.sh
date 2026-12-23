#!/usr/bin/env bash
set -Eeuo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${REPO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"

KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME:-gladys-e2e}"
KIND_CONFIG="${KIND_CONFIG:-$SCRIPT_DIR/kind-config.yaml}"
NAMESPACE="${NAMESPACE:-gladys}"
RELEASE="${RELEASE:-gladys}"
SERVER_PORT="${SERVER_PORT:-80}"

GLADYS_SRC="${GLADYS_SRC:-}"
GLADYS_IMAGE="${GLADYS_IMAGE:-}"
GLADYS_REPO="${GLADYS_REPO:-}"
GLADYS_TAG="${GLADYS_TAG:-}"
OPERATOR_IMAGE="${OPERATOR_IMAGE:-}"
OPERATOR_REPO="${OPERATOR_REPO:-}"
OPERATOR_TAG="${OPERATOR_TAG:-}"
FIXTURE_IMAGE="${FIXTURE_IMAGE:-}"
FIXTURE_REPO="${FIXTURE_REPO:-}"
FIXTURE_TAG="${FIXTURE_TAG:-}"
FIXTURE_PINNED_IMAGE=""
FIXTURE_MANIFEST_PATH="${FIXTURE_MANIFEST_PATH:-$SCRIPT_DIR/fixtures/integration/manifest.json}"
BUILD_IMAGES="${BUILD_IMAGES:-true}"

REGISTRY_NAME="${REGISTRY_NAME:-kind-registry}"
REGISTRY_PORT="${REGISTRY_PORT:-5001}"

CALICO_MANIFEST_URL="${CALICO_MANIFEST_URL:-https://raw.githubusercontent.com/projectcalico/calico/v3.33.1/manifests/calico.yaml}"
CALICO_MANIFEST_SHA256="${CALICO_MANIFEST_SHA256:-3368e62807b949438842e31f46c9b6df741731b4c755d0a622dd062b2cb20495}"

KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
E2E_LOG_DIR="${E2E_LOG_DIR:-}"

split_image_ref() {
  python3 - "$1" <<'PY'
import sys

ref = sys.argv[1]
if '@' in ref:
    ref = ref.split('@', 1)[0]
last_slash = ref.rfind('/')
last_colon = ref.rfind(':')
if last_colon > last_slash:
    print(ref[:last_colon])
    print(ref[last_colon + 1:])
else:
    print(ref)
    print('latest')
PY
}

if [ -n "$GLADYS_IMAGE" ]; then
  if [[ "$GLADYS_IMAGE" == *@* ]]; then
    echo "GLADYS_IMAGE must be a repository:tag reference" >&2
    exit 1
  fi
  read -r parsed_repo parsed_tag < <(split_image_ref "$GLADYS_IMAGE")
  GLADYS_REPO="${GLADYS_REPO:-$parsed_repo}"
  GLADYS_TAG="${GLADYS_TAG:-$parsed_tag}"
else
  GLADYS_REPO="${GLADYS_REPO:-gladys-e2e}"
  GLADYS_TAG="${GLADYS_TAG:-local}"
  GLADYS_IMAGE="${GLADYS_REPO}:${GLADYS_TAG}"
fi

if [ -n "$OPERATOR_IMAGE" ]; then
  if [[ "$OPERATOR_IMAGE" == *@* ]]; then
    echo "OPERATOR_IMAGE must be a repository:tag reference" >&2
    exit 1
  fi
  read -r parsed_repo parsed_tag < <(split_image_ref "$OPERATOR_IMAGE")
  OPERATOR_REPO="${OPERATOR_REPO:-$parsed_repo}"
  OPERATOR_TAG="${OPERATOR_TAG:-$parsed_tag}"
else
  OPERATOR_REPO="${OPERATOR_REPO:-gladys-operator-e2e}"
  OPERATOR_TAG="${OPERATOR_TAG:-local}"
  OPERATOR_IMAGE="${OPERATOR_REPO}:${OPERATOR_TAG}"
fi

if [ -n "$FIXTURE_IMAGE" ] && [[ "$FIXTURE_IMAGE" == *@* ]]; then
  FIXTURE_PINNED_IMAGE="$FIXTURE_IMAGE"
  FIXTURE_REPO="${FIXTURE_REPO:-${FIXTURE_IMAGE%%@*}}"
  FIXTURE_TAG="${FIXTURE_TAG:-1.0.0}"
  FIXTURE_IMAGE="${FIXTURE_REPO}:${FIXTURE_TAG}"
elif [ -n "$FIXTURE_IMAGE" ]; then
  read -r parsed_repo parsed_tag < <(split_image_ref "$FIXTURE_IMAGE")
  FIXTURE_REPO="${FIXTURE_REPO:-$parsed_repo}"
  FIXTURE_TAG="${FIXTURE_TAG:-$parsed_tag}"
else
  FIXTURE_REPO="${FIXTURE_REPO:-localhost:5001/gladys-e2e-fixture}"
  FIXTURE_TAG="${FIXTURE_TAG:-1.0.0}"
  FIXTURE_IMAGE="${FIXTURE_REPO}:${FIXTURE_TAG}"
fi

if [[ "$RELEASE" == *gladys* ]]; then
  FULLNAME="$RELEASE"
else
  FULLNAME="${RELEASE}-gladys"
fi
PVC_NAME="${PVC_NAME:-$FULLNAME}"
OPERATOR_DEPLOY="${FULLNAME}-operator"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/gladys-e2e.XXXXXX")"
LOG_DIR="${E2E_LOG_DIR:-$WORK_DIR/logs}"
mkdir -p "$LOG_DIR"
CLUSTER_CREATED=0
REGISTRY_CREATED=0
CURRENT_STEP="initialization"

TOKEN=""
GLADYS_POD=""
SELECTOR=""
CR_NAME=""
HASH=""
PINNED_IMAGE=""
MARKER=""

step() {
  CURRENT_STEP="$*"
  printf '\n==> step: %s\n' "$*"
}

ok() {
  printf '    ok: %s\n' "$*"
}

fail() {
  printf '    FAIL: %s\n' "$*" >&2
}

on_error() {
  local code=$?
  local line="${1:-?}"
  fail "command failed (exit ${code}) at line ${line} during step: ${CURRENT_STEP}"
}

k() {
  kubectl --context "kind-${KIND_CLUSTER_NAME}" "$@"
}

collect_diagnostics() {
  [ -n "$E2E_LOG_DIR" ] || return 0
  mkdir -p "$E2E_LOG_DIR"
  {
    echo "== kubectl get all,gladysintegrations,pvc,secrets,networkpolicies -n ${NAMESPACE}"
    k get all,gladysintegrations,persistentvolumeclaims,secrets,networkpolicies -n "$NAMESPACE" -o wide
    echo
    echo "== kubectl get pods -A -o wide"
    k get pods -A -o wide
    echo
    echo "== kubectl describe pods -n ${NAMESPACE}"
    k describe pods -n "$NAMESPACE"
    echo
    echo "== kubectl get events -n ${NAMESPACE}"
    k get events -n "$NAMESPACE" --sort-by=.lastTimestamp
    echo
    echo "== helm status ${RELEASE}"
    helm status "$RELEASE" -n "$NAMESPACE" 2>&1 || true
    echo
    echo "== gladys deployment logs"
    k -n "$NAMESPACE" logs "deployment/${FULLNAME}" --tail=300 2>&1 || true
    echo
    echo "== operator deployment logs"
    k -n "$NAMESPACE" logs "deployment/${OPERATOR_DEPLOY}" --tail=300 2>&1 || true
  } >"$E2E_LOG_DIR/diagnostics.txt" 2>&1 || true
}

cleanup() {
  local status=$?
  set +e
  if [ "$status" -ne 0 ]; then
    fail "e2e failed during step: ${CURRENT_STEP}"
    collect_diagnostics
  fi
  if [ "$KEEP_CLUSTER" = "1" ]; then
    printf '    KEEP_CLUSTER=1: keeping kind cluster %s\n' "$KIND_CLUSTER_NAME"
  else
    if [ "$CLUSTER_CREATED" = "1" ]; then
      step "cleanup: delete kind cluster ${KIND_CLUSTER_NAME}"
      kind delete cluster --name "$KIND_CLUSTER_NAME" >/dev/null 2>&1
    fi
    if [ "$REGISTRY_CREATED" = "1" ]; then
      docker rm -f "$REGISTRY_NAME" >/dev/null 2>&1
    fi
  fi
  rm -rf "$WORK_DIR"
  exit "$status"
}

trap 'on_error $LINENO' ERR
trap cleanup EXIT

wait_for() {
  local description="$1"
  local timeout="$2"
  shift 2
  local deadline=$((SECONDS + timeout))
  until "$@"; do
    if [ "$SECONDS" -ge "$deadline" ]; then
      fail "timed out after ${timeout}s waiting for: ${description}"
      return 1
    fi
    sleep 2
  done
  ok "$description"
}

# --- gladys API helpers (executed inside the Gladys Pod, on localhost) ---

gladys_api() {
  local method="$1"
  local path="$2"
  local body="${3:-}"
  local token="${4:-}"
  local payload
  payload="$(printf '%s\0%s\0%s\0%s\0%s' "$method" "$path" "$body" "$token" "$SERVER_PORT" | python3 -c '
import json
import sys

method, path, body, token, port = sys.stdin.read().split("\0")
print(json.dumps({
    "method": method,
    "path": path,
    "body": body,
    "token": token,
    "port": int(port),
}))
')"
  printf '%s' "$payload" | k exec -i -n "$NAMESPACE" "$GLADYS_POD" -- node -e '
const fs = require("fs");
const http = require("http");

const request = JSON.parse(fs.readFileSync(0, "utf8"));
const headers = {};
if (request.body) {
  headers["Content-Type"] = "application/json";
}
if (request.token) {
  headers.Authorization = `Bearer ${request.token}`;
}

const req = http.request(
  {
    host: "127.0.0.1",
    port: request.port,
    method: request.method,
    path: request.path,
    headers,
  },
  (res) => {
    let data = "";
    res.setEncoding("utf8");
    res.on("data", (chunk) => {
      data += chunk;
    });
    res.on("end", () => {
      if (res.statusCode < 200 || res.statusCode >= 300) {
        process.stderr.write(`HTTP ${res.statusCode} ${request.method} ${request.path}: ${data}\n`);
        process.exitCode = 1;
        return;
      }
      process.stdout.write(data);
    });
  },
);
req.on("error", (err) => {
  process.stderr.write(`request error ${request.method} ${request.path}: ${err.message}\n`);
  process.exitCode = 1;
});
if (request.body) {
  req.write(request.body);
}
req.end();
'
}

gladys_api_ready() {
  [ -n "$GLADYS_POD" ] && gladys_api GET /api/v1/ping '' '' >/dev/null 2>&1
}

json_field() {
  local field="$1"
  python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$field"
}

login_and_store_token() {
  local attempt response
  for attempt in $(seq 1 5); do
    if response="$(gladys_api POST /api/v1/login "$LOGIN_BODY" '' 2>/dev/null)"; then
      TOKEN="$(printf '%s' "$response" | json_field access_token)"
      if [ -n "$TOKEN" ]; then
        return 0
      fi
    fi
    sleep 2
  done
  fail "unable to login on the Gladys API"
  return 1
}

integration_status() {
  local response
  response="$(gladys_api GET "/api/v1/external_integration/${SELECTOR}" '' "$TOKEN" 2>/dev/null)" || return 1
  printf '%s' "$response" | json_field status
}

integration_is_running() {
  [ "$(integration_status 2>/dev/null || true)" = "RUNNING" ]
}

integration_is_stopped() {
  [ "$(integration_status 2>/dev/null || true)" = "STOPPED" ]
}

integration_logs() {
  local response
  response="$(gladys_api GET "/api/v1/external_integration/${SELECTOR}/logs?lines=500" '' "$TOKEN")"
  printf '%s' "$response" | json_field logs
}

logs_contain() {
  local needle="$1"
  local logs
  logs="$(integration_logs 2>/dev/null)" || return 1
  [[ "$logs" == *"$needle"* ]]
}

# --- kubernetes helpers ---

gladys_pod_name() {
  k -n "$NAMESPACE" get pods -l app.kubernetes.io/name=gladys -o json | python3 -c '
import json, sys
items = json.load(sys.stdin).get("items", [])
ready = []
for pod in items:
    meta = pod.get("metadata", {})
    status = pod.get("status", {})
    if meta.get("deletionTimestamp"):
        continue
    if status.get("phase") != "Running":
        continue
    conditions = status.get("conditions", [])
    if any(c.get("type") == "Ready" and c.get("status") == "True" for c in conditions):
        ready.append(meta.get("name", ""))
print(ready[0] if ready else "")
'
}

gladys_pod_ready() {
  [ -n "$(gladys_pod_name 2>/dev/null || true)" ]
}

refresh_gladys_pod() {
  GLADYS_POD="$(gladys_pod_name)"
  [ -n "$GLADYS_POD" ]
}

cr_json() {
  k -n "$NAMESPACE" get gladysintegration "$CR_NAME" -o json
}

cr_exists() {
  k -n "$NAMESPACE" get gladysintegration "$CR_NAME" >/dev/null 2>&1
}

cr_absent() {
  ! cr_exists
}

cr_desired_state() {
  cr_json 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("spec",{}).get("desiredState",""))'
}

cr_desired_is() {
  local expected="$1"
  [ "$(cr_desired_state 2>/dev/null || true)" = "$expected" ]
}

cr_phase() {
  cr_json 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("status",{}).get("phase",""))'
}

cr_phase_is() {
  local expected="$1"
  [ "$(cr_phase 2>/dev/null || true)" = "$expected" ]
}

cr_run_token() {
  local value
  value="$(cr_json 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("spec",{}).get("runToken",0))')" || return 1
  printf '%s' "$value"
}

cr_run_token_gt() {
  local previous="$1"
  local value
  value="$(cr_run_token)" || return 1
  [ "$value" -gt "$previous" ]
}

integration_pod_json() {
  k -n "$NAMESPACE" get pods -l "gladysassistant.com/integration=${SELECTOR}" -o json
}

integration_running_pod_name() {
  integration_pod_json 2>/dev/null | python3 -c '
import json, sys
items = json.load(sys.stdin).get("items", [])
pods = [
    p["metadata"]["name"]
    for p in items
    if not p["metadata"].get("deletionTimestamp")
    and p.get("status", {}).get("phase") == "Running"
]
print(pods[0] if pods else "")
'
}

integration_pod_is_running() {
  [ -n "$(integration_running_pod_name 2>/dev/null || true)" ]
}

no_integration_pod() {
  integration_pod_json 2>/dev/null | python3 -c '
import json, sys
items = json.load(sys.stdin).get("items", [])
raise SystemExit(0 if len(items) == 0 else 1)
'
}

no_managed_secrets() {
  local count
  count="$(k -n "$NAMESPACE" get secrets -l gladysassistant.com/managed-by=gladys -o json | python3 -c '
import json, sys
print(len(json.load(sys.stdin).get("items", [])))
')" || return 1
  [ "$count" = "0" ]
}

cr_list_empty() {
  k -n "$NAMESPACE" get gladysintegrations.gladysassistant.com -l gladysassistant.com/managed-by=gladys -o json | python3 -c '
import json, sys
raise SystemExit(0 if len(json.load(sys.stdin).get("items", [])) == 0 else 1)
'
}

assert_cr_contract() {
  local payload status=0
  payload="$(mktemp)"
  cr_json >"$payload"
  python3 - "$payload" "$SELECTOR" "$PINNED_IMAGE" "$SERVER_PORT" "$FULLNAME" "$NAMESPACE" <<'PY' || status=$?
import json
import sys

payload, selector, pinned_image, server_port, fullname, namespace = sys.argv[1:7]
with open(payload, encoding="utf-8") as handle:
    cr = json.load(handle)
meta = cr["metadata"]
spec = cr["spec"]
assert meta["annotations"].get("gladysassistant.com/selector") == selector, meta.get("annotations")
assert meta["labels"].get("gladysassistant.com/managed-by") == "gladys", meta.get("labels")
assert spec["selector"] == selector, spec.get("selector")
assert spec["image"] == pinned_image, spec.get("image")
assert spec["desiredState"] == "Running", spec.get("desiredState")
assert spec["storage"]["subPath"] == f"external-integrations/{selector}", spec.get("storage")
expected_host = f"http://{fullname}.{namespace}.svc.cluster.local:{server_port}"
assert spec["hostApiUrl"] == expected_host, (spec.get("hostApiUrl"), expected_host)
print("CR contract ok")
PY
  rm -f "$payload"
  return "$status"
}

gladys_data_folder_absent() {
  k exec -n "$NAMESPACE" "$GLADYS_POD" -- node -e \
    "process.exit(require('fs').existsSync(process.argv[1]) ? 1 : 0)" \
    "/var/lib/gladysassistant/external-integrations/${SELECTOR}"
}

assert_pod_contract() {
  local pod="$1"
  local payload status=0
  payload="$(mktemp)"
  k -n "$NAMESPACE" get pod "$pod" -o json >"$payload"
  python3 - "$payload" "$HASH" "$SELECTOR" "$CR_NAME" <<'PY' || status=$?
import json
import sys

payload, hash_, selector, cr_name = sys.argv[1:5]
with open(payload, encoding="utf-8") as handle:
    pod = json.load(handle)
meta = pod["metadata"]
labels = meta.get("labels", {})
assert labels.get("gladysassistant.com/managed-by") == "gladys", labels
assert labels.get("gladysassistant.com/integration-hash") == hash_, labels
assert labels.get("gladysassistant.com/integration") == selector, labels
assert labels.get("gladysassistant.com/run-token") is not None, labels
owners = meta.get("ownerReferences", [])
assert any(
    o.get("kind") == "GladysIntegration" and o.get("name") == cr_name for o in owners
), owners
print("Pod contract ok")
PY
  rm -f "$payload"
  return "$status"
}

assert_network_policies() {
  local np_integration="gladys-integration-${HASH}"
  local np_host_api="gladys-integration-${HASH}-host-api"
  local payload status=0
  payload="$(mktemp)"
  k -n "$NAMESPACE" get networkpolicy "$np_integration" "$np_host_api" -o json >"$payload"
  python3 - "$payload" "$np_integration" "$np_host_api" "$CR_NAME" "$SERVER_PORT" <<'PY' || status=$?
import json
import sys

payload, np_integration, np_host_api, cr_name, server_port = sys.argv[1:6]
with open(payload, encoding="utf-8") as handle:
    doc = json.load(handle)
by_name = {item["metadata"]["name"]: item for item in doc.get("items", [])}
for name in (np_integration, np_host_api):
    assert name in by_name, f"missing NetworkPolicy {name}"
    policy = by_name[name]
    meta = policy["metadata"]
    assert meta.get("labels", {}).get("gladysassistant.com/managed-by") == "gladys", meta.get("labels")
    owners = meta.get("ownerReferences", [])
    assert any(
        o.get("kind") == "GladysIntegration" and o.get("name") == cr_name for o in owners
    ), owners

integration = by_name[np_integration]
policy_types = set(integration["spec"].get("policyTypes", []))
assert {"Ingress", "Egress"} <= policy_types, policy_types
assert integration["spec"].get("ingress", []) == [], integration["spec"].get("ingress")
excepts = set()
for rule in integration["spec"].get("egress", []):
    for peer in rule.get("to", []):
        block = peer.get("ipBlock")
        if block:
            excepts.update(block.get("except", []))
assert "192.168.0.0/16" in excepts, excepts
assert "10.96.0.0/12" in excepts, excepts

host_api = by_name[np_host_api]
assert "Ingress" in set(host_api["spec"].get("policyTypes", [])), host_api["spec"].get("policyTypes")
ports = [
    port.get("port")
    for rule in host_api["spec"].get("ingress", [])
    for port in rule.get("ports", [])
]
assert int(server_port) in ports, ports
print("NetworkPolicies ok")
PY
  rm -f "$payload"
  return "$status"
}

# --- main ---

step "Validate prerequisites"
for binary in docker kind kubectl helm python3 curl; do
  command -v "$binary" >/dev/null 2>&1 || {
    fail "required binary not found: ${binary}"
    exit 1
  }
done
ok "docker, kind, kubectl, helm, python3 and curl are available"

step "Ensure local registry ${REGISTRY_NAME}"
if [ "$(docker inspect -f '{{.State.Running}}' "$REGISTRY_NAME" 2>/dev/null || true)" != "true" ]; then
  docker run -d --restart=always -p "127.0.0.1:${REGISTRY_PORT}:5000" --network bridge --name "$REGISTRY_NAME" registry:2 >/dev/null
  REGISTRY_CREATED=1
  ok "started registry container ${REGISTRY_NAME} on 127.0.0.1:${REGISTRY_PORT}"
else
  ok "reusing running registry container ${REGISTRY_NAME}"
fi

if [ "$BUILD_IMAGES" = "true" ]; then
  if [ -n "$FIXTURE_PINNED_IMAGE" ]; then
    fail "FIXTURE_IMAGE with @sha256 cannot be built; pass FIXTURE_REPO/FIXTURE_TAG or BUILD_IMAGES=false"
    exit 1
  fi

  step "Build operator image ${OPERATOR_IMAGE}"
  docker build -t "$OPERATOR_IMAGE" -f "$REPO_ROOT/operator/Dockerfile" "$REPO_ROOT/operator" 2>&1 | tee "$LOG_DIR/docker-build-operator.log"
  ok "operator image built"

  step "Build fixture image ${FIXTURE_IMAGE}"
  docker build -t "$FIXTURE_IMAGE" -f "$SCRIPT_DIR/fixtures/integration/Dockerfile" "$SCRIPT_DIR/fixtures/integration" 2>&1 | tee "$LOG_DIR/docker-build-fixture.log"
  ok "fixture image built"

  step "Build Gladys image ${GLADYS_IMAGE}"
  if [ -z "$GLADYS_SRC" ] || [ ! -d "$GLADYS_SRC/server" ]; then
    fail "GLADYS_SRC must point to a Gladys checkout containing server/ when BUILD_IMAGES=true"
    exit 1
  fi
  GLADYS_BUILD_DIR="$WORK_DIR/gladys-build"
  mkdir -p "$GLADYS_BUILD_DIR"
  tar -C "$GLADYS_SRC" \
    --exclude='./.git' \
    --exclude='./front' \
    --exclude='./node_modules' \
    --exclude='./server/node_modules' \
    --exclude='./server/gladys-data' \
    --exclude='./server/test' \
    --exclude='*.db' \
    -cf - . | tar -C "$GLADYS_BUILD_DIR" -xf -
  if [ ! -f "$GLADYS_BUILD_DIR/static/index.html" ]; then
    mkdir -p "$GLADYS_BUILD_DIR/static"
    printf '<!doctype html><html><body>Gladys e2e</body></html>\n' >"$GLADYS_BUILD_DIR/static/index.html"
  fi
  docker build -t "$GLADYS_IMAGE" -f "$GLADYS_BUILD_DIR/docker/Dockerfile.buildx" "$GLADYS_BUILD_DIR" 2>&1 | tee "$LOG_DIR/docker-build-gladys.log"
  ok "Gladys image built"
else
  step "Use prebuilt images"
  for image in "$OPERATOR_IMAGE" "$GLADYS_IMAGE"; do
    docker image inspect "$image" >/dev/null
  done
  if [ -z "$FIXTURE_PINNED_IMAGE" ]; then
    docker image inspect "$FIXTURE_IMAGE" >/dev/null
  fi
  ok "prebuilt images found"
fi

step "Push fixture image and resolve pinned digest"
if [ -n "$FIXTURE_PINNED_IMAGE" ]; then
  PINNED_IMAGE="$FIXTURE_PINNED_IMAGE"
  ok "using pinned fixture image ${PINNED_IMAGE}"
else
  docker push "$FIXTURE_IMAGE" 2>&1 | tee "$LOG_DIR/docker-push-fixture.log"
  PINNED_IMAGE="$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$FIXTURE_IMAGE" | grep -F "${FIXTURE_REPO}@sha256:" | sed -n '1p')"
  if [ -z "$PINNED_IMAGE" ]; then
    fail "unable to resolve the pushed digest of ${FIXTURE_IMAGE} under ${FIXTURE_REPO}"
    exit 1
  fi
  ok "fixture image pinned as ${PINNED_IMAGE}"
fi

if kind get clusters 2>/dev/null | grep -x "$KIND_CLUSTER_NAME" >/dev/null; then
  fail "kind cluster \"${KIND_CLUSTER_NAME}\" already exists; delete it or use another KIND_CLUSTER_NAME"
  exit 1
fi

step "Create kind cluster ${KIND_CLUSTER_NAME}"
kind create cluster --name "$KIND_CLUSTER_NAME" --config "$KIND_CONFIG" >/dev/null
CLUSTER_CREATED=1
ok "kind cluster created"

step "Wire the local registry into the kind node containerd"
if [ "$(docker inspect -f '{{json .NetworkSettings.Networks.kind}}' "$REGISTRY_NAME")" = "null" ]; then
  docker network connect kind "$REGISTRY_NAME"
fi
REGISTRY_DIR="/etc/containerd/certs.d/localhost:${REGISTRY_PORT}"
for node in $(kind get nodes --name "$KIND_CLUSTER_NAME"); do
  docker exec "$node" mkdir -p "$REGISTRY_DIR"
  printf '[host."http://%s:5000"]\n' "$REGISTRY_NAME" | docker exec -i "$node" cp /dev/stdin "${REGISTRY_DIR}/hosts.toml"
done
ok "containerd hosts.toml written under ${REGISTRY_DIR}"

step "Load operator and Gladys images into kind"
kind load docker-image "$OPERATOR_IMAGE" --name "$KIND_CLUSTER_NAME" >/dev/null
kind load docker-image "$GLADYS_IMAGE" --name "$KIND_CLUSTER_NAME" >/dev/null
ok "operator and Gladys images loaded"

step "Install Calico CNI"
curl -fsSL "$CALICO_MANIFEST_URL" -o "$WORK_DIR/calico.yaml"
actual_sha="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$WORK_DIR/calico.yaml")"
if [ -n "$CALICO_MANIFEST_SHA256" ] && [ "$actual_sha" != "$CALICO_MANIFEST_SHA256" ]; then
  fail "calico manifest sha256 mismatch: got ${actual_sha}, expected ${CALICO_MANIFEST_SHA256}"
  exit 1
fi
k create --validate=false -f "$WORK_DIR/calico.yaml" >/dev/null
k -n kube-system rollout status daemonset/calico-node --timeout=300s >/dev/null
k -n kube-system rollout status deployment/calico-kube-controllers --timeout=300s >/dev/null
k wait --for=condition=Ready node --all --timeout=240s >/dev/null
k -n kube-system rollout status deployment/coredns --timeout=240s >/dev/null
k -n local-path-storage rollout status deployment/local-path-provisioner --timeout=240s >/dev/null
ok "Calico CNI ready, nodes Ready and cluster DNS/storage running"

step "Install Gladys Helm chart"
cat >"$WORK_DIR/values.yaml" <<EOF
gladys:
  image:
    repository: "${GLADYS_REPO}"
    tag: "${GLADYS_TAG}"
    pullPolicy: IfNotPresent
  serverPort: ${SERVER_PORT}
  service:
    port: ${SERVER_PORT}
  persistence:
    size: 1Gi
operator:
  image:
    repository: "${OPERATOR_REPO}"
    tag: "${OPERATOR_TAG}"
    pullPolicy: IfNotPresent
  replicas: 1
  leaderElection: false
integration:
  networkPolicy:
    enabled: true
    clusterPodCIDRs:
      - 192.168.0.0/16
    clusterServiceCIDRs:
      - 10.96.0.0/12
EOF
export HELM_KUBECONTEXT="kind-${KIND_CLUSTER_NAME}"
helm install "$RELEASE" "$REPO_ROOT/charts/gladys" \
  --namespace "$NAMESPACE" \
  --create-namespace \
  -f "$WORK_DIR/values.yaml" \
  --wait \
  --timeout 10m >/dev/null
ok "Helm release ${RELEASE} installed"
k -n "$NAMESPACE" rollout status "deployment/${OPERATOR_DEPLOY}" --timeout=180s >/dev/null
ok "operator deployment ready"
k -n "$NAMESPACE" rollout status "deployment/${FULLNAME}" --timeout=300s >/dev/null
wait_for "Gladys Pod Ready" 300 gladys_pod_ready
refresh_gladys_pod
wait_for "Gladys API ready" 120 gladys_api_ready
ok "Gladys Pod ${GLADYS_POD} responds on port ${SERVER_PORT}"

step "Signup first admin account and login"
SIGNUP_BODY='{"firstname":"E2E","lastname":"Admin","email":"e2e@example.com","password":"E2ePassword123!","birthdate":"1990-01-01","language":"en","role":"admin"}'
LOGIN_BODY='{"email":"e2e@example.com","password":"E2ePassword123!"}'
signup_response=""
for attempt in $(seq 1 30); do
  if signup_response="$(gladys_api POST /api/v1/signup "$SIGNUP_BODY" '' 2>/dev/null)"; then
    break
  fi
  sleep 2
done
if [ -z "$signup_response" ]; then
  fail "unable to signup on the Gladys API"
  exit 1
fi
token_from_signup="$(printf '%s' "$signup_response" | json_field access_token)"
[ -n "$token_from_signup" ] || {
  fail "signup response has no access_token"
  exit 1
}
ok "signup created the admin account"
login_and_store_token
ok "login returned an access token"

step "Install fixture integration with pinned digest"
pinned_manifest="$(python3 - "$FIXTURE_MANIFEST_PATH" "$PINNED_IMAGE" <<'PY'
import json
import sys

with open(sys.argv[1], encoding='utf-8') as handle:
    manifest = json.load(handle)
manifest["docker_image"] = sys.argv[2]
print(json.dumps(manifest))
PY
)"
install_body="$(python3 - "$PINNED_IMAGE" "$pinned_manifest" <<'PY'
import json
import sys

print(json.dumps({"docker_image": sys.argv[1], "manifest": json.loads(sys.argv[2])}))
PY
)"
install_response="$(gladys_api POST /api/v1/external_integration "$install_body" "$TOKEN")"
SELECTOR="$(printf '%s' "$install_response" | json_field selector)"
if [ "$SELECTOR" != "ext-dev-e2e-fixture" ]; then
  fail "unexpected integration selector: ${SELECTOR}"
  exit 1
fi
CR_NAME="gladys-${SELECTOR}"
HASH="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(sys.argv[1].encode()).hexdigest()[:8])' "$SELECTOR")"
ok "integration installed: selector=${SELECTOR} CR=${CR_NAME}"

wait_for "GladysIntegration CR exists" 120 cr_exists
assert_cr_contract
ok "CR contract verified (annotation, labels, pinned image, subPath, hostApiUrl)"
wait_for "integration Pod Running" 240 integration_pod_is_running
POD_NAME="$(integration_running_pod_name)"
assert_pod_contract "$POD_NAME"
ok "Pod ${POD_NAME} contract verified (labels, ownerReference)"
wait_for "CR phase Running" 120 cr_phase_is Running
assert_network_policies
ok "NetworkPolicies ${HASH} verified (ingress deny, egress rules, host API port)"
wait_for "integration status RUNNING over WebSocket" 240 integration_is_running
wait_for "integration logs expose startup line" 120 logs_contain "E2E_FIXTURE STARTED"
wait_for "fixture created its /data marker" 120 logs_contain "E2E_FIXTURE DATA created="
initial_logs="$(integration_logs)"
MARKER="$(printf '%s' "$initial_logs" | sed -n 's/.*E2E_FIXTURE DATA created=\([^ ]*\).*/\1/p' | tail -n1)"
[ -n "$MARKER" ] || {
  fail "unable to read the fixture /data marker from logs"
  exit 1
}
ok "fixture logs readable through API; /data marker=${MARKER}"

step "Stop integration"
initial_run_token="$(cr_run_token)"
gladys_api POST "/api/v1/external_integration/${SELECTOR}/stop" '' "$TOKEN" >/dev/null
wait_for "integration status STOPPED" 120 integration_is_stopped
wait_for "CR desiredState Stopped" 120 cr_desired_is Stopped
wait_for "integration Pod deleted on stop" 120 no_integration_pod
ok "integration stopped; runToken was ${initial_run_token}"

step "Start integration"
gladys_api POST "/api/v1/external_integration/${SELECTOR}/start" '' "$TOKEN" >/dev/null
wait_for "CR desiredState Running" 120 cr_desired_is Running
wait_for "runToken incremented after start" 120 cr_run_token_gt "$initial_run_token"
wait_for "integration Pod Running after start" 240 integration_pod_is_running
wait_for "integration status RUNNING after start" 240 integration_is_running
wait_for "fixture read the existing /data marker after start" 120 logs_contain "E2E_FIXTURE DATA existing=${MARKER}"
ok "integration restarted with a new runToken and kept /data"

step "Delete integration Pod manually and expect recovery"
deleted_pod="$(integration_running_pod_name)"
deleted_uid="$(k -n "$NAMESPACE" get pod "$deleted_pod" -o jsonpath='{.metadata.uid}')"
k -n "$NAMESPACE" delete pod "$deleted_pod" --wait=true >/dev/null
wait_for "integration Pod recreated after manual deletion" 240 integration_pod_is_running
recovered_pod="$(integration_running_pod_name)"
recovered_uid="$(k -n "$NAMESPACE" get pod "$recovered_pod" -o jsonpath='{.metadata.uid}')"
if [ "$deleted_uid" = "$recovered_uid" ]; then
  fail "Pod UID did not change after manual deletion"
  exit 1
fi
wait_for "integration status RUNNING after Pod recovery" 240 integration_is_running
wait_for "fixture read the existing /data marker after Pod recovery" 120 logs_contain "E2E_FIXTURE DATA existing=${MARKER}"
ok "Pod ${recovered_pod} recovered (runToken may be kept or incremented) and kept /data"

step "Delete GladysIntegration CR and restart Gladys (boot reconciliation)"
k -n "$NAMESPACE" delete gladysintegration "$CR_NAME" --wait=true >/dev/null
wait_for "GladysIntegration CR deleted by user" 120 cr_absent
wait_for "integration Pod and NetworkPolicies removed by finalizer" 120 no_integration_pod
k -n "$NAMESPACE" delete pod "$GLADYS_POD" --wait=true >/dev/null
GLADYS_POD=""
wait_for "Gladys Pod Ready after restart" 300 gladys_pod_ready
refresh_gladys_pod
wait_for "Gladys API ready after restart" 120 gladys_api_ready
login_and_store_token
wait_for "GladysIntegration CR recreated at Gladys boot" 180 cr_exists
wait_for "integration Pod Running after CR recreation" 240 integration_pod_is_running
wait_for "integration status RUNNING after CR recreation" 240 integration_is_running
wait_for "fixture read the existing /data marker after CR recreation" 120 logs_contain "E2E_FIXTURE DATA existing=${MARKER}"
ok "boot reconciliation recreated the CR (row kept in DB) and the fixture recovered"

step "Uninstall integration through Gladys API"
uninstall_response="$(gladys_api DELETE "/api/v1/external_integration/${SELECTOR}" '' "$TOKEN")"
uninstall_success="$(printf '%s' "$uninstall_response" | python3 -c 'import json,sys; print(str(json.load(sys.stdin).get("success")).lower())')"
[ "$uninstall_success" = "true" ] || {
  fail "unexpected uninstall response: ${uninstall_response}"
  exit 1
}
wait_for "CR deleted by API uninstall" 120 cr_absent
wait_for "integration Pod deleted by API uninstall" 120 no_integration_pod
wait_for "integration Secrets deleted by API uninstall" 120 no_managed_secrets
wait_for "integration /data folder deleted by API uninstall" 60 gladys_data_folder_absent
k -n "$NAMESPACE" get pvc "$PVC_NAME" >/dev/null
ok "API uninstall removed CR, Pod, Secrets and /data folder; PVC ${PVC_NAME} kept"

step "Reinstall fixture before Helm uninstall"
install_response="$(gladys_api POST /api/v1/external_integration "$install_body" "$TOKEN")"
reinstalled_selector="$(printf '%s' "$install_response" | json_field selector)"
[ "$reinstalled_selector" = "$SELECTOR" ] || {
  fail "unexpected selector after reinstall: ${reinstalled_selector}"
  exit 1
}
wait_for "recreated GladysIntegration CR exists" 120 cr_exists
wait_for "reinstalled integration Pod Running" 240 integration_pod_is_running
wait_for "reinstalled integration status RUNNING" 240 integration_is_running
ok "fixture reinstalled and RUNNING before Helm uninstall"

step "Helm uninstall (pre-delete hook deletes CRs; PVC kept)"
helm uninstall "$RELEASE" --namespace "$NAMESPACE" --wait --timeout 5m >/dev/null
wait_for "pre-delete hook removed managed CRs" 120 cr_list_empty
wait_for "integration Pod deleted during helm uninstall" 120 no_integration_pod
k -n "$NAMESPACE" get pvc "$PVC_NAME" >/dev/null
ok "Helm uninstall removed CRs/Pods; PVC ${PVC_NAME} kept"

printf '\nAll end-to-end lifecycle checks passed.\n'
