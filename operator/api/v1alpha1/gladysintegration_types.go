package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type DesiredState string

const (
	DesiredStateRunning DesiredState = "Running"
	DesiredStateStopped DesiredState = "Stopped"
)

type IntegrationPhase string

const (
	PhasePending IntegrationPhase = "Pending"
	PhaseRunning IntegrationPhase = "Running"
	PhaseExited  IntegrationPhase = "Exited"
	PhaseStopped IntegrationPhase = "Stopped"
	PhaseError   IntegrationPhase = "Error"
)

type EnvVar struct {
	Name string `json:"name"`
	// +optional
	Value string `json:"value,omitempty"`
}

type Auth struct {
	SecretName string `json:"secretName"`
	Key        string `json:"key"`
}

type Resources struct {
	// +kubebuilder:default="256Mi"
	// +optional
	Memory string `json:"memory,omitempty"`
	// +kubebuilder:default="500m"
	// +optional
	CPU string `json:"cpu,omitempty"`
}

type Security struct {
	// +kubebuilder:default=true
	// +optional
	ReadOnlyRootFilesystem bool `json:"readOnlyRootFilesystem"`
}

type Storage struct {
	SubPath string `json:"subPath"`
}

type GladysIntegrationSpec struct {
	Selector string `json:"selector"`
	Image    string `json:"image"`
	// +kubebuilder:validation:Enum=Always;IfNotPresent;Never
	// +kubebuilder:default=IfNotPresent
	// +optional
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	// +optional
	Env []EnvVar `json:"env,omitempty"`
	// +optional
	Timezone   string `json:"timezone,omitempty"`
	HostAPIURL string `json:"hostApiUrl"`
	Auth       Auth   `json:"auth"`
	// +kubebuilder:default={"memory":"256Mi","cpu":"500m"}
	// +optional
	Resources Resources `json:"resources,omitempty"`
	// +kubebuilder:default={"readOnlyRootFilesystem":true}
	// +optional
	Security Security `json:"security,omitempty"`
	// +kubebuilder:validation:Enum=Running;Stopped
	// +kubebuilder:default=Stopped
	// +optional
	DesiredState DesiredState `json:"desiredState,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	RunToken int64   `json:"runToken,omitempty"`
	Storage  Storage `json:"storage"`
}

type MainStatus struct {
	// +optional
	RunToken int64 `json:"runToken,omitempty"`
	// +optional
	PodName string `json:"podName,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
}

type ExitInfo struct {
	RunToken int64 `json:"runToken"`
	ExitCode int32 `json:"exitCode"`
	// +optional
	Reason string `json:"reason,omitempty"`
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
}

type GladysIntegrationStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +kubebuilder:validation:Enum=Pending;Running;Exited;Stopped;Error
	// +optional
	Phase IntegrationPhase `json:"phase,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	Main MainStatus `json:"main,omitempty"`
	// +optional
	LastExit *ExitInfo `json:"lastExit,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=gi
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type GladysIntegration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              GladysIntegrationSpec `json:"spec"`
	// +optional
	Status GladysIntegrationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type GladysIntegrationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GladysIntegration `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GladysIntegration{}, &GladysIntegrationList{})
}
