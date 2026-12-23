package reconciler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
)

const (
	ManagedByLabel       = "gladysassistant.com/managed-by"
	ManagedByValue       = "gladys"
	IntegrationHashLabel = "gladysassistant.com/integration-hash"
	IntegrationLabel     = "gladysassistant.com/integration"
	RunTokenLabel        = "gladysassistant.com/run-token"
	Finalizer            = "gladysassistant.com/integration-cleanup"

	MainContainerName = "main"

	DefaultMemory = "256Mi"
	DefaultCPU    = "500m"
	TmpSizeLimit  = "64Mi"

	maxKubernetesNameLength = 253
	maxLabelValueLength     = 63
)

func IsValidLabelValue(value string) bool {
	if len(value) > maxLabelValueLength {
		return false
	}
	if value == "" {
		return true
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if isAlphanumeric(c) || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return isAlphanumeric(value[0]) && isAlphanumeric(value[len(value)-1])
}

func isAlphanumeric(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

type Config struct {
	PVCName              string
	ClusterPodCIDRs      []string
	ClusterServiceCIDRs  []string
	NetworkPolicyEnabled bool
}

func IntegrationHash(selector string) string {
	sum := sha256.Sum256([]byte(selector))
	return hex.EncodeToString(sum[:])[:8]
}

func PodName(crName string, runToken int64) string {
	suffix := fmt.Sprintf("-main-%d", runToken)
	candidate := crName + suffix
	if len(candidate) <= maxKubernetesNameLength {
		return candidate
	}
	sum := sha256.Sum256([]byte(candidate))
	hash := hex.EncodeToString(sum[:])[:8]
	maxBase := maxKubernetesNameLength - len(hash) - 1
	base := strings.TrimRight(crName[:min(len(crName), maxBase)], "-.")
	if base == "" {
		return hash
	}
	return base + "-" + hash
}

func BaseLabels(selector string) map[string]string {
	labels := map[string]string{
		ManagedByLabel:       ManagedByValue,
		IntegrationHashLabel: IntegrationHash(selector),
	}
	if IsValidLabelValue(selector) && selector != "" {
		labels[IntegrationLabel] = selector
	}
	return labels
}

func PodLabels(selector string, runToken int64) map[string]string {
	labels := BaseLabels(selector)
	labels[RunTokenLabel] = strconv.FormatInt(runToken, 10)
	return labels
}

func OwnerReference(cr *gladysv1alpha1.GladysIntegration) metav1.OwnerReference {
	return *metav1.NewControllerRef(cr, gladysv1alpha1.GroupVersion.WithKind("GladysIntegration"))
}

func BuildPod(cr *gladysv1alpha1.GladysIntegration, cfg Config) (*corev1.Pod, error) {
	if cfg.PVCName == "" {
		return nil, fmt.Errorf("PVC_NAME is not configured")
	}

	memory := cr.Spec.Resources.Memory
	if memory == "" {
		memory = DefaultMemory
	}
	cpu := cr.Spec.Resources.CPU
	if cpu == "" {
		cpu = DefaultCPU
	}
	memoryQuantity, err := resource.ParseQuantity(memory)
	if err != nil {
		return nil, fmt.Errorf("invalid resources.memory %q: %w", memory, err)
	}
	cpuQuantity, err := resource.ParseQuantity(cpu)
	if err != nil {
		return nil, fmt.Errorf("invalid resources.cpu %q: %w", cpu, err)
	}

	pullPolicy := cr.Spec.ImagePullPolicy
	if pullPolicy == "" {
		pullPolicy = corev1.PullIfNotPresent
	}
	timezone := cr.Spec.Timezone
	if timezone == "" {
		timezone = "UTC"
	}

	env := make([]corev1.EnvVar, 0, len(cr.Spec.Env)+4)
	for _, entry := range cr.Spec.Env {
		env = append(env, corev1.EnvVar{Name: entry.Name, Value: entry.Value})
	}
	env = append(env,
		corev1.EnvVar{Name: "GLADYS_HOST_API_URL", Value: cr.Spec.HostAPIURL},
		corev1.EnvVar{Name: "GLADYS_INTEGRATION_SELECTOR", Value: cr.Spec.Selector},
		corev1.EnvVar{Name: "TZ", Value: timezone},
		corev1.EnvVar{
			Name: "GLADYS_INTEGRATION_TOKEN",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: cr.Spec.Auth.SecretName},
					Key:                  cr.Spec.Auth.Key,
				},
			},
		},
	)

	tmpSize := resource.MustParse(TmpSizeLimit)
	requests := corev1.ResourceList{
		corev1.ResourceMemory: memoryQuantity,
		corev1.ResourceCPU:    cpuQuantity,
	}
	limits := corev1.ResourceList{
		corev1.ResourceMemory: memoryQuantity.DeepCopy(),
		corev1.ResourceCPU:    cpuQuantity.DeepCopy(),
	}

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            PodName(cr.Name, cr.Spec.RunToken),
			Namespace:       cr.Namespace,
			Labels:          PodLabels(cr.Spec.Selector, cr.Spec.RunToken),
			OwnerReferences: []metav1.OwnerReference{OwnerReference(cr)},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  ptrTo(false),
			TerminationGracePeriodSeconds: ptrTo(int64(10)),
			SecurityContext: &corev1.PodSecurityContext{
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{
				{
					Name:            MainContainerName,
					Image:           cr.Spec.Image,
					ImagePullPolicy: pullPolicy,
					Env:             env,
					SecurityContext: &corev1.SecurityContext{
						ReadOnlyRootFilesystem:   ptrTo(cr.Spec.Security.ReadOnlyRootFilesystem),
						AllowPrivilegeEscalation: ptrTo(false),
						Privileged:               ptrTo(false),
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{"ALL"},
						},
					},
					Resources: corev1.ResourceRequirements{
						Requests: requests,
						Limits:   limits,
					},
					VolumeMounts: []corev1.VolumeMount{
						{Name: "data", MountPath: "/data", SubPath: cr.Spec.Storage.SubPath},
						{Name: "tmp", MountPath: "/tmp"},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "data",
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: cfg.PVCName},
					},
				},
				{
					Name: "tmp",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{
							Medium:    corev1.StorageMediumMemory,
							SizeLimit: &tmpSize,
						},
					},
				},
			},
		},
	}, nil
}

func ptrTo[T any](value T) *T {
	return &value
}
