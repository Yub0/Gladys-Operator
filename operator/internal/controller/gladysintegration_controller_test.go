package controller

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
	"github.com/Yub0/Gladys-Operator/operator/internal/reconciler"
)

const (
	testNamespace   = "gladys"
	testCRName      = "gladys-ext-demo"
	testPVCName     = "gladys-data"
	testSecretName  = "gladys-token-ext-demo"
	testSelector    = "ext-demo"
	testAuthKey     = "token"
	testRunTokenOne = int64(1)
)

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	if err := gladysv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add gladys scheme: %v", err)
	}
	return s
}

func newTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(newTestScheme(t)).
		WithStatusSubresource(&gladysv1alpha1.GladysIntegration{}).
		WithObjects(objs...).
		Build()
}

func newTestReconciler(c client.Client, cfg reconciler.Config) *GladysIntegrationReconciler {
	return &GladysIntegrationReconciler{
		Client:    c,
		APIReader: c,
		Scheme:    c.Scheme(),
		Config:    cfg,
	}
}

func defaultConfig() reconciler.Config {
	return reconciler.Config{
		PVCName:              testPVCName,
		ClusterPodCIDRs:      []string{"10.244.0.0/16"},
		ClusterServiceCIDRs:  []string{"10.96.0.0/12"},
		NetworkPolicyEnabled: true,
	}
}

func testCR() *gladysv1alpha1.GladysIntegration {
	return &gladysv1alpha1.GladysIntegration{
		ObjectMeta: metav1.ObjectMeta{
			Name:       testCRName,
			Namespace:  testNamespace,
			Generation: 4,
			UID:        types.UID("cr-uid-1"),
		},
		Spec: gladysv1alpha1.GladysIntegrationSpec{
			Selector:        testSelector,
			Image:           "ghcr.io/example/demo@sha256:abc",
			ImagePullPolicy: corev1.PullIfNotPresent,
			Timezone:        "Europe/Paris",
			HostAPIURL:      "http://gladys.gladys.svc.cluster.local:1443",
			Env:             []gladysv1alpha1.EnvVar{{Name: "LOG_LEVEL", Value: "debug"}},
			Auth:            gladysv1alpha1.Auth{SecretName: testSecretName, Key: testAuthKey},
			Resources:       gladysv1alpha1.Resources{Memory: "256Mi", CPU: "500m"},
			Security:        gladysv1alpha1.Security{ReadOnlyRootFilesystem: true},
			DesiredState:    gladysv1alpha1.DesiredStateRunning,
			RunToken:        testRunTokenOne,
			Storage:         gladysv1alpha1.Storage{SubPath: "external-integrations/ext-demo"},
		},
	}
}

func testSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: testSecretName, Namespace: testNamespace},
		Data:       map[string][]byte{testAuthKey: []byte("jwt")},
	}
}

func testPVC() *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: testPVCName, Namespace: testNamespace},
	}
}

func request() ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: testCRName}}
}

func reconcileOnce(t *testing.T, r *GladysIntegrationReconciler) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), request())
	if err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	return result
}

func getCR(t *testing.T, c client.Client) *gladysv1alpha1.GladysIntegration {
	t.Helper()
	cr := &gladysv1alpha1.GladysIntegration{}
	if err := c.Get(context.Background(), request().NamespacedName, cr); err != nil {
		t.Fatalf("get CR: %v", err)
	}
	return cr
}

func listPods(t *testing.T, c client.Client) []corev1.Pod {
	t.Helper()
	list := &corev1.PodList{}
	if err := c.List(context.Background(), list, client.InNamespace(testNamespace)); err != nil {
		t.Fatalf("list pods: %v", err)
	}
	return list.Items
}

func listPolicies(t *testing.T, c client.Client) []networkingv1.NetworkPolicy {
	t.Helper()
	list := &networkingv1.NetworkPolicyList{}
	if err := c.List(context.Background(), list, client.InNamespace(testNamespace)); err != nil {
		t.Fatalf("list network policies: %v", err)
	}
	return list.Items
}

func getPod(t *testing.T, c client.Client, name string) *corev1.Pod {
	t.Helper()
	pod := &corev1.Pod{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, pod); err != nil {
		t.Fatalf("get pod %q: %v", name, err)
	}
	return pod
}

func updatePod(t *testing.T, c client.Client, pod *corev1.Pod) {
	t.Helper()
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatalf("update pod %q: %v", pod.Name, err)
	}
}

func updatePodStatus(t *testing.T, c client.Client, pod *corev1.Pod) {
	t.Helper()
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatalf("update pod %q status: %v", pod.Name, err)
	}
}

func conditionOf(status gladysv1alpha1.GladysIntegrationStatus, conditionType string) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, conditionType)
}

func TestReconcileCreatesPodOncePerRunToken(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())

	result := reconcileOnce(t, r)
	if result != (ctrl.Result{}) {
		t.Fatalf("unexpected result: %+v", result)
	}

	cr := getCR(t, c)
	if len(cr.Finalizers) != 1 || cr.Finalizers[0] != reconciler.Finalizer {
		t.Fatalf("finalizers = %v", cr.Finalizers)
	}
	if cr.Status.Phase != gladysv1alpha1.PhasePending {
		t.Fatalf("phase = %q, want Pending", cr.Status.Phase)
	}
	if cr.Status.ObservedGeneration != cr.Generation {
		t.Errorf("observedGeneration = %d, want %d", cr.Status.ObservedGeneration, cr.Generation)
	}
	if cr.Status.Main.RunToken != testRunTokenOne || cr.Status.Main.PodName != "gladys-ext-demo-main-1" || cr.Status.Main.StartedAt != nil {
		t.Errorf("main status = %+v", cr.Status.Main)
	}
	if cr.Status.Message == "" {
		t.Errorf("pending message is empty")
	}
	workload := conditionOf(cr.Status, ConditionWorkloadReady)
	if workload == nil || workload.Status != metav1.ConditionFalse || workload.ObservedGeneration != cr.Generation {
		t.Errorf("WorkloadReady = %+v", workload)
	}
	image := conditionOf(cr.Status, ConditionImageReady)
	if image == nil || image.Status != metav1.ConditionFalse {
		t.Errorf("ImageReady = %+v", image)
	}

	pods := listPods(t, c)
	if len(pods) != 1 {
		t.Fatalf("pods = %d, want 1", len(pods))
	}
	pod := pods[0]
	if pod.Name != "gladys-ext-demo-main-1" {
		t.Errorf("pod name = %q", pod.Name)
	}
	expectedLabels := map[string]string{
		reconciler.ManagedByLabel:       reconciler.ManagedByValue,
		reconciler.IntegrationHashLabel: reconciler.IntegrationHash(testSelector),
		reconciler.IntegrationLabel:     testSelector,
		reconciler.RunTokenLabel:        "1",
	}
	for key, value := range expectedLabels {
		if pod.Labels[key] != value {
			t.Errorf("pod label %s = %q, want %q", key, pod.Labels[key], value)
		}
	}
	if len(pod.OwnerReferences) != 1 {
		t.Fatalf("pod ownerReferences = %v", pod.OwnerReferences)
	}
	owner := pod.OwnerReferences[0]
	if owner.APIVersion != gladysv1alpha1.GroupVersion.String() || owner.Kind != "GladysIntegration" ||
		owner.Name != testCRName || owner.UID != cr.UID ||
		owner.Controller == nil || !*owner.Controller ||
		owner.BlockOwnerDeletion == nil || !*owner.BlockOwnerDeletion {
		t.Errorf("pod ownerReference = %+v", owner)
	}

	spec := pod.Spec
	if spec.RestartPolicy != corev1.RestartPolicyNever ||
		spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken ||
		spec.TerminationGracePeriodSeconds == nil || *spec.TerminationGracePeriodSeconds != 10 ||
		spec.SecurityContext == nil || spec.SecurityContext.SeccompProfile == nil ||
		spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("pod spec hardening = %+v", spec)
	}
	if len(spec.Containers) != 1 {
		t.Fatalf("containers = %d", len(spec.Containers))
	}
	container := spec.Containers[0]
	if container.Name != "main" || container.SecurityContext == nil ||
		container.SecurityContext.ReadOnlyRootFilesystem == nil || !*container.SecurityContext.ReadOnlyRootFilesystem ||
		container.SecurityContext.AllowPrivilegeEscalation == nil || *container.SecurityContext.AllowPrivilegeEscalation ||
		container.SecurityContext.Privileged == nil || *container.SecurityContext.Privileged ||
		container.SecurityContext.Capabilities == nil || len(container.SecurityContext.Capabilities.Drop) != 1 ||
		container.SecurityContext.Capabilities.Drop[0] != "ALL" {
		t.Errorf("container security = %+v", container)
	}
	if container.Resources.Limits.Cpu().Cmp(resource.MustParse("500m")) != 0 ||
		container.Resources.Requests.Cpu().Cmp(resource.MustParse("500m")) != 0 ||
		container.Resources.Limits.Memory().Cmp(resource.MustParse("256Mi")) != 0 ||
		container.Resources.Requests.Memory().Cmp(resource.MustParse("256Mi")) != 0 {
		t.Errorf("container resources = %+v", container.Resources)
	}

	if len(listPolicies(t, c)) != 2 {
		t.Fatalf("network policies not created")
	}

	// Repeated reconcile must not churn existing Pod/status/NetworkPolicies.
	statusBefore := cr.Status
	resourceVersionBefore := cr.ResourceVersion
	policyBefore := listPolicies(t, c)
	reconcileOnce(t, r)
	crAfter := getCR(t, c)
	if crAfter.ResourceVersion != resourceVersionBefore {
		t.Errorf("status churned: resourceVersion %s -> %s", resourceVersionBefore, crAfter.ResourceVersion)
	}
	if len(policyBefore) != 2 || listPolicies(t, c)[0].ResourceVersion != policyBefore[0].ResourceVersion {
		t.Errorf("network policies churned on repeated reconcile")
	}
	if len(statusBefore.Conditions) != len(crAfter.Status.Conditions) {
		t.Errorf("conditions churned")
	}
	if len(listPods(t, c)) != 1 {
		t.Fatalf("pod was recreated on repeated reconcile")
	}

	// Pod becomes Running.
	runningPod := getPod(t, c, "gladys-ext-demo-main-1")
	startTime := metav1.NewTime(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	runningPod.Status.Phase = corev1.PodRunning
	runningPod.Status.StartTime = &startTime
	updatePodStatus(t, c, runningPod)
	reconcileOnce(t, r)
	cr = getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhaseRunning || cr.Status.Message != "" {
		t.Fatalf("running status = phase %q message %q", cr.Status.Phase, cr.Status.Message)
	}
	if cr.Status.Main.StartedAt == nil || !cr.Status.Main.StartedAt.Equal(&startTime) {
		t.Errorf("main startedAt = %v", cr.Status.Main.StartedAt)
	}
	if conditionOf(cr.Status, ConditionWorkloadReady).Status != metav1.ConditionTrue ||
		conditionOf(cr.Status, ConditionImageReady).Status != metav1.ConditionTrue {
		t.Errorf("conditions = %+v", cr.Status.Conditions)
	}

	// New runToken deletes the previous Pod and creates the new one.
	cr = getCR(t, c)
	cr.Spec.RunToken = 2
	if err := c.Update(context.Background(), cr); err != nil {
		t.Fatalf("update CR: %v", err)
	}
	reconcileOnce(t, r)
	pods = listPods(t, c)
	if len(pods) != 1 || pods[0].Name != "gladys-ext-demo-main-2" {
		t.Fatalf("pods after runToken increment = %+v", pods)
	}
	cr = getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhasePending || cr.Status.Main.RunToken != 2 {
		t.Errorf("status after runToken increment = %+v", cr.Status)
	}
}

func TestFailedPodPublishesLastExitOnceAndNeverRecreates(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)

	pod := getPod(t, c, "gladys-ext-demo-main-1")
	startTime := metav1.NewTime(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	finishedAt := metav1.NewTime(time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC))
	pod.Status.Phase = corev1.PodFailed
	pod.Status.StartTime = &startTime
	pod.Status.Reason = "Error"
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name: "main",
			State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{
					ExitCode:   1,
					Reason:     "Error",
					FinishedAt: finishedAt,
				},
			},
		},
	}
	updatePodStatus(t, c, pod)

	reconcileOnce(t, r)
	cr := getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhaseExited {
		t.Fatalf("phase = %q, want Exited", cr.Status.Phase)
	}
	if cr.Status.LastExit == nil || cr.Status.LastExit.RunToken != 1 || cr.Status.LastExit.ExitCode != 1 ||
		cr.Status.LastExit.Reason != "Error" || cr.Status.LastExit.FinishedAt == nil ||
		!cr.Status.LastExit.FinishedAt.Equal(&finishedAt) {
		t.Fatalf("lastExit = %+v", cr.Status.LastExit)
	}
	if cr.Status.Main.RunToken != 1 || cr.Status.Main.PodName != "gladys-ext-demo-main-1" ||
		cr.Status.Main.StartedAt == nil || !cr.Status.Main.StartedAt.Equal(&startTime) {
		t.Errorf("main = %+v", cr.Status.Main)
	}
	if conditionOf(cr.Status, ConditionWorkloadReady).Status != metav1.ConditionFalse {
		t.Errorf("WorkloadReady = %+v", conditionOf(cr.Status, ConditionWorkloadReady))
	}

	// Mutate the terminated state and reconcile again: lastExit must not be overwritten.
	pod = getPod(t, c, "gladys-ext-demo-main-1")
	pod.Status.ContainerStatuses[0].State.Terminated.ExitCode = 42
	updatePodStatus(t, c, pod)
	reconcileOnce(t, r)
	cr = getCR(t, c)
	if cr.Status.LastExit.ExitCode != 1 {
		t.Fatalf("lastExit was overwritten: %+v", cr.Status.LastExit)
	}
	if len(listPods(t, c)) != 1 {
		t.Fatalf("terminated pod was recreated")
	}

	// Simulated operator restart: new reconciler reading persisted status.
	restarted := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, restarted)
	if len(listPods(t, c)) != 1 {
		t.Fatalf("terminated pod was recreated after operator restart")
	}
	cr = getCR(t, c)
	if cr.Status.LastExit.ExitCode != 1 || cr.Status.Phase != gladysv1alpha1.PhaseExited {
		t.Fatalf("status after restart = %+v", cr.Status)
	}

	// A Pod that disappears while lastExit matches the current runToken is not recreated.
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatalf("delete pod: %v", err)
	}
	reconcileOnce(t, restarted)
	if len(listPods(t, c)) != 0 {
		t.Fatalf("pod was recreated when lastExit matched runToken")
	}
	cr = getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhaseExited || cr.Status.LastExit == nil || cr.Status.LastExit.RunToken != 1 {
		t.Fatalf("status with missing pod = %+v", cr.Status)
	}
}

func TestLastExitMatchingRunTokenSkipsPodCreation(t *testing.T) {
	cr := testCR()
	cr.Status = gladysv1alpha1.GladysIntegrationStatus{
		Phase: gladysv1alpha1.PhaseExited,
		LastExit: &gladysv1alpha1.ExitInfo{
			RunToken: 1,
			ExitCode: 3,
			Reason:   "Error",
		},
		Main: gladysv1alpha1.MainStatus{RunToken: 1, PodName: "gladys-ext-demo-main-1"},
	}
	c := newTestClient(t, cr, testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)
	if len(listPods(t, c)) != 0 {
		t.Fatalf("pod created despite lastExit matching runToken")
	}
	got := getCR(t, c)
	if got.Status.Phase != gladysv1alpha1.PhaseExited || got.Status.LastExit == nil || got.Status.LastExit.ExitCode != 3 {
		t.Fatalf("status = %+v", got.Status)
	}
	if got.Status.Main.PodName != "gladys-ext-demo-main-1" {
		t.Errorf("main = %+v", got.Status.Main)
	}
}

func TestDesiredStateStoppedDeletesPodsAndSetsStopped(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)
	if len(listPods(t, c)) != 1 {
		t.Fatalf("expected pod before stop")
	}

	// Unrelated Pod carrying the managed-by label but another owner must be left alone.
	otherCR := testCR()
	otherCR.Name = "gladys-other"
	otherCR.UID = types.UID("cr-uid-2")
	otherCR.Spec.Selector = "other"
	foreign := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foreign-pod",
			Namespace: testNamespace,
			Labels: map[string]string{
				reconciler.ManagedByLabel: reconciler.ManagedByValue,
				reconciler.RunTokenLabel:  "1",
			},
			OwnerReferences: []metav1.OwnerReference{reconciler.OwnerReference(otherCR)},
		},
	}
	if err := c.Create(context.Background(), foreign); err != nil {
		t.Fatalf("create foreign pod: %v", err)
	}

	cr := getCR(t, c)
	cr.Spec.DesiredState = gladysv1alpha1.DesiredStateStopped
	if err := c.Update(context.Background(), cr); err != nil {
		t.Fatalf("update CR: %v", err)
	}
	reconcileOnce(t, r)

	pods := listPods(t, c)
	if len(pods) != 1 || pods[0].Name != "foreign-pod" {
		t.Fatalf("pods after stop = %+v", pods)
	}
	cr = getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhaseStopped {
		t.Fatalf("phase = %q, want Stopped", cr.Status.Phase)
	}
	if cr.Status.Main != (gladysv1alpha1.MainStatus{}) {
		t.Errorf("main must be zeroed when stopped: %+v", cr.Status.Main)
	}
	if len(listPolicies(t, c)) != 2 {
		t.Errorf("NetworkPolicies must stay while CR exists")
	}

	reconcileOnce(t, r)
	if got := len(listPods(t, c)); got != 1 {
		t.Fatalf("pod created while stopped")
	}
}

func TestMissingSecretOrPVCReportsError(t *testing.T) {
	t.Run("missing secret", func(t *testing.T) {
		c := newTestClient(t, testCR(), testPVC())
		r := newTestReconciler(c, defaultConfig())
		reconcileOnce(t, r)
		if len(listPods(t, c)) != 0 {
			t.Fatalf("pod created without secret")
		}
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "Secret") {
			t.Fatalf("status = %+v", cr.Status)
		}
		if cr.Status.ObservedGeneration != cr.Generation {
			t.Errorf("observedGeneration = %d", cr.Status.ObservedGeneration)
		}
		if cond := conditionOf(cr.Status, ConditionWorkloadReady); cond == nil || cond.Status != metav1.ConditionFalse {
			t.Errorf("WorkloadReady = %+v", cond)
		}

		if err := c.Create(context.Background(), testSecret()); err != nil {
			t.Fatalf("create secret: %v", err)
		}
		reconcileOnce(t, r)
		cr = getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhasePending || len(listPods(t, c)) != 1 {
			t.Fatalf("status after secret created = %+v pods=%d", cr.Status, len(listPods(t, c)))
		}
	})

	t.Run("secret missing key", func(t *testing.T) {
		secret := testSecret()
		secret.Data = map[string][]byte{"other": []byte("x")}
		c := newTestClient(t, testCR(), secret, testPVC())
		r := newTestReconciler(c, defaultConfig())
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "key") {
			t.Fatalf("status = %+v", cr.Status)
		}
		if len(listPods(t, c)) != 0 {
			t.Fatalf("pod created with incomplete secret")
		}
	})

	t.Run("missing pvc", func(t *testing.T) {
		c := newTestClient(t, testCR(), testSecret())
		r := newTestReconciler(c, defaultConfig())
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "PersistentVolumeClaim") {
			t.Fatalf("status = %+v", cr.Status)
		}
		if len(listPods(t, c)) != 0 {
			t.Fatalf("pod created without PVC")
		}
	})

	t.Run("pvc name not configured", func(t *testing.T) {
		c := newTestClient(t, testCR(), testSecret(), testPVC())
		r := newTestReconciler(c, reconciler.Config{NetworkPolicyEnabled: true})
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "PVC_NAME") {
			t.Fatalf("status = %+v", cr.Status)
		}
	})

	t.Run("invalid resources", func(t *testing.T) {
		cr := testCR()
		cr.Spec.Resources.Memory = "invalid"
		c := newTestClient(t, cr, testSecret(), testPVC())
		r := newTestReconciler(c, defaultConfig())
		reconcileOnce(t, r)
		got := getCR(t, c)
		if got.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(got.Status.Message, "resources.memory") {
			t.Fatalf("status = %+v", got.Status)
		}
	})

	t.Run("pod creation admission rejection", func(t *testing.T) {
		s := newTestScheme(t)
		c := fake.NewClientBuilder().
			WithScheme(s).
			WithStatusSubresource(&gladysv1alpha1.GladysIntegration{}).
			WithObjects(testCR(), testSecret(), testPVC()).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, underlying client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, obj.GetName(), nil)
					}
					return underlying.Create(ctx, obj, opts...)
				},
			}).
			Build()
		r := newTestReconciler(c, defaultConfig())
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "failed to create Pod") {
			t.Fatalf("status = %+v", cr.Status)
		}
		if len(listPods(t, c)) != 0 {
			t.Fatalf("pod should not exist after admission rejection")
		}
	})
}

func TestImagePullWaitingReasonSetsPendingAndCondition(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)

	for _, reason := range []string{"ErrImagePull", "ImagePullBackOff", "InvalidImageName"} {
		pod := getPod(t, c, "gladys-ext-demo-main-1")
		pod.Status.Phase = corev1.PodPending
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{
			{
				Name: "main",
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{
						Reason:  reason,
						Message: "pull failed",
					},
				},
			},
		}
		updatePodStatus(t, c, pod)
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhasePending {
			t.Fatalf("phase = %q, want Pending for %s", cr.Status.Phase, reason)
		}
		if !strings.Contains(cr.Status.Message, reason) || !strings.Contains(cr.Status.Message, "pull failed") {
			t.Errorf("message = %q, want reason %s and detail", cr.Status.Message, reason)
		}
		imageCondition := conditionOf(cr.Status, ConditionImageReady)
		if imageCondition == nil || imageCondition.Status != metav1.ConditionFalse || imageCondition.Reason != reason {
			t.Errorf("ImageReady = %+v, want False/%s", imageCondition, reason)
		}
		workloadCondition := conditionOf(cr.Status, ConditionWorkloadReady)
		if workloadCondition == nil || workloadCondition.Status != metav1.ConditionFalse {
			t.Errorf("WorkloadReady = %+v", workloadCondition)
		}
		if cr.Status.LastExit != nil {
			t.Errorf("lastExit must be nil while pending")
		}
	}
}

func TestPendingSchedulerMessage(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)

	pod := getPod(t, c, "gladys-ext-demo-main-1")
	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{
		{
			Type:    corev1.PodScheduled,
			Status:  corev1.ConditionFalse,
			Message: "0/1 nodes are available",
		},
	}
	updatePodStatus(t, c, pod)
	reconcileOnce(t, r)
	cr := getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhasePending {
		t.Fatalf("phase = %q", cr.Status.Phase)
	}
	if cr.Status.Message != "0/1 nodes are available" {
		t.Errorf("message = %q", cr.Status.Message)
	}
	if conditionOf(cr.Status, ConditionImageReady).Status != metav1.ConditionFalse {
		t.Errorf("ImageReady = %+v", conditionOf(cr.Status, ConditionImageReady))
	}
}

func TestNetworkPoliciesReconciledAndDeletedWithFinalizer(t *testing.T) {
	cr := testCR()
	cr.Spec.HostAPIURL = "http://gladys.gladys.svc.cluster.local:1443"
	c := newTestClient(t, cr, testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)

	policies := listPolicies(t, c)
	if len(policies) != 2 {
		t.Fatalf("policies = %d, want 2", len(policies))
	}
	hash := reconciler.IntegrationHash(testSelector)
	integrationName := "gladys-integration-" + hash
	hostAPIName := integrationName + "-host-api"
	byName := map[string]networkingv1.NetworkPolicy{}
	for _, policy := range policies {
		byName[policy.Name] = policy
	}
	integration, ok := byName[integrationName]
	if !ok {
		t.Fatalf("integration policy %q missing: %v", integrationName, byName)
	}
	hostAPI, ok := byName[hostAPIName]
	if !ok {
		t.Fatalf("host API policy %q missing: %v", hostAPIName, byName)
	}
	if integration.Spec.PodSelector.MatchLabels[reconciler.IntegrationHashLabel] != hash {
		t.Errorf("integration podSelector = %v", integration.Spec.PodSelector)
	}
	if len(integration.Spec.Ingress) != 0 {
		t.Errorf("integration ingress = %v", integration.Spec.Ingress)
	}
	if len(integration.Spec.Egress) != 3 {
		t.Fatalf("egress = %d, want 3", len(integration.Spec.Egress))
	}
	if got := integration.Spec.Egress[2].To[0].IPBlock.Except; len(got) != 2 || got[0] != "10.244.0.0/16" || got[1] != "10.96.0.0/12" {
		t.Errorf("ipBlock except = %v", got)
	}
	if got := integration.Spec.Egress[1].Ports[0].Port.IntVal; got != 1443 {
		t.Errorf("host API egress port = %d", got)
	}
	if len(hostAPI.Spec.Ingress) != 1 ||
		hostAPI.Spec.Ingress[0].From[0].PodSelector.MatchLabels[reconciler.IntegrationHashLabel] != hash {
		t.Errorf("host API ingress = %+v", hostAPI.Spec.Ingress)
	}

	// Drift is repaired; repeated reconcile with no drift does not update.
	integration = byName[integrationName]
	integration.Spec.Egress = integration.Spec.Egress[:1]
	if err := c.Update(context.Background(), &integration); err != nil {
		t.Fatalf("drift policy: %v", err)
	}
	reconcileOnce(t, r)
	integration = getPolicy(t, c, integrationName)
	if len(integration.Spec.Egress) != 3 {
		t.Fatalf("drifted integration policy not repaired: %d egress", len(integration.Spec.Egress))
	}
	rvAfterRepair := integration.ResourceVersion
	reconcileOnce(t, r)
	if getPolicyRV(t, c, integrationName) != rvAfterRepair {
		t.Errorf("integration policy churned on repeated reconcile")
	}

	// Changing hostApiUrl updates both the integration egress port and the Gladys ingress port.
	currentCR := getCR(t, c)
	currentCR.Spec.HostAPIURL = "http://gladys.gladys.svc.cluster.local:1444"
	if err := c.Update(context.Background(), currentCR); err != nil {
		t.Fatalf("update CR host API URL: %v", err)
	}
	reconcileOnce(t, r)
	integration = getPolicy(t, c, integrationName)
	if port := integration.Spec.Egress[1].Ports[0].Port.IntVal; port != 1444 {
		t.Fatalf("integration Gladys egress port = %d, want 1444", port)
	}
	hostAPI = getPolicy(t, c, hostAPIName)
	if port := hostAPI.Spec.Ingress[0].Ports[0].Port.IntVal; port != 1444 {
		t.Fatalf("host API ingress port = %d, want 1444", port)
	}

	// Server-defaulted fields (empty Protocol defaults to TCP, nil/empty slices) are semantically equal.
	integration = getPolicy(t, c, integrationName)
	integration.Spec.Ingress = nil
	clearEgressPortProtocols(integration.Spec.Egress)
	if err := c.Update(context.Background(), &integration); err != nil {
		t.Fatalf("apply server defaults to integration policy: %v", err)
	}
	hostAPI = getPolicy(t, c, hostAPIName)
	clearPortProtocols(hostAPI.Spec.Ingress)
	if err := c.Update(context.Background(), &hostAPI); err != nil {
		t.Fatalf("apply server defaults to host API policy: %v", err)
	}
	integrationRV := getPolicyRV(t, c, integrationName)
	hostAPIRV := getPolicyRV(t, c, hostAPIName)
	reconcileOnce(t, r)
	if getPolicyRV(t, c, integrationName) != integrationRV || getPolicyRV(t, c, hostAPIName) != hostAPIRV {
		t.Fatalf("server-defaulted policies triggered an update")
	}
	hostAPI = getPolicy(t, c, hostAPIName)
	if hostAPI.Spec.Ingress[0].Ports[0].Protocol != nil {
		t.Fatalf("server-defaulted policy was rewritten")
	}

	// Pod exists and has a finalizer; CR deletion must wait for Pod cleanup.
	pod := getPod(t, c, "gladys-ext-demo-main-1")
	pod.Finalizers = append(pod.Finalizers, "test.hold")
	updatePod(t, c, pod)
	currentCR = getCR(t, c)
	if err := c.Delete(context.Background(), currentCR); err != nil {
		t.Fatalf("delete CR: %v", err)
	}
	result := reconcileOnce(t, r)
	if result.RequeueAfter != requeueWhileDeleting {
		t.Errorf("result = %+v, want requeue while pod remains", result)
	}
	remaining := listPods(t, c)
	if len(remaining) != 1 || remaining[0].DeletionTimestamp.IsZero() {
		t.Fatalf("pod should be terminating with deletion timestamp: %+v", remaining)
	}
	if len(listPolicies(t, c)) != 0 {
		t.Fatalf("network policies should be deleted")
	}
	currentCR = getCR(t, c)
	if len(currentCR.Finalizers) != 1 {
		t.Fatalf("finalizer removed while pod still exists: %v", currentCR.Finalizers)
	}

	remaining[0].Finalizers = nil
	if err := c.Update(context.Background(), &remaining[0]); err != nil {
		t.Fatalf("release pod finalizer: %v", err)
	}
	reconcileOnce(t, r)
	if len(listPods(t, c)) != 0 {
		t.Fatalf("pod still present after release")
	}
	deletedCR := &gladysv1alpha1.GladysIntegration{}
	err := c.Get(context.Background(), request().NamespacedName, deletedCR)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("CR should be gone after finalizer cleanup, err=%v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: testSecretName}, &corev1.Secret{}); err != nil {
		t.Fatalf("operator must never delete Secrets: %v", err)
	}
}

func TestNetworkPoliciesSkippedWhenDisabled(t *testing.T) {
	cr := testCR()
	c := newTestClient(t, cr, testSecret(), testPVC())
	enabled := defaultConfig()
	existing := reconciler.BuildNetworkPolicies(cr, enabled)[0]
	existing.Spec.Egress = existing.Spec.Egress[:1]
	if err := c.Create(context.Background(), &existing); err != nil {
		t.Fatalf("create pre-existing policy: %v", err)
	}

	cfg := defaultConfig()
	cfg.NetworkPolicyEnabled = false
	r := newTestReconciler(c, cfg)
	reconcileOnce(t, r)

	if len(listPods(t, c)) != 1 {
		t.Fatalf("pods = %d, want 1", len(listPods(t, c)))
	}
	if len(listPolicies(t, c)) != 1 {
		t.Fatalf("policies = %d, want only the pre-existing one", len(listPolicies(t, c)))
	}
	if got := getPolicy(t, c, existing.Name); len(got.Spec.Egress) != 1 {
		t.Fatalf("pre-existing policy was reconciled while disabled: %d egress", len(got.Spec.Egress))
	}
	if cfg := getCR(t, c); cfg.Status.Phase != gladysv1alpha1.PhasePending {
		t.Fatalf("status = %+v", cfg.Status)
	}
}

func getPolicy(t *testing.T, c client.Client, name string) networkingv1.NetworkPolicy {
	t.Helper()
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, policy); err != nil {
		t.Fatalf("get policy %q: %v", name, err)
	}
	return *policy
}

func getPolicyRV(t *testing.T, c client.Client, name string) string {
	t.Helper()
	return getPolicy(t, c, name).ResourceVersion
}

func clearPortProtocols(rules []networkingv1.NetworkPolicyIngressRule) {
	for i := range rules {
		for j := range rules[i].Ports {
			rules[i].Ports[j].Protocol = nil
		}
	}
}

func clearEgressPortProtocols(rules []networkingv1.NetworkPolicyEgressRule) {
	for i := range rules {
		for j := range rules[i].Ports {
			if rules[i].Ports[j].Protocol != nil && *rules[i].Ports[j].Protocol == corev1.ProtocolTCP {
				rules[i].Ports[j].Protocol = nil
			}
		}
	}
}

func TestStatusUpdateRetriesOnConflict(t *testing.T) {
	s := newTestScheme(t)
	conflicts := 0
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gladysv1alpha1.GladysIntegration{}).
		WithObjects(testCR(), testSecret(), testPVC()).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, underlying client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if subResourceName == "status" && conflicts == 0 {
					conflicts++
					return apierrors.NewConflict(schema.GroupResource{Group: "gladysassistant.com", Resource: "gladysintegrations"}, obj.GetName(), nil)
				}
				return underlying.Status().Update(ctx, obj, opts...)
			},
		}).
		Build()
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)
	if conflicts != 1 {
		t.Fatalf("conflict was not injected")
	}
	cr := getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhasePending || cr.Status.Main.PodName == "" {
		t.Fatalf("status after conflict retry = %+v", cr.Status)
	}
}

func TestLongSelectorAndLongNameEdgeCases(t *testing.T) {
	longSelector := strings.Repeat("s", 80)
	cr := testCR()
	cr.Name = strings.Repeat("a", 250)
	cr.Spec.Selector = longSelector
	cr.Spec.Auth.SecretName = testSecretName
	secret := testSecret()
	pvc := testPVC()
	c := newTestClient(t, cr, secret, pvc)
	r := newTestReconciler(c, defaultConfig())
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: cr.Name}}); err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}

	pods := listPods(t, c)
	if len(pods) != 1 {
		t.Fatalf("pods = %d", len(pods))
	}
	pod := pods[0]
	if len(pod.Name) > 253 {
		t.Fatalf("pod name length = %d", len(pod.Name))
	}
	if pod.Labels[reconciler.IntegrationHashLabel] != reconciler.IntegrationHash(longSelector) {
		t.Errorf("integration-hash label = %q", pod.Labels[reconciler.IntegrationHashLabel])
	}
	if _, ok := pod.Labels[reconciler.IntegrationLabel]; ok {
		t.Errorf("invalid/long selector must not be put in integration label: %v", pod.Labels)
	}
	if pod.Labels[reconciler.RunTokenLabel] != "1" {
		t.Errorf("run-token label = %q", pod.Labels[reconciler.RunTokenLabel])
	}

	policies := listPolicies(t, c)
	if len(policies) != 2 {
		t.Fatalf("policies = %d, want 2", len(policies))
	}
	hash := reconciler.IntegrationHash(longSelector)
	for _, policy := range policies {
		if policy.Spec.PodSelector.MatchLabels[reconciler.IntegrationHashLabel] == hash {
			continue
		}
		if len(policy.Spec.PodSelector.MatchLabels) == 1 && policy.Spec.PodSelector.MatchLabels["app.kubernetes.io/name"] == "gladys" {
			continue
		}
		if len(policy.Spec.Ingress) == 1 && policy.Spec.Ingress[0].From[0].PodSelector.MatchLabels[reconciler.IntegrationHashLabel] == hash {
			continue
		}
		t.Errorf("policy selects wrong pods: %+v", policy.Spec)
	}
}

func TestSucceededPodFallbackExit(t *testing.T) {
	c := newTestClient(t, testCR(), testSecret(), testPVC())
	r := newTestReconciler(c, defaultConfig())
	reconcileOnce(t, r)

	pod := getPod(t, c, "gladys-ext-demo-main-1")
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.Reason = "Completed"
	updatePodStatus(t, c, pod)
	reconcileOnce(t, r)
	cr := getCR(t, c)
	if cr.Status.Phase != gladysv1alpha1.PhaseExited {
		t.Fatalf("phase = %q, want Exited", cr.Status.Phase)
	}
	if cr.Status.LastExit == nil || cr.Status.LastExit.ExitCode != 0 || cr.Status.LastExit.Reason != "Completed" ||
		cr.Status.LastExit.FinishedAt != nil {
		t.Fatalf("fallback lastExit = %+v", cr.Status.LastExit)
	}
}

func TestPrerequisitesUseAPIReader(t *testing.T) {
	t.Run("reads Secret and PVC through APIReader", func(t *testing.T) {
		cached := newTestClient(t, testCR(), testSecret(), testPVC())
		reader := newTestClient(t)
		r := newTestReconciler(cached, defaultConfig())
		r.APIReader = reader

		reconcileOnce(t, r)
		cr := getCR(t, cached)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "Secret") {
			t.Fatalf("expected missing Secret from APIReader, status = %+v", cr.Status)
		}
		if len(listPods(t, cached)) != 0 {
			t.Fatalf("pod created despite missing Secret in APIReader")
		}

		if err := reader.Create(context.Background(), testSecret()); err != nil {
			t.Fatalf("create secret in reader: %v", err)
		}
		reconcileOnce(t, r)
		cr = getCR(t, cached)
		if cr.Status.Phase != gladysv1alpha1.PhaseError || !strings.Contains(cr.Status.Message, "PersistentVolumeClaim") {
			t.Fatalf("expected missing PVC from APIReader, status = %+v", cr.Status)
		}
		if len(listPods(t, cached)) != 0 {
			t.Fatalf("pod created despite missing PVC in APIReader")
		}

		if err := reader.Create(context.Background(), testPVC()); err != nil {
			t.Fatalf("create pvc in reader: %v", err)
		}
		reconcileOnce(t, r)
		cr = getCR(t, cached)
		if cr.Status.Phase != gladysv1alpha1.PhasePending || len(listPods(t, cached)) != 1 {
			t.Fatalf("status after prerequisites available = %+v pods=%d", cr.Status, len(listPods(t, cached)))
		}
	})

	t.Run("falls back to Client when APIReader is nil", func(t *testing.T) {
		c := newTestClient(t, testCR(), testSecret(), testPVC())
		r := newTestReconciler(c, defaultConfig())
		r.APIReader = nil
		reconcileOnce(t, r)
		cr := getCR(t, c)
		if cr.Status.Phase != gladysv1alpha1.PhasePending || len(listPods(t, c)) != 1 {
			t.Fatalf("fallback status = %+v", cr.Status)
		}
	})
}

func TestRBACManifestGrantsPrerequisiteReads(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatalf("read RBAC role manifest: %v", err)
	}
	role := rbacv1.Role{}
	if err := yaml.Unmarshal(raw, &role); err != nil {
		t.Fatalf("decode RBAC role manifest: %v", err)
	}
	required := map[string]bool{
		"secrets":                false,
		"persistentvolumeclaims": false,
	}
	for _, rule := range role.Rules {
		for _, resource := range rule.Resources {
			if _, ok := required[resource]; !ok {
				continue
			}
			hasCoreGroup := false
			for _, group := range rule.APIGroups {
				if group == "" {
					hasCoreGroup = true
				}
			}
			if !hasCoreGroup {
				t.Errorf("RBAC rule for %s does not target the core API group: %+v", resource, rule)
			}
			if len(rule.Verbs) != 1 || rule.Verbs[0] != "get" {
				t.Errorf("RBAC rule for %s must grant read-only get, got %v", resource, rule.Verbs)
			}
			required[resource] = true
		}
	}
	for resource, found := range required {
		if !found {
			t.Errorf("RBAC role %q is missing a rule for %s", role.Name, resource)
		}
	}

	source, err := os.ReadFile("gladysintegration_controller.go")
	if err != nil {
		t.Fatalf("read controller source: %v", err)
	}
	for _, marker := range []string{
		`+kubebuilder:rbac:groups="",resources=secrets,verbs=get`,
		`+kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get`,
	} {
		if !strings.Contains(string(source), marker) {
			t.Errorf("controller source is missing RBAC marker %q", marker)
		}
	}
}

func TestConcurrentRunTokenIncrementDoesNotPublishWrongLastExit(t *testing.T) {
	s := newTestScheme(t)
	mutateOnList := false
	mutated := false
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&gladysv1alpha1.GladysIntegration{}).
		WithObjects(testCR(), testSecret(), testPVC()).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if mutateOnList && !mutated {
					if _, ok := list.(*corev1.PodList); ok {
						mutated = true
						latest := &gladysv1alpha1.GladysIntegration{}
						if err := underlying.Get(ctx, request().NamespacedName, latest); err != nil {
							return err
						}
						latest.Spec.RunToken = 2
						latest.Generation++
						if err := underlying.Update(ctx, latest); err != nil {
							return err
						}
					}
				}
				return underlying.List(ctx, list, opts...)
			},
		}).
		Build()
	cl := client.Client(c)
	r := newTestReconciler(cl, defaultConfig())
	reconcileOnce(t, r)

	pod := getPod(t, cl, "gladys-ext-demo-main-1")
	pod.Status.Phase = corev1.PodFailed
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name: "main",
			State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"},
			},
		},
	}
	updatePodStatus(t, cl, pod)

	mutateOnList = true
	result, err := r.Reconcile(context.Background(), request())
	if err != nil {
		t.Fatalf("Reconcile error during concurrent spec change: %v", err)
	}
	if !result.Requeue {
		t.Fatalf("expected requeue on concurrent spec change, got %+v", result)
	}
	cr := getCR(t, cl)
	if cr.Spec.RunToken != 2 {
		t.Fatalf("spec run token was not incremented: %d", cr.Spec.RunToken)
	}
	if cr.Status.LastExit != nil {
		t.Fatalf("stale reconcile persisted wrong lastExit: %+v", cr.Status.LastExit)
	}
	if cr.Status.Main.RunToken != 1 || cr.Status.Main.PodName != "gladys-ext-demo-main-1" {
		t.Fatalf("inconsistent main status after stale reconcile: %+v", cr.Status.Main)
	}

	mutateOnList = false
	reconcileOnce(t, r)
	cr = getCR(t, cl)
	if cr.Status.LastExit != nil {
		t.Fatalf("unexpected lastExit after creating new run: %+v", cr.Status.LastExit)
	}
	if cr.Status.Main.RunToken != 2 || cr.Status.Main.PodName != "gladys-ext-demo-main-2" ||
		cr.Status.Phase != gladysv1alpha1.PhasePending {
		t.Fatalf("status for new run token = %+v", cr.Status)
	}
	pods := listPods(t, cl)
	if len(pods) != 1 || pods[0].Name != "gladys-ext-demo-main-2" {
		t.Fatalf("pods after new run token = %+v", pods)
	}

	pod2 := getPod(t, cl, "gladys-ext-demo-main-2")
	pod2.Status.Phase = corev1.PodFailed
	pod2.Status.ContainerStatuses = []corev1.ContainerStatus{
		{
			Name: "main",
			State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 7, Reason: "Error"},
			},
		},
	}
	updatePodStatus(t, cl, pod2)
	reconcileOnce(t, r)
	cr = getCR(t, cl)
	if cr.Status.Phase != gladysv1alpha1.PhaseExited || cr.Status.LastExit == nil ||
		cr.Status.LastExit.RunToken != 2 || cr.Status.LastExit.ExitCode != 7 {
		t.Fatalf("status for failed run 2 = %+v", cr.Status)
	}
	if cr.Status.Main.RunToken != 2 || cr.Status.Main.PodName != "gladys-ext-demo-main-2" {
		t.Errorf("main status for failed run 2 = %+v", cr.Status.Main)
	}
}

func TestReconcileMissingCRIsNoop(t *testing.T) {
	c := newTestClient(t)
	r := newTestReconciler(c, defaultConfig())
	result := reconcileOnce(t, r)
	if result != (ctrl.Result{}) {
		t.Fatalf("result = %+v", result)
	}
}
