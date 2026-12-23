package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
)

const (
	testChartRelease   = "gladys"
	testChartNamespace = "gladys"
)

var yamlDocSeparator = regexp.MustCompile(`(?m)^---\s*$`)

func helmBinary(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("helm"); err == nil {
		return path
	}
	if _, err := os.Stat("/opt/homebrew/bin/helm"); err == nil {
		return "/opt/homebrew/bin/helm"
	}
	t.Fatal("helm binary not found in PATH or /opt/homebrew/bin/helm; install helm to run chart tests")
	return ""
}

func chartPath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "..", "charts", "gladys"))
	if err != nil {
		t.Fatalf("resolve chart path: %v", err)
	}
	return path
}

func runHelm(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(helmBinary(t), args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func renderChart(t *testing.T, extra ...string) string {
	t.Helper()
	args := append([]string{"template", testChartRelease, chartPath(t), "--namespace", testChartNamespace}, extra...)
	out, err := runHelm(t, args...)
	if err != nil {
		t.Fatalf("helm %v failed: %v\n%s", args, err, out)
	}
	return out
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	return s
}

func decodeObjects(t *testing.T, rendered string) []runtime.Object {
	t.Helper()
	decoder := serializer.NewCodecFactory(newScheme(t)).UniversalDeserializer()
	var objects []runtime.Object
	for _, doc := range yamlDocSeparator.Split(rendered, -1) {
		trimmed := strings.TrimSpace(doc)
		if trimmed == "" || !strings.Contains(trimmed, "apiVersion:") {
			continue
		}
		obj, _, err := decoder.Decode([]byte(trimmed), nil, nil)
		if err != nil {
			t.Fatalf("decode rendered YAML: %v\n%s", err, trimmed)
		}
		objects = append(objects, obj)
	}
	return objects
}

func assertNoForbiddenRuntime(t *testing.T, rendered string, objects []runtime.Object) {
	t.Helper()
	lowered := strings.ToLower(rendered)
	for _, forbidden := range []string{"docker.sock", "hostpath", "hostnetwork", "privileged", "fsgroup"} {
		if strings.Contains(lowered, forbidden) {
			t.Errorf("rendered chart contains forbidden %q", forbidden)
		}
	}
	for _, obj := range objects {
		switch typed := obj.(type) {
		case *appsv1.Deployment:
			assertPodSpecSafe(t, typed.Name, &typed.Spec.Template.Spec)
		case *batchv1.Job:
			assertPodSpecSafe(t, typed.Name, &typed.Spec.Template.Spec)
		}
	}
}

func assertPodSpecSafe(t *testing.T, name string, spec *corev1.PodSpec) {
	t.Helper()
	if spec.HostNetwork {
		t.Errorf("%s: hostNetwork is enabled", name)
	}
	if spec.SecurityContext != nil && spec.SecurityContext.FSGroup != nil {
		t.Errorf("%s: fsGroup must not be set", name)
	}
	for _, volume := range spec.Volumes {
		if volume.HostPath != nil {
			t.Errorf("%s: hostPath volume %q is forbidden", name, volume.Name)
		}
	}
	for _, container := range spec.Containers {
		if container.SecurityContext != nil && container.SecurityContext.Privileged != nil && *container.SecurityContext.Privileged {
			t.Errorf("%s: container %q is privileged", name, container.Name)
		}
	}
}

func deploymentNamed(t *testing.T, objects []runtime.Object, name string) *appsv1.Deployment {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*appsv1.Deployment); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("Deployment %q not found", name)
	return nil
}

func serviceNamed(t *testing.T, objects []runtime.Object, name string) *corev1.Service {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*corev1.Service); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("Service %q not found", name)
	return nil
}

func serviceAccountsOf(t *testing.T, objects []runtime.Object) map[string]*corev1.ServiceAccount {
	t.Helper()
	result := map[string]*corev1.ServiceAccount{}
	for _, obj := range objects {
		if typed, ok := obj.(*corev1.ServiceAccount); ok {
			result[typed.Name] = typed
		}
	}
	return result
}

func roleNamed(t *testing.T, objects []runtime.Object, name string) *rbacv1.Role {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*rbacv1.Role); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("Role %q not found", name)
	return nil
}

func roleBindingNamed(t *testing.T, objects []runtime.Object, name string) *rbacv1.RoleBinding {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*rbacv1.RoleBinding); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("RoleBinding %q not found", name)
	return nil
}

func clusterRoleNamed(t *testing.T, objects []runtime.Object, name string) *rbacv1.ClusterRole {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*rbacv1.ClusterRole); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("ClusterRole %q not found", name)
	return nil
}

func clusterRoleBindingNamed(t *testing.T, objects []runtime.Object, name string) *rbacv1.ClusterRoleBinding {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*rbacv1.ClusterRoleBinding); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("ClusterRoleBinding %q not found", name)
	return nil
}

func envMap(t *testing.T, container corev1.Container) map[string]corev1.EnvVar {
	t.Helper()
	result := make(map[string]corev1.EnvVar, len(container.Env))
	for _, env := range container.Env {
		result[env.Name] = env
	}
	return result
}

func requireEnvValue(t *testing.T, env map[string]corev1.EnvVar, name, want string) {
	t.Helper()
	got, ok := env[name]
	if !ok {
		t.Errorf("env %q missing", name)
		return
	}
	if got.Value != want {
		t.Errorf("env %q = %q, want %q", name, got.Value, want)
	}
}

func requireEnvFieldRef(t *testing.T, env map[string]corev1.EnvVar, name, fieldPath string) {
	t.Helper()
	got, ok := env[name]
	if !ok {
		t.Errorf("env %q missing", name)
		return
	}
	if got.ValueFrom == nil || got.ValueFrom.FieldRef == nil || got.ValueFrom.FieldRef.FieldPath != fieldPath {
		t.Errorf("env %q fieldRef = %+v, want %q", name, got.ValueFrom, fieldPath)
	}
}

func verbsFor(t *testing.T, rules []rbacv1.PolicyRule, apiGroup, resource string) []string {
	t.Helper()
	var verbs []string
	for _, rule := range rules {
		if !contains(rule.APIGroups, apiGroup) || !contains(rule.Resources, resource) {
			continue
		}
		verbs = append(verbs, rule.Verbs...)
	}
	sort.Strings(verbs)
	return verbs
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func requireVerbs(t *testing.T, rules []rbacv1.PolicyRule, apiGroup, resource string, want ...string) {
	t.Helper()
	sort.Strings(want)
	got := verbsFor(t, rules, apiGroup, resource)
	if len(got) != len(want) {
		t.Errorf("%s/%s verbs = %v, want %v", apiGroup, resource, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s/%s verbs = %v, want %v", apiGroup, resource, got, want)
			return
		}
	}
}

func assertNoBroadVerbs(t *testing.T, name string, rules []rbacv1.PolicyRule) {
	t.Helper()
	for _, rule := range rules {
		if contains(rule.Verbs, "*") || contains(rule.Verbs, "deletecollection") {
			t.Errorf("%s: broad verbs %v on %v", name, rule.Verbs, rule.Resources)
		}
	}
}

func TestDefaultValues(t *testing.T) {
	rendered := renderChart(t)
	objects := decodeObjects(t, rendered)
	assertNoForbiddenRuntime(t, rendered, objects)

	for _, obj := range objects {
		if _, ok := obj.(*networkingv1.NetworkPolicy); ok {
			t.Errorf("chart must not render NetworkPolicies; the operator owns them")
		}
		if _, ok := obj.(*networkingv1.Ingress); ok {
			t.Errorf("Ingress rendered while disabled")
		}
	}

	gladysDeployment := deploymentNamed(t, objects, "gladys")
	if gladysDeployment.Spec.Replicas == nil || *gladysDeployment.Spec.Replicas != 1 {
		t.Errorf("gladys replicas = %v, want 1", gladysDeployment.Spec.Replicas)
	}
	if gladysDeployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("gladys strategy = %q, want Recreate", gladysDeployment.Spec.Strategy.Type)
	}
	if got := gladysDeployment.Labels["app.kubernetes.io/name"]; got != "gladys" {
		t.Errorf("gladys deployment label app.kubernetes.io/name = %q", got)
	}
	if got := gladysDeployment.Spec.Template.Labels["app.kubernetes.io/name"]; got != "gladys" {
		t.Errorf("gladys pod label app.kubernetes.io/name = %q", got)
	}
	if got := gladysDeployment.Spec.Template.Spec.ServiceAccountName; got != "gladys" {
		t.Errorf("gladys serviceAccountName = %q", got)
	}
	podSpec := gladysDeployment.Spec.Template.Spec
	if podSpec.SecurityContext == nil {
		t.Fatal("gladys pod securityContext missing")
	}
	if !boolValue(podSpec.SecurityContext.RunAsNonRoot) {
		t.Errorf("gladys runAsNonRoot not true")
	}
	if podSpec.SecurityContext.RunAsUser == nil || *podSpec.SecurityContext.RunAsUser != 1000 {
		t.Errorf("gladys runAsUser = %v, want 1000", podSpec.SecurityContext.RunAsUser)
	}
	if podSpec.SecurityContext.RunAsGroup == nil || *podSpec.SecurityContext.RunAsGroup != 1000 {
		t.Errorf("gladys runAsGroup = %v, want 1000", podSpec.SecurityContext.RunAsGroup)
	}
	if podSpec.SecurityContext.FSGroup != nil {
		t.Errorf("gladys fsGroup must not be set")
	}
	if len(podSpec.Containers) != 1 {
		t.Fatalf("gladys containers = %d, want 1", len(podSpec.Containers))
	}
	container := podSpec.Containers[0]
	if container.Image != "ghcr.io/gladysassistant/gladys:5.3.8" {
		t.Errorf("gladys image = %q", container.Image)
	}
	if container.SecurityContext == nil || container.SecurityContext.AllowPrivilegeEscalation == nil || *container.SecurityContext.AllowPrivilegeEscalation {
		t.Errorf("gladys allowPrivilegeEscalation must be false")
	}
	env := envMap(t, container)
	requireEnvValue(t, env, "NODE_ENV", "production")
	requireEnvValue(t, env, "SERVER_PORT", "80")
	requireEnvValue(t, env, "TZ", "UTC")
	requireEnvValue(t, env, "SQLITE_FILE_PATH", "/var/lib/gladysassistant/gladys-production.db")
	requireEnvValue(t, env, "GLADYS_INTEGRATION_HOST_API_URL", "http://gladys.gladys.svc.cluster.local:80")
	requireEnvFieldRef(t, env, "POD_NAME", "metadata.name")
	requireEnvFieldRef(t, env, "POD_NAMESPACE", "metadata.namespace")
	if _, ok := env["GLADYS_CONTAINER_RUNTIME"]; ok {
		t.Errorf("GLADYS_CONTAINER_RUNTIME must not be set (auto-detection)")
	}
	mounted := false
	for _, mount := range container.VolumeMounts {
		if mount.MountPath == "/var/lib/gladysassistant" {
			mounted = true
		}
	}
	if !mounted {
		t.Errorf("gladys PVC is not mounted at /var/lib/gladysassistant")
	}
	claimFound := false
	for _, volume := range podSpec.Volumes {
		if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == "gladys" {
			claimFound = true
		}
	}
	if !claimFound {
		t.Errorf("gladys pod does not reference PVC %q", "gladys")
	}

	service := serviceNamed(t, objects, "gladys")
	if service.Spec.Type != corev1.ServiceTypeClusterIP {
		t.Errorf("service type = %q", service.Spec.Type)
	}
	if service.Spec.Selector["app.kubernetes.io/name"] != "gladys" {
		t.Errorf("service selector = %v", service.Spec.Selector)
	}
	if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 80 || service.Spec.Ports[0].TargetPort.IntValue() != 80 {
		t.Errorf("service ports = %+v", service.Spec.Ports)
	}

	var pvc *corev1.PersistentVolumeClaim
	for _, obj := range objects {
		if typed, ok := obj.(*corev1.PersistentVolumeClaim); ok {
			pvc = typed
		}
	}
	if pvc == nil {
		t.Fatal("PVC not rendered for default values")
	}
	if pvc.Name != "gladys" {
		t.Errorf("pvc name = %q", pvc.Name)
	}
	if len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
		t.Errorf("pvc accessModes = %v", pvc.Spec.AccessModes)
	}
	if pvc.Annotations["helm.sh/resource-policy"] != "keep" {
		t.Errorf("pvc annotations = %v, want helm.sh/resource-policy=keep", pvc.Annotations)
	}
	if pvc.Spec.StorageClassName != nil {
		t.Errorf("pvc storageClassName = %v, want unset", *pvc.Spec.StorageClassName)
	}
	if got := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != "10Gi" {
		t.Errorf("pvc storage = %s, want 10Gi", got.String())
	}

	gladysRole := roleNamed(t, objects, "gladys")
	assertNoBroadVerbs(t, "gladys Role", gladysRole.Rules)
	requireVerbs(t, gladysRole.Rules, "gladysassistant.com", "gladysintegrations", "create", "get", "list", "watch", "update", "patch", "delete")
	requireVerbs(t, gladysRole.Rules, "gladysassistant.com", "gladysintegrations/status", "get")
	requireVerbs(t, gladysRole.Rules, "", "pods", "get", "list", "watch")
	requireVerbs(t, gladysRole.Rules, "", "pods/log", "get")
	requireVerbs(t, gladysRole.Rules, "", "secrets", "get", "list", "create", "delete")
	if verbs := verbsFor(t, gladysRole.Rules, "", "pods"); contains(verbs, "create") || contains(verbs, "delete") {
		t.Errorf("gladys Role must not create/delete pods: %v", verbs)
	}
	for _, forbidden := range []string{"nodes", "networkpolicies", "persistentvolumeclaims", "leases"} {
		for _, rule := range gladysRole.Rules {
			if contains(rule.Resources, forbidden) {
				t.Errorf("gladys Role contains forbidden resource %q", forbidden)
			}
		}
	}
	binding := roleBindingNamed(t, objects, "gladys")
	if binding.RoleRef.Kind != "Role" || binding.RoleRef.Name != "gladys" {
		t.Errorf("gladys binding roleRef = %+v", binding.RoleRef)
	}
	if len(binding.Subjects) != 1 || binding.Subjects[0].Kind != "ServiceAccount" || binding.Subjects[0].Name != "gladys" || binding.Subjects[0].Namespace != testChartNamespace {
		t.Errorf("gladys binding subjects = %+v", binding.Subjects)
	}
	if _, ok := serviceAccountsOf(t, objects)["gladys"]; !ok {
		t.Errorf("gladys ServiceAccount missing")
	}

	operatorRole := roleNamed(t, objects, "gladys-operator")
	assertNoBroadVerbs(t, "operator Role", operatorRole.Rules)
	requireVerbs(t, operatorRole.Rules, "gladysassistant.com", "gladysintegrations", "get", "list", "watch", "create", "update", "patch", "delete")
	requireVerbs(t, operatorRole.Rules, "gladysassistant.com", "gladysintegrations/status", "get", "update", "patch")
	requireVerbs(t, operatorRole.Rules, "gladysassistant.com", "gladysintegrations/finalizers", "update")
	requireVerbs(t, operatorRole.Rules, "", "pods", "get", "list", "watch", "create", "update", "patch", "delete")
	requireVerbs(t, operatorRole.Rules, "", "secrets", "get")
	requireVerbs(t, operatorRole.Rules, "", "persistentvolumeclaims", "get")
	requireVerbs(t, operatorRole.Rules, "", "events", "create", "patch")
	requireVerbs(t, operatorRole.Rules, "networking.k8s.io", "networkpolicies", "get", "list", "watch", "create", "update", "patch", "delete")
	requireVerbs(t, operatorRole.Rules, "coordination.k8s.io", "leases", "get", "list", "watch", "create", "update", "patch")
	operatorBinding := roleBindingNamed(t, objects, "gladys-operator")
	if operatorBinding.RoleRef.Name != "gladys-operator" || len(operatorBinding.Subjects) != 1 || operatorBinding.Subjects[0].Name != "gladys-operator" {
		t.Errorf("operator RoleBinding = %+v", operatorBinding)
	}
	if _, ok := serviceAccountsOf(t, objects)["gladys-operator"]; !ok {
		t.Errorf("operator ServiceAccount missing")
	}
	nodeClusterRole := clusterRoleNamed(t, objects, "gladys-operator-node-reader")
	requireVerbs(t, nodeClusterRole.Rules, "", "nodes", "get", "list", "watch")
	if len(nodeClusterRole.Rules) != 1 {
		t.Errorf("node ClusterRole must only grant nodes: %+v", nodeClusterRole.Rules)
	}
	nodeBinding := clusterRoleBindingNamed(t, objects, "gladys-operator-node-reader")
	if nodeBinding.RoleRef.Kind != "ClusterRole" || nodeBinding.RoleRef.Name != "gladys-operator-node-reader" {
		t.Errorf("node ClusterRoleBinding roleRef = %+v", nodeBinding.RoleRef)
	}
	if len(nodeBinding.Subjects) != 1 || nodeBinding.Subjects[0].Name != "gladys-operator" || nodeBinding.Subjects[0].Namespace != testChartNamespace {
		t.Errorf("node ClusterRoleBinding subjects = %+v", nodeBinding.Subjects)
	}

	operatorDeployment := deploymentNamed(t, objects, "gladys-operator")
	if operatorDeployment.Spec.Replicas == nil || *operatorDeployment.Spec.Replicas != 2 {
		t.Errorf("operator replicas = %v, want 2", operatorDeployment.Spec.Replicas)
	}
	if operatorDeployment.Spec.Template.Spec.ServiceAccountName != "gladys-operator" {
		t.Errorf("operator serviceAccountName = %q", operatorDeployment.Spec.Template.Spec.ServiceAccountName)
	}
	manager := operatorDeployment.Spec.Template.Spec.Containers[0]
	if manager.Image != "ghcr.io/yub0/gladys-operator:0.1.0" {
		t.Errorf("operator image = %q", manager.Image)
	}
	if len(manager.Args) != 1 || manager.Args[0] != "--leader-elect=true" {
		t.Errorf("operator args = %v", manager.Args)
	}
	operatorEnv := envMap(t, manager)
	requireEnvFieldRef(t, operatorEnv, "WATCH_NAMESPACE", "metadata.namespace")
	requireEnvValue(t, operatorEnv, "PVC_NAME", "gladys")
	requireEnvValue(t, operatorEnv, "CLUSTER_POD_CIDRS", "10.244.0.0/16")
	requireEnvValue(t, operatorEnv, "CLUSTER_SERVICE_CIDRS", "10.96.0.0/12")
	requireEnvValue(t, operatorEnv, "NETWORK_POLICY_ENABLED", "true")

	job := jobNamed(t, objects, "gladys-pre-delete-cleanup")
	if job.Annotations["helm.sh/hook"] != "pre-delete" {
		t.Errorf("hook job hook annotation = %q", job.Annotations["helm.sh/hook"])
	}
	if job.Annotations["helm.sh/hook-weight"] == "" {
		t.Errorf("hook job hook-weight annotation missing")
	}
	if job.Annotations["helm.sh/hook-delete-policy"] != "before-hook-creation,hook-succeeded" {
		t.Errorf("hook job delete policy = %q", job.Annotations["helm.sh/hook-delete-policy"])
	}
	cleanup := job.Spec.Template.Spec.Containers[0]
	if cleanup.Image != "registry.k8s.io/kubectl:v1.32.3" {
		t.Errorf("hook job image = %q", cleanup.Image)
	}
	hookPodSpec := job.Spec.Template.Spec
	if hookPodSpec.SecurityContext == nil {
		t.Fatal("hook pod securityContext missing")
	}
	if !boolValue(hookPodSpec.SecurityContext.RunAsNonRoot) {
		t.Errorf("hook runAsNonRoot not true")
	}
	if hookPodSpec.SecurityContext.RunAsUser == nil || *hookPodSpec.SecurityContext.RunAsUser == 0 {
		t.Errorf("hook runAsUser must be an explicit non-root uid, got %v", hookPodSpec.SecurityContext.RunAsUser)
	}
	if hookPodSpec.SecurityContext.RunAsGroup == nil || *hookPodSpec.SecurityContext.RunAsGroup == 0 {
		t.Errorf("hook runAsGroup must be an explicit non-root gid, got %v", hookPodSpec.SecurityContext.RunAsGroup)
	}
	if len(cleanup.Command) != 1 || cleanup.Command[0] != "/bin/kubectl" {
		t.Errorf("hook job command = %v, want [/bin/kubectl] (distroless image has no shell)", cleanup.Command)
	}
	wantArgs := []string{
		"delete",
		"gladysintegrations.gladysassistant.com",
		"-n",
		testChartNamespace,
		"-l",
		"gladysassistant.com/managed-by=gladys",
		"--wait",
		"--timeout=120s",
	}
	if strings.Join(cleanup.Args, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("hook job args = %v, want %v", cleanup.Args, wantArgs)
	}
	command := strings.Join(append(append([]string{}, cleanup.Command...), cleanup.Args...), " ")
	if strings.Contains(command, "persistentvolumeclaim") || strings.Contains(command, "pvc") {
		t.Errorf("hook job must not touch the PVC: %q", command)
	}
	if job.Spec.Template.Spec.ServiceAccountName != "gladys-pre-delete-cleanup" {
		t.Errorf("hook job serviceAccountName = %q", job.Spec.Template.Spec.ServiceAccountName)
	}
	hookPodLabels := job.Spec.Template.Labels
	if hookPodLabels["app.kubernetes.io/name"] == "gladys" {
		t.Errorf("hook job Pod must not use the Gladys Service selector labels: %v", hookPodLabels)
	}
	if hookPodLabels["app.kubernetes.io/name"] != "gladys-pre-delete-cleanup" || hookPodLabels["app.kubernetes.io/instance"] != testChartRelease {
		t.Errorf("hook job Pod labels = %v", hookPodLabels)
	}
	hookRole := roleNamed(t, objects, "gladys-pre-delete-cleanup")
	if hookRole.Annotations["helm.sh/hook"] != "pre-delete" {
		t.Errorf("hook Role hook annotation = %q", hookRole.Annotations["helm.sh/hook"])
	}
	requireVerbs(t, hookRole.Rules, "gladysassistant.com", "gladysintegrations", "get", "list", "delete")
	if len(hookRole.Rules) != 1 {
		t.Errorf("hook Role must only grant gladysintegrations: %+v", hookRole.Rules)
	}
	hookBinding := roleBindingNamed(t, objects, "gladys-pre-delete-cleanup")
	if hookBinding.Annotations["helm.sh/hook"] != "pre-delete" || hookBinding.RoleRef.Name != "gladys-pre-delete-cleanup" {
		t.Errorf("hook RoleBinding = %+v", hookBinding)
	}
	hookSA, ok := serviceAccountsOf(t, objects)["gladys-pre-delete-cleanup"]
	if !ok {
		t.Errorf("hook ServiceAccount missing")
	} else if hookSA.Annotations["helm.sh/hook"] != "pre-delete" {
		t.Errorf("hook ServiceAccount hook annotation = %q", hookSA.Annotations["helm.sh/hook"])
	}
}

func TestIngressValues(t *testing.T) {
	rendered := renderChart(t,
		"--set", "gladys.ingress.enabled=true",
		"--set", "gladys.ingress.host=gladys.example.com",
		"--set", "gladys.ingress.className=nginx",
		"--set", "gladys.ingress.tls[0].secretName=gladys-tls",
		"--set", "gladys.ingress.tls[0].hosts[0]=gladys.example.com",
	)
	objects := decodeObjects(t, rendered)
	assertNoForbiddenRuntime(t, rendered, objects)

	var ingress *networkingv1.Ingress
	for _, obj := range objects {
		if typed, ok := obj.(*networkingv1.Ingress); ok {
			ingress = typed
		}
	}
	if ingress == nil {
		t.Fatal("Ingress not rendered while enabled")
	}
	if ingress.Name != "gladys" {
		t.Errorf("ingress name = %q", ingress.Name)
	}
	if ingress.Spec.IngressClassName == nil || *ingress.Spec.IngressClassName != "nginx" {
		t.Errorf("ingressClassName = %v", ingress.Spec.IngressClassName)
	}
	if len(ingress.Spec.TLS) != 1 || ingress.Spec.TLS[0].SecretName != "gladys-tls" || len(ingress.Spec.TLS[0].Hosts) != 1 || ingress.Spec.TLS[0].Hosts[0] != "gladys.example.com" {
		t.Errorf("ingress tls = %+v", ingress.Spec.TLS)
	}
	if len(ingress.Spec.Rules) != 1 || ingress.Spec.Rules[0].Host != "gladys.example.com" {
		t.Errorf("ingress rules = %+v", ingress.Spec.Rules)
	}
	paths := ingress.Spec.Rules[0].HTTP.Paths
	if len(paths) != 1 || paths[0].Backend.Service == nil || paths[0].Backend.Service.Name != "gladys" || paths[0].Backend.Service.Port.Number != 80 {
		t.Errorf("ingress backend = %+v", paths)
	}
}

func TestExistingClaimValues(t *testing.T) {
	rendered := renderChart(t, "--set", "gladys.persistence.existingClaim=shared-data")
	objects := decodeObjects(t, rendered)
	assertNoForbiddenRuntime(t, rendered, objects)

	for _, obj := range objects {
		if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
			t.Errorf("PVC must not be rendered when existingClaim is set")
		}
	}
	gladysDeployment := deploymentNamed(t, objects, "gladys")
	claimName := ""
	for _, volume := range gladysDeployment.Spec.Template.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil {
			claimName = volume.PersistentVolumeClaim.ClaimName
		}
	}
	if claimName != "shared-data" {
		t.Errorf("gladys claimName = %q, want shared-data", claimName)
	}
	operatorDeployment := deploymentNamed(t, objects, "gladys-operator")
	env := envMap(t, operatorDeployment.Spec.Template.Spec.Containers[0])
	requireEnvValue(t, env, "PVC_NAME", "shared-data")
}

func TestCustomValuesAndNetworkPolicyDisabled(t *testing.T) {
	rendered := renderChart(t,
		"--set", "gladys.serverPort=1443",
		"--set", "gladys.timezone=Europe/Paris",
		"--set", "gladys.integrationHostApiUrl=http://gladys.internal.example",
		"--set", "gladys.service.port=1443",
		"--set", "gladys.persistence.storageClass=fast",
		"--set", "gladys.persistence.accessMode=ReadWriteMany",
		"--set", "integration.networkPolicy.enabled=false",
		"--set", "integration.networkPolicy.clusterPodCIDRs={10.0.0.0/8,172.16.0.0/12}",
		"--set", "integration.networkPolicy.clusterServiceCIDRs={10.96.0.0/12}",
		"--set", "operator.replicas=3",
		"--set", "operator.leaderElection=false",
	)
	objects := decodeObjects(t, rendered)
	assertNoForbiddenRuntime(t, rendered, objects)

	gladysDeployment := deploymentNamed(t, objects, "gladys")
	container := gladysDeployment.Spec.Template.Spec.Containers[0]
	if container.Ports[0].ContainerPort != 1443 {
		t.Errorf("containerPort = %d, want 1443", container.Ports[0].ContainerPort)
	}
	env := envMap(t, container)
	requireEnvValue(t, env, "SERVER_PORT", "1443")
	requireEnvValue(t, env, "TZ", "Europe/Paris")
	requireEnvValue(t, env, "GLADYS_INTEGRATION_HOST_API_URL", "http://gladys.internal.example")

	service := serviceNamed(t, objects, "gladys")
	if service.Spec.Ports[0].Port != 1443 || service.Spec.Ports[0].TargetPort.IntValue() != 1443 {
		t.Errorf("service ports = %+v", service.Spec.Ports)
	}

	var pvc *corev1.PersistentVolumeClaim
	for _, obj := range objects {
		if typed, ok := obj.(*corev1.PersistentVolumeClaim); ok {
			pvc = typed
		}
	}
	if pvc == nil {
		t.Fatal("PVC not rendered")
	}
	if len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteMany {
		t.Errorf("pvc accessModes = %v", pvc.Spec.AccessModes)
	}
	if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "fast" {
		t.Errorf("pvc storageClassName = %v, want fast", pvc.Spec.StorageClassName)
	}

	operatorDeployment := deploymentNamed(t, objects, "gladys-operator")
	if *operatorDeployment.Spec.Replicas != 3 {
		t.Errorf("operator replicas = %d, want 3", *operatorDeployment.Spec.Replicas)
	}
	manager := operatorDeployment.Spec.Template.Spec.Containers[0]
	if len(manager.Args) != 1 || manager.Args[0] != "--leader-elect=false" {
		t.Errorf("operator args = %v", manager.Args)
	}
	operatorEnv := envMap(t, manager)
	requireEnvValue(t, operatorEnv, "CLUSTER_POD_CIDRS", "10.0.0.0/8,172.16.0.0/12")
	requireEnvValue(t, operatorEnv, "CLUSTER_SERVICE_CIDRS", "10.96.0.0/12")
	requireEnvValue(t, operatorEnv, "NETWORK_POLICY_ENABLED", "false")
}

func TestMatchingCustomServerPort(t *testing.T) {
	rendered := renderChart(t,
		"--set", "gladys.serverPort=1443",
		"--set", "gladys.service.port=1443",
	)
	objects := decodeObjects(t, rendered)
	assertNoForbiddenRuntime(t, rendered, objects)

	gladysDeployment := deploymentNamed(t, objects, "gladys")
	container := gladysDeployment.Spec.Template.Spec.Containers[0]
	if container.Ports[0].ContainerPort != 1443 {
		t.Errorf("containerPort = %d, want 1443", container.Ports[0].ContainerPort)
	}
	env := envMap(t, container)
	requireEnvValue(t, env, "SERVER_PORT", "1443")
	requireEnvValue(t, env, "GLADYS_INTEGRATION_HOST_API_URL", "http://gladys.gladys.svc.cluster.local:1443")

	service := serviceNamed(t, objects, "gladys")
	if service.Spec.Ports[0].Port != 1443 || service.Spec.Ports[0].TargetPort.IntValue() != 1443 {
		t.Errorf("service ports = %+v", service.Spec.Ports)
	}

	operatorEnv := envMap(t, deploymentNamed(t, objects, "gladys-operator").Spec.Template.Spec.Containers[0])
	requireEnvValue(t, operatorEnv, "PVC_NAME", "gladys")
	requireEnvValue(t, operatorEnv, "NETWORK_POLICY_ENABLED", "true")
}

func TestMismatchedServiceAndServerPortFails(t *testing.T) {
	args := []string{"template", testChartRelease, chartPath(t), "--namespace", testChartNamespace, "--set", "gladys.serverPort=1443"}
	out, err := runHelm(t, args...)
	if err == nil {
		t.Fatalf("helm template succeeded with mismatched service.port and serverPort")
	}
	for _, fragment := range []string{"gladys.service.port", "gladys.serverPort", "must equal"} {
		if !strings.Contains(out, fragment) {
			t.Errorf("error output missing %q:\n%s", fragment, out)
		}
	}
}

func TestInvalidSchemaValues(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"replicas 2", []string{"--set", "gladys.replicas=2"}},
		{"accessMode invalid", []string{"--set", "gladys.persistence.accessMode=ReadWriteOncee"}},
		{"serverPort out of range", []string{"--set", "gladys.serverPort=70000"}},
		{"service port zero", []string{"--set", "gladys.service.port=0"}},
		{"persistence size invalid", []string{"--set", "gladys.persistence.size=ten"}},
		{"operator replicas zero", []string{"--set", "operator.replicas=0"}},
		{"service type invalid", []string{"--set", "gladys.service.type=ExternalName"}},
		{"pullPolicy invalid", []string{"--set", "gladys.image.pullPolicy=Sometimes"}},
		{"networkPolicy enabled wrong type", []string{"--set", "integration.networkPolicy.enabled=maybe"}},
		{"kubectl image empty", []string{"--set-string", "hooks.kubectlImage="}},
		{"tls entry without secretName", []string{"--set", "gladys.ingress.enabled=true", "--set", "gladys.ingress.tls[0].hosts[0]=gladys.example.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"template", testChartRelease, chartPath(t), "--namespace", testChartNamespace}, tc.args...)
			out, err := runHelm(t, args...)
			if err == nil {
				t.Fatalf("helm template succeeded with invalid values: %v", tc.args)
			}
			if !strings.Contains(out, "values don't meet the specifications of the schema") {
				t.Errorf("unexpected error output: %s", out)
			}
		})
	}
}

func TestChartLints(t *testing.T) {
	out, err := runHelm(t, "lint", chartPath(t))
	if err != nil {
		t.Fatalf("helm lint failed: %v\n%s", err, out)
	}
}

func TestCRDIsByteIdentical(t *testing.T) {
	chartCRD, err := os.ReadFile(filepath.Join(chartPath(t), "crds", "gladysassistant.com_gladysintegrations.yaml"))
	if err != nil {
		t.Fatalf("read chart CRD: %v", err)
	}
	sourceCRD, err := os.ReadFile(filepath.Join("..", "..", "config", "crd", "bases", "gladysassistant.com_gladysintegrations.yaml"))
	if err != nil {
		t.Fatalf("read operator generated CRD: %v", err)
	}
	if string(chartCRD) != string(sourceCRD) {
		t.Fatalf("chart CRD differs from operator/config/crd/bases/gladysassistant.com_gladysintegrations.yaml")
	}
	if !strings.Contains(string(chartCRD), "name: gladysintegrations.gladysassistant.com") {
		t.Errorf("CRD does not define gladysintegrations.gladysassistant.com")
	}

	rendered := renderChart(t, "--include-crds")
	if !strings.Contains(rendered, "kind: CustomResourceDefinition") {
		t.Errorf("helm template --include-crds did not render the CRD")
	}
}

func jobNamed(t *testing.T, objects []runtime.Object, name string) *batchv1.Job {
	t.Helper()
	for _, obj := range objects {
		if typed, ok := obj.(*batchv1.Job); ok && typed.Name == name {
			return typed
		}
	}
	t.Fatalf("Job %q not found", name)
	return nil
}

func boolValue(value *bool) bool {
	return value != nil && *value
}
