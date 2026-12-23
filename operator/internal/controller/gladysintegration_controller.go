package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
)

type GladysIntegrationReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=gladysassistant.com,resources=gladysintegrations/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch

func (r *GladysIntegrationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, nil
}

func (r *GladysIntegrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gladysv1alpha1.GladysIntegration{}).
		Complete(r)
}
