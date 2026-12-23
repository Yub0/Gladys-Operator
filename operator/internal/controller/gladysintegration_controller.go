package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
	"github.com/Yub0/Gladys-Operator/operator/internal/reconciler"
)

const (
	ConditionWorkloadReady = "WorkloadReady"
	ConditionImageReady    = "ImageReady"

	requeueWhileDeleting = time.Second
)

type GladysIntegrationReconciler struct {
	client.Client
	APIReader client.Reader
	Scheme    *runtime.Scheme
	Config    reconciler.Config
}

var errStaleReconcile = errors.New("specification changed during reconcile")

type observedSpec struct {
	UID          types.UID
	Generation   int64
	RunToken     int64
	DesiredState gladysv1alpha1.DesiredState
}

// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch

func (r *GladysIntegrationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	cr := &gladysv1alpha1.GladysIntegration{}
	if err := r.Get(ctx, req.NamespacedName, cr); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !cr.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, cr)
	}

	if !controllerutil.ContainsFinalizer(cr, reconciler.Finalizer) {
		controllerutil.AddFinalizer(cr, reconciler.Finalizer)
		if err := r.Update(ctx, cr); err != nil {
			return ctrl.Result{}, err
		}
	}

	observed := observedSpec{
		UID:          cr.UID,
		Generation:   cr.Generation,
		RunToken:     cr.Spec.RunToken,
		DesiredState: cr.Spec.DesiredState,
	}

	if err := r.reconcileNetworkPolicies(ctx, cr); err != nil {
		return ctrl.Result{}, err
	}

	pods, err := r.ownedPods(ctx, cr)
	if err != nil {
		return ctrl.Result{}, err
	}

	deleted := false
	currentToken := strconv.FormatInt(observed.RunToken, 10)
	for _, pod := range pods {
		var stale bool
		if cr.Spec.DesiredState == gladysv1alpha1.DesiredStateStopped {
			stale = true
		} else {
			stale = pod.Labels[reconciler.RunTokenLabel] != currentToken
		}
		if !stale || !pod.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		deleted = true
	}
	if deleted {
		pods, err = r.ownedPods(ctx, cr)
		if err != nil {
			return ctrl.Result{}, err
		}
		for _, pod := range pods {
			if !pod.DeletionTimestamp.IsZero() {
				return ctrl.Result{RequeueAfter: requeueWhileDeleting}, nil
			}
		}
	}

	var currentPod *corev1.Pod
	for _, pod := range pods {
		if pod.Labels[reconciler.RunTokenLabel] == currentToken {
			currentPod = pod
			break
		}
	}

	var errorMessage string
	if cr.Spec.DesiredState == gladysv1alpha1.DesiredStateRunning && currentPod == nil {
		if cr.Status.LastExit == nil || cr.Status.LastExit.RunToken != cr.Spec.RunToken {
			message, err := r.validatePrerequisites(ctx, cr)
			if err != nil {
				return ctrl.Result{}, err
			}
			if message != "" {
				errorMessage = message
			} else {
				pod, err := reconciler.BuildPod(cr, r.Config)
				if err != nil {
					errorMessage = err.Error()
				} else {
					if err := r.Create(ctx, pod); err != nil {
						if apierrors.IsAlreadyExists(err) {
							existing := &corev1.Pod{}
							if getErr := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: pod.Name}, existing); getErr != nil {
								return ctrl.Result{}, getErr
							}
							currentPod = existing
						} else {
							errorMessage = fmt.Sprintf("failed to create Pod %q: %v", pod.Name, err)
						}
					} else {
						currentPod = pod
					}
				}
			}
		}
	}

	if err := r.persistStatus(ctx, req.NamespacedName, observed, func(latest *gladysv1alpha1.GladysIntegration) gladysv1alpha1.GladysIntegrationStatus {
		return buildStatus(latest, currentPod, errorMessage, observed.RunToken)
	}); err != nil {
		if errors.Is(err, errStaleReconcile) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *GladysIntegrationReconciler) reconcileDelete(ctx context.Context, cr *gladysv1alpha1.GladysIntegration) (ctrl.Result, error) {
	pods, err := r.ownedPods(ctx, cr)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, pod := range pods {
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}

	policies, err := r.ownedNetworkPolicies(ctx, cr)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, policy := range policies {
		if !policy.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(ctx, policy); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}

	pods, err = r.ownedPods(ctx, cr)
	if err != nil {
		return ctrl.Result{}, err
	}
	policies, err = r.ownedNetworkPolicies(ctx, cr)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(pods) > 0 || len(policies) > 0 {
		return ctrl.Result{RequeueAfter: requeueWhileDeleting}, nil
	}

	if controllerutil.ContainsFinalizer(cr, reconciler.Finalizer) {
		controllerutil.RemoveFinalizer(cr, reconciler.Finalizer)
		if err := r.Update(ctx, cr); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

func (r *GladysIntegrationReconciler) reconcileNetworkPolicies(ctx context.Context, cr *gladysv1alpha1.GladysIntegration) error {
	if !r.Config.NetworkPolicyEnabled {
		return nil
	}
	desiredPolicies := reconciler.BuildNetworkPolicies(cr, r.Config)
	for i := range desiredPolicies {
		desired := &desiredPolicies[i]
		existing := &networkingv1.NetworkPolicy{}
		err := r.Get(ctx, types.NamespacedName{Namespace: desired.Namespace, Name: desired.Name}, existing)
		if apierrors.IsNotFound(err) {
			if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if networkPolicyMatches(existing, desired) {
			continue
		}
		existing.Labels = desired.Labels
		existing.OwnerReferences = desired.OwnerReferences
		existing.Spec = desired.Spec
		if err := r.Update(ctx, existing); err != nil {
			return err
		}
	}
	return nil
}

func networkPolicyMatches(existing, desired *networkingv1.NetworkPolicy) bool {
	if !reflect.DeepEqual(existing.Labels, desired.Labels) {
		return false
	}
	if !reflect.DeepEqual(existing.OwnerReferences, desired.OwnerReferences) {
		return false
	}
	return reflect.DeepEqual(
		normalizeNetworkPolicySpec(existing.Spec),
		normalizeNetworkPolicySpec(desired.Spec),
	)
}

func normalizeNetworkPolicySpec(spec networkingv1.NetworkPolicySpec) networkingv1.NetworkPolicySpec {
	normalized := networkingv1.NetworkPolicySpec{}
	spec.DeepCopyInto(&normalized)
	normalized.PodSelector = normalizeLabelSelector(normalized.PodSelector)
	if len(normalized.Ingress) == 0 {
		normalized.Ingress = nil
	} else {
		for i := range normalized.Ingress {
			normalized.Ingress[i].From = normalizePeers(normalized.Ingress[i].From)
			normalized.Ingress[i].Ports = normalizePorts(normalized.Ingress[i].Ports)
		}
	}
	if len(normalized.Egress) == 0 {
		normalized.Egress = nil
	} else {
		for i := range normalized.Egress {
			normalized.Egress[i].To = normalizePeers(normalized.Egress[i].To)
			normalized.Egress[i].Ports = normalizePorts(normalized.Egress[i].Ports)
		}
	}
	return normalized
}

func normalizeLabelSelector(selector metav1.LabelSelector) metav1.LabelSelector {
	if len(selector.MatchLabels) == 0 {
		selector.MatchLabels = nil
	}
	if len(selector.MatchExpressions) == 0 {
		selector.MatchExpressions = nil
	}
	return selector
}

func normalizePeers(peers []networkingv1.NetworkPolicyPeer) []networkingv1.NetworkPolicyPeer {
	if len(peers) == 0 {
		return nil
	}
	for i := range peers {
		if peers[i].PodSelector != nil {
			selector := normalizeLabelSelector(*peers[i].PodSelector)
			peers[i].PodSelector = &selector
		}
		if peers[i].NamespaceSelector != nil {
			selector := normalizeLabelSelector(*peers[i].NamespaceSelector)
			peers[i].NamespaceSelector = &selector
		}
		if peers[i].IPBlock != nil {
			block := *peers[i].IPBlock
			if len(block.Except) == 0 {
				block.Except = nil
			}
			peers[i].IPBlock = &block
		}
	}
	return peers
}

func normalizePorts(ports []networkingv1.NetworkPolicyPort) []networkingv1.NetworkPolicyPort {
	if len(ports) == 0 {
		return nil
	}
	for i := range ports {
		if ports[i].Protocol == nil || *ports[i].Protocol == "" {
			protocol := corev1.ProtocolTCP
			ports[i].Protocol = &protocol
		}
	}
	return ports
}

func (r *GladysIntegrationReconciler) prerequisiteReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func (r *GladysIntegrationReconciler) validatePrerequisites(ctx context.Context, cr *gladysv1alpha1.GladysIntegration) (string, error) {
	if r.Config.PVCName == "" {
		return "PVC_NAME is not configured", nil
	}

	reader := r.prerequisiteReader()
	secret := &corev1.Secret{}
	err := reader.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: cr.Spec.Auth.SecretName}, secret)
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("Secret %q not found", cr.Spec.Auth.SecretName), nil
	}
	if err != nil {
		return "", err
	}
	if _, ok := secret.Data[cr.Spec.Auth.Key]; !ok {
		return fmt.Sprintf("Secret %q does not contain key %q", cr.Spec.Auth.SecretName, cr.Spec.Auth.Key), nil
	}

	pvc := &corev1.PersistentVolumeClaim{}
	err = reader.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: r.Config.PVCName}, pvc)
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("PersistentVolumeClaim %q not found", r.Config.PVCName), nil
	}
	if err != nil {
		return "", err
	}
	return "", nil
}

func (r *GladysIntegrationReconciler) ownedPods(ctx context.Context, cr *gladysv1alpha1.GladysIntegration) ([]*corev1.Pod, error) {
	list := &corev1.PodList{}
	if err := r.List(ctx, list, client.InNamespace(cr.Namespace), client.MatchingLabels{reconciler.ManagedByLabel: reconciler.ManagedByValue}); err != nil {
		return nil, err
	}
	owned := make([]*corev1.Pod, 0, len(list.Items))
	for i := range list.Items {
		pod := list.Items[i]
		if metav1.IsControlledBy(&pod, cr) {
			owned = append(owned, &pod)
		}
	}
	return owned, nil
}

func (r *GladysIntegrationReconciler) ownedNetworkPolicies(ctx context.Context, cr *gladysv1alpha1.GladysIntegration) ([]*networkingv1.NetworkPolicy, error) {
	list := &networkingv1.NetworkPolicyList{}
	if err := r.List(ctx, list, client.InNamespace(cr.Namespace), client.MatchingLabels{reconciler.ManagedByLabel: reconciler.ManagedByValue}); err != nil {
		return nil, err
	}
	owned := make([]*networkingv1.NetworkPolicy, 0, len(list.Items))
	for i := range list.Items {
		policy := list.Items[i]
		if metav1.IsControlledBy(&policy, cr) {
			owned = append(owned, &policy)
		}
	}
	return owned, nil
}

func (r *GladysIntegrationReconciler) persistStatus(ctx context.Context, key types.NamespacedName, observed observedSpec, build func(*gladysv1alpha1.GladysIntegration) gladysv1alpha1.GladysIntegrationStatus) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		latest := &gladysv1alpha1.GladysIntegration{}
		if err := r.Get(ctx, key, latest); err != nil {
			return err
		}
		if latest.UID != observed.UID ||
			latest.Generation != observed.Generation ||
			latest.Spec.RunToken != observed.RunToken ||
			latest.Spec.DesiredState != observed.DesiredState {
			return errStaleReconcile
		}
		newStatus := build(latest)
		newStatus.ObservedGeneration = latest.Generation
		if reflect.DeepEqual(latest.Status, newStatus) {
			return nil
		}
		latest.Status = newStatus
		return r.Status().Update(ctx, latest)
	})
}

func podRunToken(pod *corev1.Pod, fallback int64) int64 {
	if pod == nil {
		return fallback
	}
	raw, ok := pod.Labels[reconciler.RunTokenLabel]
	if !ok {
		return fallback
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func buildStatus(cr *gladysv1alpha1.GladysIntegration, currentPod *corev1.Pod, errorMessage string, observedRunToken int64) gladysv1alpha1.GladysIntegrationStatus {
	status := gladysv1alpha1.GladysIntegrationStatus{
		ObservedGeneration: cr.Generation,
		LastExit:           cr.Status.LastExit,
	}
	existingConditions := cr.Status.Conditions
	runToken := podRunToken(currentPod, observedRunToken)

	switch {
	case errorMessage != "":
		status.Phase = gladysv1alpha1.PhaseError
		status.Message = errorMessage
		setConditions(&status, existingConditions, cr.Generation,
			condition(ConditionWorkloadReady, metav1.ConditionFalse, "Error", errorMessage),
			condition(ConditionImageReady, metav1.ConditionFalse, "Error", errorMessage),
		)
	case cr.Spec.DesiredState == gladysv1alpha1.DesiredStateStopped:
		status.Phase = gladysv1alpha1.PhaseStopped
	case currentPod == nil:
		status.Phase = gladysv1alpha1.PhaseExited
		if cr.Status.Main.RunToken == observedRunToken {
			status.Main = cr.Status.Main
		}
		setConditions(&status, existingConditions, cr.Generation,
			condition(ConditionWorkloadReady, metav1.ConditionFalse, "Exited", ""),
			condition(ConditionImageReady, metav1.ConditionTrue, "ImageReady", ""),
		)
	case currentPod.Status.Phase == corev1.PodRunning:
		status.Phase = gladysv1alpha1.PhaseRunning
		status.Main = gladysv1alpha1.MainStatus{
			RunToken:  runToken,
			PodName:   currentPod.Name,
			StartedAt: currentPod.Status.StartTime,
		}
		setConditions(&status, existingConditions, cr.Generation,
			condition(ConditionWorkloadReady, metav1.ConditionTrue, "Running", ""),
			condition(ConditionImageReady, metav1.ConditionTrue, "ImageReady", ""),
		)
	case currentPod.Status.Phase == corev1.PodSucceeded || currentPod.Status.Phase == corev1.PodFailed:
		status.Phase = gladysv1alpha1.PhaseExited
		status.Main = gladysv1alpha1.MainStatus{
			RunToken:  runToken,
			PodName:   currentPod.Name,
			StartedAt: currentPod.Status.StartTime,
		}
		if cr.Status.LastExit == nil || cr.Status.LastExit.RunToken != runToken {
			exit := exitInfoFromPod(currentPod, runToken)
			status.LastExit = &exit
		}
		reason := string(currentPod.Status.Phase)
		if currentPod.Status.Reason != "" {
			reason = currentPod.Status.Reason
		}
		setConditions(&status, existingConditions, cr.Generation,
			condition(ConditionWorkloadReady, metav1.ConditionFalse, "PodExited", reason),
			condition(ConditionImageReady, metav1.ConditionTrue, "ImageReady", ""),
		)
	default:
		status.Phase = gladysv1alpha1.PhasePending
		status.Main = gladysv1alpha1.MainStatus{
			RunToken:  runToken,
			PodName:   currentPod.Name,
			StartedAt: currentPod.Status.StartTime,
		}
		waitReason, waitMessage := imagePullWait(currentPod)
		if waitReason != "" {
			message := waitReason
			if waitMessage != "" {
				message = fmt.Sprintf("%s: %s", waitReason, waitMessage)
			}
			status.Message = message
			setConditions(&status, existingConditions, cr.Generation,
				condition(ConditionWorkloadReady, metav1.ConditionFalse, "Pending", message),
				condition(ConditionImageReady, metav1.ConditionFalse, waitReason, message),
			)
		} else {
			message := pendingMessage(currentPod)
			status.Message = message
			setConditions(&status, existingConditions, cr.Generation,
				condition(ConditionWorkloadReady, metav1.ConditionFalse, "Pending", message),
				condition(ConditionImageReady, metav1.ConditionFalse, "Pending", message),
			)
		}
	}

	return status
}

type statusCondition struct {
	conditionType string
	status        metav1.ConditionStatus
	reason        string
	message       string
}

func condition(conditionType string, status metav1.ConditionStatus, reason, message string) statusCondition {
	return statusCondition{conditionType: conditionType, status: status, reason: reason, message: message}
}

func setConditions(status *gladysv1alpha1.GladysIntegrationStatus, existing []metav1.Condition, generation int64, conditions ...statusCondition) {
	status.Conditions = append([]metav1.Condition(nil), existing...)
	for _, entry := range conditions {
		meta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               entry.conditionType,
			Status:             entry.status,
			Reason:             entry.reason,
			Message:            entry.message,
			ObservedGeneration: generation,
		})
	}
}

func imagePullWait(pod *corev1.Pod) (string, string) {
	for _, containerStatus := range pod.Status.ContainerStatuses {
		if containerStatus.Name != reconciler.MainContainerName || containerStatus.State.Waiting == nil {
			continue
		}
		switch containerStatus.State.Waiting.Reason {
		case "ErrImagePull", "ImagePullBackOff", "InvalidImageName":
			return containerStatus.State.Waiting.Reason, containerStatus.State.Waiting.Message
		}
	}
	return "", ""
}

func pendingMessage(pod *corev1.Pod) string {
	for _, podCondition := range pod.Status.Conditions {
		if podCondition.Type == corev1.PodScheduled && podCondition.Status == corev1.ConditionFalse && podCondition.Message != "" {
			return podCondition.Message
		}
	}
	if pod.Status.Message != "" {
		return pod.Status.Message
	}
	return "Waiting for Pod to start"
}

func exitInfoFromPod(pod *corev1.Pod, runToken int64) gladysv1alpha1.ExitInfo {
	exit := gladysv1alpha1.ExitInfo{
		RunToken: runToken,
	}
	reason := pod.Status.Reason
	var finishedAt *metav1.Time
	for _, containerStatus := range pod.Status.ContainerStatuses {
		if containerStatus.Name != reconciler.MainContainerName || containerStatus.State.Terminated == nil {
			continue
		}
		terminated := containerStatus.State.Terminated
		exit.ExitCode = terminated.ExitCode
		if terminated.Reason != "" {
			reason = terminated.Reason
		}
		if !terminated.FinishedAt.IsZero() {
			copied := terminated.FinishedAt.DeepCopy()
			finishedAt = copied
		}
		break
	}
	if reason == "" {
		reason = string(pod.Status.Phase)
	}
	exit.Reason = reason
	exit.FinishedAt = finishedAt
	return exit
}

func (r *GladysIntegrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gladysv1alpha1.GladysIntegration{}).
		Owns(&corev1.Pod{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Complete(r)
}
