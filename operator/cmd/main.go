package main

import (
	"flag"
	"fmt"
	"os"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	gladysv1alpha1 "github.com/Yub0/Gladys-Operator/operator/api/v1alpha1"
	"github.com/Yub0/Gladys-Operator/operator/internal/controller"
	"github.com/Yub0/Gladys-Operator/operator/internal/reconciler"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(gladysv1alpha1.AddToScheme(scheme))
}

func main() {
	var enableLeaderElection bool
	var watchNamespaceFlag string
	flag.BoolVar(&enableLeaderElection, "leader-elect", true, "Enable leader election for controller manager.")
	flag.StringVar(&watchNamespaceFlag, "watch-namespace", "", "Namespace watched by the operator (defaults to WATCH_NAMESPACE).")
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	setupLog := ctrl.Log.WithName("setup")

	watchNamespace := watchNamespaceFlag
	if watchNamespace == "" {
		watchNamespace = os.Getenv("WATCH_NAMESPACE")
	}
	if watchNamespace == "" {
		setupLog.Error(fmt.Errorf("WATCH_NAMESPACE is empty"), "unable to start manager")
		os.Exit(1)
	}

	config, err := ctrl.GetConfig()
	if err != nil {
		setupLog.Error(err, "unable to load Kubernetes configuration")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:                  scheme,
		LeaderElection:          enableLeaderElection,
		LeaderElectionID:        "gladysassistant.com.gladys-operator",
		LeaderElectionNamespace: watchNamespace,
		HealthProbeBindAddress:  ":8081",
		Cache: cache.Options{
			DefaultNamespaces: map[string]cache.Config{watchNamespace: {}},
		},
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err := (&controller.GladysIntegrationReconciler{
		Client:    mgr.GetClient(),
		APIReader: mgr.GetAPIReader(),
		Scheme:    mgr.GetScheme(),
		Config: reconciler.Config{
			PVCName:              os.Getenv("PVC_NAME"),
			ClusterPodCIDRs:      reconciler.ParseCIDRs(os.Getenv("CLUSTER_POD_CIDRS")),
			ClusterServiceCIDRs:  reconciler.ParseCIDRs(os.Getenv("CLUSTER_SERVICE_CIDRS")),
			NetworkPolicyEnabled: reconciler.ParseNetworkPolicyEnabled(os.Getenv("NETWORK_POLICY_ENABLED")),
		},
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "GladysIntegration")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "manager exited with error")
		os.Exit(1)
	}
}
