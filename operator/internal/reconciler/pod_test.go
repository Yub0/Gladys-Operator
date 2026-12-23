package reconciler

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
)

func testIntegration() *gladysv1alpha1.GladysIntegration {
	return &gladysv1alpha1.GladysIntegration{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "gladys-ext-demo",
			Namespace: "gladys",
			UID:       types.UID("cr-uid"),
		},
		Spec: gladysv1alpha1.GladysIntegrationSpec{
			Selector:        "ext-demo",
			Image:           "ghcr.io/example/demo@sha256:abc",
			ImagePullPolicy: corev1.PullIfNotPresent,
			ImagePullSecrets: []corev1.LocalObjectReference{
				{Name: "ignored-in-v1"},
			},
			Timezone:   "Europe/Paris",
			HostAPIURL: "http://gladys.gladys.svc.cluster.local:1443",
			Env: []gladysv1alpha1.EnvVar{
				{Name: "LOG_LEVEL", Value: "debug"},
			},
			Auth: gladysv1alpha1.Auth{SecretName: "gladys-token-ext-demo", Key: "token"},
			Resources: gladysv1alpha1.Resources{
				Memory: "128Mi",
				CPU:    "250m",
			},
			Security:     gladysv1alpha1.Security{ReadOnlyRootFilesystem: true},
			DesiredState: gladysv1alpha1.DesiredStateRunning,
			RunToken:     3,
			Storage:      gladysv1alpha1.Storage{SubPath: "external-integrations/ext-demo"},
		},
	}
}

func TestIntegrationHashAndLabels(t *testing.T) {
	hash := IntegrationHash("ext-demo")
	if len(hash) != 8 {
		t.Fatalf("hash length = %d, want 8", len(hash))
	}
	if strings.ToLower(hash) != hash {
		t.Fatalf("hash %q is not lowercase", hash)
	}
	if hash != IntegrationHash("ext-demo") {
		t.Fatalf("hash is not deterministic")
	}
	if hash == IntegrationHash("ext-other") {
		t.Fatalf("different selectors collided")
	}

	labels := PodLabels("ext-demo", 7)
	if labels[ManagedByLabel] != ManagedByValue {
		t.Errorf("managed-by = %q", labels[ManagedByLabel])
	}
	if labels[IntegrationHashLabel] != hash {
		t.Errorf("integration-hash = %q, want %q", labels[IntegrationHashLabel], hash)
	}
	if labels[IntegrationLabel] != "ext-demo" {
		t.Errorf("integration = %q, want ext-demo", labels[IntegrationLabel])
	}
	if labels[RunTokenLabel] != "7" {
		t.Errorf("run-token = %q, want 7", labels[RunTokenLabel])
	}

	longSelector := strings.Repeat("a", 64)
	longLabels := BaseLabels(longSelector)
	if _, ok := longLabels[IntegrationLabel]; ok {
		t.Fatalf("long selector must not be placed in integration label")
	}
	if longLabels[IntegrationHashLabel] != IntegrationHash(longSelector) {
		t.Fatalf("long selector hash missing")
	}

	for _, invalid := range []string{"-dash", "dash-", "space here", "a/b", strings.Repeat("a", 64)} {
		if IsValidLabelValue(invalid) {
			t.Errorf("IsValidLabelValue(%q) = true, want false", invalid)
		}
	}
	for _, valid := range []string{"", "a", "ext-demo", "Ext_1.2", strings.Repeat("a", 63)} {
		if !IsValidLabelValue(valid) {
			t.Errorf("IsValidLabelValue(%q) = false, want true", valid)
		}
	}
}

func TestPodName(t *testing.T) {
	if got := PodName("gladys-ext-demo", 4); got != "gladys-ext-demo-main-4" {
		t.Fatalf("PodName = %q", got)
	}

	longName := strings.Repeat("a", 253)
	name := PodName(longName, 12)
	if len(name) > maxKubernetesNameLength {
		t.Fatalf("long pod name length = %d, want <= %d", len(name), maxKubernetesNameLength)
	}
	if !strings.Contains(name, "-") {
		t.Fatalf("long pod name %q lacks hash suffix", name)
	}
	if strings.HasPrefix(name, "--") || strings.HasSuffix(name, "-") {
		t.Fatalf("long pod name %q is not DNS-1123", name)
	}
	if PodName(longName, 12) != name {
		t.Fatalf("long pod name is not deterministic")
	}

	otherLong := strings.Repeat("a", 252) + "b"
	if PodName(otherLong, 12) == name {
		t.Fatalf("two long CR names collided on the same pod name")
	}
	if PodName(longName, 13) == name {
		t.Fatalf("different run tokens collided on the same pod name")
	}
}

func TestBuildPodSpec(t *testing.T) {
	cr := testIntegration()
	cfg := Config{PVCName: "gladys-data"}
	pod, err := BuildPod(cr, cfg)
	if err != nil {
		t.Fatalf("BuildPod error: %v", err)
	}

	if pod.Name != "gladys-ext-demo-main-3" || pod.Namespace != "gladys" {
		t.Errorf("pod identity = %s/%s", pod.Namespace, pod.Name)
	}
	if pod.Labels[ManagedByLabel] != ManagedByValue ||
		pod.Labels[IntegrationHashLabel] != IntegrationHash("ext-demo") ||
		pod.Labels[IntegrationLabel] != "ext-demo" ||
		pod.Labels[RunTokenLabel] != "3" {
		t.Errorf("pod labels = %v", pod.Labels)
	}
	if len(pod.OwnerReferences) != 1 {
		t.Fatalf("ownerReferences = %v", pod.OwnerReferences)
	}
	owner := pod.OwnerReferences[0]
	if owner.APIVersion != gladysv1alpha1.GroupVersion.String() ||
		owner.Kind != "GladysIntegration" ||
		owner.Name != cr.Name ||
		owner.UID != cr.UID ||
		owner.Controller == nil || !*owner.Controller ||
		owner.BlockOwnerDeletion == nil || !*owner.BlockOwnerDeletion {
		t.Errorf("ownerReference = %+v", owner)
	}

	if pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Errorf("restartPolicy = %q", pod.Spec.RestartPolicy)
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Errorf("automountServiceAccountToken must be false")
	}
	if pod.Spec.TerminationGracePeriodSeconds == nil || *pod.Spec.TerminationGracePeriodSeconds != 10 {
		t.Errorf("terminationGracePeriodSeconds = %v", pod.Spec.TerminationGracePeriodSeconds)
	}
	if pod.Spec.SecurityContext == nil || pod.Spec.SecurityContext.SeccompProfile == nil ||
		pod.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("pod securityContext = %+v", pod.Spec.SecurityContext)
	}
	if pod.Spec.ImagePullSecrets != nil {
		t.Errorf("imagePullSecrets must be ignored in v1")
	}

	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("containers = %d, want 1", len(pod.Spec.Containers))
	}
	container := pod.Spec.Containers[0]
	if container.Name != "main" || container.Image != cr.Spec.Image || container.ImagePullPolicy != corev1.PullIfNotPresent {
		t.Errorf("container identity = %+v", container)
	}
	security := container.SecurityContext
	if security == nil ||
		security.ReadOnlyRootFilesystem == nil || !*security.ReadOnlyRootFilesystem ||
		security.AllowPrivilegeEscalation == nil || *security.AllowPrivilegeEscalation ||
		security.Privileged == nil || *security.Privileged ||
		security.Capabilities == nil || len(security.Capabilities.Drop) != 1 || security.Capabilities.Drop[0] != "ALL" {
		t.Errorf("container securityContext = %+v", security)
	}

	wantMemory := resource.MustParse("128Mi")
	wantCPU := resource.MustParse("250m")
	for _, list := range []corev1.ResourceList{container.Resources.Requests, container.Resources.Limits} {
		memory := list[corev1.ResourceMemory]
		cpu := list[corev1.ResourceCPU]
		if memory.Cmp(wantMemory) != 0 || cpu.Cmp(wantCPU) != 0 {
			t.Errorf("resources = %v", list)
		}
	}

	env := map[string]corev1.EnvVar{}
	for _, entry := range container.Env {
		env[entry.Name] = entry
	}
	if env["LOG_LEVEL"].Value != "debug" {
		t.Errorf("spec env missing: %v", container.Env)
	}
	if env["GLADYS_HOST_API_URL"].Value != cr.Spec.HostAPIURL {
		t.Errorf("GLADYS_HOST_API_URL = %q", env["GLADYS_HOST_API_URL"].Value)
	}
	if env["GLADYS_INTEGRATION_SELECTOR"].Value != "ext-demo" {
		t.Errorf("GLADYS_INTEGRATION_SELECTOR = %q", env["GLADYS_INTEGRATION_SELECTOR"].Value)
	}
	if env["TZ"].Value != "Europe/Paris" {
		t.Errorf("TZ = %q", env["TZ"].Value)
	}
	token := env["GLADYS_INTEGRATION_TOKEN"]
	if token.ValueFrom == nil || token.ValueFrom.SecretKeyRef == nil ||
		token.ValueFrom.SecretKeyRef.Name != "gladys-token-ext-demo" ||
		token.ValueFrom.SecretKeyRef.Key != "token" {
		t.Errorf("token env = %+v", token)
	}

	var dataMount, tmpMount *corev1.VolumeMount
	for i := range container.VolumeMounts {
		switch container.VolumeMounts[i].Name {
		case "data":
			dataMount = &container.VolumeMounts[i]
		case "tmp":
			tmpMount = &container.VolumeMounts[i]
		}
	}
	if dataMount == nil || dataMount.MountPath != "/data" || dataMount.SubPath != "external-integrations/ext-demo" {
		t.Errorf("data mount = %+v", dataMount)
	}
	if tmpMount == nil || tmpMount.MountPath != "/tmp" {
		t.Errorf("tmp mount = %+v", tmpMount)
	}

	var pvcVolume, tmpVolume *corev1.Volume
	for i := range pod.Spec.Volumes {
		switch pod.Spec.Volumes[i].Name {
		case "data":
			pvcVolume = &pod.Spec.Volumes[i]
		case "tmp":
			tmpVolume = &pod.Spec.Volumes[i]
		}
	}
	if pvcVolume == nil || pvcVolume.PersistentVolumeClaim == nil || pvcVolume.PersistentVolumeClaim.ClaimName != "gladys-data" {
		t.Errorf("data volume = %+v", pvcVolume)
	}
	if tmpVolume == nil || tmpVolume.EmptyDir == nil || tmpVolume.EmptyDir.Medium != corev1.StorageMediumMemory ||
		tmpVolume.EmptyDir.SizeLimit == nil || tmpVolume.EmptyDir.SizeLimit.Cmp(resource.MustParse("64Mi")) != 0 {
		t.Errorf("tmp volume = %+v", tmpVolume)
	}
}

func TestBuildPodDefaults(t *testing.T) {
	cr := testIntegration()
	cr.Spec.Resources = gladysv1alpha1.Resources{}
	cr.Spec.Timezone = ""
	cr.Spec.ImagePullPolicy = ""
	cr.Spec.Security.ReadOnlyRootFilesystem = false
	pod, err := BuildPod(cr, Config{PVCName: "gladys-data"})
	if err != nil {
		t.Fatalf("BuildPod error: %v", err)
	}
	container := pod.Spec.Containers[0]
	if container.ImagePullPolicy != corev1.PullIfNotPresent {
		t.Errorf("default imagePullPolicy = %q", container.ImagePullPolicy)
	}
	if container.SecurityContext.ReadOnlyRootFilesystem == nil || *container.SecurityContext.ReadOnlyRootFilesystem {
		t.Errorf("readOnlyRootFilesystem = %v, want false from spec", container.SecurityContext.ReadOnlyRootFilesystem)
	}
	if got := container.Resources.Limits[corev1.ResourceMemory]; got.Cmp(resource.MustParse("256Mi")) != 0 {
		t.Errorf("default memory = %v", got)
	}
	if got := container.Resources.Limits[corev1.ResourceCPU]; got.Cmp(resource.MustParse("500m")) != 0 {
		t.Errorf("default cpu = %v", got)
	}
	env := map[string]string{}
	for _, entry := range container.Env {
		if entry.Name == "TZ" {
			env[entry.Name] = entry.Value
		}
	}
	if env["TZ"] != "UTC" {
		t.Errorf("default TZ = %q, want UTC", env["TZ"])
	}
}

func TestBuildPodErrors(t *testing.T) {
	cr := testIntegration()
	if _, err := BuildPod(cr, Config{}); err == nil || !strings.Contains(err.Error(), "PVC_NAME") {
		t.Fatalf("expected PVC_NAME error, got %v", err)
	}
	cr.Spec.Resources.Memory = "not-a-quantity"
	if _, err := BuildPod(cr, Config{PVCName: "gladys-data"}); err == nil || !strings.Contains(err.Error(), "resources.memory") {
		t.Fatalf("expected memory error, got %v", err)
	}
	cr = testIntegration()
	cr.Spec.Resources.CPU = "not-a-quantity"
	if _, err := BuildPod(cr, Config{PVCName: "gladys-data"}); err == nil || !strings.Contains(err.Error(), "resources.cpu") {
		t.Fatalf("expected cpu error, got %v", err)
	}
}

func TestFakeClientSchemeSupportsOwnerRef(t *testing.T) {
	cr := testIntegration()
	s := scheme.Scheme
	if err := gladysv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	client := fake.NewClientBuilder().WithScheme(s).WithObjects(cr).Build()
	if err := client.Get(t.Context(), types.NamespacedName{Namespace: cr.Namespace, Name: cr.Name}, &gladysv1alpha1.GladysIntegration{}); err != nil {
		t.Fatalf("get CR: %v", err)
	}
}
